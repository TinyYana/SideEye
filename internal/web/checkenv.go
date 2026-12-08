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

	var warnings []string

	apiKeyState := "unset (replay-only mode)"
	mode := "replay-only"
	if cfg.LLM != nil {
		apiKeyState = "configured"
		mode = "replay+sandbox"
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
	_, _ = fmt.Fprintf(out, "api_key=%s\n", apiKeyState)
	_, _ = fmt.Fprintf(out, "mode=%s\n", mode)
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
