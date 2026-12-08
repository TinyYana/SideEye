package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	"syscall"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/lockfile"
)

const (
	usageStateVersion = 1
	hmacKeyBytes      = 32
)

var errPersistFailClosed = errors.New("配額持久化狀態寫入失敗，已進入保護停用狀態")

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
	QuotaPersistFailed          QuotaDenial = "internal_unavailable"
)

type persistedUsageState struct {
	Version          int            `json:"version"`
	Day              string         `json:"day"`
	GlobalDailyUsed  int            `json:"global_daily_used"`
	IPDailyUsed      map[string]int `json:"ip_daily_used"`
	CampaignCalls    int            `json:"campaign_calls"`
	CampaignSpentUSD float64        `json:"campaign_spent_usd"`
	UpdatedAt        string         `json:"updated_at"`
}

type rawPersistedUsageState struct {
	Version          *int            `json:"version"`
	Day              *string         `json:"day"`
	GlobalDailyUsed  *int            `json:"global_daily_used"`
	IPDailyUsed      *map[string]int `json:"ip_daily_used"`
	CampaignCalls    *int            `json:"campaign_calls"`
	CampaignSpentUSD *float64        `json:"campaign_spent_usd"`
	UpdatedAt        *string         `json:"updated_at"`
}

// DailyLimiterOptions 設定每日限流器與可選的跨重啟活動總預算持久化。
type DailyLimiterOptions struct {
	IPDailyLimit          int
	GlobalDailyLimit      int
	CampaignBudgetUSD     float64
	DisableCampaignBudget bool
	CampaignMaxCalls      int
	StatePath             string
	IPHMACKey             []byte
	Now                   func() time.Time
	LogWriter             io.Writer
}

// DailyLimiter 依 UTC 日曆日執行全站與單 IP 的保守硬上限，並支援跨重啟原子持久化活動總預算、
// 累積總呼叫上限與 HMAC 雜湊之匿名 IP 分桶；IPv6 全域位址自動聚合為 /64 首碼，絕不寫入明文 IP。
type DailyLimiter struct {
	ipLimit           int
	globalLimit       int
	maxIPs            int
	campaignBudgetUSD float64
	budgetEnabled     bool
	campaignMaxCalls  int
	statePath         string
	hmacKey           []byte
	now               func() time.Time
	logWriter         io.Writer

	mu               sync.Mutex
	stateLock        *lockfile.Lock
	day              string
	globalUsed       int
	ipUsed           map[string]int
	campaignCalls    int
	campaignSpentUSD float64
	persistBroken    bool
}

func randomHMACKey() []byte {
	k := make([]byte, hmacKeyBytes)
	if _, err := rand.Read(k); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return k
}

// NewDailyLimiter 建立純記憶體每日限流器。
func NewDailyLimiter(ipLimit, globalLimit int) *DailyLimiter {
	return &DailyLimiter{
		ipLimit:     ipLimit,
		globalLimit: globalLimit,
		maxIPs:      DefaultMaxTrackedIPs,
		hmacKey:     randomHMACKey(),
		now:         time.Now,
		logWriter:   io.Discard,
		ipUsed:      make(map[string]int),
	}
}

// NewPersistentDailyLimiter 建立支援活動總預算、累積呼叫上限、跨程序獨占鎖與原子快照持久化的限流器。
// 若無法取得狀態檔獨占鎖，或狀態檔存在但缺欄、損毀或不可讀，回傳明確錯誤而絕不靜默歸零。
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

	var hmacKey []byte
	if len(opts.IPHMACKey) > 0 {
		hmacKey = append([]byte(nil), opts.IPHMACKey...)
	}

	l := &DailyLimiter{
		ipLimit:           ipLimit,
		globalLimit:       globalLimit,
		maxIPs:            DefaultMaxTrackedIPs,
		campaignBudgetUSD: budgetUSD,
		budgetEnabled:     budgetEnabled,
		campaignMaxCalls:  opts.CampaignMaxCalls,
		statePath:         statePath,
		hmacKey:           hmacKey,
		now:               nowFn,
		logWriter:         logW,
		ipUsed:            make(map[string]int),
	}

	today := nowFn().UTC().Format("2006-01-02")
	if statePath == "" {
		if len(l.hmacKey) == 0 {
			l.hmacKey = randomHMACKey()
		}
		l.day = today
		return l, nil
	}

	if info, err := os.Stat(statePath); err == nil && info.IsDir() {
		return nil, errors.New("持久化狀態路徑不可為目錄")
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o750); err != nil {
		return nil, fmt.Errorf("建立持久化狀態目錄失敗：%w", err)
	}
	lock, err := lockfile.Acquire(statePath + ".lock")
	if err != nil {
		return nil, fmt.Errorf("無法取得持久化狀態獨占鎖：%w", err)
	}
	l.stateLock = lock
	releaseOnErr := true
	defer func() {
		if releaseOnErr {
			_ = l.Close()
		}
	}()

	st, exists, err := loadUsageState(statePath)
	if err != nil {
		return nil, err
	}
	if len(l.hmacKey) == 0 {
		key, err := loadOrCreateHMACKey(statePath+".key", exists && len(st.IPDailyUsed) > 0)
		if err != nil {
			return nil, err
		}
		l.hmacKey = key
	}

	if exists {
		l.day = st.Day
		l.globalUsed = st.GlobalDailyUsed
		for k, v := range st.IPDailyUsed {
			l.ipUsed[k] = v
		}
		l.campaignCalls = st.CampaignCalls
		l.campaignSpentUSD = st.CampaignSpentUSD
		l.rolloverLocked(nowFn())
	} else {
		l.day = today
	}
	if err := l.persistLocked(); err != nil {
		return nil, fmt.Errorf("持久化狀態檔寫入失敗：%w", err)
	}
	releaseOnErr = false
	return l, nil
}

// Close 釋放狀態檔持有的跨程序獨占鎖。可重複呼叫。
func (l *DailyLimiter) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	lock := l.stateLock
	l.stateLock = nil
	l.mu.Unlock()
	if lock != nil {
		return lock.Close()
	}
	return nil
}

// IsPersistBroken 回報持久化寫入是否曾失敗並進入 fail-closed 停用狀態。
func (l *DailyLimiter) IsPersistBroken() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.persistBroken
}

// AllowAndConsume 檢查並在允許時立即扣減 1 次全站與單 IP 額度（不含進行中預留，供單純限流與單元測試使用）。
func (l *DailyLimiter) AllowAndConsume(ip string, now time.Time) (QuotaSnapshot, QuotaDenial) {
	snap, denial, err := l.allowAndConsume(ip, now, 0)
	if err != nil {
		return snap, QuotaPersistFailed
	}
	return snap, denial
}

// AllowAndConsumeTurn 在發送上游請求前檢查全部護欄，並以單輪全階段成本上界 reserveUSD 進行原子預留與持久化。
// 回傳的 settle 函式供回合結束時依實際花費結算，或於異常／未取得 usage 時保留可能已計費之預扣。
func (l *DailyLimiter) AllowAndConsumeTurn(ip string, now time.Time, reserveUSD float64) (QuotaSnapshot, QuotaDenial, func(actualUSD float64, callsAttempted int, unmeteredErr bool), error) {
	if reserveUSD < 0 || math.IsNaN(reserveUSD) || math.IsInf(reserveUSD, 0) {
		reserveUSD = 0
	}
	reserveUSD = roundUSD(reserveUSD)
	snap, denial, err := l.allowAndConsume(ip, now, reserveUSD)
	if err != nil || denial != QuotaAllowed {
		return snap, denial, func(float64, int, bool) {}, err
	}
	var once sync.Once
	settle := func(actualUSD float64, callsAttempted int, unmeteredErr bool) {
		once.Do(func() {
			l.settleTurn(reserveUSD, actualUSD, callsAttempted, unmeteredErr)
		})
	}
	return snap, QuotaAllowed, settle, nil
}

func (l *DailyLimiter) allowAndConsume(ip string, now time.Time, reserveUSD float64) (QuotaSnapshot, QuotaDenial, error) {
	key := l.ipBucketKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.persistBroken {
		return l.snapshotLocked(key), QuotaPersistFailed, errPersistFailClosed
	}
	l.rolloverLocked(now)

	if l.budgetEnabled && l.budgetWouldExceedLocked(reserveUSD) {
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

	prevDay := l.day
	prevGlobal := l.globalUsed
	prevCalls := l.campaignCalls
	prevSpent := l.campaignSpentUSD

	l.globalUsed++
	l.ipUsed[key] = used + 1
	l.campaignCalls++
	if reserveUSD > 0 {
		l.campaignSpentUSD = roundUSD(l.campaignSpentUSD + reserveUSD)
	}
	if err := l.persistLocked(); err != nil {
		// 預留持久化失敗：回復本次未送出請求的增量並進入 fail-closed 狀態。
		l.day = prevDay
		l.globalUsed = prevGlobal
		if used == 0 {
			delete(l.ipUsed, key)
		} else {
			l.ipUsed[key] = used
		}
		l.campaignCalls = prevCalls
		l.campaignSpentUSD = prevSpent
		l.persistBroken = true
		l.logPersistWarnLocked(err)
		return l.snapshotLocked(key), QuotaPersistFailed, err
	}
	return l.snapshotLocked(key), QuotaAllowed, nil
}

func (l *DailyLimiter) settleTurn(reserveUSD, actualUSD float64, callsAttempted int, unmeteredErr bool) {
	if actualUSD < 0 || math.IsNaN(actualUSD) || math.IsInf(actualUSD, 0) {
		actualUSD = 0
	}
	actualUSD = roundUSD(actualUSD)

	var finalCharge float64
	switch {
	case callsAttempted == 0 && !unmeteredErr:
		finalCharge = 0
	case unmeteredErr:
		// 只要有任一呼叫在未取得 usage 的情況下失敗（如 503／逾時／空回無 usage），保留可能已計費的預扣。
		finalCharge = max(reserveUSD, actualUSD)
	default:
		finalCharge = actualUSD
	}

	l.mu.Lock()
	prevSpent := l.campaignSpentUSD
	targetSpent := roundUSD(max(0.0, prevSpent+(finalCharge-reserveUSD)))
	l.campaignSpentUSD = targetSpent
	err := l.persistLocked()
	if err != nil {
		// 結算寫碟失敗時：絕不向下扣回既有預留（保留 max），並立即進入 fail-closed 停止後續計費呼叫。
		l.campaignSpentUSD = max(prevSpent, targetSpent)
		l.persistBroken = true
		l.logPersistWarnLocked(err)
	}
	l.mu.Unlock()
}

// CampaignDenial 唯讀檢查保護狀態、活動期間總預算與累積呼叫是否已耗盡或可執行下一輪。
func (l *DailyLimiter) CampaignDenial(now time.Time, nextTurnReserveUSD float64) QuotaDenial {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.persistBroken {
		return QuotaPersistFailed
	}
	l.rolloverLocked(now)
	if l.budgetEnabled && l.budgetWouldExceedLocked(nextTurnReserveUSD) {
		return QuotaCampaignBudgetExceeded
	}
	if l.campaignMaxCalls > 0 && l.campaignCalls >= l.campaignMaxCalls {
		return QuotaCampaignCallsExceeded
	}
	return QuotaAllowed
}

// RecordSpend 累積記錄單次直接模型呼叫的花費（USD）並原子持久化。
func (l *DailyLimiter) RecordSpend(usd float64) {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return
	}
	l.mu.Lock()
	l.campaignSpentUSD = roundUSD(l.campaignSpentUSD + usd)
	err := l.persistLocked()
	if err != nil {
		l.persistBroken = true
		l.logPersistWarnLocked(err)
	}
	l.mu.Unlock()
}

// Snapshot 回傳指定 IP 的當日與活動期間配額狀態，不扣減額度。
func (l *DailyLimiter) Snapshot(ip string, now time.Time) QuotaSnapshot {
	key := l.ipBucketKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rolloverLocked(now) {
		if err := l.persistLocked(); err != nil {
			l.persistBroken = true
			l.logPersistWarnLocked(err)
		}
	}
	return l.snapshotLocked(key)
}

func (l *DailyLimiter) ipBucketKey(rawIP string) string {
	norm := RateLimitKey(rawIP)
	mac := hmac.New(sha256.New, l.hmacKey)
	_, _ = mac.Write([]byte(norm))
	return hex.EncodeToString(mac.Sum(nil))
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

func (l *DailyLimiter) budgetWouldExceedLocked(reserveUSD float64) bool {
	if !l.budgetEnabled {
		return false
	}
	if l.campaignSpentUSD >= l.campaignBudgetUSD {
		return true
	}
	if reserveUSD > 0 && l.campaignSpentUSD+reserveUSD > l.campaignBudgetUSD+1e-9 {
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
	ipCopy := make(map[string]int, len(l.ipUsed))
	for k, v := range l.ipUsed {
		if v > 0 {
			ipCopy[k] = v
		}
	}
	st := persistedUsageState{
		Version:          usageStateVersion,
		Day:              l.day,
		GlobalDailyUsed:  l.globalUsed,
		IPDailyUsed:      ipCopy,
		CampaignCalls:    l.campaignCalls,
		CampaignSpentUSD: roundUSD(l.campaignSpentUSD),
		UpdatedAt:        nowFn().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(l.statePath, ".usage-*.tmp", data, 0o600)
}

func (l *DailyLimiter) logPersistWarnLocked(err error) {
	if l.logWriter == nil {
		return
	}
	_, _ = fmt.Fprintf(l.logWriter, "{\"level\":\"warn\",\"msg\":\"usage_persist_failed\",\"error_code\":%q,\"fail_closed\":true}\n", classifyPersistError(err))
}

func classifyPersistError(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "permission_denied"
	case errors.Is(err, syscall.EROFS):
		return "read_only_fs"
	case errors.Is(err, syscall.ENOSPC):
		return "no_space"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	default:
		return "io_error"
	}
}

func atomicWriteFile(targetPath, tmpPattern string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, tmpPattern)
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
	if err := tmp.Chmod(mode); err != nil {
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
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func loadOrCreateHMACKey(keyPath string, requireExisting bool) ([]byte, error) {
	info, err := os.Stat(keyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if requireExisting {
				return nil, errors.New("持久化狀態含既有 IP 分桶但缺少 HMAC 金鑰檔，拒絕靜默歸零")
			}
			key := randomHMACKey()
			encoded := []byte(hex.EncodeToString(key) + "\n")
			if err := atomicWriteFile(keyPath, ".usage-key-*.tmp", encoded, 0o600); err != nil {
				return nil, fmt.Errorf("建立 IP HMAC 金鑰檔失敗：%w", err)
			}
			return key, nil
		}
		return nil, fmt.Errorf("讀取 IP HMAC 金鑰檔失敗：%w", err)
	}
	if info.IsDir() {
		return nil, errors.New("IP HMAC 金鑰路徑不可為目錄")
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("讀取 IP HMAC 金鑰檔失敗：%w", err)
	}
	return parseHMACKeyBytes(data)
}

func parseHMACKeyBytes(data []byte) ([]byte, error) {
	rawHex := strings.TrimSpace(string(data))
	key, err := hex.DecodeString(rawHex)
	if err != nil || len(key) != hmacKeyBytes {
		return nil, errors.New("IP HMAC 金鑰檔格式毀損或長度不符")
	}
	return key, nil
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
	var raw rawPersistedUsageState
	if err := jsonx.DecodeBytes(data, &raw); err != nil {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔格式毀損：%w", err)
	}
	if raw.Version == nil || raw.Day == nil || raw.GlobalDailyUsed == nil || raw.IPDailyUsed == nil || *raw.IPDailyUsed == nil || raw.CampaignCalls == nil || raw.CampaignSpentUSD == nil || raw.UpdatedAt == nil {
		return persistedUsageState{}, false, errors.New("持久化狀態檔缺少必填欄位或含 null 值，拒絕靜默歸零")
	}
	if *raw.Version != usageStateVersion {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔版本不支援：%d", *raw.Version)
	}
	if _, err := time.Parse("2006-01-02", *raw.Day); err != nil || len(*raw.Day) != 10 {
		return persistedUsageState{}, false, fmt.Errorf("持久化狀態檔日期格式不合法：%q", *raw.Day)
	}
	if _, err := time.Parse(time.RFC3339, *raw.UpdatedAt); err != nil {
		return persistedUsageState{}, false, errors.New("持久化狀態檔更新時間格式不合法")
	}
	spent := *raw.CampaignSpentUSD
	if *raw.GlobalDailyUsed < 0 || *raw.CampaignCalls < 0 || spent < 0 || math.IsNaN(spent) || math.IsInf(spent, 0) {
		return persistedUsageState{}, false, errors.New("持久化狀態檔計數不合法（出現負值或非有限數）")
	}
	if *raw.CampaignCalls < *raw.GlobalDailyUsed {
		return persistedUsageState{}, false, errors.New("持久化狀態檔計數不一致（campaign_calls 小於 global_daily_used）")
	}
	ipSum := 0
	for k, v := range *raw.IPDailyUsed {
		if !isValidHMACBucketKey(k) || v <= 0 {
			return persistedUsageState{}, false, errors.New("持久化狀態檔 IP 分桶鍵或計數不合法")
		}
		ipSum += v
	}
	if ipSum > *raw.GlobalDailyUsed {
		return persistedUsageState{}, false, errors.New("持久化狀態檔計數不一致（ip_daily_used 總和大於 global_daily_used）")
	}
	return persistedUsageState{
		Version:          *raw.Version,
		Day:              *raw.Day,
		GlobalDailyUsed:  *raw.GlobalDailyUsed,
		IPDailyUsed:      *raw.IPDailyUsed,
		CampaignCalls:    *raw.CampaignCalls,
		CampaignSpentUSD: spent,
		UpdatedAt:        *raw.UpdatedAt,
	}, true, nil
}

func isValidHMACBucketKey(k string) bool {
	if len(k) != hmacKeyBytes*2 {
		return false
	}
	_, err := hex.DecodeString(k)
	return err == nil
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
