//go:build wasip1

// Package main is the WASM (wasip1) entrypoint for the urMail AI Mail Assistant plugin.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"

	"github.com/urApps-app/urmail-plugin-ai/aiapp"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func init() {
	plugingo.RegisterFilter("mail.message.render_meta", renderMetaFilter)
}

// renderMetaFilter is the on_filter handler for mail.message.render_meta. It is
// declared fail-open and non-security-critical, so on any failure (including a
// panic) it hands the incoming value back unchanged instead of crashing the
// instance.
func renderMetaFilter(inv plugingo.HookInvocation) (res plugingo.FilterResult) {
	defer func() {
		if r := recover(); r != nil {
			res = plugingo.FilterResult{Value: inv.Value}
		}
	}()
	app, err := getPlugin()
	if err != nil {
		return plugingo.FilterResult{Value: inv.Value}
	}
	out := app.RenderMetaFilter(context.Background(), inv.Context.MailboxID, inv.Value, inv.Args)
	return plugingo.FilterResult{Value: out}
}

type sdkPlatform struct{}

func (sdkPlatform) HostAPICall(_ context.Context, req aiapp.HostAPICallRequest) (aiapp.HostAPICallResponse, error) {
	resp, err := plugingo.HostAPICall(plugingo.HostAPICallRequest{
		Method:  req.Method,
		Path:    req.Path,
		Headers: req.Headers,
		BodyB64: req.BodyB64,
	})
	if err != nil {
		return aiapp.HostAPICallResponse{}, err
	}
	return aiapp.HostAPICallResponse{
		Status:  resp.Status,
		Headers: resp.Headers,
		BodyB64: resp.BodyB64,
		Error:   resp.Error,
	}, nil
}

func (sdkPlatform) DoHTTPRequest(_ context.Context, req aiapp.HostHTTPRequest) (aiapp.HostHTTPResponse, error) {
	resp, err := plugingo.DoHTTPRequest(plugingo.OutboundHTTPRequest{
		Method:    req.Method,
		URL:       req.URL,
		Headers:   req.Headers,
		BodyB64:   req.BodyB64,
		TimeoutMS: req.TimeoutMS,
	})
	if err != nil {
		return aiapp.HostHTTPResponse{}, err
	}
	return aiapp.HostHTTPResponse{
		Status:  resp.Status,
		Headers: resp.Headers,
		BodyB64: resp.BodyB64,
		Error:   resp.Error,
	}, nil
}

func (sdkPlatform) KVGet(_ context.Context, key string) ([]byte, bool, error) {
	resp, err := plugingo.KVGet(key)
	if err != nil {
		return nil, false, err
	}
	if resp.Error != "" {
		return nil, false, errors.New(resp.Error)
	}
	if !resp.Found {
		return nil, false, nil
	}
	raw, err := base64.StdEncoding.DecodeString(resp.ValueB64)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func (sdkPlatform) KVPut(_ context.Context, key string, val []byte, ttlSeconds int64) error {
	resp, err := plugingo.KVPut(plugingo.KVPutRequest{
		Key:        key,
		ValueB64:   base64.StdEncoding.EncodeToString(val),
		TTLSeconds: ttlSeconds,
	})
	if err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	return nil
}

func (sdkPlatform) KVDelete(_ context.Context, key string) error {
	resp, err := plugingo.KVDelete(key)
	if err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	return nil
}

func (sdkPlatform) KVList(_ context.Context, prefix string, limit int) ([]string, error) {
	resp, err := plugingo.KVList(plugingo.KVListRequest{
		Prefix: prefix,
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp.Keys, nil
}

func (sdkPlatform) Log(level, msg string, fields map[string]any) {
	plugingo.Log(level, msg, fields)
}

func (sdkPlatform) NowUnix() int64 {
	return int64(plugingo.NowUnix())
}

func (sdkPlatform) RandomBytes(n int) []byte {
	if n <= 0 {
		return nil
	}
	return plugingo.RandomBytes(uint64(n))
}

var (
	pluginOnce sync.Once
	pluginApp  *aiapp.WASMPlugin
	pluginErr  error
)

func getPlugin() (*aiapp.WASMPlugin, error) {
	pluginOnce.Do(func() {
		pluginApp, pluginErr = aiapp.NewWASMPlugin(sdkPlatform{})
	})
	return pluginApp, pluginErr
}

//go:wasmexport handle_http
func handleHTTP() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(plugingo.HTTPResponse{Status: 500})
		}
	}()
	var req aiapp.PluginHTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 400})
	}
	app, err := getPlugin()
	if err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 500})
	}
	resp := app.HandleHTTP(context.Background(), req)
	return plugingo.OutputJSON(plugingo.HTTPResponse{
		Status:  resp.Status,
		Headers: resp.Headers,
		BodyB64: resp.BodyB64,
	})
}

//go:wasmexport on_event
func onEvent() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(plugingo.EventResponse{OK: false, Error: "internal panic"})
		}
	}()
	return plugingo.OutputJSON(plugingo.EventResponse{OK: true})
}

//go:wasmexport on_action
func onAction() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(plugingo.ActionResponse{OK: false, Error: "internal panic"})
		}
	}()
	var req aiapp.ActionRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.ActionResponse{OK: false, Error: err.Error()})
	}
	app, err := getPlugin()
	if err != nil {
		return plugingo.OutputJSON(plugingo.ActionResponse{OK: false, Error: err.Error()})
	}
	resp := app.HandleAction(context.Background(), req)
	return plugingo.OutputJSON(plugingo.ActionResponse{
		OK:         resp.OK,
		MessageKey: resp.MessageKey,
		Data:       resp.Data,
		Error:      resp.Error,
	})
}

//go:wasmexport on_tick
func onTick() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(plugingo.TickResponse{OK: false, Error: "internal panic"})
		}
	}()
	return plugingo.OutputJSON(plugingo.TickResponse{OK: true})
}

//go:wasmexport on_config_changed
func onConfigChanged() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(plugingo.StatusResponse{OK: false, Error: "internal panic"})
		}
	}()
	if app, err := getPlugin(); err == nil {
		app.InvalidateConfig()
	}
	return plugingo.OutputJSON(plugingo.StatusResponse{OK: true})
}

type lifecycleEventRequest struct {
	Event     string `json:"event"`
	PurgeData bool   `json:"purge_data,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type lifecycleEventResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

//go:wasmexport on_activate
func onActivate() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: "internal panic"})
		}
	}()
	var req lifecycleEventRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: err.Error()})
	}
	app, err := getPlugin()
	if err != nil {
		return plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: err.Error()})
	}
	app.OnActivate(context.Background())
	return plugingo.OutputJSON(lifecycleEventResponse{OK: true})
}

//go:wasmexport on_deactivate
func onDeactivate() (rc int32) {
	defer func() {
		if r := recover(); r != nil {
			rc = plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: "internal panic"})
		}
	}()
	var req lifecycleEventRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: err.Error()})
	}
	app, err := getPlugin()
	if err != nil {
		return plugingo.OutputJSON(lifecycleEventResponse{OK: false, Error: err.Error()})
	}
	app.OnDeactivate(context.Background())
	return plugingo.OutputJSON(lifecycleEventResponse{OK: true})
}

func main() {}
