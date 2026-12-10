package aiapp

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Input bounds for everything that crosses the WASM boundary. Values arrive
// from the core bridge (/_internal/call) and are bounded again here so the
// plugin never trusts upstream limits.
const (
	// maxRequestBodyB64 bounds the base64 request body (about 768 KiB decoded).
	// Legitimate AI payloads are at most draft(64 KiB)+body(64 KiB)+small fields.
	maxRequestBodyB64 = 1 << 20
	maxRequestPath    = 512
	maxRequestQuery   = 4096
	maxWidgetConfig   = 2048
	maxFolderLen      = 512

	maxUserEndpointLen = 2048
	maxUserModelLen    = 256
	maxUserAPIKeyLen   = 4096

	// Render-meta filter bounds.
	maxFilterPayload    = 256 << 10
	maxBadgeMessageRune = 500
	maxBadgeLabelRune   = 32
)

// BCP-47-ish language tag: 2–3 letter primary, optional 2–8 alnum subtags.
// Spaces and non-ASCII are rejected so the value stays safe to interpolate
// into the system prompt (e.g. "zh-CN", "en", "pt-BR"; not "Simplified Chinese").
var targetLanguageRE = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// validTargetLanguage reports whether s is a safe target-language hint.
func validTargetLanguage(s string) bool {
	if s == "" || len(s) > 32 || !utf8.ValidString(s) {
		return false
	}
	return targetLanguageRE.MatchString(s)
}

// validateRequestEnvelope applies cheap structural checks to an incoming
// request before any routing or decoding is done.
func validateRequestEnvelope(req PluginHTTPRequest) (string, bool) {
	if len(req.Path) > maxRequestPath {
		return "path too long", false
	}
	if len(req.Query) > maxRequestQuery {
		return "query too long", false
	}
	if len(req.BodyB64) > maxRequestBodyB64 {
		return "request body too large", false
	}
	if strings.ContainsAny(req.Path, "\x00\r\n") {
		return "invalid path", false
	}
	return "", true
}

func isKnownProvider(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case ProviderOpenAI, ProviderAnthropic, ProviderAzure, ProviderOllama:
		return true
	default:
		return false
	}
}

// validateUserAIConfigFields checks the shape of a user-supplied BYOK config.
// Governance (https/private-host/allow-list) is enforced separately by
// validateBYOKGovernance when the config is activated.
func validateUserAIConfigFields(c userAIConfig) string {
	if p := strings.TrimSpace(c.Provider); p != "" && !isKnownProvider(p) {
		return "unsupported provider"
	}
	if len(c.Endpoint) > maxUserEndpointLen {
		return "endpoint too long"
	}
	if ep := strings.TrimSpace(c.Endpoint); ep != "" {
		if strings.ContainsAny(ep, "\x00\r\n\t ") {
			return "invalid endpoint URL"
		}
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return "invalid endpoint URL"
		}
	}
	if len(c.Model) > maxUserModelLen || strings.ContainsAny(c.Model, "\x00\r\n") {
		return "invalid model"
	}
	if len(c.APIKey) > maxUserAPIKeyLen || strings.ContainsAny(c.APIKey, "\x00\r\n") {
		return "invalid api key"
	}
	return ""
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}
