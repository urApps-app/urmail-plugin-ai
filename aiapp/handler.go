package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// PluginConfig holds the operator-configured settings for urmail-ai.
type PluginConfig struct {
	CostMicrosPerThousandTokens *int64   `json:"cost_micros_per_thousand_tokens,omitempty"`
	Provider                    string   `json:"provider"`
	Endpoint                    string   `json:"endpoint"`
	APIKey                      string   `json:"api_key"`
	Model                       string   `json:"model"`
	AllowPrivateEndpoint        bool     `json:"allow_private_endpoint"`
	AllowedPrivateEndpoints     []string `json:"allowed_private_endpoints"`
	EnableReadingAssist         bool     `json:"enable_reading_assist"`
	EnableWritingAssist         bool     `json:"enable_writing_assist"`
	EnablePhishingCheck         bool     `json:"enable_phishing_check"`
	PersonalBYOKMode            string   `json:"personal_byok_mode"`
	ApprovedBYOKEndpoints       []string `json:"approved_byok_endpoints"`
}

func defaultPluginConfig() PluginConfig {
	return PluginConfig{
		Provider:            ProviderOpenAI,
		Endpoint:            "https://api.openai.com/v1",
		Model:               "gpt-4o-mini",
		EnableReadingAssist: true,
		EnableWritingAssist: true,
		EnablePhishingCheck: true,
		PersonalBYOKMode:    "public",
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

// WASMPlugin implements the urmail-ai WASM plugin lifecycle and HTTP handlers.
type WASMPlugin struct {
	plat   Platform
	taskMu sync.Mutex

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
		return ActionResponse{OK: false, Error: "provider connection failed"}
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
	case req.Method == http.MethodGet && (route == "/settings" || route == "/preferences"):
		return p.handleGetMailboxPreferences(ctx, req)
	case (req.Method == http.MethodPatch || req.Method == http.MethodPut) && (route == "/settings" || route == "/preferences"):
		return p.handlePutMailboxSettings(ctx, req)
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

func (p *WASMPlugin) handleGetMailboxPreferences(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	mailboxID, ok := mailboxIDFromHeader(req.Headers)
	if !ok {
		return jsonError(401, "MAILBOX_AUTHORIZATION_DENIED", "missing mailbox id")
	}
	userCfg, hasCustom, err := p.getUserConfig(ctx, mailboxID)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", "preferences unavailable")
	}
	if !hasCustom {
		userCfg = userAIConfig{Provider: ProviderOpenAI}
	}
	userCfg.KeyConfigured = strings.TrimSpace(userCfg.APIKey) != ""
	userCfg.APIKey = ""
	userCfg.ClearAPIKey = false
	return jsonResponse(200, userCfg)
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

	existing, _, err := p.getUserConfig(ctx, mailboxID)
	if err != nil {
		return jsonError(503, "AI_UNAVAILABLE", "preferences unavailable")
	}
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

func userConfigSecretKVKey(mailboxID int64) string {
	return fmt.Sprintf("secret:user_cfg:%d", mailboxID)
}

func userConfigLegacyKVKey(mailboxID int64) string {
	return fmt.Sprintf("user_cfg:%d", mailboxID)
}

func (p *WASMPlugin) getUserConfig(ctx context.Context, mailboxID int64) (userAIConfig, bool, error) {
	raw, found, err := p.plat.KVGet(ctx, userConfigSecretKVKey(mailboxID))
	if err != nil {
		return userAIConfig{}, false, err
	}
	if !found {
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

func isCloudEndpoint(_ string, endpoint string) bool {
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
