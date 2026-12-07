package main_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type testKVStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *testKVStore) Get(_ context.Context, _, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	return v, ok, nil
}

func (s *testKVStore) Put(_ context.Context, _, key string, val []byte, _ int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), val...)
	return nil
}

func (s *testKVStore) Delete(_ context.Context, _, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func (s *testKVStore) List(_ context.Context, _, prefix string, _ int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func TestManifestV2Valid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	m, err := plugin.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.ID != "urmail-ai" || m.Publisher != "urmail-official" || m.MinHostVersion != "1.0.0" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if m.Wasm == nil || m.Wasm.MemoryMaxMB != 64 || m.Wasm.CallTimeoutMS != 60000 || m.Wasm.MaxInstances != 8 {
		t.Fatalf("unexpected wasm config: %+v", m.Wasm)
	}
}

func TestWASMCompileAndHostLoad(t *testing.T) {
	outWasm := filepath.Join(t.TempDir(), "urmail-ai.wasm")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-buildmode=c-shared", "-o", outWasm, ".")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile urmail-ai wasip1: %v\n%s", err, string(out))
	}
	wasmBytes, err := os.ReadFile(outWasm)
	if err != nil {
		t.Fatalf("read wasm: %v", err)
	}
	manifestRaw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m pluginhost.ManifestV2
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	contents := &pluginhost.URPlugContents{
		ManifestRaw: manifestRaw,
		Manifest:    m,
		WasmBytes:   wasmBytes,
		StaticFiles: map[string]pluginhost.StaticFile{},
		I18nFiles:   map[string][]byte{},
	}

	kv := &testKVStore{}
	rt, err := pluginhost.NewPluginRuntime(context.Background(), pluginhost.PluginSpec{
		PluginID:                 "urmail-ai",
		Version:                  m.Version,
		Enabled:                  true,
		Contents:                 contents,
		ApprovedHosts:            []string{"*"},
		ApprovedHostCapabilities: []string{"core:api@1", "core:kv@1", "net:http@1"},
		GatewayURL:               "http://gateway.local",
		TokenProvider:            pluginhost.StaticTokenProvider{AccessToken: "tok"},
		KVStore:                  kv,
		SSRFGuard: &ssrf.Guard{
			AllowHTTP: true,
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		GatewayClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/plugin/v1/self/config" {
					body := `{"plugin_id":"urmail-ai","config":{"provider":"openai","endpoint":"https://api.openai.com/v1","model":"gpt-4o-mini","api_key":"sk-test"}}`
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
			}),
		},
		OutboundClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/models") {
					body := `{"data":[{"id":"gpt-4o-mini"}]}`
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
			}),
		},
	}, nil, nil)
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}
	defer rt.Close(context.Background())

	actRaw, err := rt.Call(context.Background(), "on_action", []byte(`{"action_id":"test"}`), 0)
	if err != nil {
		t.Fatalf("on_action test: %v", err)
	}
	var actResp plugingo.ActionResponse
	if err := json.Unmarshal(actRaw, &actResp); err != nil || !actResp.OK {
		t.Fatalf("unexpected on_action response: %s err=%v", string(actRaw), err)
	}

	httpIn, _ := json.Marshal(plugingo.HTTPRequest{
		Method:  "GET",
		Path:    "/v1/mailbox/target",
		Headers: map[string]string{"X-Urmail-Mailbox-ID": "7"},
	})
	httpRaw, err := rt.Call(context.Background(), "handle_http", httpIn, 0)
	if err != nil {
		t.Fatalf("handle_http /v1/mailbox/target: %v", err)
	}
	var httpResp plugingo.HTTPResponse
	if err := json.Unmarshal(httpRaw, &httpResp); err != nil || httpResp.Status != 200 {
		t.Fatalf("unexpected handle_http response: %s err=%v", string(httpRaw), err)
	}
	decoded, _ := base64.StdEncoding.DecodeString(httpResp.BodyB64)
	if !strings.Contains(string(decoded), `"plugin_enabled":true`) {
		t.Fatalf("expected plugin_enabled:true, got %s", string(decoded))
	}

	// Verify capability-relative path /target works identically.
	capIn, _ := json.Marshal(plugingo.HTTPRequest{
		Method:  "GET",
		Path:    "/target",
		Headers: map[string]string{"X-Urmail-Mailbox-ID": "7"},
	})
	capRaw, err := rt.Call(context.Background(), "handle_http", capIn, 0)
	if err != nil {
		t.Fatalf("handle_http /target: %v", err)
	}
	var capResp plugingo.HTTPResponse
	if err := json.Unmarshal(capRaw, &capResp); err != nil || capResp.Status != 200 {
		t.Fatalf("unexpected handle_http /target response: %s err=%v", string(capRaw), err)
	}
}
