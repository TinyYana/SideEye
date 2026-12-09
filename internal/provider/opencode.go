package provider

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"strings"
)

// OpenCodeSessionHeader 是 opencode.ai 上游要求的 session 標頭；缺少時上游回 HTTP 400 MissingSessionID。
const OpenCodeSessionHeader = "x-opencode-session"

// IsOpenCodeBaseURL 回報 baseURL 是否指向 opencode.ai 或其子網域。
// 只認 http(s) 與 hostname 邊界；notopencode.ai、opencode.ai.evil.com 這類字串不會命中。
func IsOpenCodeBaseURL(rawBaseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

// NewSessionID 產生與金鑰、IP、Cookie 無關的不透明隨機 session 識別碼。
func NewSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read 保證填滿且不失敗。
	return "se-" + hex.EncodeToString(b[:])
}
