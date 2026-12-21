package web

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// CheckEnv 驗證環境變數設定、持久化狀態目錄可寫性與生產安全警告，
// 並僅輸出脫敏摘要（絕不印出金鑰、金鑰前綴或敏感環境變數內容）。
func CheckEnv(getenv func(string) string, out io.Writer) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if out == nil {
		out = io.Discard
	}

	cfg, err := ConfigFromEnv(getenv)
	if err != nil {
		return err
	}
	if err := cfg.normalize(); err != nil {
		return err
	}

	if err := cfg.checkBwrap(); err != nil {
		return err
	}
	var warnings []string

	apiKeyState := "unset (replay-only mode)"
	mode := "replay-only"
	if cfg.LLM != nil {
		apiKeyState = "configured"
	}
	ompBinState, workDirState, ompErr := CheckOmpEnv(cfg)
	if cfg.LLM != nil {
		mode = "replay_fallback"
		if ompErr == nil && cfg.OmpBin != "" {
			mode = "live_omp"
		}
	}
	if cfg.LLM != nil && ompErr != nil {
		warnings = append(warnings, "omp 即時對話不可用，會以免金鑰回放降級："+ompErr.Error())
	}

	usageState := "memory-only"
	if cfg.UsageStatePath != "" {
		stPath := filepath.Clean(cfg.UsageStatePath)
		st, exists, err := loadUsageState(stPath)
		if err != nil {
			return err
		}
		keyPath := stPath + ".key"
		if keyData, keyErr := os.ReadFile(keyPath); keyErr == nil {
			if _, err := parseHMACKeyBytes(keyData); err != nil {
				return err
			}
		} else if !errors.Is(keyErr, os.ErrNotExist) {
			return fmt.Errorf("讀取 IP HMAC 金鑰檔失敗：%w", keyErr)
		} else if exists && len(st.IPDailyUsed) > 0 {
			return errors.New("持久化狀態含既有 IP 分桶但缺少 HMAC 金鑰檔，拒絕靜默歸零")
		}
		dir := filepath.Dir(stPath)
		info, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("SIDEEYE_WEB_USAGE_STATE_PATH 目錄不可存取：%w", err)
		}
		if !info.IsDir() {
			return errors.New("SIDEEYE_WEB_USAGE_STATE_PATH 上層路徑不是目錄")
		}
		probe, err := os.CreateTemp(dir, ".check-env-*.tmp")
		if err != nil {
			return fmt.Errorf("SIDEEYE_WEB_USAGE_STATE_PATH 目錄不可寫入：%w", err)
		}
		probeName := probe.Name()
		_ = probe.Close()
		_ = os.Remove(probeName)
		usageState = "configured (writable)"
	} else if cfg.LLM != nil {
		warnings = append(warnings, "SIDEEYE_WEB_USAGE_STATE_PATH 未設定；重啟後每日與活動累積計數會歸零")
	}

	originSummary := "same-origin"
	if len(cfg.AllowedOrigins) > 0 {
		originSummary = fmt.Sprintf("%d configured", len(cfg.AllowedOrigins))
		for _, origin := range cfg.AllowedOrigins {
			if origin == "*" {
				warnings = append(warnings, `SIDEEYE_WEB_ALLOWED_ORIGINS 包含萬用字元 "*"，生產環境請改為明確的 https 來源`)
				continue
			}
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
				return fmt.Errorf("SIDEEYE_WEB_ALLOWED_ORIGINS 包含無效來源 %q", origin)
			}
			host := strings.ToLower(u.Hostname())
			if u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
				warnings = append(warnings, fmt.Sprintf("SIDEEYE_WEB_ALLOWED_ORIGINS 使用非 HTTPS 來源（%s），公開環境建議改用 https", u.Host))
			}
		}
	}

	if !cfg.TrustProxy {
		warnings = append(warnings, "SIDEEYE_WEB_TRUST_PROXY=false；若部署於 Nginx 或 Cloudflare 後方，所有訪客將共用代理 IP 配額")
	} else {
		host, _, err := net.SplitHostPort(cfg.Addr)
		if err == nil && (host == "" || host == "0.0.0.0" || host == "::") && strings.TrimSpace(getenv("SIDEEYE_WEB_TRUSTED_PROXIES")) == "" {
			warnings = append(warnings, "SIDEEYE_WEB_TRUST_PROXY=true 且監聽萬用位址，請確認防火牆已封鎖外部直連並設定 SIDEEYE_WEB_TRUSTED_PROXIES")
		}
	}
	if cfg.TrustCFHeader && !cfg.TrustProxy {
		warnings = append(warnings, "SIDEEYE_WEB_TRUST_CF_HEADER=true 但 SIDEEYE_WEB_TRUST_PROXY=false，CF 標頭不會生效")
	}
	if cfg.LLM != nil && cfg.DisableCampaignBudget && cfg.CampaignMaxCalls == 0 {
		warnings = append(warnings, "SIDEEYE_WEB_CAMPAIGN_BUDGET_USD 與 SIDEEYE_WEB_CAMPAIGN_MAX_CALLS 皆已停用，公開環境缺少總花費硬上限")
	}

	budgetSummary := "disabled"
	if !cfg.DisableCampaignBudget {
		budgetSummary = fmt.Sprintf("%.2f", cfg.CampaignBudgetUSD)
	}
	callsSummary := "disabled"
	if cfg.CampaignMaxCalls > 0 {
		callsSummary = fmt.Sprintf("%d", cfg.CampaignMaxCalls)
	}

	_, _ = fmt.Fprintf(out, "sideeye-web check-env: ok\n")
	frames := "none"
	if len(cfg.FrameAncestors) > 0 {
		frames = strings.Join(cfg.FrameAncestors, ",")
	}
	_, _ = fmt.Fprintf(out, "frame_ancestors=%s\nomp_queue_wait=%s\n", frames, cfg.OmpQueueWait)
	_, _ = fmt.Fprintf(out, "api_key=%s\n", apiKeyState)
	_, _ = fmt.Fprintf(out, "mode=%s\n", mode)
	_, _ = fmt.Fprintf(out, "omp_bin=%s\n", ompBinState)
	_, _ = fmt.Fprintf(out, "work_dir=%s\n", workDirState)
	_, _ = fmt.Fprintf(out, "media_dir=%s\n", mediaDirState(cfg, &warnings))
	_, _ = fmt.Fprintf(out, "releases_dir=%s\n", releasesDirState(cfg, &warnings))
	_, _ = fmt.Fprintf(out, "addr=%s\n", cfg.Addr)
	_, _ = fmt.Fprintf(out, "usage_state=%s\n", usageState)
	_, _ = fmt.Fprintf(out, "campaign_budget_usd=%s\n", budgetSummary)
	_, _ = fmt.Fprintf(out, "campaign_max_calls=%s\n", callsSummary)
	_, _ = fmt.Fprintf(out, "ip_daily_limit=%d\n", cfg.IPDailyLimit)
	_, _ = fmt.Fprintf(out, "global_daily_limit=%d\n", cfg.GlobalDailyLimit)
	_, _ = fmt.Fprintf(out, "llm_timeout=%s\n", cfg.LLMTimeout)
	_, _ = fmt.Fprintf(out, "trust_proxy=%t\n", cfg.TrustProxy)
	_, _ = fmt.Fprintf(out, "trust_cf_header=%t\n", cfg.TrustCFHeader)
	_, _ = fmt.Fprintf(out, "allowed_origins=%s\n", originSummary)
	for _, w := range warnings {
		_, _ = fmt.Fprintf(out, "WARN: %s\n", w)
	}
	return nil
}

// CheckOmpEnv 回報 omp 執行檔與工作根目錄的狀態，不建立任何東西。
// 回傳的 error 非 nil 代表伺服器會降級到免金鑰回放（與 NewServer 的降級條件一致）。
func CheckOmpEnv(cfg Config) (binState, dirState string, err error) {
	binState = "unset (will run in replay fallback)"
	if cfg.OmpBin != "" {
		if e := ompBinUsable(cfg.OmpBin); e != nil {
			binState = "unusable (will run in replay fallback)"
			err = fmt.Errorf("SIDEEYE_WEB_OMP_BIN %w", e)
		} else {
			binState = "ready (executable)"
		}
	}
	root, e := resolveOmpWorkRoot(cfg.OmpWorkDir)
	if e != nil {
		return binState, "invalid", errors.Join(err, e)
	}
	if e := probeOmpWorkRoot(root); e != nil {
		return binState, "unusable", errors.Join(err, e)
	}
	return binState, "writable (no symlink)", err
}

// probeOmpWorkRoot 唯讀檢查：根目錄若已存在必須是真實目錄且可寫；不存在則最近的既有上層必須是可寫目錄。
func probeOmpWorkRoot(root string) error {
	dir := root
	for {
		info, err := os.Lstat(dir)
		if err == nil {
			if dir == root && info.Mode()&os.ModeSymlink != 0 {
				return errors.New("SIDEEYE_WEB_WORK_DIR 是符號連結，拒絕使用")
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if info, err = os.Stat(dir); err != nil {
					return fmt.Errorf("SIDEEYE_WEB_WORK_DIR 上層無法解析：%w", err)
				}
			}
			if !info.IsDir() {
				return errors.New("SIDEEYE_WEB_WORK_DIR 路徑上有非目錄項目")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("SIDEEYE_WEB_WORK_DIR 不可存取：%w", err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("SIDEEYE_WEB_WORK_DIR 找不到可用的上層目錄")
		}
		dir = parent
	}
	probe, err := os.CreateTemp(dir, ".check-env-*.tmp")
	if err != nil {
		return fmt.Errorf("SIDEEYE_WEB_WORK_DIR 不可寫入：%w", err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// mediaDirState 回報實機媒體目錄狀態與三個約定檔名的到位情況；選填，缺檔只警告不失敗。
func mediaDirState(cfg Config, warnings *[]string) string {
	if cfg.MediaDir == "" {
		return "unset (desktop plugin page shows no media)"
	}
	srv := &Server{cfg: cfg}
	m := srv.mediaAvailable()
	if !m.Video && !m.Pet && !m.Card {
		*warnings = append(*warnings, "SIDEEYE_WEB_MEDIA_DIR 已設定，但找不到 native-plugin.mp4、native-pet.png、native-card.png 任何一個一般檔案")
	}
	return fmt.Sprintf("configured (video=%t pet=%t card=%t)", m.Video, m.Pet, m.Card)
}

// releasesDirState 回報發行檔目錄狀態與六檔白名單的到位情況；選填，缺檔只警告不失敗。
func releasesDirState(cfg Config, warnings *[]string) string {
	if cfg.ReleasesDir == "" {
		return "unset (desktop plugin page shows no direct downloads)"
	}
	r := (&Server{cfg: cfg}).releasesAvailable()
	if !r.Available {
		*warnings = append(*warnings, "SIDEEYE_WEB_RELEASES_DIR 已設定，但找不到任何平台壓縮包（先在發行機執行 scripts/package-release.sh 再同步進來）")
	}
	return fmt.Sprintf("configured (platforms=%d checksums=%t version=%s)", len(r.Platforms), r.Checksums, r.Version)
}
