package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// QuotaSnapshot 是當日配額的可見狀態（不含任何 IP 或對話內容）。
type QuotaSnapshot struct {
	Day             string `json:"day"`
	IPDailyLimit    int    `json:"ip_daily_limit"`
	IPRemaining     int    `json:"ip_remaining"`
	GlobalLimit     int    `json:"global_daily_limit"`
	GlobalRemaining int    `json:"global_remaining"`
}

// QuotaDenial 標示配額攔截原因。
type QuotaDenial string

const (
	QuotaAllowed        QuotaDenial = ""
	QuotaGlobalExceeded QuotaDenial = "global_quota_exceeded"
	QuotaIPExceeded     QuotaDenial = "ip_quota_exceeded"
)

// DailyLimiter 依 UTC 日曆日執行全站與單 IP 的保守硬上限。
// 資料只存在記憶體，換日自動清零，不落磁碟；IPv6 全域位址自動聚合為 /64 首碼。
type DailyLimiter struct {
	ipLimit     int
	globalLimit int
	maxIPs      int

	mu         sync.Mutex
	day        string
	globalUsed int
	ipUsed     map[string]int
}

// NewDailyLimiter 建立每日限流器。
func NewDailyLimiter(ipLimit, globalLimit int) *DailyLimiter {
	return &DailyLimiter{
		ipLimit:     ipLimit,
		globalLimit: globalLimit,
		maxIPs:      DefaultMaxTrackedIPs,
		ipUsed:      make(map[string]int),
	}
}

// AllowAndConsume 檢查並在允許時立即扣減 1 次全站與單 IP 額度。
func (l *DailyLimiter) AllowAndConsume(ip string, now time.Time) (QuotaSnapshot, QuotaDenial) {
	key := RateLimitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)

	if l.globalUsed >= l.globalLimit {
		return l.snapshotLocked(key), QuotaGlobalExceeded
	}
	used, exists := l.ipUsed[key]
	if !exists && len(l.ipUsed) >= l.maxIPs {
		return l.snapshotLocked(key), QuotaGlobalExceeded
	}
	if used >= l.ipLimit {
		return l.snapshotLocked(key), QuotaIPExceeded
	}
	l.globalUsed++
	l.ipUsed[key] = used + 1
	return l.snapshotLocked(key), QuotaAllowed
}

// Snapshot 回傳指定 IP 的當日剩餘配額，不扣減額度。
func (l *DailyLimiter) Snapshot(ip string, now time.Time) QuotaSnapshot {
	key := RateLimitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)
	return l.snapshotLocked(key)
}

func (l *DailyLimiter) rolloverLocked(now time.Time) {
	day := now.UTC().Format("2006-01-02")
	if l.day != day {
		l.day = day
		l.globalUsed = 0
		l.ipUsed = make(map[string]int)
	}
}

func (l *DailyLimiter) snapshotLocked(key string) QuotaSnapshot {
	ipRem := l.ipLimit - l.ipUsed[key]
	if ipRem < 0 {
		ipRem = 0
	}
	globalRem := l.globalLimit - l.globalUsed
	if globalRem < 0 {
		globalRem = 0
	}
	return QuotaSnapshot{
		Day:             l.day,
		IPDailyLimit:    l.ipLimit,
		IPRemaining:     ipRem,
		GlobalLimit:     l.globalLimit,
		GlobalRemaining: globalRem,
	}
}

// MinuteLimiter 提供輕量的單 IP 每分鐘頻率限制（用於 /api/replay 避免無上限建暫存目錄與 SQLite）。
// IPv6 全域位址自動聚合為 /64 首碼，與 DailyLimiter 一致。
type MinuteLimiter struct {
	limit  int
	maxIPs int

	mu     sync.Mutex
	minute int64
	ipUsed map[string]int
}

// NewMinuteLimiter 建立每分鐘單 IP 限流器。
func NewMinuteLimiter(limit int) *MinuteLimiter {
	if limit <= 0 {
		limit = DefaultReplayPerMinLimit
	}
	return &MinuteLimiter{
		limit:  limit,
		maxIPs: DefaultMaxTrackedIPs,
		ipUsed: make(map[string]int),
	}
}

// Allow 檢查並在允許時扣減該 IP 當分鐘 1 次額度。
func (m *MinuteLimiter) Allow(ip string, now time.Time) bool {
	key := RateLimitKey(ip)
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := now.UTC().Unix() / 60
	if m.minute != bucket {
		m.minute = bucket
		m.ipUsed = make(map[string]int)
	}
	used, exists := m.ipUsed[key]
	if !exists && len(m.ipUsed) >= m.maxIPs {
		return false
	}
	if used >= m.limit {
		return false
	}
	m.ipUsed[key] = used + 1
	return true
}

// RateLimitKey 把 IP 正規化為限流分桶鍵：
// 清除 IPv6 zone 與 IPv4-mapped 封裝；IPv4 維持精確 /32；
// 全域 IPv6 位址（非 loopback、私網或 link-local）聚合至 /64 首碼，
// 防止單一 IPv6 /64 用戶端輪換後 64 bit 尾碼繞過限流或灌爆 maxIPs。
func RateLimitKey(rawIP string) string {
	addr, ok := parseValidAddr(rawIP)
	if !ok {
		if trimmed := strings.TrimSpace(rawIP); trimmed != "" {
			return trimmed
		}
		return "unknown"
	}
	if addr.Is6() && !addr.IsLoopback() && !addr.IsPrivate() && !addr.IsLinkLocalUnicast() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func defaultTrustedProxyPrefixes() []netip.Prefix {
	cidrs := []string{
		"127.0.0.0/8",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16",
		"100.64.0.0/10",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// ClientIP 解析請求來源 IP。預設 trustProxy=false 時完全忽略代理標頭並退回 RemoteAddr。
// 僅在 trustProxy=true 且實際 TCP RemoteAddr 落在預設受信任代理前綴內時，才由右往左掃描 X-Forwarded-For。
func ClientIP(r *http.Request, trustProxy bool) string {
	return ClientIPWithOptions(r, trustProxy, false, defaultTrustedProxyPrefixes())
}

// ClientIPWithProxies 依自訂受信任代理 CIDR 清單解析來源 IP（不採信 CF-Connecting-IP）。
func ClientIPWithProxies(r *http.Request, trustProxy bool, trustedProxies []netip.Prefix) string {
	return ClientIPWithOptions(r, trustProxy, false, trustedProxies)
}

// ClientIPWithOptions 先驗證實際 TCP RemoteAddr 必須落在 trustedProxies 之內，才允許採信轉發標頭：
// - 若 trustCFHeader=true，優先採信受信任邊緣標頭 CF-Connecting-IP。
// - 否則由右往左掃描 X-Forwarded-For，跳過內部代理跳點並取最右端第一個非受信任代理的合法 IP。
// 若 RemoteAddr 不在 trustedProxies 之內，一律忽略轉發標頭並退回 RemoteAddr。
func ClientIPWithOptions(r *http.Request, trustProxy, trustCFHeader bool, trustedProxies []netip.Prefix) string {
	if isTrustedProxyPeer(r, trustProxy, trustedProxies) {
		if trustCFHeader {
			if addr, ok := parseValidAddr(r.Header.Get("CF-Connecting-IP")); ok {
				return addr.String()
			}
		}
		if vals := r.Header.Values("X-Forwarded-For"); len(vals) > 0 {
			var parts []string
			for _, v := range vals {
				for _, p := range strings.Split(v, ",") {
					if trimmed := strings.TrimSpace(p); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			}
			var rightmostValid string
			for i := len(parts) - 1; i >= 0; i-- {
				addr, ok := parseValidAddr(parts[i])
				if !ok {
					// 遇到非法片段立即停止往左掃描，避免攻擊者注入無效值操控解析。
					break
				}
				if rightmostValid == "" {
					rightmostValid = addr.String()
				}
				if !isTrustedProxyAddr(addr, trustedProxies) {
					return addr.String()
				}
			}
			if rightmostValid != "" {
				return rightmostValid
			}
		}
	}
	return remoteAddrIP(r.RemoteAddr)
}

func isTrustedProxyPeer(r *http.Request, trustProxy bool, trustedProxies []netip.Prefix) bool {
	if !trustProxy {
		return false
	}
	peer, ok := parseRemoteAddr(r.RemoteAddr)
	if !ok {
		return false
	}
	return isTrustedProxyAddr(peer, trustedProxies)
}

func isTrustedProxyAddr(addr netip.Addr, prefixes []netip.Prefix) bool {
	addr = addr.Unmap().WithZone("")
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(raw string) (netip.Addr, bool) {
	host := strings.TrimSpace(raw)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return parseValidAddr(host)
}

func remoteAddrIP(raw string) string {
	if addr, ok := parseRemoteAddr(raw); ok {
		return addr.String()
	}
	host := strings.TrimSpace(raw)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" {
		return "unknown"
	}
	return host
}

// parseValidAddr 解析並正規化 IP：解除 IPv4-mapped 並清除 IPv6 zone，
// 避免攻擊者藉 2001:db8::1%a / %b 繞過限流、灌爆 maxIPs 或讓 Prefix.Contains 失效。
func parseValidAddr(raw string) (netip.Addr, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}
