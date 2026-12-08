// Package aiapp implements the urmail-ai WASM plugin logic.
package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type fakePlatform struct {
	mu      sync.Mutex
	kv      map[string][]byte
	cfgJSON json.RawMessage
	httpFn  func(req HostHTTPRequest) (HostHTTPResponse, error)
}

func newFakePlatform(cfg PluginConfig) *fakePlatform {
	raw, _ := json.Marshal(cfg)
	return &fakePlatform{
		kv:      make(map[string][]byte),
		cfgJSON: raw,
	}
}

func (f *fakePlatform) HostAPICall(_ context.Context, req HostAPICallRequest) (HostAPICallResponse, error) {
	if req.Path == "/api/plugin/v1/self/config" {
		body, _ := json.Marshal(map[string]any{"config": f.cfgJSON})
		return HostAPICallResponse{
			Status:  200,
			BodyB64: base64.StdEncoding.EncodeToString(body),
		}, nil
	}
	return HostAPICallResponse{Status: 404}, nil
}

func (f *fakePlatform) DoHTTPRequest(_ context.Context, req HostHTTPRequest) (HostHTTPResponse, error) {
	if f.httpFn != nil {
		return f.httpFn(req)
	}
	return HostHTTPResponse{Status: 404}, nil
}

func (f *fakePlatform) KVGet(_ context.Context, key string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.kv[key]
	return v, ok, nil
}

func (f *fakePlatform) KVPut(_ context.Context, key string, val []byte, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kv[key] = append([]byte(nil), val...)
	return nil
}

func (f *fakePlatform) KVDelete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.kv, key)
	return nil
}

func (f *fakePlatform) KVList(_ context.Context, prefix string, _ int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.kv {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (f *fakePlatform) Log(string, string, map[string]any) {}
func (f *fakePlatform) NowUnix() int64                     { return 1765000000 }
func (f *fakePlatform) RandomBytes(n int) []byte           { return make([]byte, n) }

func makeHTTPReq(method, path, query string, mailboxID int64, body any) PluginHTTPRequest {
	var bodyB64 string
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyB64 = base64.StdEncoding.EncodeToString(raw)
	}
	headers := map[string]string{}
	if mailboxID > 0 {
		headers["X-Urmail-Mailbox-ID"] = "42"
	}
	return PluginHTTPRequest{
		Method:  method,
		Path:    path,
		Query:   query,
		Headers: headers,
		BodyB64: bodyB64,
	}
}

func decodeHTTPResp(t *testing.T, resp PluginHTTPResponse) map[string]any {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(resp.BodyB64)
	if err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal resp %s: %v", string(raw), err)
	}
	return out
}

func TestSummarizeConsentQuotaCacheAndPhishingKV(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.APIKey = "sk-test"
	cfg.DailyCallLimitPerMailbox = 2
	plat := newFakePlatform(cfg)

	llmCalls := 0
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		llmCalls++
		if strings.HasSuffix(req.URL, "/chat/completions") {
			rawReq, _ := base64.StdEncoding.DecodeString(req.BodyB64)
			var payload map[string]any
			_ = json.Unmarshal(rawReq, &payload)
			msgs := payload["messages"].([]any)
			sys := msgs[0].(map[string]any)["content"].(string)

			var assistantJSON string
			if strings.Contains(sys, "risk_level") {
				assistantJSON = `{"score":0.9,"risk_level":"high","reasons":["urgent credential request"],"indicators":[{"type":"credential_request","evidence":"verify password"}]}`
			} else {
				assistantJSON = `{"bullets":["Invoice #101 is due"],"todos":[],"key_dates":[],"language":"en"}`
			}
			body, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": assistantJSON}}},
				"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150},
			})
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString(body)}, nil
		}
		return HostHTTPResponse{Status: 404}, nil
	}

	app, err := NewWASMPlugin(plat)
	if err != nil {
		t.Fatalf("NewWASMPlugin: %v", err)
	}

	// 1. Cloud consent required on first call
	r1 := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "summarize",
		"body":      "Please pay invoice #101.",
	}))
	if r1.Status != 403 {
		t.Fatalf("expected 403 consent required, got %d", r1.Status)
	}

	// 2. Consent and summarize
	rConsent := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/consent", "", 42, map[string]any{"allow_cloud": true}))
	if rConsent.Status != 200 {
		t.Fatalf("consent failed: %d", rConsent.Status)
	}
	r2 := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "summarize",
		"body":      "Please pay invoice #101.",
	}))
	if r2.Status != 200 {
		t.Fatalf("summarize failed: %d", r2.Status)
	}
	m2 := decodeHTTPResp(t, r2)
	if m2["cache_hit"] != false || llmCalls != 1 {
		t.Fatalf("expected cache miss and 1 llm call, got %+v calls=%d", m2, llmCalls)
	}

	// 3. Second identical summarize hits KV cache
	r3 := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "summarize",
		"body":      "Please pay invoice #101.",
	}))
	m3 := decodeHTTPResp(t, r3)
	if m3["cache_hit"] != true || llmCalls != 1 {
		t.Fatalf("expected cache hit, got %+v calls=%d", m3, llmCalls)
	}

	// 4. Phishing check persists to KV and is readable via GET /v1/mailbox/phishing
	rPhish := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation":    "phishing",
		"body":         "Click here to verify password now.",
		"folder":       "INBOX",
		"uid_validity": 9,
		"uid":          12,
	}))
	if rPhish.Status != 200 {
		t.Fatalf("phishing check failed: %d", rPhish.Status)
	}
	rGetPhish := app.HandleHTTP(context.Background(), makeHTTPReq("GET", "/v1/mailbox/phishing", "folder=INBOX&uid_validity=9&uid=12", 42, nil))
	if rGetPhish.Status != 200 {
		t.Fatalf("get phishing failed: %d", rGetPhish.Status)
	}
	phishBody := decodeHTTPResp(t, rGetPhish)
	if phishBody["phishing"] == nil {
		t.Fatalf("expected persisted phishing finding, got %+v", phishBody)
	}

	// 5. Daily call limit (2 calls) blocks 3rd unique non-cached call
	rQuotaBlocked := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "summarize",
		"body":      "A completely new message that misses cache.",
	}))
	if rQuotaBlocked.Status != 429 {
		t.Fatalf("expected 429 quota exceeded, got %d", rQuotaBlocked.Status)
	}
}

func TestOllamaAndAnthropicProvidersAndActionTest(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOllama
	cfg.Endpoint = "http://127.0.0.1:11434"
	cfg.Model = "qwen2.5:7b"
	cfg.AllowPrivateEndpoint = true

	plat := newFakePlatform(cfg)
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		switch {
		case strings.HasSuffix(req.URL, "/api/tags"):
			body := `{"models":[{"name":"qwen2.5:7b"}]}`
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
		case strings.HasSuffix(req.URL, "/api/chat"):
			body := `{"message":{"content":"{\"bullets\":[\"Local summary\"],\"todos\":[],\"key_dates\":[],\"language\":\"en\"}"},"prompt_eval_count":20,"eval_count":10}`
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
		case strings.HasSuffix(req.URL, "/v1/messages"):
			body := `{"content":[{"type":"text","text":"{\"revised_text\":\"Polished text.\",\"changes\":[],\"tone\":\"formal\"}"}],"usage":{"input_tokens":10,"output_tokens":5}}`
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
		default:
			return HostHTTPResponse{Status: 404}, nil
		}
	}

	app, _ := NewWASMPlugin(plat)
	actResp := app.HandleAction(context.Background(), ActionRequest{ActionID: "test"})
	if !actResp.OK {
		t.Fatalf("expected action test OK, got %+v", actResp)
	}

	// Local ollama does NOT require cloud consent
	sumResp := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "summarize",
		"body":      "Hello local model.",
	}))
	if sumResp.Status != 200 {
		t.Fatalf("expected 200 without cloud consent for local ollama, got %d", sumResp.Status)
	}

	// Personal BYOK using Anthropic
	putResp := app.HandleHTTP(context.Background(), makeHTTPReq("PUT", "/v1/mailbox/settings", "", 42, map[string]any{
		"use_custom": true,
		"provider":   "anthropic",
		"endpoint":   "https://api.anthropic.com",
		"model":      "claude-3-5-sonnet-latest",
		"api_key":    "sk-ant-test",
	}))
	if putResp.Status != 200 {
		t.Fatalf("put settings failed: %d", putResp.Status)
	}

	polResp := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/assist", "", 42, map[string]any{
		"operation": "polish",
		"draft":     "pls fix asap",
	}))
	if polResp.Status != 200 {
		t.Fatalf("anthropic polish failed: %d", polResp.Status)
	}
}

func TestPluginSummarizeRequiresMailboxHeaderAndIgnoresBodyMailboxID(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOpenAI
	cfg.Endpoint = "https://api.openai.com/v1"
	cfg.Model = "gpt-4o-mini"
	cfg.APIKey = "sk-test"
	cfg.DailyCallLimitPerMailbox = 1

	plat := newFakePlatform(cfg)
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		body := `{"choices":[{"message":{"content":"{\"bullets\":[\"Summary\"],\"todos\":[],\"key_dates\":[],\"language\":\"en\"}"}}],"usage":{"total_tokens":50}}`
		return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
	}
	app, _ := NewWASMPlugin(plat)

	// 1. Missing X-Urmail-Mailbox-ID must be rejected even if body.mailbox_id is provided.
	rNoHdr := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/summarize", "", 0, map[string]any{
		"mailbox_id": 999,
		"subject":    "Test",
		"body":       "Hello world",
	}))
	if rNoHdr.Status != 401 {
		t.Fatalf("expected 401 when X-Urmail-Mailbox-ID missing, got %d", rNoHdr.Status)
	}

	// 2. Cloud endpoint requires consent for header mailbox (42), ignoring spoofed body.mailbox_id (999).
	rNoConsent := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/summarize", "", 42, map[string]any{
		"mailbox_id": 999,
		"subject":    "Test",
		"body":       "Hello world",
	}))
	if rNoConsent.Status != 403 {
		t.Fatalf("expected 403 cloud consent required, got %d", rNoConsent.Status)
	}

	// Grant consent for mailbox 42.
	rConsent := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/v1/mailbox/consent", "", 42, map[string]any{
		"allow_cloud": true,
	}))
	if rConsent.Status != 200 {
		t.Fatalf("consent failed: %d", rConsent.Status)
	}

	// 3. First summarize succeeds and charges quota to mailbox 42 (not 999).
	rOK := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/summarize", "", 42, map[string]any{
		"mailbox_id": 999,
		"subject":    "Test",
		"body":       "Hello world",
	}))
	if rOK.Status != 200 {
		t.Fatalf("expected 200 summarize, got %d", rOK.Status)
	}

	// Spoofed mailbox 999 must have 0 quota usage, while mailbox 42 has 1 and is now at limit.
	if q999 := app.getDailyQuota(context.Background(), 999); q999.Calls != 0 {
		t.Fatalf("expected mailbox 999 quota 0, got %d", q999.Calls)
	}
	if q42 := app.getDailyQuota(context.Background(), 42); q42.Calls != 1 {
		t.Fatalf("expected mailbox 42 quota 1, got %d", q42.Calls)
	}

	// 4. Second summarize for mailbox 42 is blocked by daily quota even with spoofed body.mailbox_id=999.
	rQuota := app.HandleHTTP(context.Background(), makeHTTPReq("POST", "/summarize", "", 42, map[string]any{
		"mailbox_id": 999,
		"subject":    "Test 2",
		"body":       "Another message",
	}))
	if rQuota.Status != 429 {
		t.Fatalf("expected 429 daily quota exceeded, got %d", rQuota.Status)
	}
}

func TestUserConfigSecretKVAndLegacyFallback(t *testing.T) {
	ctx := context.Background()
	plat := newFakePlatform(PluginConfig{
		Provider:         ProviderOpenAI,
		Endpoint:         "https://api.openai.com/v1",
		Model:            "gpt-4o-mini",
		PersonalBYOKMode: "allowed",
	})
	app, _ := NewWASMPlugin(plat)

	// Legacy unencrypted key must still be readable via getUserConfig fallback.
	legacyRaw, _ := json.Marshal(userAIConfig{
		UseCustom: true,
		Provider:  ProviderOpenAI,
		Endpoint:  "https://api.openai.com/v1",
		Model:     "gpt-4o-mini",
		APIKey:    "sk-legacy-123",
	})
	_ = plat.KVPut(ctx, userConfigLegacyKVKey(42), legacyRaw, 0)

	gotLegacy, found, err := app.getUserConfig(ctx, 42)
	if err != nil || !found || gotLegacy.APIKey != "sk-legacy-123" {
		t.Fatalf("expected legacy user_cfg fallback to return APIKey, got found=%v err=%v cfg=%+v", found, err, gotLegacy)
	}

	// Saving config via handlePutMailboxSettings must write to secret:user_cfg:42 and remove legacy user_cfg:42.
	resp := app.HandleHTTP(ctx, makeHTTPReq("PUT", "/settings", "", 42, map[string]any{
		"use_custom": true,
		"provider":   ProviderOpenAI,
		"endpoint":   "https://api.openai.com/v1",
		"model":      "gpt-4o-mini",
		"api_key":    "sk-new-secret-456",
	}))
	if resp.Status != 200 {
		t.Fatalf("PUT /settings failed: %d %s", resp.Status, resp.BodyB64)
	}
	if _, legacyStillExists := plat.kv[userConfigLegacyKVKey(42)]; legacyStillExists {
		t.Fatal("expected legacy user_cfg:42 key to be deleted after migration to secret:user_cfg:42")
	}
	if _, secretExists := plat.kv[userConfigSecretKVKey(42)]; !secretExists {
		t.Fatal("expected secret:user_cfg:42 key to be stored")
	}
	gotNew, found, err := app.getUserConfig(ctx, 42)
	if err != nil || !found || gotNew.APIKey != "sk-new-secret-456" {
		t.Fatalf("expected secret:user_cfg:42 to return new APIKey, got found=%v err=%v cfg=%+v", found, err, gotNew)
	}
}

func TestWidgetConfigAndVisibility(t *testing.T) {
	ctx := context.Background()
	plat := newFakePlatform(PluginConfig{
		Provider:                 ProviderOpenAI,
		Endpoint:                 "https://api.openai.com/v1",
		Model:                    "gpt-4o-mini",
		EnableReadingAssist:      true,
		EnableWritingAssist:      true,
		EnablePhishingCheck:      true,
		PersonalBYOKMode:         "public",
		DailyCallLimitPerMailbox: 200,
	})
	app, err := NewWASMPlugin(plat)
	if err != nil {
		t.Fatalf("NewWASMPlugin: %v", err)
	}

	// Default widget request: visible=true, show_quick_prompts=true.
	r1 := app.HandleHTTP(ctx, makeHTTPReq("GET", "/widget", "", 42, nil))
	if r1.Status != 200 {
		t.Fatalf("GET /widget status = %d", r1.Status)
	}
	var w1 struct {
		Visible          bool           `json:"visible"`
		ShowQuickPrompts bool           `json:"show_quick_prompts"`
		Badge            string         `json:"badge"`
		BadgeKey         string         `json:"badge_key"`
		BadgeVariant     string         `json:"badge_variant"`
		Value            string         `json:"value"`
		ValueKey         string         `json:"value_key"`
		ValueParams      map[string]any `json:"value_params"`
		Subtitle         string         `json:"subtitle"`
		SubtitleKey      string         `json:"subtitle_key"`
		Items            []struct {
			ID          string         `json:"id"`
			Label       string         `json:"label"`
			LabelKey    string         `json:"label_key"`
			LabelParams map[string]any `json:"label_params"`
			Meta        string         `json:"meta"`
			MetaKey     string         `json:"meta_key"`
			Status      string         `json:"status"`
			Route       string         `json:"route"`
		} `json:"items"`
		Actions []struct {
			ID       string `json:"id"`
			Label    string `json:"label"`
			LabelKey string `json:"label_key"`
			Route    string `json:"route"`
		} `json:"actions"`
	}
	raw1, _ := base64.StdEncoding.DecodeString(r1.BodyB64)
	if err := json.Unmarshal(raw1, &w1); err != nil {
		t.Fatalf("unmarshal widget response: %v", err)
	}
	if !w1.Visible || !w1.ShowQuickPrompts {
		t.Fatalf("unexpected default widget response: %+v", w1)
	}
	if w1.Badge != "" || w1.Value != "" || w1.Subtitle != "" {
		t.Fatalf("expected zero hardcoded strings in widget response, got badge=%q value=%q subtitle=%q", w1.Badge, w1.Value, w1.Subtitle)
	}
	if w1.BadgeKey != "plugin.urmail_ai.ui.ready" || w1.BadgeVariant != "success" {
		t.Fatalf("unexpected badge: key=%q variant=%q", w1.BadgeKey, w1.BadgeVariant)
	}
	if w1.ValueKey != "plugin.urmail-ai.widget.quota_value_limited" || w1.SubtitleKey != "plugin.urmail-ai.widget.quota_subtitle" {
		t.Fatalf("unexpected value/subtitle keys: %q / %q", w1.ValueKey, w1.SubtitleKey)
	}
	if len(w1.Items) != 4 || w1.Items[0].ID != "active_model" || w1.Items[0].Status != "ok" || w1.Items[0].LabelKey != "plugin.urmail-ai.widget.item.provider_model" {
		t.Fatalf("unexpected widget items: %+v", w1.Items)
	}
	if len(w1.Actions) != 2 || w1.Actions[0].Route != "/workspace/mail" {
		t.Fatalf("unexpected widget actions: %+v", w1.Actions)
	}

	// With ?config={"show_quick_prompts":false}.
	q := "config=" + url.QueryEscape(`{"show_quick_prompts":false}`)
	r2 := app.HandleHTTP(ctx, makeHTTPReq("GET", "/widget", q, 42, nil))
	if r2.Status != 200 {
		t.Fatalf("GET /widget?config=... status = %d", r2.Status)
	}
	var w2 struct {
		Visible          bool              `json:"visible"`
		ShowQuickPrompts bool              `json:"show_quick_prompts"`
		Items            []json.RawMessage `json:"items"`
		Actions          []json.RawMessage `json:"actions"`
	}
	raw2, _ := base64.StdEncoding.DecodeString(r2.BodyB64)
	if err := json.Unmarshal(raw2, &w2); err != nil {
		t.Fatalf("unmarshal widget response 2: %v", err)
	}
	if !w2.Visible || w2.ShowQuickPrompts || len(w2.Items) != 1 || len(w2.Actions) != 0 {
		t.Fatalf("expected visible=true, show_quick_prompts=false, 1 item, 0 actions, got %+v", w2)
	}

	// Invalid ?config= returns 400.
	rBad := app.HandleHTTP(ctx, makeHTTPReq("GET", "/widget", "config=not-json", 42, nil))
	if rBad.Status != 400 {
		t.Fatalf("expected 400 for invalid widget config, got %d", rBad.Status)
	}

	// When unconfigured, returns empty state + unconfigured badge_key without value/items.
	rawUnconfigured, _ := json.Marshal(PluginConfig{
		Provider:            ProviderOpenAI,
		Endpoint:            "",
		Model:               "",
		EnableReadingAssist: true,
		PersonalBYOKMode:    "public",
	})
	plat.cfgJSON = rawUnconfigured
	app.OnDeactivate(ctx)
	app.OnActivate(ctx)

	rUnconf := app.HandleHTTP(ctx, makeHTTPReq("GET", "/widget", "", 42, nil))
	if rUnconf.Status != 200 {
		t.Fatalf("GET /widget unconfigured status = %d", rUnconf.Status)
	}
	var wUnconf struct {
		Visible  bool              `json:"visible"`
		BadgeKey string            `json:"badge_key"`
		ValueKey string            `json:"value_key"`
		Items    []json.RawMessage `json:"items"`
		Empty    *struct {
			TitleKey       string `json:"title_key"`
			DescriptionKey string `json:"description_key"`
			ActionLabelKey string `json:"action_label_key"`
			ActionRoute    string `json:"action_route"`
		} `json:"empty"`
	}
	rawU, _ := base64.StdEncoding.DecodeString(rUnconf.BodyB64)
	if err := json.Unmarshal(rawU, &wUnconf); err != nil {
		t.Fatalf("unmarshal widget unconfigured response: %v", err)
	}
	if !wUnconf.Visible || wUnconf.BadgeKey != "plugin.urmail_ai.ui.unconfigured" || wUnconf.ValueKey != "" || len(wUnconf.Items) != 0 {
		t.Fatalf("unexpected unconfigured widget payload: %+v", wUnconf)
	}
	if wUnconf.Empty == nil || wUnconf.Empty.TitleKey != "plugin.urmail-ai.widget.empty.title" || wUnconf.Empty.ActionRoute != "/workspace/settings?tab=plugin:urmail-ai" {
		t.Fatalf("unexpected empty state: %+v", wUnconf.Empty)
	}

	// When all AI assist features are disabled, visible becomes false.
	rawDisabled, _ := json.Marshal(PluginConfig{
		Provider:            ProviderOpenAI,
		Endpoint:            "https://api.openai.com/v1",
		Model:               "gpt-4o-mini",
		EnableReadingAssist: false,
		EnableWritingAssist: false,
		EnablePhishingCheck: false,
		PersonalBYOKMode:    "public",
	})
	plat.cfgJSON = rawDisabled
	app.OnDeactivate(ctx)
	app.OnActivate(ctx)

	rHidden := app.HandleHTTP(ctx, makeHTTPReq("GET", "/widget", "", 42, nil))
	if rHidden.Status != 200 {
		t.Fatalf("GET /widget disabled status = %d", rHidden.Status)
	}
	var wHidden struct {
		Visible bool `json:"visible"`
	}
	rawH, _ := base64.StdEncoding.DecodeString(rHidden.BodyB64)
	if err := json.Unmarshal(rawH, &wHidden); err != nil {
		t.Fatalf("unmarshal widget hidden response: %v", err)
	}
	if wHidden.Visible {
		t.Fatal("expected visible=false when all AI assist features are disabled")
	}
}
