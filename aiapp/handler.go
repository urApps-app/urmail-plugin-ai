package aiapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ttlCacheSeconds    int64 = 86400   // 24 hours
	ttlQuotaSeconds    int64 = 172800  // 48 hours
	ttlPhishingSeconds int64 = 2592000 // 30 days
)

// PluginConfig holds the operator-configured settings for urmail-ai.
type PluginConfig struct {
	Provider                  string   `json:"provider"`
	Endpoint                  string   `json:"endpoint"`
	APIKey                    string   `json:"api_key"`
	Model                     string   `json:"model"`
	AllowPrivateEndpoint      bool     `json:"allow_private_endpoint"`
	AllowedPrivateEndpoints   []string `json:"allowed_private_endpoints"`
	EnableReadingAssist       bool     `json:"enable_reading_assist"`
	EnableWritingAssist       bool     `json:"enable_writing_assist"`
	EnablePhishingCheck       bool     `json:"enable_phishing_check"`
	PersonalBYOKMode          string   `json:"personal_byok_mode"`
	ApprovedBYOKEndpoints     []string `json:"approved_byok_endpoints"`
	DailyCallLimitPerMailbox  int      `json:"daily_call_limit_per_mailbox"`
	DailyTokenLimitPerMailbox int      `json:"daily_token_limit_per_mailbox"`
}

func defaultPluginConfig() PluginConfig {
	return PluginConfig{
		Provider:                  ProviderOpenAI,
		Endpoint:                  "https://api.openai.com/v1",
		Model:                     "gpt-4o-mini",
		EnableReadingAssist:       true,
		EnableWritingAssist:       true,
		EnablePhishingCheck:       true,
		PersonalBYOKMode:          "public",
		DailyCallLimitPerMailbox:  200,
		DailyTokenLimitPerMailbox: 500000,
	}
}

type userAIConfig struct {
	UseCustom     bool   `json:"use_custom"`
	Provider      string `json:"provider"`
	Endpoint      string `json:"endpoint"`
	Model         string `json:"model"`
	APIKey        string `json:"api_key,omitempty"`
	KeyConfigured bool   `json:"key_configured,omitempty"`
	ClearAPIKey   bool   `json:"clear_api_key,omitempty"`
}

type consentRecord struct {
	AllowCloud bool  `json:"allow_cloud"`
	UpdatedAt  int64 `json:"updated_at"`
}

type quotaRecord struct {
	Calls  int `json:"calls"`
	Tokens int `json:"tokens"`
}

type cachedResult struct {
	Result          json.RawMessage `json:"result"`
	TemplateVersion int             `json:"template_version"`
}

// WASMPlugin implements the urmail-ai WASM plugin lifecycle and HTTP handlers.
type WASMPlugin struct {
	plat Platform

	mu        sync.Mutex
	cfg       PluginConfig
	cfgLoaded bool
}

// NewWASMPlugin constructs a WASMPlugin bound to plat.
func NewWASMPlugin(plat Platform) (*WASMPlugin, error) {
	if plat == nil {
		return nil, errors.New("aiapp: nil platform")
	}
	return &WASMPlugin{plat: plat}, nil
}

// InvalidateConfig clears the cached plugin configuration.
func (p *WASMPlugin) InvalidateConfig() {
	p.mu.Lock()
	p.cfgLoaded = false
	p.mu.Unlock()
}

func (p *WASMPlugin) loadConfig(ctx context.Context) (PluginConfig, error) {
	p.mu.Lock()
	if p.cfgLoaded {
		cfg := p.cfg
		p.mu.Unlock()
		return cfg, nil
	}
	p.mu.Unlock()

	resp, err := p.plat.HostAPICall(ctx, HostAPICallRequest{
		Method: "GET",
		Path:   "/api/plugin/v1/self/config",
	})
	if err != nil {
		return PluginConfig{}, err
	}
	if resp.Error != "" {
		return PluginConfig{}, errors.New(resp.Error)
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return PluginConfig{}, fmt.Errorf("self/config returned HTTP %d", resp.Status)
	}
	rawBody, err := base64.StdEncoding.DecodeString(resp.BodyB64)
	if err != nil {
		return PluginConfig{}, err
	}
	var envelope struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		return PluginConfig{}, err
	}

	cfg := defaultPluginConfig()
	if len(envelope.Config) > 0 {
		if err := json.Unmarshal(envelope.Config, &cfg); err != nil {
			return PluginConfig{}, err
		}
	}
	if cfg.Provider == "" {
		cfg.Provider = ProviderOpenAI
	}
	if cfg.PersonalBYOKMode == "" {
		cfg.PersonalBYOKMode = "public"
	}

	p.mu.Lock()
	p.cfg = cfg
	p.cfgLoaded = true
	p.mu.Unlock()
	return cfg, nil
}

// logPanic records that a panic was converted into a controlled error. The
// panic value is deliberately not logged: it may embed request data.
func (p *WASMPlugin) logPanic(op string) {
	defer func() { _ = recover() }()
	p.plat.Log("error", "urmail-ai recovered from panic", map[string]any{"op": op})
}

// HandleAction handles console management actions (such as "test").
func (p *WASMPlugin) HandleAction(ctx context.Context, req ActionRequest) (resp ActionResponse) {
	defer func() {
		if r := recover(); r != nil {
			p.logPanic("action")
			resp = ActionResponse{OK: false, Error: "internal error"}
		}
	}()
	if len(req.ActionID) > 64 || req.ActionID != "test" {
		return ActionResponse{OK: false, Error: "unknown action"}
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return ActionResponse{OK: false, Error: err.Error()}
	}
	models, err := fetchModelsWithProvider(ctx, p.plat, providerConfig{
		Kind:     cfg.Provider,
		Endpoint: cfg.Endpoint,
		Model:    cfg.Model,
		APIKey:   cfg.APIKey,
	})
	if err != nil {
		return ActionResponse{OK: false, Error: truncateRunes(err.Error(), 300)}
	}
	data, _ := json.Marshal(map[string]any{"models": models, "provider": cfg.Provider})
	return ActionResponse{
		OK:         true,
		MessageKey: "plugin.ai.action.test_ok",
		Data:       data,
	}
}

// HandleHTTP dispatches internal HTTP calls from core proxy / gateway.
func (p *WASMPlugin) HandleHTTP(ctx context.Context, req PluginHTTPRequest) (resp PluginHTTPResponse) {
	defer func() {
		if r := recover(); r != nil {
			p.logPanic("handle_http")
			resp = jsonError(500, "INTERNAL_ERROR", "internal error")
		}
	}()
	if msg, ok := validateRequestEnvelope(req); !ok {
		status := 400
		if len(req.BodyB64) > maxRequestBodyB64 {
			status = 413
		}
		return jsonError(status, "INVALID_PARAMS", msg)
	}
	req.Method = strings.ToUpper(strings.TrimSpace(req.Method))
	route := normalizeAIRoutePath(req.Path)
	switch {
	case req.Method == http.MethodGet && route == "/target":
		return p.handleMailboxTarget(ctx, req)
	case req.Method == http.MethodGet && route == "/widget":
		return p.handleGetWidget(ctx, req)
	case req.Method == http.MethodGet && route == "/preferences":
		return p.handleGetMailboxPreferences(ctx, req)
	case req.Method == http.MethodPatch && route == "/preferences":
		return p.handlePutMailboxSettings(ctx, req)
	case req.Method == http.MethodGet && route == "/settings":
		return p.handleGetMailboxSettings(ctx, req)
	case req.Method == http.MethodPut && route == "/settings":
		return p.handlePutMailboxSettings(ctx, req)
	case req.Method == http.MethodPost && route == "/consent":
		return p.handleMailboxConsent(ctx, req)
	case req.Method == http.MethodPost && route == "/models":
		return p.handleMailboxModels(ctx, req)
	case req.Method == http.MethodPost && route == "/assist":
		return p.handleMailboxAssist(ctx, req)
	case req.Method == http.MethodGet && route == "/phishing":
		return p.handleGetPhishing(ctx, req)
	case req.Method == http.MethodPost && route == "/summarize":
		return p.handlePluginSummarize(ctx, req)
	default:
		return jsonError(404, "NOT_FOUND", "route not found")
	}
}

func normalizeAIRoutePath(raw string) string {
	p := strings.TrimSpace(raw)
	if before, _, ok := strings.Cut(p, "?"); ok {
		p = before
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	for _, prefix := range []string{"/v1/mailbox", "/v1/plugin", "/v1/ai", "/ai"} {
		if p == prefix {
			return "/"
		}
		if strings.HasPrefix(p, prefix+"/") {
			return strings.TrimPrefix(p, prefix)
		}
	}
	return p
}

// OnActivate resets cached configuration and logs plugin activation.
func (p *WASMPlugin) OnActivate(_ context.Context) {
	p.InvalidateConfig()
	p.plat.Log("info", "urmail-ai activated", nil)
}

// OnDeactivate resets cached configuration and logs plugin deactivation.
func (p *WASMPlugin) OnDeactivate(_ context.Context) {
	p.InvalidateConfig()
	p.plat.Log("info", "urmail-ai deactivated", nil)
}

type widgetConfig struct {
	ShowQuickPrompts *bool `json:"show_quick_prompts,omitempty"`
}

func parseRequestQuery(req PluginHTTPRequest) url.Values {
	rawQuery := req.Query
	if rawQuery == "" {
		if _, after, ok := strings.Cut(req.Path, "?"); ok {
			rawQuery = after
		}
	}
	params, _ := url.ParseQuery(rawQuery)
	return params
}

func (p *WASMPlugin) handleGetWidget(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	var wcfg widgetConfig
	if rawCfg := strings.TrimSpace(parseRequestQuery(req).Get("config")); rawCfg != "" {
		if len(rawCfg) > maxWidgetConfig {
			return jsonError(400, "INVALID_PARAMS", "widget config too large")
		}
		if err := json.Unmarshal([]byte(rawCfg), &wcfg); err != nil {
			return jsonError(400, "INVALID_PARAMS", "invalid widget config json")
		}
	}
	showQuickPrompts := true
	if wcfg.ShowQuickPrompts != nil {
		showQuickPrompts = *wcfg.ShowQuickPrompts
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	userCfg, hasCustom, _ := p.getUserConfig(ctx, mailboxID)
	activeProvider := cfg.Provider
	activeModel := cfg.Model
	activeEndpoint := cfg.Endpoint
	allowed := cfg.Endpoint != "" && cfg.Model != ""
	if hasCustom && userCfg.UseCustom && cfg.PersonalBYOKMode != "disabled" {
		if err := validateBYOKGovernance(cfg, userCfg.Endpoint); err == nil {
			activeProvider = userCfg.Provider
			activeModel = userCfg.Model
			activeEndpoint = userCfg.Endpoint
			allowed = activeEndpoint != "" && activeModel != ""
		}
	}
	anyAssistEnabled := cfg.EnableReadingAssist || cfg.EnableWritingAssist || cfg.EnablePhishingCheck
	visible := anyAssistEnabled && (allowed || cfg.PersonalBYOKMode != "disabled")
	if !allowed {
		return jsonResponse(200, map[string]any{
			"visible":            visible,
			"badge_key":          "plugin.urmail_ai.ui.unconfigured",
			"badge_variant":      "secondary",
			"show_quick_prompts": showQuickPrompts,
			"action_route":       "/workspace/settings?tab=plugin:urmail-ai",
			"empty": map[string]any{
				"title_key":        "plugin.urmail-ai.widget.empty.title",
				"description_key":  "plugin.urmail-ai.widget.empty.description",
				"action_label_key": "plugin.urmail-ai.widget.empty.action",
				"action_route":     "/workspace/settings?tab=plugin:urmail-ai",
			},
		})
	}

	quota := p.getDailyQuota(ctx, mailboxID)
	valueKey := "plugin.urmail-ai.widget.quota_value_unlimited"
	valueParams := map[string]any{"used": quota.Calls}
	if cfg.DailyCallLimitPerMailbox > 0 {
		valueKey = "plugin.urmail-ai.widget.quota_value_limited"
		valueParams = map[string]any{
			"used":  quota.Calls,
			"limit": cfg.DailyCallLimitPerMailbox,
		}
	}

	items := []map[string]any{
		{
			"id":           "active_model",
			"label_key":    "plugin.urmail-ai.widget.item.provider_model",
			"label_params": map[string]any{"provider": activeProvider, "model": activeModel},
			"meta_key":     "plugin.urmail_ai.ui.ready",
			"status":       "ok",
			"route":        "/workspace/settings?tab=plugin:urmail-ai",
		},
	}
	var actions []map[string]any
	if showQuickPrompts {
		if cfg.EnableReadingAssist {
			items = append(items, map[string]any{
				"id":        "summarize",
				"label_key": "plugin.urmail-ai.widget.item.summarize",
				"meta_key":  "plugin.urmail_ai.ui.summarize",
				"status":    "ok",
				"route":     "/workspace/mail",
			})
		}
		if cfg.EnableWritingAssist {
			items = append(items, map[string]any{
				"id":        "draft",
				"label_key": "plugin.urmail-ai.widget.item.draft",
				"meta_key":  "plugin.urmail_ai.ui.draft_reply",
				"status":    "ok",
				"route":     "/workspace/mail",
			})
		}
		if cfg.EnablePhishingCheck {
			items = append(items, map[string]any{
				"id":        "phishing",
				"label_key": "plugin.urmail-ai.widget.item.phishing",
				"meta_key":  "plugin.urmail_ai.ui.phishing_check",
				"status":    "ok",
				"route":     "/workspace/mail",
			})
		}
		actions = []map[string]any{
			{
				"id":        "open_mail",
				"label_key": "plugin.urmail-ai.widget.action.open_mail",
				"route":     "/workspace/mail",
				"variant":   "outline",
			},
			{
				"id":        "open_settings",
				"label_key": "plugin.urmail-ai.widget.action.settings",
				"route":     "/workspace/settings?tab=plugin:urmail-ai",
				"variant":   "ghost",
			},
		}
	}

	payload := map[string]any{
		"configured":         true,
		"provider":           activeProvider,
		"model":              activeModel,
		"calls_today":        quota.Calls,
		"daily_call_limit":   cfg.DailyCallLimitPerMailbox,
		"visible":            visible,
		"value_key":          valueKey,
		"value_params":       valueParams,
		"subtitle_key":       "plugin.urmail-ai.widget.quota_subtitle",
		"badge_key":          "plugin.urmail_ai.ui.ready",
		"badge_variant":      "success",
		"items":              items,
		"show_quick_prompts": showQuickPrompts,
		"action_route":       "/workspace/settings?tab=plugin:urmail-ai",
		"action_label_key":   "plugin.urmail-ai.widget.action.settings",
	}
	if len(actions) > 0 {
		payload["actions"] = actions
	}
	return jsonResponse(200, payload)
}

func (p *WASMPlugin) handleGetMailboxPreferences(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	userCfg, hasCustom, _ := p.getUserConfig(ctx, mailboxID)
	if !hasCustom {
		userCfg = userAIConfig{Provider: ProviderOpenAI}
	}
	userCfg.APIKey = ""
	userCfg.ClearAPIKey = false
	return jsonResponse(200, userCfg)
}

func (p *WASMPlugin) handleMailboxTarget(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}

	userCfg, hasCustom, _ := p.getUserConfig(ctx, mailboxID)
	activeProvider := cfg.Provider
	activeModel := cfg.Model
	activeEndpoint := cfg.Endpoint
	isCustom := false
	allowed := cfg.Endpoint != "" && cfg.Model != ""

	if hasCustom && userCfg.UseCustom && cfg.PersonalBYOKMode != "disabled" {
		if err := validateBYOKGovernance(cfg, userCfg.Endpoint); err == nil {
			isCustom = true
			activeProvider = userCfg.Provider
			activeModel = userCfg.Model
			activeEndpoint = userCfg.Endpoint
			allowed = activeEndpoint != "" && activeModel != ""
		}
	}

	isCloud := isCloudEndpoint(activeProvider, activeEndpoint)
	consentRequired := false
	if isCloud && !isCustom && allowed {
		consented, _ := p.hasCloudConsent(ctx, mailboxID)
		consentRequired = !consented
	}

	quota := p.getDailyQuota(ctx, mailboxID)
	return jsonResponse(200, map[string]any{
		"enabled":            true,
		"plugin_enabled":     true,
		"allowed":            allowed,
		"is_custom":          isCustom,
		"provider":           activeProvider,
		"model":              activeModel,
		"endpoint":           activeEndpoint,
		"is_cloud":           isCloud,
		"consent_required":   consentRequired,
		"personal_byok_mode": cfg.PersonalBYOKMode,
		"approved_endpoints": cfg.ApprovedBYOKEndpoints,
		"features": map[string]bool{
			"reading_assist": cfg.EnableReadingAssist,
			"writing_assist": cfg.EnableWritingAssist,
			"phishing_check": cfg.EnablePhishingCheck,
		},
		"ui_labels": map[string]string{
			"title":              "plugin.urmail_ai.ui.title",
			"summarize":          "plugin.urmail_ai.ui.summarize",
			"draft_reply":        "plugin.urmail_ai.ui.draft_reply",
			"write":              "plugin.urmail_ai.ui.write",
			"generate":           "plugin.urmail_ai.ui.generate",
			"consent_banner":     "plugin.urmail_ai.ui.consent_banner",
			"allow_cloud":        "plugin.urmail_ai.ui.allow_cloud_ai",
			"thinking":           "plugin.urmail_ai.ui.thinking",
			"insert_reply":       "plugin.urmail_ai.ui.insert_reply",
			"prompt_placeholder": "plugin.urmail_ai.ui.prompt_placeholder",
			"phishing_high":      "plugin.urmail_ai.ui.phishing_high",
			"phishing_medium":    "plugin.urmail_ai.ui.phishing_medium",
			"note_summarize":     "plugin.urmail_ai.ui.note_summarize",
			"note_polish":        "plugin.urmail_ai.ui.note_polish",
			"note_expand":        "plugin.urmail_ai.ui.note_expand",
			"task_breakdown":     "plugin.urmail_ai.ui.task_breakdown",
		},
		"quota": map[string]int{
			"daily_call_limit":  cfg.DailyCallLimitPerMailbox,
			"used_calls":        quota.Calls,
			"daily_token_limit": cfg.DailyTokenLimitPerMailbox,
			"used_tokens":       quota.Tokens,
		},
	})
}

func (p *WASMPlugin) handleGetMailboxSettings(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	userCfg, hasCustom, _ := p.getUserConfig(ctx, mailboxID)
	if !hasCustom {
		userCfg = userAIConfig{Provider: ProviderOpenAI}
	}
	userCfg.KeyConfigured = strings.TrimSpace(userCfg.APIKey) != ""
	userCfg.APIKey = ""
	userCfg.ClearAPIKey = false

	consented, _ := p.hasCloudConsent(ctx, mailboxID)
	quota := p.getDailyQuota(ctx, mailboxID)

	return jsonResponse(200, map[string]any{
		"ai":                 userCfg,
		"personal_byok_mode": cfg.PersonalBYOKMode,
		"approved_endpoints": cfg.ApprovedBYOKEndpoints,
		"cloud_consented":    consented,
		"quota": map[string]int{
			"daily_call_limit":  cfg.DailyCallLimitPerMailbox,
			"used_calls":        quota.Calls,
			"daily_token_limit": cfg.DailyTokenLimitPerMailbox,
			"used_tokens":       quota.Tokens,
		},
	})
}

func (p *WASMPlugin) handlePutMailboxSettings(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	var incoming userAIConfig
	if err := decodeRequestJSON(req.BodyB64, &incoming); err != nil {
		return jsonError(400, "INVALID_PARAMS", "invalid json")
	}
	if msg := validateUserAIConfigFields(incoming); msg != "" {
		return jsonError(400, "INVALID_PARAMS", msg)
	}
	if incoming.UseCustom && cfg.PersonalBYOKMode == "disabled" {
		return jsonError(403, "AI_PERSONAL_BYOK_DISABLED", "personal BYOK is disabled")
	}
	if incoming.UseCustom {
		if err := validateBYOKGovernance(cfg, incoming.Endpoint); err != nil {
			return jsonError(403, "AI_ENDPOINT_FORBIDDEN", err.Error())
		}
	}

	existing, _, _ := p.getUserConfig(ctx, mailboxID)
	secret := strings.TrimSpace(incoming.APIKey)
	if incoming.ClearAPIKey {
		secret = ""
	} else if secret == "" {
		secret = existing.APIKey
	}

	toSave := userAIConfig{
		UseCustom: incoming.UseCustom,
		Provider:  strings.TrimSpace(incoming.Provider),
		Endpoint:  strings.TrimSpace(incoming.Endpoint),
		Model:     strings.TrimSpace(incoming.Model),
		APIKey:    secret,
	}
	if toSave.Provider == "" {
		toSave.Provider = ProviderOpenAI
	}
	raw, _ := json.Marshal(toSave) //nolint:gosec // user_cfg KV stores per-mailbox BYOK key inside host-encrypted secret KV
	if err := p.plat.KVPut(ctx, userConfigSecretKVKey(mailboxID), raw, 0); err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	_ = p.plat.KVDelete(ctx, userConfigLegacyKVKey(mailboxID))

	toSave.KeyConfigured = toSave.APIKey != ""
	toSave.APIKey = ""
	return jsonResponse(200, map[string]any{"ai": toSave})
}

func (p *WASMPlugin) handleMailboxConsent(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	var body struct {
		AllowCloud bool `json:"allow_cloud"`
	}
	if err := decodeRequestJSON(req.BodyB64, &body); err != nil {
		return jsonError(400, "INVALID_PARAMS", "invalid json")
	}
	rec := consentRecord{
		AllowCloud: body.AllowCloud,
		UpdatedAt:  p.plat.NowUnix(),
	}
	raw, _ := json.Marshal(rec)
	if err := p.plat.KVPut(ctx, fmt.Sprintf("consent:%d", mailboxID), raw, 0); err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	return jsonResponse(200, map[string]any{"allow_cloud": body.AllowCloud})
}

func (p *WASMPlugin) handleMailboxModels(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	var body struct {
		Provider string `json:"provider"`
		Endpoint string `json:"endpoint"`
		Model    string `json:"model"`
		APIKey   string `json:"api_key"`
	}
	_ = decodeRequestJSON(req.BodyB64, &body)
	if msg := validateUserAIConfigFields(userAIConfig{Provider: body.Provider, Endpoint: body.Endpoint, Model: body.Model, APIKey: body.APIKey}); msg != "" {
		return jsonError(400, "INVALID_PARAMS", msg)
	}

	var pCfg providerConfig
	if strings.TrimSpace(body.Endpoint) != "" {
		if cfg.PersonalBYOKMode == "disabled" {
			return jsonError(403, "AI_PERSONAL_BYOK_DISABLED", "personal BYOK is disabled")
		}
		if err := validateBYOKGovernance(cfg, body.Endpoint); err != nil {
			return jsonError(403, "AI_ENDPOINT_FORBIDDEN", err.Error())
		}
		key := strings.TrimSpace(body.APIKey)
		if key == "" {
			if saved, ok, _ := p.getUserConfig(ctx, mailboxID); ok && strings.TrimRight(saved.Endpoint, "/") == strings.TrimRight(body.Endpoint, "/") {
				key = saved.APIKey
			}
		}
		pCfg = providerConfig{
			Kind:     body.Provider,
			Endpoint: body.Endpoint,
			Model:    body.Model,
			APIKey:   key,
		}
	} else {
		pCfg = providerConfig{
			Kind:     cfg.Provider,
			Endpoint: cfg.Endpoint,
			Model:    cfg.Model,
			APIKey:   cfg.APIKey,
		}
	}

	models, err := fetchModelsWithProvider(ctx, p.plat, pCfg)
	if err != nil {
		return mapProviderError(err)
	}
	return jsonResponse(200, map[string]any{"status": "reachable", "models": models})
}

func (p *WASMPlugin) handleMailboxAssist(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}

	var input struct {
		Operation      string `json:"operation"`
		Action         string `json:"action"`
		Mode           string `json:"mode"`
		Subject        string `json:"subject"`
		Body           string `json:"body"`
		Text           string `json:"text"`
		From           string `json:"from"`
		Draft          string `json:"draft"`
		Instruction    string `json:"instruction"`
		Prompt         string `json:"prompt"`
		TargetLanguage string `json:"target_language"`
		LengthLimit    int    `json:"length_limit"`
		Folder         string `json:"folder"`
		UID            uint32 `json:"uid"`
		UIDValidity    uint32 `json:"uid_validity"`
		ConsentCloud   bool   `json:"consent_cloud"`
	}
	if err := decodeRequestJSON(req.BodyB64, &input); err != nil {
		return jsonError(400, "INVALID_PARAMS", "invalid json")
	}

	if input.Body == "" && input.Text != "" {
		input.Body = input.Text
	}
	if input.Instruction == "" && input.Prompt != "" {
		input.Instruction = input.Prompt
	}
	if input.Operation == "" && input.Action == "" && input.Mode != "" {
		input.Action = input.Mode
	}
	if input.Operation == "" && input.Action != "" {
		switch input.Action {
		case "draft":
			input.Operation = "draft_new"
		case "summarize_note":
			input.Operation = "summarize"
		case "polish_note":
			input.Operation = "polish"
			if input.Draft == "" {
				input.Draft = input.Body
			}
		case "expand_note":
			input.Operation = "custom"
			if input.Instruction == "" {
				input.Instruction = "Expand and elaborate on the following note content clearly."
			}
		case "breakdown_task", "extract_tasks":
			input.Operation = "todos"
		default:
			input.Operation = input.Action
		}
	}

	if !isOperationAllowed(cfg, input.Operation) {
		return jsonError(403, "AI_DISABLED", "requested AI feature is disabled")
	}

	if input.Operation == "draft_new" && input.Body == "" {
		input.Body = input.Instruction
	}

	opIn := operationInput{
		Operation:      input.Operation,
		Subject:        input.Subject,
		Body:           input.Body,
		From:           input.From,
		Draft:          input.Draft,
		Instruction:    input.Instruction,
		TargetLanguage: input.TargetLanguage,
		LengthLimit:    input.LengthLimit,
	}
	compReq, tplVersion, err := buildPromptRequest(p.plat, opIn)
	if err != nil {
		return jsonError(400, "INVALID_PARAMS", err.Error())
	}

	// Resolve active provider (custom BYOK vs platform default)
	pCfg := providerConfig{
		Kind:     cfg.Provider,
		Endpoint: cfg.Endpoint,
		Model:    cfg.Model,
		APIKey:   cfg.APIKey,
	}
	isCustom := false
	if userCfg, hasCustom, _ := p.getUserConfig(ctx, mailboxID); hasCustom && userCfg.UseCustom {
		if cfg.PersonalBYOKMode == "disabled" {
			return jsonError(403, "AI_PERSONAL_BYOK_DISABLED", "personal BYOK is disabled")
		}
		if err := validateBYOKGovernance(cfg, userCfg.Endpoint); err != nil {
			return jsonError(403, "AI_ENDPOINT_FORBIDDEN", err.Error())
		}
		isCustom = true
		pCfg = providerConfig{
			Kind:     userCfg.Provider,
			Endpoint: userCfg.Endpoint,
			Model:    userCfg.Model,
			APIKey:   userCfg.APIKey,
		}
	}

	if !isCustom && isCloudEndpoint(pCfg.Kind, pCfg.Endpoint) {
		consented, _ := p.hasCloudConsent(ctx, mailboxID)
		if !consented {
			if input.ConsentCloud {
				rawConsent, _ := json.Marshal(consentRecord{AllowCloud: true, UpdatedAt: p.plat.NowUnix()})
				_ = p.plat.KVPut(ctx, fmt.Sprintf("consent:%d", mailboxID), rawConsent, 0)
			} else {
				return jsonError(403, "AI_CLOUD_CONSENT_REQUIRED", "cloud AI consent required")
			}
		}
	}

	if !isCustom {
		quota := p.getDailyQuota(ctx, mailboxID)
		if (cfg.DailyCallLimitPerMailbox > 0 && quota.Calls >= cfg.DailyCallLimitPerMailbox) ||
			(cfg.DailyTokenLimitPerMailbox > 0 && quota.Tokens >= cfg.DailyTokenLimitPerMailbox) {
			return jsonError(429, "AI_QUOTA_EXCEEDED", "daily AI quota exceeded")
		}
	}

	cacheKey := p.buildCacheKey(mailboxID, pCfg.Kind, pCfg.Model, opIn)
	if rawCache, found, err := p.plat.KVGet(ctx, cacheKey); err == nil && found {
		var cached cachedResult
		if json.Unmarshal(rawCache, &cached) == nil && len(cached.Result) > 0 {
			return jsonResponse(200, map[string]any{
				"result":           cached.Result,
				"degraded":         false,
				"degrade_reason":   "",
				"template_version": cached.TemplateVersion,
				"cache_hit":        true,
			})
		}
	}

	compResp, err := completeWithProvider(ctx, p.plat, pCfg, compReq)
	if err != nil {
		return mapProviderError(err)
	}
	validated, err := validateOperationOutput(input.Operation, compResp.Content)
	if err != nil {
		return jsonError(502, "AI_UNAVAILABLE", "model returned invalid schema")
	}

	if !isCustom {
		p.incrementDailyQuota(ctx, mailboxID, compResp.TotalTokens)
	}

	cacheBytes, _ := json.Marshal(cachedResult{Result: validated, TemplateVersion: tplVersion})
	_ = p.plat.KVPut(ctx, cacheKey, cacheBytes, ttlCacheSeconds)

	if input.Operation == "phishing" && input.Folder != "" && input.UIDValidity > 0 && input.UID > 0 {
		phishKey := phishingKVKey(mailboxID, input.Folder, input.UIDValidity, input.UID)
		_ = p.plat.KVPut(ctx, phishKey, validated, ttlPhishingSeconds)
	}

	return jsonResponse(200, map[string]any{
		"result":           validated,
		"degraded":         false,
		"degrade_reason":   "",
		"template_version": tplVersion,
		"cache_hit":        false,
	})
}

func (p *WASMPlugin) handleGetPhishing(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	params := parseRequestQuery(req)
	folder := strings.TrimSpace(params.Get("folder"))
	uidValidity64, _ := strconv.ParseUint(params.Get("uid_validity"), 10, 32)
	uid64, _ := strconv.ParseUint(params.Get("uid"), 10, 32)
	if folder == "" || len(folder) > maxFolderLen || uidValidity64 == 0 || uid64 == 0 {
		return jsonError(400, "INVALID_PARAMS", "missing folder, uid_validity, or uid")
	}
	raw, found, err := p.plat.KVGet(ctx, phishingKVKey(mailboxID, folder, uint32(uidValidity64), uint32(uid64)))
	if err != nil || !found || len(raw) == 0 {
		return jsonResponse(200, map[string]any{})
	}
	return jsonResponse(200, map[string]any{"phishing": json.RawMessage(raw)})
}

// RenderMetaFilter enriches mail.message.render_meta filter values with cached
// AI phishing/safety metadata when available for the target message.
func (p *WASMPlugin) RenderMetaFilter(ctx context.Context, mailboxID int64, rawValue, rawArgs json.RawMessage) (out json.RawMessage) {
	defer func() {
		if r := recover(); r != nil {
			p.logPanic("render_meta")
			out = rawValue
		}
	}()
	if mailboxID <= 0 || len(rawArgs) == 0 || len(rawArgs) > maxFilterPayload || len(rawValue) > maxFilterPayload {
		return rawValue
	}
	var args struct {
		Folder      string `json:"folder"`
		UIDValidity uint32 `json:"uid_validity"`
		UID         uint32 `json:"uid"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return rawValue
	}
	folder := strings.TrimSpace(args.Folder)
	if folder == "" || len(folder) > maxFolderLen || args.UIDValidity == 0 || args.UID == 0 {
		return rawValue
	}
	raw, found, err := p.plat.KVGet(ctx, phishingKVKey(mailboxID, folder, args.UIDValidity, args.UID))
	if err != nil || !found || len(raw) == 0 {
		return rawValue
	}
	var cached struct {
		RiskLevel string   `json:"risk_level"`
		Summary   string   `json:"summary"`
		Reason    string   `json:"reason"`
		Reasons   []string `json:"reasons"`
	}
	if err := json.Unmarshal(raw, &cached); err != nil {
		return rawValue
	}

	cached.RiskLevel = truncateRunes(cached.RiskLevel, maxBadgeLabelRune)
	msg := strings.TrimSpace(cached.Summary)
	if msg == "" {
		msg = strings.TrimSpace(cached.Reason)
	}
	if msg == "" && len(cached.Reasons) > 0 {
		parts := make([]string, 0, len(cached.Reasons))
		for _, r := range cached.Reasons {
			if t := strings.TrimSpace(r); t != "" {
				parts = append(parts, t)
			}
		}
		msg = strings.Join(parts, "; ")
	}
	msg = truncateRunes(msg, maxBadgeMessageRune)

	meta := map[string]any{}
	if len(rawValue) > 0 && strings.TrimSpace(string(rawValue)) != "null" {
		if err := json.Unmarshal(rawValue, &meta); err != nil {
			return rawValue
		}
	}

	tone := "neutral"
	switch strings.ToLower(strings.TrimSpace(cached.RiskLevel)) {
	case "high", "critical":
		tone = "danger"
	case "medium", "warning":
		tone = "warning"
	case "low", "safe":
		tone = "success"
	}

	badges, _ := meta["badges"].([]any)
	if cached.RiskLevel != "" {
		badges = append(badges, map[string]any{
			"plugin_id": "urmail-ai",
			"label":     "AI: " + cached.RiskLevel,
			"tone":      tone,
			"tooltip":   msg,
		})
		meta["badges"] = badges
	}
	if tone == "danger" || tone == "warning" {
		banners, _ := meta["banners"].([]any)
		if msg != "" {
			banners = append(banners, map[string]any{
				"plugin_id": "urmail-ai",
				"title":     "AI Phishing Check",
				"message":   msg,
				"tone":      tone,
			})
			meta["banners"] = banners
		}
	}

	encoded, err := json.Marshal(meta)
	if err != nil {
		return rawValue
	}
	return encoded
}

func (p *WASMPlugin) handlePluginSummarize(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok || mailboxID <= 0 {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", err.Error())
	}
	if !cfg.EnableReadingAssist {
		return jsonError(403, "AI_DISABLED", "reading assist is disabled")
	}
	var body struct {
		Subject  string `json:"subject"`
		From     string `json:"from"`
		Body     string `json:"body"`
		Language string `json:"language"`
		MaxWords int    `json:"max_words"`
	}
	if err := decodeRequestJSON(req.BodyB64, &body); err != nil {
		return jsonError(400, "INVALID_PARAMS", "invalid json")
	}
	pCfg := providerConfig{
		Kind:     cfg.Provider,
		Endpoint: cfg.Endpoint,
		Model:    cfg.Model,
		APIKey:   cfg.APIKey,
	}
	if isCloudEndpoint(pCfg.Kind, pCfg.Endpoint) {
		consented, _ := p.hasCloudConsent(ctx, mailboxID)
		if !consented {
			return jsonError(403, "AI_CLOUD_CONSENT_REQUIRED", "cloud AI consent required")
		}
	}
	quota := p.getDailyQuota(ctx, mailboxID)
	if (cfg.DailyCallLimitPerMailbox > 0 && quota.Calls >= cfg.DailyCallLimitPerMailbox) ||
		(cfg.DailyTokenLimitPerMailbox > 0 && quota.Tokens >= cfg.DailyTokenLimitPerMailbox) {
		return jsonError(429, "AI_QUOTA_EXCEEDED", "daily AI quota exceeded")
	}

	opIn := operationInput{
		Operation:   "summarize",
		Subject:     body.Subject,
		From:        body.From,
		Body:        body.Body,
		LengthLimit: body.MaxWords * 6,
	}
	compReq, _, err := buildPromptRequest(p.plat, opIn)
	if err != nil {
		return jsonError(400, "INVALID_PARAMS", err.Error())
	}
	compResp, err := completeWithProvider(ctx, p.plat, pCfg, compReq)
	if err != nil {
		return mapProviderError(err)
	}
	validated, err := validateOperationOutput("summarize", compResp.Content)
	if err != nil {
		return jsonError(502, "AI_UNAVAILABLE", "model returned invalid schema")
	}
	p.incrementDailyQuota(ctx, mailboxID, compResp.TotalTokens)
	var sumObj struct {
		Bullets  []string `json:"bullets"`
		Language string   `json:"language"`
	}
	_ = json.Unmarshal(validated, &sumObj)
	return jsonResponse(200, map[string]any{
		"summary":  strings.Join(sumObj.Bullets, "\n"),
		"language": sumObj.Language,
		"model":    cfg.Model,
	})
}

func userConfigSecretKVKey(mailboxID int64) string {
	return fmt.Sprintf("secret:user_cfg:%d", mailboxID)
}

func userConfigLegacyKVKey(mailboxID int64) string {
	return fmt.Sprintf("user_cfg:%d", mailboxID)
}

func (p *WASMPlugin) getUserConfig(ctx context.Context, mailboxID int64) (userAIConfig, bool, error) {
	raw, found, err := p.plat.KVGet(ctx, userConfigSecretKVKey(mailboxID))
	if err != nil || !found {
		// Graceful fallback for legacy unencrypted entries or older hosts.
		raw, found, err = p.plat.KVGet(ctx, userConfigLegacyKVKey(mailboxID))
		if err != nil || !found {
			return userAIConfig{}, false, err
		}
	}
	var cfg userAIConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return userAIConfig{}, false, err
	}
	return cfg, true, nil
}

func (p *WASMPlugin) hasCloudConsent(ctx context.Context, mailboxID int64) (bool, error) {
	raw, found, err := p.plat.KVGet(ctx, fmt.Sprintf("consent:%d", mailboxID))
	if err != nil || !found {
		return false, err
	}
	var rec consentRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return false, err
	}
	return rec.AllowCloud, nil
}

func (p *WASMPlugin) dailyQuotaKey(mailboxID int64) string {
	day := time.Unix(p.plat.NowUnix(), 0).UTC().Format("2006-01-02")
	return fmt.Sprintf("quota:%d:%s", mailboxID, day)
}

func (p *WASMPlugin) getDailyQuota(ctx context.Context, mailboxID int64) quotaRecord {
	raw, found, err := p.plat.KVGet(ctx, p.dailyQuotaKey(mailboxID))
	if err != nil || !found {
		return quotaRecord{}
	}
	var q quotaRecord
	_ = json.Unmarshal(raw, &q)
	return q
}

func (p *WASMPlugin) incrementDailyQuota(ctx context.Context, mailboxID int64, tokens int) {
	key := p.dailyQuotaKey(mailboxID)
	q := p.getDailyQuota(ctx, mailboxID)
	q.Calls++
	if tokens > 0 {
		q.Tokens += tokens
	}
	raw, _ := json.Marshal(q)
	_ = p.plat.KVPut(ctx, key, raw, ttlQuotaSeconds)
}

func (p *WASMPlugin) buildCacheKey(mailboxID int64, provider, model string, in operationInput) string {
	raw, _ := json.Marshal(struct {
		Provider string
		Model    string
		Input    operationInput
	}{provider, model, in})
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("cache:%d:%s", mailboxID, hex.EncodeToString(sum[:16]))
}

func phishingKVKey(mailboxID int64, folder string, uidValidity, uid uint32) string {
	sum := sha256.Sum256([]byte(folder))
	return fmt.Sprintf("phishing:%d:%s:%d:%d", mailboxID, hex.EncodeToString(sum[:12]), uidValidity, uid)
}

func isOperationAllowed(cfg PluginConfig, op string) bool {
	switch op {
	case "summarize", "translate", "classify", "todos", "custom":
		return cfg.EnableReadingAssist
	case "draft_new", "draft_reply", "polish":
		return cfg.EnableWritingAssist
	case "phishing":
		return cfg.EnablePhishingCheck
	default:
		return false
	}
}

func isPrivateOrLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	return false
}

func validateBYOKGovernance(cfg PluginConfig, endpoint string) error {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		return errors.New("endpoint is required")
	}
	parsed, err := url.Parse(ep)
	if err != nil || parsed.Hostname() == "" {
		return errors.New("invalid endpoint URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && (!cfg.AllowPrivateEndpoint || scheme != "http") {
		return errors.New("endpoint must use https")
	}
	if isPrivateOrLocalHost(parsed.Hostname()) {
		if !cfg.AllowPrivateEndpoint {
			return errors.New("private endpoints are not allowed")
		}
		if len(cfg.AllowedPrivateEndpoints) > 0 {
			allowedMatch := false
			for _, allowed := range cfg.AllowedPrivateEndpoints {
				if strings.TrimRight(strings.TrimSpace(allowed), "/") == ep {
					allowedMatch = true
					break
				}
			}
			if !allowedMatch {
				return errors.New("endpoint is not in allowed_private_endpoints")
			}
		}
	}
	if cfg.PersonalBYOKMode == "approved" {
		for _, allowed := range cfg.ApprovedBYOKEndpoints {
			if strings.TrimRight(strings.TrimSpace(allowed), "/") == ep {
				return nil
			}
		}
		return errors.New("endpoint is not in approved_byok_endpoints")
	}
	return nil
}

func isCloudEndpoint(provider, endpoint string) bool {
	if strings.EqualFold(provider, ProviderOllama) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return true
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || host == "host.docker.internal" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return false
	}
	return true
}

func mailboxIDFromHeader(headers map[string]string) (int64, bool) {
	for k, v := range headers {
		if strings.EqualFold(k, "X-Urmail-Mailbox-ID") {
			id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err == nil && id > 0 {
				return id, true
			}
		}
	}
	return 0, false
}

func decodeRequestJSON(bodyB64 string, dst any) error {
	if bodyB64 == "" {
		return errors.New("empty body")
	}
	if len(bodyB64) > maxRequestBodyB64 {
		return errors.New("request body too large")
	}
	raw, err := base64.StdEncoding.DecodeString(bodyB64)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// mapProviderError converts provider failures into stable, user-safe API
// errors. Upstream error text (host errors, response bodies) is never echoed to
// callers because it may embed endpoint URLs or credentials.
func mapProviderError(err error) PluginHTTPResponse {
	switch {
	case errors.Is(err, errProviderDisabled):
		return jsonError(403, "AI_DISABLED", errProviderDisabled.Error())
	case errors.Is(err, errProviderUnauth):
		return jsonError(403, "AI_DISABLED", errProviderUnauth.Error())
	case errors.Is(err, errProviderRateLimit):
		return jsonError(429, "AI_RATE_LIMITED", errProviderRateLimit.Error())
	case errors.Is(err, errInvalidRequest):
		return jsonError(400, "INVALID_PARAMS", errInvalidRequest.Error())
	case errors.Is(err, errInvalidResponse):
		return jsonError(502, "AI_PROVIDER_UNREACHABLE", errInvalidResponse.Error())
	default:
		return jsonError(502, "AI_PROVIDER_UNREACHABLE", errProviderUnreachable.Error())
	}
}

func jsonResponse(status int, payload any) PluginHTTPResponse {
	raw, _ := json.Marshal(payload)
	return PluginHTTPResponse{
		Status:  status,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(raw),
	}
}

func jsonError(status int, code, message string) PluginHTTPResponse {
	return jsonResponse(status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
