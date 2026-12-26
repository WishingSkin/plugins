// Package airelay provides shared SSRF-safe pooled HTTP clients, secret redaction,
// reasoning effort helpers, quick preset profiles, and sanitized-400 fallback utilities
// reused across WishingSkin AI plugins.
package airelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ClientOptions controls URL validation and pooled transport selection for outbound AI calls.
type ClientOptions struct {
	AllowPrivate         bool
	StrictPublicHTTPS    bool
	AllowLoopbackForTest bool
	Timeout              time.Duration
}

// PresetProfile defines a reusable speed/quality preset for reasoning-capable models.
type PresetProfile struct {
	ID                    string `json:"id"`
	Label                 string `json:"label"`
	Description           string `json:"description"`
	ReasoningEffort       string `json:"reasoningEffort"`
	RecommendedTimeoutSec int    `json:"recommendedTimeoutSec"`
}

var (
	reVersionSegment = regexp.MustCompile(`(?i)^v\d+(?:alpha|beta|\.\d+)*$`)

	cloudMetadataPrefix = netip.MustParsePrefix("100.100.100.200/32")
	specialNonPublicPrefixes = []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT
		netip.MustParsePrefix("0.0.0.0/8"),       // RFC 1122 "this network"
		netip.MustParsePrefix("192.0.0.0/24"),    // RFC 6890 IETF Protocol Assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // RFC 5737 TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // RFC 2544 Benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // RFC 5737 TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // RFC 5737 TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // RFC 1112 Reserved / Broadcast
		netip.MustParsePrefix("::/128"),          // IPv6 Unspecified
		netip.MustParsePrefix("100::/64"),        // RFC 6666 Discard-Only
		netip.MustParsePrefix("2001:db8::/32"),   // RFC 3849 Documentation
		netip.MustParsePrefix("fec0::/10"),       // RFC 3879 Deprecated Site-Local
	}

	transportPublic           = newSafeTransport(false, false, false)
	transportPrivate          = newSafeTransport(true, false, false)
	transportStrictPublic     = newSafeTransport(false, true, false)
	transportStrictPublicTest = newSafeTransport(false, true, true)

	builtinPresets = []PresetProfile{
		{
			ID:                    "fast_low",
			Label:                 "快速省费",
			Description:           "低推理深度（low），响应更快且节省 token，适合日常快速预览。",
			ReasoningEffort:       "low",
			RecommendedTimeoutSec: 120,
		},
		{
			ID:                    "balanced_medium",
			Label:                 "均衡推荐",
			Description:           "中等推理深度（medium），兼顾速度与像素细节表现。",
			ReasoningEffort:       "medium",
			RecommendedTimeoutSec: 180,
		},
		{
			ID:                    "quality_high",
			Label:                 "高精细节",
			Description:           "高推理深度（high），适合复杂角色服饰与多层次发型精绘。",
			ReasoningEffort:       "high",
			RecommendedTimeoutSec: 240,
		},
	}
)

// Presets returns a copy of the built-in quick model preset profiles.
func Presets() []PresetProfile {
	out := make([]PresetProfile, len(builtinPresets))
	copy(out, builtinPresets)
	return out
}

// LookupPreset resolves a built-in preset profile by ID (case-insensitive).
func LookupPreset(id string) (PresetProfile, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, p := range builtinPresets {
		if p.ID == norm {
			return p, true
		}
	}
	return PresetProfile{}, false
}

// IsForbiddenIP reports whether ip falls into link-local, multicast, unspecified,
// or cloud metadata ranges (including 100.100.100.200/32) that must never be reached
// by outbound plugin requests.
func IsForbiddenIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return cloudMetadataPrefix.Contains(addr.Unmap())
}

// IsSpecialOrNonPublicIP reports whether ip is non-public, private, loopback, forbidden,
// or falls within special-use / reserved ranges (CGNAT, TEST-NET, benchmarking, reserved, etc.).
func IsSpecialOrNonPublicIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if IsForbiddenIP(ip) || ip.IsLoopback() || ip.IsPrivate() || !ip.IsGlobalUnicast() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, p := range specialNonPublicPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateTargetURL validates rawURL according to opts and returns the parsed URL
// and whether its hostname is a loopback literal/name.
func ValidateTargetURL(rawURL string, opts ClientOptions) (*url.URL, bool, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || len(rawURL) > 2048 || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, false, errors.New("接口 URL 配置无效")
	}
	host := strings.ToLower(u.Hostname())
	isLoopbackHost := host == "localhost" || host == "127.0.0.1" || host == "::1"
	ipLit := net.ParseIP(host)
	if ipLit != nil {
		if ip4 := ipLit.To4(); ip4 != nil {
			ipLit = ip4
		}
	}
	isPrivateLit := ipLit != nil && (ipLit.IsPrivate() || ipLit.IsLoopback())

	if opts.StrictPublicHTTPS {
		allowTestLoopback := opts.AllowLoopbackForTest && isLoopbackHost
		if u.Scheme == "http" {
			if !allowTestLoopback {
				return nil, false, errors.New("自带 API Key 模式仅允许公网 HTTPS 接口地址")
			}
		} else if u.Scheme != "https" {
			return nil, false, errors.New("自带 API Key 模式仅允许公网 HTTPS 接口地址")
		}
		if !allowTestLoopback {
			if isLoopbackHost {
				return nil, false, errors.New("自带 API Key 模式禁止访问本机回环地址")
			}
			if ipLit != nil && IsSpecialOrNonPublicIP(ipLit) {
				return nil, false, errors.New("自带 API Key 模式禁止访问内网或保留 IP 地址")
			}
		}
		return u, isLoopbackHost, nil
	}

	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost && !(opts.AllowPrivate && isPrivateLit) {
			return nil, false, errors.New("仅允许 HTTPS 接口，或启用内网访问后使用局域网/回环 HTTP")
		}
	default:
		return nil, false, errors.New("不支持的接口协议，请使用 https 或允许的 http")
	}
	if ipLit != nil && IsForbiddenIP(ipLit) {
		return nil, false, errors.New("禁止访问链路本地或元数据保留 IP 地址")
	}
	if ipLit != nil && !opts.AllowPrivate && !isLoopbackHost && IsSpecialOrNonPublicIP(ipLit) {
		return nil, false, errors.New("默认禁止访问内网或保留 IP 地址，如需对接局域网节点请在后台启用允许内网")
	}
	return u, isLoopbackHost, nil
}

func newSafeTransport(allowPrivate, strictPublicHTTPS, allowLoopbackForTest bool) *http.Transport {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, p, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			hostLower := strings.ToLower(h)
			isLoopbackHost := hostLower == "localhost" || hostLower == "127.0.0.1" || hostLower == "::1"
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, h)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("无法解析接口域名")
			}
			for _, ipAddr := range ips {
				ip := ipAddr.IP
				if ip4 := ip.To4(); ip4 != nil {
					ip = ip4
				}
				if IsForbiddenIP(ip) {
					return nil, errors.New("目标地址解析到受限元数据或保留网段")
				}
				if strictPublicHTTPS {
					if allowLoopbackForTest && isLoopbackHost {
						if !ip.IsLoopback() {
							return nil, errors.New("回环域名必须解析到本机回环地址")
						}
						continue
					}
					if IsSpecialOrNonPublicIP(ip) {
						return nil, errors.New("自带 API Key 模式禁止访问内网或保留地址")
					}
					continue
				}
				if isLoopbackHost {
					if !ip.IsLoopback() {
						return nil, errors.New("回环域名必须解析到本机回环地址")
					}
				} else if !allowPrivate && IsSpecialOrNonPublicIP(ip) {
					return nil, errors.New("默认禁止访问内网或保留 IP，如需对接局域网节点请在后台启用允许内网")
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), p))
		},
	}
}

// NewSafeClient returns an HTTP client backed by a shared pooled SSRF-safe transport
// with redirects disabled.
func NewSafeClient(rawURL string, opts ClientOptions) (*http.Client, error) {
	if _, _, err := ValidateTargetURL(rawURL, opts); err != nil {
		return nil, err
	}
	tr := transportPublic
	switch {
	case opts.StrictPublicHTTPS && opts.AllowLoopbackForTest:
		tr = transportStrictPublicTest
	case opts.StrictPublicHTTPS:
		tr = transportStrictPublic
	case opts.AllowPrivate:
		tr = transportPrivate
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// RedactSecret scrubs raw and URL-escaped forms of secrets from msg.
func RedactSecret(msg string, secrets ...string) string {
	out := msg
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = strings.ReplaceAll(out, s, "[REDACTED]")
		if esc := url.QueryEscape(s); esc != "" && esc != s {
			out = strings.ReplaceAll(out, esc, "[REDACTED]")
		}
	}
	return out
}

// NormalizeReasoningEffort validates an optional reasoning effort setting.
// Unknown or "auto" values return "".
func NormalizeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "minimal", "low", "medium", "high":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

// ReasoningEffortBudget maps a normalized reasoning effort to a thinking token budget.
func ReasoningEffortBudget(effort string, allowZero bool) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none":
		if allowZero {
			return 0, true
		}
		return 0, false
	case "minimal":
		return 512, true
	case "low":
		return 1024, true
	case "medium":
		return 4096, true
	case "high":
		return 8192, true
	default:
		return 0, false
	}
}

// IsNonParamUpstreamError reports whether a 4xx upstream error payload indicates a
// non-parameter failure (auth, quota, rate limit, model missing, context overflow, safety)
// where retrying with degraded parameters would not help.
func IsNonParamUpstreamError(bodyBytes []byte) bool {
	low := strings.ToLower(string(bodyBytes))
	for _, kw := range []string{
		"invalid_api_key", "authentication", "unauthorized",
		"insufficient_quota", "quota", "billing", "rate_limit",
		"model_not_found", "does not exist", "context_length",
		"maximum context", "content_filter", "safety", "moderation",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func extractUpstreamErrorMessage(bodyBytes []byte) string {
	trimmed := strings.TrimSpace(string(bodyBytes))
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(bodyBytes, &parsed) == nil {
		if m, ok := parsed.Error.(map[string]any); ok {
			if msg, ok := m["message"].(string); ok && strings.TrimSpace(msg) != "" {
				return strings.TrimSpace(msg)
			}
		}
		if s, ok := parsed.Error.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if strings.TrimSpace(parsed.Message) != "" {
			return strings.TrimSpace(parsed.Message)
		}
	}
	runes := []rune(trimmed)
	if len(runes) > 240 {
		return string(runes[:240]) + "…"
	}
	return trimmed
}

// FormatUpstreamHTTPError builds a redacted diagnostic error with protocol and degradation hints.
func FormatUpstreamHTTPError(prefix, format string, status int, bodyBytes []byte, secret string, degraded bool) error {
	detail := extractUpstreamErrorMessage(bodyBytes)
	if detail != "" {
		detail = RedactSecret(detail, secret)
	}
	base := fmt.Sprintf("%s返回 HTTP %d", prefix, status)
	if detail != "" {
		base += ": " + detail
	}
	if degraded || status == http.StatusBadRequest || status == http.StatusUnprocessableEntity {
		tag := "（协议 " + format
		if degraded {
			tag += "，已尝试降级参数/流式"
		}
		tag += "）"
		base += tag
	}
	return errors.New(base)
}

// NormalizeOpenAIStyleEndpoint appends defaultSuffix when rawURL points at a base origin
// or versioned gateway prefix (e.g. /v1, /v1beta/openai, /compatible-mode/v1, /api/paas/v4).
func NormalizeOpenAIStyleEndpoint(rawURL, defaultSuffix, detectSuffix string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	p := strings.TrimRight(u.Path, "/")
	lowP := strings.ToLower(p)
	if p == "" {
		u.Path = defaultSuffix
		return u.String()
	}
	if strings.HasSuffix(lowP, strings.ToLower(detectSuffix)) {
		return trimmed
	}
	if detectSuffix == "/images/generations" && strings.HasSuffix(lowP, "/images/edits") {
		return trimmed
	}
	if detectSuffix == "/images/edits" && strings.HasSuffix(lowP, "/images/generations") {
		return trimmed
	}
	lastSeg := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		lastSeg = p[idx+1:]
	}
	if strings.HasSuffix(lowP, "/openai") ||
		strings.HasSuffix(lowP, "/v1beta/openai") ||
		strings.HasSuffix(lowP, "/compatible-mode/v1") ||
		strings.HasSuffix(lowP, "/api/paas/v4") ||
		reVersionSegment.MatchString(lastSeg) {
		u.Path = p + strings.TrimPrefix(defaultSuffix, "/v1")
		return u.String()
	}
	return trimmed
}

// StripDataURL strips a data:<mime>;base64, prefix if present.
func StripDataURL(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "base64,"); idx >= 0 {
		return s[idx+7:]
	}
	return s
}

// ExtractImagePayloadFromJSON recursively searches an upstream JSON payload for a base64 image
// (b64_json / data) or image URL (http(s):// / data:image/).
func ExtractImagePayloadFromJSON(raw []byte) (string, string) {
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return "", ""
	}
	var walk func(v any) (string, string)
	walk = func(v any) (string, string) {
		switch node := v.(type) {
		case map[string]any:
			if b64, ok := node["b64_json"].(string); ok && b64 != "" {
				return b64, ""
			}
			if b64, ok := node["data"].(string); ok && len(b64) > 64 {
				return b64, ""
			}
			if u, ok := node["url"].(string); ok && strings.HasPrefix(u, "http") {
				return "", u
			}
			if u, ok := node["url"].(string); ok && strings.HasPrefix(u, "data:image/") {
				return u, ""
			}
			for _, val := range node {
				if b, u := walk(val); b != "" || u != "" {
					return b, u
				}
			}
		case []any:
			for _, item := range node {
				if b, u := walk(item); b != "" || u != "" {
					return b, u
				}
			}
		}
		return "", ""
	}
	return walk(parsed)
}
