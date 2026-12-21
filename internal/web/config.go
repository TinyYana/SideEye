// Package web 實作 SideEye 公開互動 Web 體驗殼的 HTTP 伺服器、免金鑰劇本回放與受控零工具沙盒代理。
// 本套件只能單向引用核心套件，cmd/sideeye 絕不可反向引用本套件。
package web

import (
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
)

const (
	DefaultAddr                 = "127.0.0.1:8080"
	DefaultIPDailyLimit         = 20
	DefaultGlobalDailyLimit     = 150
	DefaultCampaignBudgetUSD    = 8.0
	DefaultReplayPerMinLimit    = 30
	DefaultReplayMaxConcurrency = 8
	DefaultSessionMaxTurns      = 6
	DefaultLLMTimeout           = 15 * time.Second
	MinWriteTimeout             = 75 * time.Second
	DefaultMaxInputRunes        = 800
	DefaultAgentMaxTokens       = 512
	DefaultMaxRequestBytes      = 32 << 10
	DefaultSessionTTL           = 30 * time.Minute
	DefaultMaxActiveSessions    = 256
	DefaultMaxTrackedIPs        = 10000
	DefaultMaxVisitors          = 2048
)

// Config 控制公開體驗殼的安全上限、模型設定與代理信任邊界。
// TrustProxy 僅限服務部署於受信任反向代理（例如 Cloudflare、Nginx、Fly.io、Cloud Run）之後才可啟用；
// 直接對外暴露時必須保持 false，否則客戶端可偽造代理標頭。
// TrustCFHeader 僅限前端經過 Cloudflare 且由受信任代理轉送時啟用，單純 Nginx 反代請維持 false。
type Config struct {
	FrameAncestors        []string
	OmpQueueWait          time.Duration
	Addr                  string
	LLM                   provider.Provider
	IPDailyLimit          int
	GlobalDailyLimit      int
	CampaignBudgetUSD     float64
	DisableCampaignBudget bool
	CampaignMaxCalls      int
	UsageStatePath        string
	ReplayPerMinLimit     int
	ReplayMaxConcurrency  int
	SessionMaxTurns       int
	LLMTimeout            time.Duration
	MaxInputRunes         int
	AgentMaxTokens        int
	MaxRequestBytes       int64
	SessionTTL            time.Duration
	MaxActiveSessions     int
	MaxVisitors           int
	// 即時對話的真實 omp 子程序設定。OmpBin 或 Upstream 缺任一項，自由對話一律降級到免金鑰回放。
	RequireBwrap         bool
	BwrapBin             string
	OmpBin               string        // SIDEEYE_WEB_OMP_BIN：omp 可執行檔絕對路徑
	OmpWorkDir           string        // SIDEEYE_WEB_WORK_DIR：session 工作根目錄；空值退回 OS 暫存目錄下的專用資料夾
	OmpGoBin             string        // SIDEEYE_WEB_GO_BIN：run_tests 使用的 go；空值時從 PATH 尋找
	OmpMaxConcurrent     int           // 同時執行的 omp 子程序上限（每個約數百 MB），預設 2
	OmpTurnTimeout       time.Duration // 單輪 omp 時限，預設 90s
	OmpTurnMaxCostUSD    float64       // 單輪 omp 自身花費上限（--max-cost），預設 0.20
	Upstream             *OmpUpstream  // 真實模型服務；金鑰只在本機代理內注入，絕不給 omp
	ompNoPrewarm         bool          // 僅測試：不預熱 GOCACHE
	noTestRunner         bool          // 僅測試：不套用替身執行器，驗證沒有 omp 時的降級
	ompExtraEnv          []string      // 僅測試：替身 omp 行程的額外環境
	testRunner           turnRunner    // 僅測試：以替身取代真實 omp 執行器
	MediaDir             string        // SIDEEYE_WEB_MEDIA_DIR：桌面插件實機影片與截圖目錄（選填，空值不提供媒體）
	ReleasesDir          string        // SIDEEYE_WEB_RELEASES_DIR：scripts/package-release.sh 產物目錄（選填，空值不提供下載）
	CharacterFS          fs.FS         // 以角色包目錄為根；nil 時用內嵌的預設角色
	TrustProxy           bool
	TrustCFHeader        bool
	TrustedProxyPrefixes []netip.Prefix
	AllowedOrigins       []string
	Assets               fs.FS
	LogWriter            io.Writer
	Now                  func() time.Time
}

// ConfigFromEnv 從環境變數載入保守預設配置。未提供模型金鑰時只啟用免金鑰劇本回放，
// 自由對話會優雅降級而不報錯。金鑰內容絕不出現在日誌或錯誤訊息中。
// 注意：僅限運行在受信任反向代理之後才啟用 SIDEEYE_WEB_TRUST_PROXY=true。
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := Config{
		Addr:                 resolveAddr(getenv),
		IPDailyLimit:         DefaultIPDailyLimit,
		GlobalDailyLimit:     DefaultGlobalDailyLimit,
		CampaignBudgetUSD:    DefaultCampaignBudgetUSD,
		ReplayPerMinLimit:    DefaultReplayPerMinLimit,
		ReplayMaxConcurrency: DefaultReplayMaxConcurrency,
		SessionMaxTurns:      DefaultSessionMaxTurns,
		LLMTimeout:           DefaultLLMTimeout,
		MaxInputRunes:        DefaultMaxInputRunes,
		AgentMaxTokens:       DefaultAgentMaxTokens,
		MaxRequestBytes:      DefaultMaxRequestBytes,
		SessionTTL:           DefaultSessionTTL,
		MaxActiveSessions:    DefaultMaxActiveSessions,
		MaxVisitors:          DefaultMaxVisitors,
		Now:                  time.Now,
	}

	var err error
	cfg.FrameAncestors = strings.FieldsFunc(getenv("SIDEEYE_WEB_FRAME_ANCESTORS"), func(r rune) bool { return r == ',' || r == ' ' })
	cfg.OmpQueueWait = 8 * time.Second
	if raw := strings.TrimSpace(getenv("SIDEEYE_WEB_OMP_QUEUE_WAIT")); raw != "" {
		cfg.OmpQueueWait, err = time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("SIDEEYE_WEB_OMP_QUEUE_WAIT 需為 0s 到 30s 的時間")
		}
	}
	if err := cfg.validateAdmission(); err != nil {
		return Config{}, err
	}
	if cfg.IPDailyLimit, err = envPositiveInt(getenv, "SIDEEYE_WEB_IP_DAILY_LIMIT", DefaultIPDailyLimit); err != nil {
		return Config{}, err
	}
	if cfg.GlobalDailyLimit, err = envPositiveInt(getenv, "SIDEEYE_WEB_GLOBAL_DAILY_LIMIT", DefaultGlobalDailyLimit); err != nil {
		return Config{}, err
	}
	if cfg.CampaignBudgetUSD, cfg.DisableCampaignBudget, err = envCampaignBudget(getenv, "SIDEEYE_WEB_CAMPAIGN_BUDGET_USD", DefaultCampaignBudgetUSD); err != nil {
		return Config{}, err
	}
	if cfg.CampaignMaxCalls, err = envNonNegativeInt(getenv, "SIDEEYE_WEB_CAMPAIGN_MAX_CALLS", 0); err != nil {
		return Config{}, err
	}
	cfg.UsageStatePath = strings.TrimSpace(getenv("SIDEEYE_WEB_USAGE_STATE_PATH"))
	if cfg.RequireBwrap, err = envBool(getenv, "SIDEEYE_WEB_REQUIRE_BWRAP", false); err != nil {
		return Config{}, err
	}
	cfg.BwrapBin = strings.TrimSpace(getenv("SIDEEYE_WEB_BWRAP_BIN"))
	cfg.OmpBin = strings.TrimSpace(getenv("SIDEEYE_WEB_OMP_BIN"))
	cfg.OmpWorkDir = strings.TrimSpace(getenv("SIDEEYE_WEB_WORK_DIR"))
	cfg.OmpGoBin = strings.TrimSpace(getenv("SIDEEYE_WEB_GO_BIN"))
	cfg.MediaDir = strings.TrimSpace(getenv("SIDEEYE_WEB_MEDIA_DIR"))
	cfg.ReleasesDir = strings.TrimSpace(getenv("SIDEEYE_WEB_RELEASES_DIR"))
	if cfg.OmpMaxConcurrent, err = envPositiveInt(getenv, "SIDEEYE_WEB_OMP_MAX_CONCURRENT", DefaultOmpMaxConcurrent); err != nil {
		return Config{}, err
	}
	if cfg.OmpTurnTimeout, err = envPositiveDuration(getenv, "SIDEEYE_WEB_OMP_TURN_TIMEOUT", DefaultOmpTurnTimeout); err != nil {
		return Config{}, err
	}
	if raw := strings.TrimSpace(getenv("SIDEEYE_WEB_OMP_TURN_MAX_COST_USD")); raw != "" {
		v, perr := strconv.ParseFloat(raw, 64)
		if perr != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 5 {
			return Config{}, fmt.Errorf("SIDEEYE_WEB_OMP_TURN_MAX_COST_USD 需為 0 到 5 之間的正數")
		}
		cfg.OmpTurnMaxCostUSD = v
	} else {
		cfg.OmpTurnMaxCostUSD = DefaultOmpTurnMaxCost
	}
	if cfg.ReplayPerMinLimit, err = envPositiveInt(getenv, "SIDEEYE_WEB_REPLAY_PER_MIN", DefaultReplayPerMinLimit); err != nil {
		return Config{}, err
	}
	if cfg.ReplayMaxConcurrency, err = envPositiveInt(getenv, "SIDEEYE_WEB_REPLAY_MAX_CONCURRENCY", DefaultReplayMaxConcurrency); err != nil {
		return Config{}, err
	}
	if cfg.SessionMaxTurns, err = envPositiveInt(getenv, "SIDEEYE_WEB_SESSION_MAX_TURNS", DefaultSessionMaxTurns); err != nil {
		return Config{}, err
	}
	if cfg.MaxInputRunes, err = envPositiveInt(getenv, "SIDEEYE_WEB_MAX_INPUT_RUNES", DefaultMaxInputRunes); err != nil {
		return Config{}, err
	}
	if cfg.AgentMaxTokens, err = envPositiveInt(getenv, "SIDEEYE_WEB_AGENT_MAX_TOKENS", DefaultAgentMaxTokens); err != nil {
		return Config{}, err
	}
	if cfg.LLMTimeout, err = envPositiveDuration(getenv, "SIDEEYE_WEB_LLM_TIMEOUT", DefaultLLMTimeout); err != nil {
		return Config{}, err
	}
	if cfg.TrustProxy, err = envBool(getenv, "SIDEEYE_WEB_TRUST_PROXY", false); err != nil {
		return Config{}, err
	}
	if cfg.TrustCFHeader, err = envBool(getenv, "SIDEEYE_WEB_TRUST_CF_HEADER", false); err != nil {
		return Config{}, err
	}
	if raw := strings.TrimSpace(getenv("SIDEEYE_WEB_TRUSTED_PROXIES")); raw != "" {
		prefixes, err := parseProxyPrefixes(raw)
		if err != nil {
			return Config{}, fmt.Errorf("SIDEEYE_WEB_TRUSTED_PROXIES 不合法：%w", err)
		}
		cfg.TrustedProxyPrefixes = prefixes
	}
	if raw := strings.TrimSpace(getenv("SIDEEYE_WEB_ALLOWED_ORIGINS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if origin := strings.TrimSpace(part); origin != "" {
				cfg.AllowedOrigins = append(cfg.AllowedOrigins, origin)
			}
		}
	}

	// 不讀使用者家目錄。systemd credential 僅在環境未提供金鑰時使用。
	key := strings.TrimSpace(getenv("LLM_API_KEY"))
	if dir := getenv("CREDENTIALS_DIRECTORY"); key == "" && dir != "" {
		data, readErr := os.ReadFile(filepath.Join(dir, "llm_api_key"))
		if readErr != nil && !os.IsNotExist(readErr) {
			return Config{}, fmt.Errorf("無法讀取 llm_api_key 憑證")
		}
		key = strings.TrimSpace(string(data))
	}
	if key != "" {
		baseURL := strings.TrimSpace(getenv(provider.BaseURLEnv))
		if baseURL == "" {
			baseURL = provider.DefaultBaseURL
		}
		model := strings.TrimSpace(getenv(provider.ModelEnv))
		if model == "" {
			model = provider.DefaultModel
		}
		client, err := provider.NewOpenAI(provider.OpenAIConfig{
			BaseURL: baseURL,
			Model:   model,
			APIKey:  key,
		})
		if err != nil {
			return Config{}, fmt.Errorf("建立模型用戶端失敗：%w", err)
		}
		cfg.LLM = client
		cfg.Upstream = NewOmpUpstream(baseURL, model, key)
	}
	return cfg, nil
}

var frameOrigin = regexp.MustCompile(`^https://(\*\.)?([a-zA-Z0-9.-]+)(?::([0-9]{1,5}))?$`)

func validFrameOrigin(origin string) bool {
	parts := frameOrigin.FindStringSubmatch(origin)
	if parts == nil {
		return false
	}
	wildcard, host, port := parts[1] != "", parts[2], parts[3]
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return !wildcard
	}
	if len(host) > 253 || (wildcard && !strings.Contains(host, ".")) {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

func (c Config) validateAdmission() error {
	for _, origin := range c.FrameAncestors {
		if !validFrameOrigin(origin) {
			return fmt.Errorf("SIDEEYE_WEB_FRAME_ANCESTORS 僅接受 HTTPS 來源，例如 https://app.gather.town")
		}
	}
	if c.OmpQueueWait < 0 || c.OmpQueueWait > 30*time.Second {
		return fmt.Errorf("SIDEEYE_WEB_OMP_QUEUE_WAIT 需為 0s 到 30s 的時間")
	}
	return nil
}

func (c *Config) normalize() error {
	if err := c.validateAdmission(); err != nil {
		return err
	}
	if err := c.resolveBwrap(); err != nil {
		return err
	}
	if c.CampaignBudgetUSD < 0 || math.IsNaN(c.CampaignBudgetUSD) || math.IsInf(c.CampaignBudgetUSD, 0) {
		return fmt.Errorf("SIDEEYE_WEB_CAMPAIGN_BUDGET_USD 需為非負有限數字")
	}
	if c.CampaignMaxCalls < 0 {
		return fmt.Errorf("SIDEEYE_WEB_CAMPAIGN_MAX_CALLS 需為非負整數")
	}
	if strings.TrimSpace(c.Addr) == "" {
		c.Addr = DefaultAddr
	}
	if c.IPDailyLimit <= 0 {
		c.IPDailyLimit = DefaultIPDailyLimit
	}
	if c.GlobalDailyLimit <= 0 {
		c.GlobalDailyLimit = DefaultGlobalDailyLimit
	}
	if !c.DisableCampaignBudget && c.CampaignBudgetUSD == 0 {
		c.CampaignBudgetUSD = DefaultCampaignBudgetUSD
	}
	c.UsageStatePath = strings.TrimSpace(c.UsageStatePath)
	if c.MediaDir = strings.TrimSpace(c.MediaDir); c.MediaDir != "" {
		if !filepath.IsAbs(c.MediaDir) {
			return fmt.Errorf("SIDEEYE_WEB_MEDIA_DIR 必須是絕對路徑")
		}
		c.MediaDir = filepath.Clean(c.MediaDir)
	}
	if c.ReleasesDir = strings.TrimSpace(c.ReleasesDir); c.ReleasesDir != "" {
		if !filepath.IsAbs(c.ReleasesDir) {
			return fmt.Errorf("SIDEEYE_WEB_RELEASES_DIR 必須是絕對路徑")
		}
		c.ReleasesDir = filepath.Clean(c.ReleasesDir)
	}
	if c.ReplayPerMinLimit <= 0 {
		c.ReplayPerMinLimit = DefaultReplayPerMinLimit
	}
	if c.ReplayMaxConcurrency <= 0 {
		c.ReplayMaxConcurrency = DefaultReplayMaxConcurrency
	}
	if c.SessionMaxTurns <= 0 {
		c.SessionMaxTurns = DefaultSessionMaxTurns
	}
	if c.LLMTimeout <= 0 {
		c.LLMTimeout = DefaultLLMTimeout
	}
	if c.MaxInputRunes <= 0 {
		c.MaxInputRunes = DefaultMaxInputRunes
	}
	if c.AgentMaxTokens <= 0 {
		c.AgentMaxTokens = DefaultAgentMaxTokens
	}
	if c.MaxRequestBytes <= 0 {
		c.MaxRequestBytes = DefaultMaxRequestBytes
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = DefaultSessionTTL
	}
	if c.MaxVisitors <= 0 {
		c.MaxVisitors = DefaultMaxVisitors
	}
	if c.MaxActiveSessions <= 0 {
		c.MaxActiveSessions = DefaultMaxActiveSessions
	}
	if len(c.TrustedProxyPrefixes) == 0 {
		c.TrustedProxyPrefixes = defaultTrustedProxyPrefixes()
	}
	if c.LogWriter == nil {
		c.LogWriter = io.Discard
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return nil
}

func resolveAddr(getenv func(string) string) string {
	if addr := strings.TrimSpace(getenv("SIDEEYE_WEB_ADDR")); addr != "" {
		return addr
	}
	if port := strings.TrimSpace(getenv("PORT")); port != "" {
		return ":" + port
	}
	return DefaultAddr
}

func envPositiveInt(getenv func(string) string, name string, fallback int) (int, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s 需為正整數", name)
	}
	return v, nil
}

func envNonNegativeInt(getenv func(string) string, name string, fallback int) (int, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s 需為非負整數（0 表示停用）", name)
	}
	return v, nil
}

func envCampaignBudget(getenv func(string) string, name string, fallback float64) (float64, bool, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, false, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false, fmt.Errorf("%s 需為非負有限數字（0 表示停用）", name)
	}
	if v == 0 {
		return 0, true, nil
	}
	return v, false, nil
}

func envPositiveDuration(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s 需為正時間間隔（例如 15s）", name)
	}
	return d, nil
}

func envBool(getenv func(string) string, name string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s 需為 true 或 false", name)
	}
	return v, nil
}

func parseProxyPrefixes(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("無效 CIDR %q", s)
			}
			out = append(out, p)
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("無效 IP %q", s)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}
