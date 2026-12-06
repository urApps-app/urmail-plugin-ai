package aiapp

import (
	"context"
	"encoding/json"
)

// Platform abstracts the host functions provided by urmail-plugin-host.
type Platform interface {
	HostAPICall(ctx context.Context, req HostAPICallRequest) (HostAPICallResponse, error)
	DoHTTPRequest(ctx context.Context, req HostHTTPRequest) (HostHTTPResponse, error)
	KVGet(ctx context.Context, key string) ([]byte, bool, error)
	KVPut(ctx context.Context, key string, val []byte, ttlSeconds int64) error
	KVDelete(ctx context.Context, key string) error
	KVList(ctx context.Context, prefix string, limit int) ([]string, error)
	Log(level, msg string, fields map[string]any)
	NowUnix() int64
	RandomBytes(n int) []byte
}

// HostAPICallRequest mirrors plugingo.HostAPICallRequest.
type HostAPICallRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// HostAPICallResponse mirrors plugingo.HostAPICallResponse.
type HostAPICallResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// HostHTTPRequest mirrors plugingo.OutboundHTTPRequest.
type HostHTTPRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	BodyB64   string            `json:"body_b64,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
}

// HostHTTPResponse mirrors plugingo.OutboundHTTPResponse.
type HostHTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// PluginHTTPRequest mirrors plugingo.HTTPRequest.
type PluginHTTPRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// PluginHTTPResponse mirrors plugingo.HTTPResponse.
type PluginHTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// ActionRequest mirrors plugingo.ActionRequest.
type ActionRequest struct {
	ActionID string          `json:"action_id"`
	Params   json.RawMessage `json:"params,omitempty"`
}

// ActionResponse mirrors plugingo.ActionResponse.
type ActionResponse struct {
	OK         bool            `json:"ok"`
	MessageKey string          `json:"message_key,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
	Error      string          `json:"error,omitempty"`
}
