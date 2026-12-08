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
// 資料只存在記憶體，換日自動清零，不落磁碟。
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
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)

	if l.globalUsed >= l.globalLimit {
		return l.snapshotLocked(ip), QuotaGlobalExceeded
	}
	used, exists := l.ipUsed[ip]
	if !exists && len(l.ipUsed) >= l.maxIPs {
		return l.snapshotLocked(ip), QuotaGlobalExceeded
	}
	if used >= l.ipLimit {
		return l.snapshotLocked(ip), QuotaIPExceeded
	}
	l.globalUsed++
	l.ipUsed[ip] = used + 1
	return l.snapshotLocked(ip), QuotaAllowed
}

// Snapshot 回傳指定 IP 的當日剩餘配額，不扣減額度。
func (l *DailyLimiter) Snapshot(ip string, now time.Time) QuotaSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)
	return l.snapshotLocked(ip)
}

func (l *DailyLimiter) rolloverLocked(now time.Time) {
	day := now.UTC().Format("2006-01-02")
	if l.day != day {
		l.day = day
		l.globalUsed = 0
		l.ipUsed = make(map[string]int)
	}
}

func (l *DailyLimiter) snapshotLocked(ip string) QuotaSnapshot {
	ipRem := l.ipLimit - l.ipUsed[ip]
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

// ClientIP 解析請求來源 IP。預設不信任代理標頭，只在 trustProxy 為 true 時讀取
// CF-Connecting-IP 與 X-Forwarded-For，其餘情況安全退回 RemoteAddr。
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if ip, ok := parseValidIP(r.Header.Get("CF-Connecting-IP")); ok {
			return ip
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				if ip, ok := parseValidIP(part); ok {
					return ip
				}
			}
		}
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip, ok := parseValidIP(host); ok {
		return ip
	}
	if host == "" {
		return "unknown"
	}
	return host
}

func parseValidIP(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", false
	}
	return addr.Unmap().String(), true
}
