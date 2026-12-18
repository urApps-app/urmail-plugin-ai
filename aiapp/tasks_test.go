package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func runTaskTest(t *testing.T, app *WASMPlugin, task, id string, in operationInput) taskReceipt {
	t.Helper()
	ctx := context.Background()
	raw, _ := json.Marshal(in)
	resolve, _ := json.Marshal(map[string]int{"input_bytes": len(raw)})
	r := TaskRequest{Contract: "ai.task@1", ID: task, MailboxID: 42, Operation: "resolve", Payload: resolve}
	res := app.HandleTask(ctx, r)
	if !res.OK {
		t.Fatalf("resolve: %+v", res)
	}
	r.RequestID = id
	r.Operation = "execute"
	r.Payload, _ = json.Marshal(map[string]any{"resolution": res.Data, "input": json.RawMessage(raw)})
	got := app.HandleTask(ctx, r)
	if !got.OK {
		t.Fatalf("execute: %+v", got)
	}
	receipt := got.Data.(taskReceipt)
	r.Operation = "reconcile"
	r.Payload = nil
	again := app.HandleTask(ctx, r)
	if !again.OK || again.Data.(taskReceipt).Status != receipt.Status {
		t.Fatalf("reconcile: %+v", again)
	}
	return receipt
}

func TestTaskResolutionReceiptAndConfigurationFence(t *testing.T) {
	ctx := context.Background()
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOllama
	cfg.Endpoint = "https://inference.example"
	plat := newFakePlatform(cfg)
	total := 0
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		total++
		if req.URL != "https://inference.example/api/chat" {
			t.Fatalf("destination %q", req.URL)
		}
		raw, _ := base64.StdEncoding.DecodeString(req.BodyB64)
		if !strings.Contains(string(raw), "mention the meeting") {
			t.Fatal("supplemental instruction missing")
		}
		body := `{"message":{"content":"{\"bullets\":[\"Meeting Friday\"],\"todos\":[],\"key_dates\":[],\"language\":\"en\"}"},"prompt_eval_count":25,"eval_count":10}`
		return HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))}, nil
	}
	app, _ := NewWASMPlugin(plat)
	in := operationInput{Body: "Meeting on Friday", Instruction: "mention the meeting"}
	ref := runTaskTest(t, app, "summary@1", "same", in)
	if ref.Status != "completed" || ref.Tokens != 35 {
		t.Fatal(ref)
	}
	runTaskTest(t, app, "summary@1", "same", in)
	if total != 1 {
		t.Fatalf("made %d external calls", total)
	}
	raw, _ := json.Marshal(in)
	metadata, _ := json.Marshal(map[string]int{"input_bytes": len(raw)})
	r := TaskRequest{Contract: "ai.task@1", ID: "summary@1", MailboxID: 42, Operation: "resolve", Payload: metadata}
	resolve := app.HandleTask(ctx, r)
	res := resolve.Data.(taskResolution)
	if !res.LocalizedSummary || res.Locality != "cloud" || res.Payer != "company" {
		t.Fatal(res)
	}
	cfg.Model = "updated"
	plat.cfgJSON, _ = json.Marshal(cfg)
	r.RequestID = "new"
	r.Operation = "execute"
	r.Payload, _ = json.Marshal(map[string]any{"resolution": res, "input": json.RawMessage(raw)})
	out := app.HandleTask(ctx, r)
	if !out.OK || out.Data.(taskReceipt).Status != "released" || total != 1 {
		t.Fatalf("configuration fence: %+v", out)
	}
	for _, path := range []string{"/assist", "/consent", "/summarize", "/phishing"} {
		if app.HandleHTTP(ctx, makeHTTPReq("POST", path, "", 42, map[string]any{"body": "text"})).Status != 404 {
			t.Errorf("old route reachable: %s", path)
		}
	}
}

func TestReleasedAcknowledgementAndNewExecution(t *testing.T) {
	cfg := defaultPluginConfig()
	cfg.Provider = ProviderOllama
	cfg.Endpoint = "https://inference.example"
	plat := newFakePlatform(cfg)
	calls := 0
	plat.httpFn = func(req HostHTTPRequest) (HostHTTPResponse, error) {
		calls++
		return HostHTTPResponse{Status: 429}, nil
	}
	app, _ := NewWASMPlugin(plat)
	input := operationInput{Body: "test"}
	one := runTaskTest(t, app, "summary@1", "summary-review", input)
	ack := app.HandleTask(context.Background(), TaskRequest{Contract: "ai.task@1", ID: "summary@1", MailboxID: 42, RequestID: "summary-review", Operation: "reconcile", Payload: json.RawMessage(`{"acknowledged":true}`)})
	two := runTaskTest(t, app, "summary@1", "summary-review", input)
	t.Logf("first=%s ack=%v second=%s calls=%d", one.Status, ack.OK, two.Status, calls)
	if !ack.OK || one.Status != "released" || two.Status != "released" || calls != 1 {
		t.Fatal("replaying a released execution must preserve its receipt")
	}
	runTaskTest(t, app, "summary@1", "new-execution", input)
	if calls != 2 {
		t.Error("retry did not reach provider")
	}
}
