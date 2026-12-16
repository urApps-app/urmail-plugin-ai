// Package aiapp implements the urmail-ai WASM plugin logic.
package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
		// Mirror the headers injected by the authenticated core mailbox bridge.
		mailbox := strconv.FormatInt(mailboxID, 10)
		headers["X-Urmail-Mailbox-ID"] = mailbox
		headers["X-Mailbox-ID"] = mailbox
		headers["X-Urmail-Tenant-ID"] = "1"
		headers["X-Tenant-ID"] = "1"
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

func TestOllamaAndAnthropicProvidersAndActionTest(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOllama
	cfg.Endpoint = "http://127.0.0.1:11434"
	cfg.Model = "qwen2.5:7b"
	cfg.AllowPrivateEndpoint = true
	cfg.AllowedPrivateEndpoints = []string{cfg.Endpoint}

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

	req := operationInput{Body: "Hello local model."}
	if r := runTaskTest(t, app, "summary@1", "local", req); r.Status != "completed" {
		t.Fatalf("local summary: %+v", r)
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

	if r := runTaskTest(t, app, "improve@1", "personal", operationInput{Draft: "pls fix asap"}); r.Status != "completed" {
		t.Fatalf("personal polish: %+v", r)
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

func TestOpenAIReasoningModelPayloadAndBudget(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOpenAI
	cfg.Endpoint = "https://api.openai.com/v1"
	cfg.Model = "o3-mini"
	cfg.APIKey = "sk-test"

	var capturedBody map[string]any
	plat := newFakePlatform(cfg)
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		raw, _ := base64.StdEncoding.DecodeString(req.BodyB64)
		_ = json.Unmarshal(raw, &capturedBody)
		body := `{"choices":[{"message":{"content":"{\"bullets\":[\"Reasoning summary\"],\"todos\":[],\"key_dates\":[],\"language\":\"en\"}"}}],"usage":{"prompt_tokens":100,"completion_tokens":12000,"total_tokens":12100}}`
		return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
	}

	app, _ := NewWASMPlugin(plat)
	receipt := runTaskTest(t, app, "summary@1", "reasoning-1", operationInput{Body: "Quarterly review email."})
	if receipt.Status != "completed" || receipt.Tokens != 12100 {
		t.Fatalf("expected reasoning model task to complete without uncertain discard, got %+v", receipt)
	}
	if _, hasOld := capturedBody["max_tokens"]; hasOld {
		t.Fatalf("reasoning model must not send max_tokens, got %v", capturedBody)
	}
	if _, hasNew := capturedBody["max_completion_tokens"]; !hasNew {
		t.Fatalf("reasoning model must send max_completion_tokens, got %v", capturedBody)
	}
	if _, hasTemp := capturedBody["temperature"]; hasTemp {
		t.Fatalf("reasoning model must omit temperature, got %v", capturedBody)
	}
}

func TestAzureConfigurableAPIVersionAndRealConnectionTest(t *testing.T) {
	ctx := context.Background()
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderAzure
	cfg.Endpoint = "https://my-resource.openai.azure.com"
	cfg.AzureAPIVersion = "2025-01-01-preview"
	cfg.Model = "gpt-4o-deploy"
	cfg.APIKey = "az-key"

	var lastURL string
	status := 401
	plat := newFakePlatform(cfg)
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		lastURL = req.URL
		if req.Headers["api-key"] != "az-key" {
			return HostHTTPResponse{Status: 401}, nil
		}
		if status != 200 {
			return HostHTTPResponse{Status: status}, nil
		}
		body := `{"choices":[{"message":{"content":"pong"}}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`
		return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
	}

	app, _ := NewWASMPlugin(plat)
	// Must fail when Azure returns 401 (no longer a fake pass).
	failResp := app.HandleAction(ctx, ActionRequest{ActionID: "test"})
	if failResp.OK {
		t.Fatalf("expected Azure test action to fail on HTTP 401, got %+v", failResp)
	}
	wantURL := "https://my-resource.openai.azure.com/openai/deployments/gpt-4o-deploy/chat/completions?api-version=2025-01-01-preview"
	if lastURL != wantURL {
		t.Fatalf("Azure URL = %q, want %q", lastURL, wantURL)
	}

	status = 200
	okResp := app.HandleAction(ctx, ActionRequest{ActionID: "test"})
	if !okResp.OK {
		t.Fatalf("expected Azure test action to succeed on HTTP 200, got %+v", okResp)
	}
}

func TestGeminiProviderCompletionAndModelTest(t *testing.T) {
	ctx := context.Background()
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderGemini
	cfg.Endpoint = "https://generativelanguage.googleapis.com/v1beta"
	cfg.Model = "gemini-2.5-flash"
	cfg.APIKey = "gem-key"

	var gotGenerateURL, gotAPIKey string
	var gotBody map[string]any
	plat := newFakePlatform(cfg)
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		gotAPIKey = req.Headers["x-goog-api-key"]
		switch {
		case req.Method == "GET" && strings.HasSuffix(req.URL, "/v1beta/models"):
			body := `{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]},{"name":"models/text-embedding-004","supportedGenerationMethods":["embedContent"]}]}`
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
		case req.Method == "POST" && strings.Contains(req.URL, ":generateContent"):
			gotGenerateURL = req.URL
			raw, _ := base64.StdEncoding.DecodeString(req.BodyB64)
			_ = json.Unmarshal(raw, &gotBody)
			body := `{"candidates":[{"content":{"parts":[{"text":"thinking...","thought":true},{"text":"{\"bullets\":[\"Gemini summary\"],\"todos\":[],\"key_dates\":[],\"language\":\"en\"}"}]}}],"usageMetadata":{"promptTokenCount":15,"candidatesTokenCount":20,"thoughtsTokenCount":100,"totalTokenCount":135}}`
			return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
		default:
			return HostHTTPResponse{Status: 404}, nil
		}
	}

	app, _ := NewWASMPlugin(plat)
	actResp := app.HandleAction(ctx, ActionRequest{ActionID: "test"})
	if !actResp.OK {
		t.Fatalf("expected Gemini test action OK, got %+v", actResp)
	}
	var actData struct {
		Models []string `json:"models"`
	}
	_ = json.Unmarshal(actResp.Data, &actData)
	if len(actData.Models) != 1 || actData.Models[0] != "gemini-2.5-flash" {
		t.Fatalf("expected filtered generateContent models [gemini-2.5-flash], got %v", actData.Models)
	}

	receipt := runTaskTest(t, app, "summary@1", "gem-1", operationInput{Body: "Hello Gemini."})
	if receipt.Status != "completed" || receipt.Tokens != 135 {
		t.Fatalf("expected Gemini task completed with 135 tokens, got %+v", receipt)
	}
	if gotGenerateURL != "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("unexpected Gemini generateContent URL: %q", gotGenerateURL)
	}
	if gotAPIKey != "gem-key" {
		t.Fatalf("expected x-goog-api-key header, got %q", gotAPIKey)
	}
	if gotBody["systemInstruction"] == nil || gotBody["contents"] == nil {
		t.Fatalf("expected systemInstruction and contents in Gemini body, got %v", gotBody)
	}
}

func TestLegacyConfigMigratedToSecretKVOnRead(t *testing.T) {
	ctx := context.Background()
	plat := newFakePlatform(PluginConfig{
		Provider:         ProviderOpenAI,
		Endpoint:         "https://api.openai.com/v1",
		Model:            "gpt-4o-mini",
		PersonalBYOKMode: "allowed",
	})
	app, _ := NewWASMPlugin(plat)

	legacyRaw, _ := json.Marshal(userAIConfig{
		UseCustom: true,
		Provider:  ProviderOpenAI,
		Endpoint:  "https://api.openai.com/v1",
		Model:     "gpt-4o-mini",
		APIKey:    "sk-legacy-123",
	})
	_ = plat.KVPut(ctx, userConfigLegacyKVKey(7), legacyRaw, 0)

	got, found, err := app.getUserConfig(ctx, 7)
	if err != nil || !found || got.APIKey != "sk-legacy-123" {
		t.Fatalf("legacy fallback read failed: found=%v err=%v cfg=%+v", found, err, got)
	}
	// The plaintext legacy entry must have been migrated into the secret KV
	// and removed in the same call.
	secretRaw, secretExists := plat.kv[userConfigSecretKVKey(7)]
	if !secretExists {
		t.Fatal("expected secret:user_cfg:7 to exist after legacy migration")
	}
	if string(secretRaw) != string(legacyRaw) {
		t.Fatal("migrated secret value must match the legacy value")
	}
	if _, stillLegacy := plat.kv[userConfigLegacyKVKey(7)]; stillLegacy {
		t.Fatal("expected legacy user_cfg:7 to be deleted immediately after migration")
	}
}

func TestProviderResponseSizeCapped(t *testing.T) {
	big := strings.Repeat("A", maxHTTPResponseB64+8)
	plat := newFakePlatform(PluginConfig{
		Provider:         ProviderOpenAI,
		Endpoint:         "https://api.openai.com/v1",
		Model:            "gpt-4o-mini",
		PersonalBYOKMode: "allowed",
	})
	plat.httpFn = func(_ HostHTTPRequest) (HostHTTPResponse, error) {
		return HostHTTPResponse{Status: 200, BodyB64: big}, nil
	}
	app, _ := NewWASMPlugin(plat)
	_, _, err := doPluginHTTPJSON(context.Background(), app.plat, "POST", "https://api.openai.com/v1/chat/completions", nil, nil, 1000)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected oversized response to be rejected, got err=%v", err)
	}
}

func TestOnDeactivatePurgeDataWipesKV(t *testing.T) {
	ctx := context.Background()
	plat := newFakePlatform(PluginConfig{
		Provider:         ProviderOpenAI,
		Endpoint:         "https://api.openai.com/v1",
		Model:            "gpt-4o-mini",
		PersonalBYOKMode: "allowed",
	})
	app, _ := NewWASMPlugin(plat)

	// Seed every namespace the plugin owns.
	cfgRaw, _ := json.Marshal(userAIConfig{Provider: ProviderOpenAI, APIKey: "sk-1"})
	_ = plat.KVPut(ctx, userConfigLegacyKVKey(9), cfgRaw, 0)
	_ = plat.KVPut(ctx, userConfigSecretKVKey(9), cfgRaw, 0)
	receipt, _ := json.Marshal(taskReceipt{Status: "completed"})
	_ = plat.KVPut(ctx, "secret:task:9:abcd", receipt, 0)

	app.OnDeactivate(ctx, true)

	if len(plat.kv) != 0 {
		t.Fatalf("expected all plugin KV keys purged, remaining: %v", plat.kv)
	}
}

func TestOnDeactivateWithoutPurgeKeepsKV(t *testing.T) {
	ctx := context.Background()
	plat := newFakePlatform(PluginConfig{Provider: ProviderOpenAI, Endpoint: "https://api.openai.com/v1", Model: "gpt-4o-mini", PersonalBYOKMode: "allowed"})
	app, _ := NewWASMPlugin(plat)
	cfgRaw, _ := json.Marshal(userAIConfig{Provider: ProviderOpenAI, APIKey: "sk-1"})
	_ = plat.KVPut(ctx, userConfigSecretKVKey(9), cfgRaw, 0)

	app.OnDeactivate(ctx, false)

	if _, ok := plat.kv[userConfigSecretKVKey(9)]; !ok {
		t.Fatal("without purge_data the stored BYOK config must be retained")
	}
}

type failingDeletePlatform struct {
	*fakePlatform
	listCalls int
	deleteErr error
}

func (f *failingDeletePlatform) KVList(ctx context.Context, prefix string, limit int) ([]string, error) {
	f.listCalls++
	keys, err := f.fakePlatform.KVList(ctx, prefix, limit)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

func (f *failingDeletePlatform) KVDelete(context.Context, string) error {
	return f.deleteErr
}

func TestPurgeAllDataTerminatesOnKVDeleteError(t *testing.T) {
	ctx := context.Background()
	base := newFakePlatform(defaultPluginConfig())
	// Seed more than listLimit (100) keys under a single prefix so a naive
	// loop would re-fetch the same full page forever when KVDelete fails.
	for i := 0; i < 120; i++ {
		_ = base.KVPut(ctx, fmt.Sprintf("secret:task:1:%03d", i), []byte(`{"status":"completed"}`), 0)
	}
	plat := &failingDeletePlatform{
		fakePlatform: base,
		deleteErr:    errors.New("kv delete failed"),
	}
	app, _ := NewWASMPlugin(plat)

	err := app.purgeAllData(ctx)
	if !errors.Is(err, plat.deleteErr) {
		t.Fatalf("purgeAllData() error = %v, want %v", err, plat.deleteErr)
	}
	if plat.listCalls != len(purgePrefixes) {
		t.Fatalf("expected exactly %d KVList calls (one per prefix), got %d", len(purgePrefixes), plat.listCalls)
	}
}
