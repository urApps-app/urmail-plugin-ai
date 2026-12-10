// Package aiapp implements the urmail-ai WASM plugin logic.
package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
