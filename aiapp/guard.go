package aiapp

import (
	"errors"
	"net/netip"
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

	maxUserEndpointLen    = 2048
	maxUserModelLen       = 256
	maxUserAPIKeyLen      = 4096
	maxAzureAPIVersionLen = 64
)

// BCP-47-ish language tag: 2–3 letter primary, optional 2–8 alnum subtags.
// Spaces and non-ASCII are rejected so the value stays safe to interpolate
// into the system prompt (e.g. "zh-CN", "en", "pt-BR"; not "Simplified Chinese").
var targetLanguageRE = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

var azureAPIVersionRE = regexp.MustCompile(`^[0-9A-Za-z._-]{1,64}$`)

// validTargetLanguage reports whether s is a safe target-language hint.
func validTargetLanguage(s string) bool {
	if s == "" || len(s) > 32 || !utf8.ValidString(s) {
		return false
	}
	return targetLanguageRE.MatchString(s)
}

func validAzureAPIVersion(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > maxAzureAPIVersionLen {
		return false
	}
	return azureAPIVersionRE.MatchString(s)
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
	case ProviderOpenAI, ProviderAnthropic, ProviderAzure, ProviderOllama, ProviderGemini:
		return true
	default:
		return false
	}
}

func parseAndValidateEndpointURL(raw string) (*url.URL, string, error) {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		return nil, "", errors.New("endpoint is required")
	}
	if len(ep) > maxUserEndpointLen || strings.ContainsAny(ep, "\x00\r\n\t ") {
		return nil, "", errors.New("invalid endpoint URL")
	}
	u, err := url.Parse(ep)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, "", errors.New("invalid endpoint URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, "", errors.New("invalid endpoint URL")
	}
	return u, strings.TrimRight(ep, "/"), nil
}

func isPrivateOrLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimRight(strings.TrimSpace(host), "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		h == "host.docker.internal" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isSensitiveAddr(addr.Unmap())
	}
	// netip rejected the form. A numeric-looking host (bare integer such as
	// 2130706433, octal 0177.0.0.1, or hex 0x7f.0.0.1) is interpreted
	// inconsistently across resolvers and can silently map to loopback or a
	// private range, so classify it as sensitive instead of treating it as a
	// DNS name.
	return isAmbiguousNumericHost(h)
}

// isAmbiguousNumericHost reports whether h is a numeric IP spelling that
// netip.ParseAddr deliberately rejects (leading zeros, 0x hex, or an integer
// form). Such hosts bypass naive "parse as IP, else DNS" logic. Only treat h
// as an ambiguous numeric/hex IP when every dot-separated label is purely
// decimal digits or a 0x-prefixed hex integer, so legitimate DNS hostnames
// containing "0x" (such as api.0x.org) are not rejected.
func isAmbiguousNumericHost(h string) bool {
	if h == "" || strings.ContainsRune(h, ':') {
		return false // IPv6 literals are handled by ParseAddr above
	}
	labels := strings.Split(strings.ToLower(h), ".")
	for _, label := range labels {
		if !isNumericOrHexLabel(label) {
			return false
		}
	}
	return true
}

func isNumericOrHexLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") {
		if len(label) == 2 {
			return false
		}
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// isSensitiveAddr reports whether addr points into a loopback, private,
// link-local, shared, benchmark, documentation, multicast, or reserved range
// that must never be a BYOK endpoint destination.
func isSensitiveAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		o := addr.As4()
		switch {
		case o[0] == 100 && o[1] >= 64 && o[1] <= 127: // 100.64.0.0/10 shared
			return true
		case o[0] == 192 && o[1] == 0 && o[2] <= 2: // 192.0.0.0/24 + TEST-NET-1
			return true
		case o[0] == 198 && (o[1] == 18 || o[1] == 19): // 198.18.0.0/15 benchmark
			return true
		case o[0] == 198 && o[1] == 51 && o[2] == 100: // 198.51.100.0/24 TEST-NET-2
			return true
		case o[0] == 203 && o[1] == 0 && o[2] == 113: // 203.0.113.0/24 TEST-NET-3
			return true
		case o[0] >= 240: // 240.0.0.0/4 reserved + broadcast
			return true
		}
		return false
	}
	// IPv6: documentation range 2001:db8::/32.
	b := addr.As16()
	return b[0] == 0x20 && b[1] == 0x01 && b[2] == 0x0d && b[3] == 0xb8
}

// validateEndpointPolicy enforces identical URL and private-endpoint governance
// rules across BYOK save, console connection test, and runtime task resolution.
func validateEndpointPolicy(cfg PluginConfig, endpoint string) (isLocal bool, err error) {
	parsed, ep, err := parseAndValidateEndpointURL(endpoint)
	if err != nil {
		return false, err
	}
	if isPrivateOrLocalHost(parsed.Hostname()) {
		if !cfg.AllowPrivateEndpoint {
			return false, errors.New("private endpoints are not allowed")
		}
		for _, allowed := range cfg.AllowedPrivateEndpoints {
			if strings.TrimRight(strings.TrimSpace(allowed), "/") == ep {
				return true, nil
			}
		}
		return false, errors.New("endpoint is not in allowed_private_endpoints")
	}
	if strings.ToLower(parsed.Scheme) != "https" {
		return false, errors.New("endpoint must use https")
	}
	return false, nil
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
		if _, _, err := parseAndValidateEndpointURL(ep); err != nil {
			return "invalid endpoint URL"
		}
	}
	if len(c.Model) > maxUserModelLen || strings.ContainsAny(c.Model, "\x00\r\n") {
		return "invalid model"
	}
	if len(c.APIKey) > maxUserAPIKeyLen || strings.ContainsAny(c.APIKey, "\x00\r\n") {
		return "invalid api key"
	}
	if v := strings.TrimSpace(c.AzureAPIVersion); !validAzureAPIVersion(v) {
		return "invalid azure api version"
	}
	return ""
}
