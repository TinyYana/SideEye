package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
)

const (
	usageStateVersion       = 1
	estimatedTurnReserveUSD = 0.004
)

// QuotaSnapshot 是當日與活動期間配額的可見狀態（不含任何 IP 或對話內容）。
type QuotaSnapshot struct {
	Day                    string  `json:"day"`
	IPDailyLimit           int     `json:"ip_daily_limit"`
	IPRemaining            int     `json:"ip_remaining"`
	GlobalLimit            int     `json:"global_daily_limit"`
	GlobalRemaining        int     `json:"global_remaining"`
	CampaignBudgetUSD      float64 `json:"campaign_budget_usd,omitempty"`
	CampaignSpentUSD       float64 `json:"campaign_spent_usd,omitempty"`
	CampaignBudgetExceeded bool    `json:"campaign_budget_exceeded,omitempty"`
	CampaignMaxCalls       int     `json:"campaign_max_calls,omitempty"`
	CampaignCallsUsed      int     `json:"campaign_calls_used,omitempty"`
	CampaignCallsRemaining *int    `json:"campaign_calls_remaining,omitempty"`
	CampaignCallsExceeded  bool    `json:"campaign_calls_exceeded,omitempty"`
	CampaignExhausted      bool    `json:"campaign_exhausted,omitempty"`
}

// QuotaDenial 標示配額攔截原因。
type QuotaDenial string

const (
	QuotaAllowed                QuotaDenial = ""
	QuotaCampaignBudgetExceeded QuotaDenial = "campaign_budget_exceeded"
	QuotaCampaignCallsExceeded  QuotaDenial = "campaign_calls_exceeded"
	QuotaGlobalExceeded         QuotaDenial = "global_quota_exceeded"
	QuotaIPExceeded             QuotaDenial = "ip_quota_exceeded"
)

type persistedUsageState struct {
	Version          int     `json:"version"`
	Day              string  `json:"day"`
	GlobalDailyUsed  int     `json:"global_daily_used"`
	CampaignCalls    int     `json:"campaign_calls"`
	CampaignSpentUSD float64 `json:"campaign_spent_usd"`
	UpdatedAt        string  `json:"updated_at"`
}

// DailyLimiterOptions 設定每日限流器與可選的跨重啟活動總預算持久化。
type DailyLimiterOptions struct {
	IPDailyLimit          int
	GlobalDailyLimit      int
	CampaignBudgetUSD     float64
	DisableCampaignBudget bool
	CampaignMaxCalls      int
	StatePath             string
	Now                   func() time.Time
	LogWriter             io.Writer
}

// DailyLimiter 依 UTC 日曆日執行全站與單 IP 的保守硬上限，並支援跨重啟原子持久化活動總預算與總呼叫上限。
// 單 IP 桶只存在記憶體，換日自動清零，絕不寫入磁碟；IPv6 全域位址自動聚合為 /64 首碼。
type DailyLimiter struct {
	ipLimit           int
	globalLimit       int
	maxIPs            int
	campaignBudgetUSD float64
	budgetEnabled     bool
	campaignMaxCalls  int
	statePath         string
	now               func() time.Time
	logWriter         io.Writer

	mu               sync.Mutex
	day              string
	globalUsed       int
	ipUsed           map[string]int
	campaignCalls    int
	campaignSpentUSD float64
	inFlightTurns    int
}

// NewDailyLimiter 建立純記憶體每日限流器。
func NewDailyLimiter(ipLimit, globalLimit int) *DailyLimiter {
	return &DailyLimiter{
		ipLimit:     ipLimit,
		globalLimit: globalLimit,
		maxIPs:      DefaultMaxTrackedIPs,
		now:         time.Now,
		logWriter:   io.Discard,
		ipUsed:      make(map[string]int),
	}
}

// NewPersistentDailyLimiter 建立支援活動總預算、累積呼叫上限與原子快照持久化的限流器。
// 若持久化狀態檔存在但損毀或不可讀，回傳明確錯誤而絕不靜默歸零。
func NewPersistentDailyLimiter(opts DailyLimiterOptions) (*DailyLimiter, error) {
	if opts.CampaignBudgetUSD < 0 || math.IsNaN(opts.CampaignBudgetUSD) || math.IsInf(opts.CampaignBudgetUSD, 0) {
		return nil, fmt.Errorf("SIDEEYE_WEB_CAMPAIGN_BUDGET_USD 需為非負有限數字")
	}
	if opts.CampaignMaxCalls < 0 {
		return nil, fmt.Errorf("SIDEEYE_WEB_CAMPAIGN_MAX_CALLS 需為非負整數")
	}
	ipLimit := opts.IPDailyLimit
	if ipLimit <= 0 {
		ipLimit = DefaultIPDailyLimit
	}
	globalLimit := opts.GlobalDailyLimit
	if globalLimit <= 0 {
		globalLimit = DefaultGlobalDailyLimit
	}
	budgetEnabled := !opts.DisableCampaignBudget
	budgetUSD := opts.CampaignBudgetUSD
	if budgetEnabled && budgetUSD == 0 {
		budgetUSD = DefaultCampaignBudgetUSD
	}
	if !budgetEnabled {
		budgetUSD = 0
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logW := opts.LogWriter
	if logW == nil {
		logW = io.Discard
	}
	statePath := strings.TrimSpace(opts.StatePath)
	if statePath != "" {
		statePath = filepath.Clean(statePath)
	}

	l := &DailyLimiter{
		ipLimit:           ipLimit,
		globalLimit:       globalLimit,
		maxIPs:            DefaultMaxTrackedIPs,
		campaignBudgetUSD: budgetUSD,
		budgetEnabled:     budgetEnabled,
		campaignMaxCalls:  opts.CampaignMaxCalls,
		statePath:         statePath,
		now:               nowFn,
		logWriter:         logW,
		ipUsed:            make(map[string]int),
	}

	today := nowFn().UTC().Format("2006-01-02")
	if statePath == "" {
		l.day = today
		return l, nil
	}

	st, exists, err := loadUsageState(statePath)
	if err != nil {
		return nil, err
	}
	if exists {
		l.day = st.Day
		l.globalUsed = st.GlobalDailyUsed
		l.campaignCalls = st.CampaignCalls
		l.campaignSpentUSD = st.CampaignSpentUSD
		l.rolloverLocked(nowFn())
	} else {
		if err := os.MkdirAll(filepath.Dir(statePath), 0o750); err != nil {
			return nil, fmt.Errorf("建立持久化狀態目錄失敗：%w", err)
		}
		l.day = today
	}
	if err := l.persistLocked(); err != nil {
		return nil, fmt.Errorf("持久化狀態檔寫入失敗：%w", err)
	}
	return l, nil
}

// AllowAndConsume 檢查並在允許時立即扣減 1 次全站與單 IP 額度（不含進行中預留，供單純限流與單元測試使用）。
func (l *DailyLimiter) AllowAndConsume(ip string, now time.Time) (QuotaSnapshot, QuotaDenial) {
	snap, denial, err := l.allowAndConsume(ip, now, false)
	if err != nil {
		return snap, QuotaGlobalExceeded
	}
	return snap, denial
}

// AllowAndConsumeTurn 檢查活動總預算、累積總呼叫與每日上限，通過時原子扣減並回傳釋放進行中預留的函式。
// 呼叫端必須在回合結束後呼叫 release（可用 defer）釋放進行中預留。
func (l *DailyLimiter) AllowAndConsumeTurn(ip string, now time.Time) (QuotaSnapshot, QuotaDenial, func(), error) {
	snap, denial, err := l.allowAndConsume(ip, now, true)
	if err != nil || denial != QuotaAllowed {
		return snap, denial, func() {}, err
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			l.mu.Lock()
			if l.inFlightTurns > 0 {
				l.inFlightTurns--
			}
			l.mu.Unlock()
		})
	}
	return snap, QuotaAllowed, release, nil
}

func (l *DailyLimiter) allowAndConsume(ip string, now time.Time, trackInFlight bool) (QuotaSnapshot, QuotaDenial, error) {
	key := RateLimitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)

	if l.budgetEnabled && l.budgetExhaustedLocked() {
		return l.snapshotLocked(key), QuotaCampaignBudgetExceeded, nil
	}
	if l.campaignMaxCalls > 0 && l.campaignCalls >= l.campaignMaxCalls {
		return l.snapshotLocked(key), QuotaCampaignCallsExceeded, nil
	}
	if l.globalUsed >= l.globalLimit {
		return l.snapshotLocked(key), QuotaGlobalExceeded, nil
	}
	used, exists := l.ipUsed[key]
	if !exists && len(l.ipUsed) >= l.maxIPs {
		return l.snapshotLocked(key), QuotaGlobalExceeded, nil
	}
	if used >= l.ipLimit {
		return l.snapshotLocked(key), QuotaIPExceeded, nil
	}

	l.globalUsed++
	l.ipUsed[key] = used + 1
	l.campaignCalls++
	if trackInFlight {
		l.inFlightTurns++
	}
	if err := l.persistLocked(); err != nil {
		l.globalUsed--
		if used == 0 {
			delete(l.ipUsed, key)
		} else {
			l.ipUsed[key] = used
		}
		l.campaignCalls--
		if trackInFlight && l.inFlightTurns > 0 {
			l.inFlightTurns--
		}
		return l.snapshotLocked(key), "", err
	}
	return l.snapshotLocked(key), QuotaAllowed, nil
}

// CampaignDenial 唯讀檢查活動期間總預算與累積呼叫是否已耗盡。
func (l *DailyLimiter) CampaignDenial(now time.Time) QuotaDenial {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rolloverLocked(now)
	if l.budgetEnabled && l.budgetExhaustedLocked() {
		return QuotaCampaignBudgetExceeded
	}
	if l.campaignMaxCalls > 0 && l.campaignCalls >= l.campaignMaxCalls {
		return QuotaCampaignCallsExceeded
	}
	return QuotaAllowed
}

// RecordSpend 累積記錄一次模型呼叫的花費（USD）並原子持久化。
func (l *DailyLimiter) RecordSpend(usd float64) {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return
	}
	l.mu.Lock()
	l.campaignSpentUSD += usd
	err := l.persistLocked()
	l.mu.Unlock()
	if err != nil && l.logWriter != nil {
		_, _ = fmt.Fprintf(l.logWriter, "{\"level\":\"warn\",\"msg\":\"usage_persist_failed\",\"error\":%q}\n", err.Error())
	}
}

// Snapshot 回傳指定 IP 的當日與活動期間配額狀態，不扣減額度。
func (l *DailyLimiter) Snapshot(ip string, now time.Time) QuotaSnapshot {
	key := RateLimitKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rolloverLocked(now) {
		if err := l.persistLocked(); err != nil && l.logWriter != nil {
			_, _ = fmt.Fprintf(l.logWriter, "{\"level\":\"warn\",\"msg\":\"usage_persist_failed\",\"error\":%q}\n", err.Error())
		}
	}
	return l.snapshotLocked(key)
}

func (l *DailyLimiter) rolloverLocked(now time.Time) bool {
	day := now.UTC().Format("2006-01-02")
	if l.day != day {
		l.day = day
		l.globalUsed = 0
		l.ipUsed = make(map[string]int)
		return true
	}
	return false
}

func (l *DailyLimiter) budgetExhaustedLocked() bool {
	if !l.budgetEnabled {
		return false
	}
	if l.campaignSpentUSD >= l.campaignBudgetUSD {
		return true
	}
	if l.inFlightTurns > 0 && l.campaignSpentUSD+float64(l.inFlightTurns)*estimatedTurnReserveUSD >= l.campaignBudgetUSD {
		return true
	}
	return false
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
	budgetExceeded := l.budgetEnabled && l.campaignSpentUSD >= l.campaignBudgetUSD
	callsExceeded := l.campaignMaxCalls > 0 && l.campaignCalls >= l.campaignMaxCalls
	snap := QuotaSnapshot{
		Day:                    l.day,
		IPDailyLimit:           l.ipLimit,
		IPRemaining:            ipRem,
		GlobalLimit:            l.globalLimit,
		GlobalRemaining:        globalRem,
		CampaignBudgetExceeded: budgetExceeded,
		CampaignCallsUsed:      l.campaignCalls,
		CampaignCallsExceeded:  callsExceeded,
		CampaignExhausted:      budgetExceeded || callsExceeded,
	}
	if l.budgetEnabled {
		snap.CampaignBudgetUSD = l.campaignBudgetUSD
		snap.CampaignSpentUSD = roundUSD(l.campaignSpentUSD)
	}
	if l.campaignMaxCalls > 0 {
		snap.CampaignMaxCalls = l.campaignMaxCalls
		rem := l.campaignMaxCalls - l.campaignCalls
		if rem < 0 {
			rem = 0
		}
		snap.CampaignCallsRemaining = &rem
	}
	return snap
}

func (l *DailyLimiter) persistLocked() error {
	if l.statePath == "" {
		return nil
	}
	nowFn := l.now
	if nowFn == nil {
		nowFn = time.Now
	}
	st := persistedUsageState{
		Version:          usageStateVersion,
		Day:              l.day,
		GlobalDailyUsed:  l.globalUsed,
		CampaignCalls:    l.campaignCalls,
		CampaignSpentUSD: roundUSD(l.campaignSpentUSD),
		UpdatedAt:        nowFn().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(l.statePath)
	tmp, err := os.CreateTemp(dir, ".usage-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, l.statePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func loadUsageState(path string) (persistedUsageState, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return persistedUsageState{}, false, nil
		}
		return persistedUsageState{}, false, fmt.Errorf("讀取持久化狀態檔失敗：%w", err)
	}
	if info.IsDir() {
		return persistedUsageState{}, false, errors.New("持久化狀態路徑不可為目錄")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return persistedUsageState{}, false, fmt.Errorf("讀取持久化狀態檔失敗：%w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return persistedUsageState{}, false, errors.New("持久化狀態檔為空或已毀損，拒絕靜默歸零")
	}
	var st persistedUsageState
	if err := jsonx.DecodeBytes(data, &st); err != nil {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔格式毀損：%w", err)
	}
	if st.Version != usageStateVersion {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔版本不支援：%d", st.Version)
	}
	if _, err := time.Parse("2006-01-02", st.Day); err != nil || len(st.Day) != 10 {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔日期格式不合法：%q", st.Day)
	}
	if st.GlobalDailyUsed < 0 || st.CampaignCalls < 0 || st.CampaignSpentUSD < 0 || math.IsNaN(st.CampaignSpentUSD) || math.IsInf(st.CampaignSpentUSD, 0) {
		return persistedUsageState{}, false, errors.New("持久化狀態檔計數不合法（出現負值或非有限數）")
	}
	return st, true, nil
}

func roundUSD(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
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
