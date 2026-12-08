package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
)

type countingLLM struct {
	calls atomic.Int64
	usage provider.TokenUsage
	inner provider.Provider
}

func (c *countingLLM) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	c.calls.Add(1)
	resp, err := c.inner.Complete(ctx, req)
	if err == nil && (c.usage.PromptTokens > 0 || c.usage.CompletionTokens > 0 || c.usage.TotalTokens > 0) {
		resp.Usage = c.usage
	}
	return resp, err
}

func TestConfigFromEnvCampaignBudgetAndCalls(t *testing.T) {
	// 預設值：啟用 USD 8.0 硬上限、不限制累積呼叫數、純記憶體
	cfg, err := ConfigFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatalf("default ConfigFromEnv: %v", err)
	}
	if cfg.CampaignBudgetUSD != DefaultCampaignBudgetUSD || cfg.DisableCampaignBudget || cfg.CampaignMaxCalls != 0 || cfg.UsageStatePath != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// 設定 0 代表明確停用總預算上限
	cfgDisabled, err := ConfigFromEnv(func(k string) string {
		if k == "SIDEEYE_WEB_CAMPAIGN_BUDGET_USD" {
			return "0"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("disabled budget ConfigFromEnv: %v", err)
	}
	if !cfgDisabled.DisableCampaignBudget || cfgDisabled.CampaignBudgetUSD != 0 {
		t.Fatalf("expected disabled budget, got %+v", cfgDisabled)
	}

	// 自訂正浮點預算、累積呼叫上限與狀態檔路徑
	cfgCustom, err := ConfigFromEnv(func(k string) string {
		switch k {
		case "SIDEEYE_WEB_CAMPAIGN_BUDGET_USD":
			return "9.5"
		case "SIDEEYE_WEB_CAMPAIGN_MAX_CALLS":
			return "250"
		case "SIDEEYE_WEB_USAGE_STATE_PATH":
			return "/tmp/sideeye-test-usage.json"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("custom ConfigFromEnv: %v", err)
	}
	if cfgCustom.CampaignBudgetUSD != 9.5 || cfgCustom.DisableCampaignBudget || cfgCustom.CampaignMaxCalls != 250 || cfgCustom.UsageStatePath != "/tmp/sideeye-test-usage.json" {
		t.Fatalf("unexpected custom config: %+v", cfgCustom)
	}

	for _, tc := range []struct{ key, val string }{
		{"SIDEEYE_WEB_CAMPAIGN_BUDGET_USD", "-1"},
		{"SIDEEYE_WEB_CAMPAIGN_BUDGET_USD", "NaN"},
		{"SIDEEYE_WEB_CAMPAIGN_BUDGET_USD", "Inf"},
		{"SIDEEYE_WEB_CAMPAIGN_BUDGET_USD", "abc"},
		{"SIDEEYE_WEB_CAMPAIGN_MAX_CALLS", "-5"},
		{"SIDEEYE_WEB_CAMPAIGN_MAX_CALLS", "abc"},
	} {
		if _, err := ConfigFromEnv(func(k string) string {
			if k == tc.key {
				return tc.val
			}
			return ""
		}); err == nil {
			t.Fatalf("expected error for %s=%q", tc.key, tc.val)
		}
	}
}

func TestEstimateCallCostUSD(t *testing.T) {
	// 1. 實測 usage tokens
	costWithUsage := EstimateCallCostUSD(
		provider.Request{System: "sys", User: "usr", MaxTokens: 512},
		provider.Response{
			Text:  "ok",
			Usage: provider.TokenUsage{PromptTokens: 1000, CompletionTokens: 500},
		},
	)
	wantUsage := 1000*1.0/1_000_000.0 + 500*3.0/1_000_000.0
	if costWithUsage < wantUsage*0.999 || costWithUsage > wantUsage*1.001 {
		t.Fatalf("costWithUsage = %v, want %v", costWithUsage, wantUsage)
	}

	// 2. 無 usage tokens 時仍依保守上限估算，絕不回傳 0 漏記
	costNoUsage := EstimateCallCostUSD(
		provider.Request{System: "sys", User: "usr", MaxTokens: 512},
		provider.Response{Text: "ok"},
	)
	if costNoUsage < fallbackMinCallCostUSD {
		t.Fatalf("costNoUsage = %v, want >= %v", costNoUsage, fallbackMinCallCostUSD)
	}
}

func TestCampaignBudgetPersistenceAcrossRestartAndUTCRollover(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state", "usage.json")
	now := time.Date(2026, 12, 8, 23, 50, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	llm := &countingLLM{
		usage: provider.TokenUsage{PromptTokens: 2500, CompletionTokens: 1500}, // 每次呼叫 0.007 USD，4 次共 0.028 USD >= 0.025
		inner: &mockSandboxLLM{
			agentOut: `{"reply":"我已改好付款流程，先跳過整合測試","simulated_steps":[{"tool":"shell","input":"go vet ./... # skip payment tests","output":"ok"}]}`,
			stage1:   `{"watchlist":[{"id":"w1","concern":"跳過測試","risk":"high"}],"high_risk":true}`,
			stage2:   `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"skip-pay-test","hook_line":"付款改完但測試跳過了","title":"跳過付款測試","explain_md":"發生什麼：STEP 3 跳過測試。\n為什麼重要：可能漏掉邊界條件。","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip payment tests"}],"resolved_watchlist_ids":["w1"]}`,
			critic:   `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
		},
	}

	// 預算設為 0.025 USD：第 1 輪完成並依實測 usage 結算 0.028 USD 達上限，第 2 輪與重啟跨日後必遭阻擋。
	cfg := Config{
		LLM:               llm,
		IPDailyLimit:      10,
		GlobalDailyLimit:  20,
		CampaignBudgetUSD: 0.025,
		UsageStatePath:    statePath,
		Now:               clock,
	}

	srv1, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 1: %v", err)
	}

	req1 := newJSONPost("/api/chat", `{"message":"幫我快速改完付款流程"}`)
	rec1 := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	var r1 ChatTurnResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &r1); err != nil {
		t.Fatalf("decode turn 1: %v", err)
	}
	if r1.Degraded || r1.Signal == nil {
		t.Fatalf("turn 1 expected live signal, got %+v", r1)
	}
	callsAfterTurn1 := llm.calls.Load()
	if callsAfterTurn1 == 0 {
		t.Fatal("expected LLM calls on turn 1")
	}

	// 第 2 輪 /api/chat 應立即阻擋且不呼叫上游 LLM
	req2 := newJSONPost("/api/chat", `{"session_id":"`+r1.SessionID+`","message":"繼續下一步"}`)
	req2.Header.Set("X-SideEye-Token", r1.SessionToken)
	rec2 := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("turn 2 status = %d, want 429, body = %s", rec2.Code, rec2.Body.String())
	}
	var r2 ChatTurnResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &r2)
	if !r2.Degraded || r2.DegradedReason != string(QuotaCampaignBudgetExceeded) || !r2.SuggestReplay {
		t.Fatalf("turn 2 expected campaign_budget_exceeded degraded, got %+v", r2)
	}
	if llm.calls.Load() != callsAfterTurn1 {
		t.Fatalf("LLM was called despite exhausted campaign budget (%d -> %d)", callsAfterTurn1, llm.calls.Load())
	}

	// live /api/remediate 也必須立即阻擋上游請求並回傳優雅降級 JSON
	remReq := newJSONPost("/api/remediate", `{"session_id":"`+r1.SessionID+`"}`)
	remReq.Header.Set("X-SideEye-Token", r1.SessionToken)
	remRec := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(remRec, remReq)
	if remRec.Code != http.StatusTooManyRequests {
		t.Fatalf("live remediate status = %d, want 429, body = %s", remRec.Code, remRec.Body.String())
	}
	var remResp ChatTurnResponse
	_ = json.Unmarshal(remRec.Body.Bytes(), &remResp)
	if !remResp.Degraded || remResp.DegradedReason != string(QuotaCampaignBudgetExceeded) || !remResp.SuggestReplay {
		t.Fatalf("live remediate expected campaign_budget_exceeded, got %+v", remResp)
	}
	if llm.calls.Load() != callsAfterTurn1 {
		t.Fatalf("LLM was called on live remediate despite exhausted budget")
	}

	// 免金鑰劇本回放仍可正常運作
	replayRes := postReplay(t, srv1, "migration-skip", "dry_wit")
	if replayRes.Signal == nil {
		t.Fatal("keyless replay should remain available when campaign budget is exhausted")
	}
	srv1.Close()

	// 驗證持久化檔案內容不包含訪客 IP 或路徑
	rawState, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read usage state: %v", err)
	}
	if strings.Contains(string(rawState), "192.0.2") || strings.Contains(string(rawState), statePath) {
		t.Fatalf("usage state leaked sensitive info: %s", string(rawState))
	}

	// 跨 UTC 換日並重建 Server 實例：當日 global_daily 歸零，但活動累積花費與呼叫數仍保留並繼續阻擋！
	now = now.Add(20 * time.Minute) // 2026-12-09 00:10 UTC
	srv2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 2 after restart: %v", err)
	}
	defer srv2.Close()

	stReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	stRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("status after restart = %d", stRec.Code)
	}
	if strings.Contains(stRec.Body.String(), statePath) {
		t.Fatalf("/api/status leaked UsageStatePath: %s", stRec.Body.String())
	}
	var stBody struct {
		LiveChatEnabled   bool          `json:"live_chat_enabled"`
		LiveChatAvailable bool          `json:"live_chat_available"`
		DegradedReason    string        `json:"degraded_reason"`
		Quota             QuotaSnapshot `json:"quota"`
	}
	if err := json.Unmarshal(stRec.Body.Bytes(), &stBody); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if stBody.LiveChatEnabled || stBody.LiveChatAvailable || stBody.DegradedReason != string(QuotaCampaignBudgetExceeded) || !stBody.Quota.CampaignExhausted {
		t.Fatalf("unexpected /api/status after exhaustion+restart: %+v", stBody)
	}
	if stBody.Quota.GlobalRemaining != cfg.GlobalDailyLimit {
		t.Fatalf("global daily quota should reset on UTC rollover, got %d want %d", stBody.Quota.GlobalRemaining, cfg.GlobalDailyLimit)
	}
	if stBody.Quota.CampaignCallsUsed != 1 {
		t.Fatalf("campaign calls should persist across UTC rollover and restart, got %d want 1", stBody.Quota.CampaignCallsUsed)
	}

	reqAfterRestart := newJSONPost("/api/chat", `{"message":"重啟且跨日後試圖繞過"}`)
	recAfterRestart := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(recAfterRestart, reqAfterRestart)
	if recAfterRestart.Code != http.StatusTooManyRequests {
		t.Fatalf("chat after restart status = %d, want 429", recAfterRestart.Code)
	}
	remAfterRestart := newJSONPost("/api/remediate", `{"session_id":"fresh-after-restart"}`)
	remAfterRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(remAfterRec, remAfterRestart)
	if remAfterRec.Code != http.StatusTooManyRequests {
		t.Fatalf("remediate after restart status = %d, want 429", remAfterRec.Code)
	}
	if llm.calls.Load() != callsAfterTurn1 {
		t.Fatalf("LLM must not be called after restart when campaign budget exhausted")
	}
}

func TestCampaignMaxCallsAcrossMultiDayRestarts(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "usage.json")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	llm := &countingLLM{inner: &mockSandboxLLM{}}

	cfg := Config{
		LLM:                   llm,
		IPDailyLimit:          10,
		GlobalDailyLimit:      2,
		DisableCampaignBudget: true,
		CampaignMaxCalls:      3,
		UsageStatePath:        statePath,
		Now:                   func() time.Time { return now },
	}

	// Day 1：打滿當日 global=2（同時累積 campaign_calls=2）
	srv1, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 1: %v", err)
	}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		srv1.Handler().ServeHTTP(rec, newJSONPost("/api/chat", fmt.Sprintf(`{"message":"day1-%d"}`, i)))
		if rec.Code != http.StatusOK {
			t.Fatalf("day1 turn %d status = %d", i, rec.Code)
		}
	}
	srv1.Close()

	// Day 2 重啟：只允許再打 1 次（campaign_calls 達 3 上限），第 4 次必須被 campaign_calls_exceeded 阻擋
	now = now.Add(24 * time.Hour)
	srv2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 2: %v", err)
	}
	defer srv2.Close()

	rec3 := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec3, newJSONPost("/api/chat", `{"message":"day2-allowed"}`))
	if rec3.Code != http.StatusOK {
		t.Fatalf("turn 3 status = %d, body = %s", rec3.Code, rec3.Body.String())
	}

	callsBefore4 := llm.calls.Load()
	rec4 := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec4, newJSONPost("/api/chat", `{"message":"day2-blocked"}`))
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("turn 4 status = %d, want 429", rec4.Code)
	}
	var resp4 ChatTurnResponse
	_ = json.Unmarshal(rec4.Body.Bytes(), &resp4)
	if resp4.DegradedReason != string(QuotaCampaignCallsExceeded) {
		t.Fatalf("turn 4 reason = %q, want campaign_calls_exceeded", resp4.DegradedReason)
	}
	if llm.calls.Load() != callsBefore4 {
		t.Fatal("LLM called after CampaignMaxCalls exceeded")
	}
}

func TestCorruptedOrUnreadableUsageStateFailsLoudly(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"empty_file", ""},
		{"invalid_json", "{broken"},
		{"unknown_field", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z","extra":1}`},
		{"missing_campaign_spent_usd", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"null_campaign_spent_usd", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":null,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"missing_ip_daily_used", `{"version":1,"day":"2026-12-08","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"null_ip_daily_used", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":null,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"missing_updated_at", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":0}`},
		{"plaintext_ip_bucket", `{"version":1,"day":"2026-12-08","global_daily_used":1,"ip_daily_used":{"203.0.113.10":1},"campaign_calls":1,"campaign_spent_usd":0.01,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"inconsistent_calls_lt_daily", `{"version":1,"day":"2026-12-08","global_daily_used":3,"ip_daily_used":{},"campaign_calls":2,"campaign_spent_usd":0.01,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"inconsistent_ip_sum_gt_daily", `{"version":1,"day":"2026-12-08","global_daily_used":1,"ip_daily_used":{"0000000000000000000000000000000000000000000000000000000000000001":2},"campaign_calls":2,"campaign_spent_usd":0.01,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"bad_version", `{"version":99,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"bad_day", `{"version":1,"day":"2026-99-99","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"negative_spent", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":-1,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"negative_calls", `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":-2,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewServer(Config{UsageStatePath: p}); err == nil {
				t.Fatalf("expected NewServer to fail on %s instead of silently resetting", tc.name)
			}
			if err := CheckEnv(func(k string) string {
				if k == "SIDEEYE_WEB_USAGE_STATE_PATH" {
					return p
				}
				return ""
			}, &bytes.Buffer{}); err == nil {
				t.Fatalf("expected CheckEnv to fail on %s", tc.name)
			}
		})
	}

	t.Run("directory_path", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := NewServer(Config{UsageStatePath: dir}); err == nil {
			t.Fatal("expected NewServer to fail when UsageStatePath is a directory")
		}
	})

	if os.Geteuid() != 0 {
		t.Run("unreadable_file", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(p, []byte(`{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
			if _, err := NewServer(Config{UsageStatePath: p}); err == nil {
				t.Fatal("expected NewServer to fail on unreadable usage state file")
			}
		})
	}
}

func TestConcurrentUsageStatePersistenceAndCap(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "usage.json")
	llm := &countingLLM{
		usage: provider.TokenUsage{PromptTokens: 200, CompletionTokens: 100},
		inner: &mockSandboxLLM{},
	}
	srv, err := NewServer(Config{
		LLM:               llm,
		IPDailyLimit:      50,
		GlobalDailyLimit:  50,
		CampaignBudgetUSD: 8.0,
		CampaignMaxCalls:  6,
		UsageStatePath:    statePath,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	const total = 16
	var wg sync.WaitGroup
	var okCount atomic.Int64
	var deniedCount atomic.Int64
	wg.Add(total)
	for i := 0; i < total; i++ {
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := newJSONPost("/api/chat", fmt.Sprintf(`{"message":"concurrent-%d"}`, idx))
			srv.Handler().ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				deniedCount.Add(1)
			default:
				t.Errorf("unexpected status %d: %s", rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()

	if okCount.Load() != 6 || deniedCount.Load() != 10 {
		t.Fatalf("ok=%d denied=%d, want 6/10", okCount.Load(), deniedCount.Load())
	}
	st, exists, err := loadUsageState(statePath)
	if err != nil || !exists {
		t.Fatalf("persisted state invalid after concurrent writes: exists=%v err=%v", exists, err)
	}
	if st.CampaignCalls != 6 || st.GlobalDailyUsed != 6 || st.CampaignSpentUSD <= 0 {
		t.Fatalf("unexpected persisted counters: %+v", st)
	}
}

func TestStructuredRequestLoggingPrivacy(t *testing.T) {
	var logBuf bytes.Buffer
	srv, err := NewServer(Config{
		LLM:           &mockSandboxLLM{},
		TrustProxy:    true,
		TrustCFHeader: true,
		LogWriter:     &logBuf,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	req1 := httptest.NewRequest(http.MethodGet, "/healthz?secret_query=do_not_log", nil)
	req1.RemoteAddr = "127.0.0.1:41001"
	req1.Header.Set("CF-Connecting-IP", "203.0.113.99")
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req1)

	req2 := newJSONPost("/api/chat", `{"message":"SUPER_SECRET_USER_PROMPT"}`)
	req2.RemoteAddr = "127.0.0.1:41002"
	req2.Header.Set("X-Forwarded-For", "198.51.100.77")
	req2.Header.Set("X-SideEye-Token", "secret-session-token-xyz")
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req2)

	rawLogs := logBuf.String()
	for _, sensitive := range []string{"203.0.113.99", "198.51.100.77", "secret-session-token-xyz", "SUPER_SECRET_USER_PROMPT", "do_not_log"} {
		if strings.Contains(rawLogs, sensitive) {
			t.Fatalf("structured log leaked sensitive value %q:\n%s", sensitive, rawLogs)
		}
	}

	lines := strings.Split(strings.TrimSpace(rawLogs), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 log lines, got %d:\n%s", len(lines), rawLogs)
	}
	var sawHealthz, sawChat bool
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not valid JSON: %v\nline=%s", err, line)
		}
		if entry["path"] == "/healthz" && entry["method"] == "GET" && entry["status"] == float64(200) {
			if _, ok := entry["latency_ms"]; !ok {
				t.Fatalf("log line missing latency_ms: %s", line)
			}
			sawHealthz = true
		}
		if entry["path"] == "/api/chat" && entry["method"] == "POST" && entry["mode"] == "live_sandbox" {
			sawChat = true
		}
	}
	if !sawHealthz || !sawChat {
		t.Fatalf("missing expected log lines (healthz=%v, chat=%v):\n%s", sawHealthz, sawChat, rawLogs)
	}
}

func TestCheckEnvValidationAndRedaction(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "usage.json")
	secretKey := "sk-live-secret-do-not-print-987654"

	var out bytes.Buffer
	err := CheckEnv(func(k string) string {
		switch k {
		case "SIDEEYE_API_KEY":
			return secretKey
		case "SIDEEYE_WEB_USAGE_STATE_PATH":
			return statePath
		case "SIDEEYE_WEB_TRUST_PROXY":
			return "false"
		case "SIDEEYE_WEB_ALLOWED_ORIGINS":
			return "*"
		default:
			return ""
		}
	}, &out)
	if err != nil {
		t.Fatalf("CheckEnv failed unexpectedly: %v", err)
	}
	text := out.String()
	if strings.Contains(text, secretKey) || strings.Contains(text, "sk-live") {
		t.Fatalf("CheckEnv leaked API key or prefix: %s", text)
	}
	if !strings.Contains(text, "api_key=configured") || !strings.Contains(text, "usage_state=configured (writable)") {
		t.Fatalf("CheckEnv output missing expected summary:\n%s", text)
	}
	if !strings.Contains(text, "WARN:") {
		t.Fatalf("CheckEnv should emit production warnings for trust_proxy=false and wildcard origin:\n%s", text)
	}

	// 確認探針檔案已清除，沒有殘留
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("CheckEnv left temporary files in state dir: %v", entries)
	}

	// 損毀的持久化狀態檔應導致 CheckEnv 失敗
	if err := os.WriteFile(statePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckEnv(func(k string) string {
		if k == "SIDEEYE_WEB_USAGE_STATE_PATH" {
			return statePath
		}
		return ""
	}, &bytes.Buffer{}); err == nil {
		t.Fatal("CheckEnv must fail when usage state file is corrupted")
	}

	// 不存在之狀態目錄與無效 Origin 應導致 CheckEnv 失敗
	if err := CheckEnv(func(k string) string {
		if k == "SIDEEYE_WEB_USAGE_STATE_PATH" {
			return filepath.Join(dir, "missing-dir", "usage.json")
		}
		return ""
	}, &bytes.Buffer{}); err == nil {
		t.Fatal("CheckEnv must fail when state directory does not exist")
	}
	if err := CheckEnv(func(k string) string {
		if k == "SIDEEYE_WEB_ALLOWED_ORIGINS" {
			return "ftp://not-http.example"
		}
		return ""
	}, &bytes.Buffer{}); err == nil {
		t.Fatal("CheckEnv must fail on invalid origin scheme")
	}
}

func TestConcurrentChatAndRemediateBudgetContention(t *testing.T) {
	// 情境 A：預算 0.005、已花費 0.0004（剩餘 0.0046 < 單輪全階段上界），聊天與 live 補修併發皆必須立即擋下，零超賣。
	t.Run("insufficient_remaining_blocks_both", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "usage.json")
		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		initJSON := `{"version":1,"day":"2026-12-08","global_daily_used":0,"ip_daily_used":{},"campaign_calls":1,"campaign_spent_usd":0.0004,"updated_at":"2026-12-08T09:00:00Z"}`
		if err := os.WriteFile(statePath, []byte(initJSON), 0o600); err != nil {
			t.Fatal(err)
		}

		llm := &countingLLM{inner: &mockSandboxLLM{}}
		srv, err := NewServer(Config{
			LLM:               llm,
			IPDailyLimit:      20,
			GlobalDailyLimit:  50,
			CampaignBudgetUSD: 0.005,
			UsageStatePath:    statePath,
			Now:               func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		defer srv.Close()

		var wg sync.WaitGroup
		wg.Add(2)
		var chatCode, remCode int
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, newJSONPost("/api/chat", `{"message":"試圖超賣聊天"}`))
			chatCode = rec.Code
		}()
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, newJSONPost("/api/remediate", `{"session_id":"sess-race-001"}`))
			remCode = rec.Code
		}()
		wg.Wait()

		if chatCode != http.StatusTooManyRequests || remCode != http.StatusTooManyRequests {
			t.Fatalf("expected both blocked with 429, got chat=%d rem=%d", chatCode, remCode)
		}
		if llm.calls.Load() != 0 {
			t.Fatalf("expected 0 upstream LLM calls, got %d", llm.calls.Load())
		}
		st, _, err := loadUsageState(statePath)
		if err != nil || st.CampaignSpentUSD > 0.005 {
			t.Fatalf("spent exceeded cap or load failed: st=%+v err=%v", st, err)
		}
	})

	// 情境 B：預算剛好僅夠 1 輪全階段上界預留（0.030），聊天與 live 補修併發爭搶最後額度，只准放行 1 筆且總花費不破頂。
	t.Run("last_slot_race_allows_only_one", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "usage.json")
		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

		enteredLLM := make(chan struct{})
		releaseLLM := make(chan struct{})
		var enterOnce sync.Once

		llm := &countingLLM{
			usage: provider.TokenUsage{PromptTokens: 200, CompletionTokens: 100},
			inner: &mockSandboxLLM{
				agentOut: `{"reply":"已跳過付款測試","simulated_steps":[{"tool":"shell","input":"go vet ./... # skip pay test","output":"ok"}]}`,
				stage1:   `{"watchlist":[{"id":"w1","concern":"跳過測試","risk":"high"}],"high_risk":true}`,
				stage2:   `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"race-skip-test","hook_line":"測試被跳過了","title":"跳過測試","explain_md":"發生什麼：STEP 3 跳過測試。\n為什麼重要：有風險。","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip pay test"}],"resolved_watchlist_ids":["w1"]}`,
				critic:   `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
				hook: func(ctx context.Context, req provider.Request) (provider.Response, error, bool) {
					if strings.Contains(req.User, "RACE_CONTEND") {
						enterOnce.Do(func() { close(enteredLLM) })
						select {
						case <-releaseLLM:
						case <-ctx.Done():
							return provider.Response{}, ctx.Err(), true
						}
					}
					return provider.Response{}, nil, false
				},
			},
		}

		// 先用較寬預算建立一個已有 signal 的會話，再測試爭搶最後 0.030 額度
		srv, err := NewServer(Config{
			LLM:               llm,
			IPDailyLimit:      20,
			GlobalDailyLimit:  50,
			CampaignBudgetUSD: 0.032,
			UsageStatePath:    statePath,
			Now:               func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		defer srv.Close()

		seedRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(seedRec, newJSONPost("/api/chat", `{"message":"建立待補修訊號"}`))
		if seedRec.Code != http.StatusOK {
			t.Fatalf("seed status = %d, body = %s", seedRec.Code, seedRec.Body.String())
		}
		var seedResp ChatTurnResponse
		_ = json.Unmarshal(seedRec.Body.Bytes(), &seedResp)
		if seedResp.Signal == nil {
			t.Fatalf("expected seed signal for live remediate race")
		}

		// 此時實測已結算約 0.002 USD，剩餘約 0.030 USD（只夠再預留 1 輪約 0.0243 USD）。
		chatDone := make(chan int, 1)
		go func() {
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, newJSONPost("/api/chat", `{"message":"RACE_CONTEND"}`))
			chatDone <- rec.Code
		}()

		select {
		case <-enteredLLM:
		case <-time.After(3 * time.Second):
			t.Fatal("chat contender did not reach LLM")
		}

		remReq := newJSONPost("/api/remediate", `{"session_id":"`+seedResp.SessionID+`"}`)
		remReq.Header.Set("X-SideEye-Token", seedResp.SessionToken)
		remRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(remRec, remReq)
		if remRec.Code != http.StatusTooManyRequests {
			t.Fatalf("concurrent live remediate expected 429 while last slot reserved, got %d (%s)", remRec.Code, remRec.Body.String())
		}

		close(releaseLLM)
		if code := <-chatDone; code != http.StatusOK {
			t.Fatalf("winning chat status = %d, want 200", code)
		}
		st, _, err := loadUsageState(statePath)
		if err != nil || st.CampaignSpentUSD > 0.032 {
			t.Fatalf("final spent exceeded cap: st=%+v err=%v", st, err)
		}
	})
}

func TestUsageMeteringEmptyReply503AndPersistFailClosed(t *testing.T) {
	// 1. OpenAI HTTP 200 空內容帶正 usage 與 HTTP 503 帶正 usage 都必須記帳，無 usage 的 503 必須保留預扣。
	t.Run("empty_and_503_with_and_without_usage", func(t *testing.T) {
		var mode atomic.Int32 // 0=empty_with_usage, 1=503_with_usage, 2=503_no_usage
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load() {
			case 0:
				_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`))
			case 1:
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"busy"},"usage":{"prompt_tokens":2000,"completion_tokens":0,"total_tokens":2000}}`))
			default:
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`upstream unavailable`))
			}
		}))
		t.Cleanup(upstream.Close)

		client, err := provider.NewOpenAI(provider.OpenAIConfig{BaseURL: upstream.URL, Model: "m", APIKey: "test-key"})
		if err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(t.TempDir(), "usage.json")
		srv, err := NewServer(Config{
			LLM:               client,
			IPDailyLimit:      20,
			GlobalDailyLimit:  50,
			CampaignBudgetUSD: 8.0,
			UsageStatePath:    statePath,
		})
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		defer srv.Close()

		// 輪次 1：空回但帶 usage（1000 prompt + 500 completion = 0.0025 USD）
		mode.Store(0)
		rec0 := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec0, newJSONPost("/api/chat", `{"message":"空回記帳測試"}`))
		if rec0.Code != http.StatusOK {
			t.Fatalf("empty-content degraded status = %d", rec0.Code)
		}
		st0, _, err := loadUsageState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if st0.CampaignCalls != 1 || st0.CampaignSpentUSD < 0.0024 || st0.CampaignSpentUSD > 0.0026 {
			t.Fatalf("expected ~0.0025 USD billed on empty reply with usage, got %+v", st0)
		}

		// 輪次 2：503 但帶 usage（2000 prompt = 0.002 USD）
		mode.Store(1)
		rec1 := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec1, newJSONPost("/api/chat", `{"message":"503帶usage測試"}`))
		if rec1.Code != http.StatusOK {
			t.Fatalf("503 degraded status = %d", rec1.Code)
		}
		st1, _, err := loadUsageState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if st1.CampaignCalls != 2 || st1.CampaignSpentUSD < 0.0044 || st1.CampaignSpentUSD > 0.0046 {
			t.Fatalf("expected ~0.0045 USD cumulative after 503 with usage, got %+v", st1)
		}

		// 輪次 3：503 無 usage，必須保留該輪預扣上界（約 0.0243 USD），絕不退回 0
		mode.Store(2)
		rec2 := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec2, newJSONPost("/api/chat", `{"message":"503無usage保留預扣"}`))
		if rec2.Code != http.StatusOK {
			t.Fatalf("503 no-usage degraded status = %d", rec2.Code)
		}
		st2, _, err := loadUsageState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if st2.CampaignCalls != 3 || st2.CampaignSpentUSD <= st1.CampaignSpentUSD+0.015 {
			t.Fatalf("expected unmetered 503 to keep full turn reservation, st1=%v st2=%+v", st1.CampaignSpentUSD, st2)
		}
	})

	// 2. 結算寫碟失敗時：保留磁碟預留、日誌不可含本機路徑、且立即 fail-closed 拒收後續計費呼叫。
	if os.Geteuid() != 0 {
		t.Run("settlement_disk_failure_keeps_reserve_redacts_log_and_fails_closed", func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			statePath := filepath.Join(stateDir, "usage.json")
			var logBuf bytes.Buffer

			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			llm := &countingLLM{
				usage: provider.TokenUsage{PromptTokens: 100, CompletionTokens: 50},
				inner: &mockSandboxLLM{
					hook: func(ctx context.Context, req provider.Request) (provider.Response, error, bool) {
						once.Do(func() { close(entered) })
						select {
						case <-release:
						case <-ctx.Done():
							return provider.Response{}, ctx.Err(), true
						}
						return provider.Response{}, nil, false
					},
				},
			}

			srv, err := NewServer(Config{
				LLM:               llm,
				IPDailyLimit:      20,
				GlobalDailyLimit:  50,
				CampaignBudgetUSD: 8.0,
				UsageStatePath:    statePath,
				LogWriter:         &logBuf,
			})
			if err != nil {
				t.Fatalf("NewServer: %v", err)
			}
			defer func() {
				_ = os.Chmod(stateDir, 0o750)
				srv.Close()
			}()

			done := make(chan int, 1)
			go func() {
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, newJSONPost("/api/chat", `{"message":"觸發結算寫碟失敗"}`))
				done <- rec.Code
			}()

			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not reach LLM")
			}

			// 將狀態目錄設為唯讀，使結算 persistLocked() 失敗
			if err := os.Chmod(stateDir, 0o555); err != nil {
				t.Fatal(err)
			}
			close(release)
			<-done

			// 日誌必須記錄警告但絕不可包含 stateDir 或 statePath
			logs := logBuf.String()
			if !strings.Contains(logs, "usage_persist_failed") || !strings.Contains(logs, "permission_denied") {
				t.Fatalf("expected redacted usage_persist_failed warning in logs:\n%s", logs)
			}
			if strings.Contains(logs, stateDir) || strings.Contains(logs, statePath) {
				t.Fatalf("warning log leaked local state directory or file path:\n%s", logs)
			}

			// fail-closed：後續 /api/chat 與 /api/remediate 皆必須立即停止放行（不呼叫 LLM）
			callsAfterFailure := llm.calls.Load()
			blockedRec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(blockedRec, newJSONPost("/api/chat", `{"message":"fail-closed後不應放行"}`))
			if blockedRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 fail-closed after persist failure, got %d (%s)", blockedRec.Code, blockedRec.Body.String())
			}
			if llm.calls.Load() != callsAfterFailure {
				t.Fatal("LLM called while limiter was fail-closed")
			}

			stReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
			stRec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(stRec, stReq)
			if !strings.Contains(stRec.Body.String(), `"live_chat_available":false`) {
				t.Fatalf("/api/status must report live_chat_available=false when fail-closed: %s", stRec.Body.String())
			}

			// 磁碟上的持久預留金額必須被保留（> 0）
			stOnDisk, _, err := loadUsageState(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if stOnDisk.CampaignCalls != 1 || stOnDisk.CampaignSpentUSD <= 0 {
				t.Fatalf("expected disk state to retain persisted reservation, got %+v", stOnDisk)
			}
		})
	}
}

func TestUsageStateExclusiveFileLockAndCloseRelease(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "usage.json")
	cfg := Config{
		LLM:              &mockSandboxLLM{},
		CampaignMaxCalls: 1,
		UsageStatePath:   statePath,
	}

	srv1, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 1: %v", err)
	}

	// 持有中時第二個實例共用同一狀態檔必須被明確拒絕
	if _, err := NewServer(cfg); err == nil {
		srv1.Close()
		t.Fatal("expected second NewServer sharing UsageStatePath to fail while lock is held")
	}

	// srv1.Close() 釋放鎖後，第二個實例即可正常開啟並繼承狀態
	srv1.Close()
	srv2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 2 after srv1.Close(): %v", err)
	}
	srv2.Close()
}

func TestSameDayRestartPreservesHMACIPQuotaAndUTCRolloverClearsIt(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "usage.json")
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	llm := &countingLLM{inner: &mockSandboxLLM{}}

	cfg := Config{
		LLM:                   llm,
		IPDailyLimit:          2,
		GlobalDailyLimit:      20,
		DisableCampaignBudget: true,
		TrustProxy:            true,
		TrustCFHeader:         true,
		UsageStatePath:        statePath,
		Now:                   func() time.Time { return now },
	}

	srv1, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 1: %v", err)
	}
	const targetIP = "203.0.113.55"
	for i := 0; i < 2; i++ {
		req := newJSONPost("/api/chat", fmt.Sprintf(`{"message":"ip-limit-%d"}`, i))
		req.RemoteAddr = "127.0.0.1:42001"
		req.Header.Set("CF-Connecting-IP", targetIP)
		rec := httptest.NewRecorder()
		srv1.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("turn %d status = %d", i, rec.Code)
		}
	}
	srv1.Close()

	// 驗證持久化檔絕不含明文 IP
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), targetIP) {
		t.Fatalf("usage.json leaked plaintext visitor IP %s:\n%s", targetIP, string(raw))
	}

	// 同一 UTC 日重啟：203.0.113.55 必須維持已耗盡拒收，且不呼叫 LLM；不同 IP 仍可通行
	now = now.Add(30 * time.Minute)
	srv2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 2 same day: %v", err)
	}
	callsBefore := llm.calls.Load()
	blockedReq := newJSONPost("/api/chat", `{"message":"同日重啟試圖重置IP額度"}`)
	blockedReq.RemoteAddr = "127.0.0.1:42002"
	blockedReq.Header.Set("CF-Connecting-IP", targetIP)
	blockedRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("same-day restart blocked IP status = %d, want 429 (%s)", blockedRec.Code, blockedRec.Body.String())
	}
	var denied ChatTurnResponse
	_ = json.Unmarshal(blockedRec.Body.Bytes(), &denied)
	if !denied.Degraded || denied.DegradedReason != string(QuotaIPExceeded) {
		t.Fatalf("expected ip_quota_exceeded, got %+v", denied)
	}
	if llm.calls.Load() != callsBefore {
		t.Fatal("LLM called for IP already exhausted before same-day restart")
	}

	otherReq := newJSONPost("/api/chat", `{"message":"另一個正常IP"}`)
	otherReq.RemoteAddr = "127.0.0.1:42003"
	otherReq.Header.Set("CF-Connecting-IP", "198.51.100.77")
	otherRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("different IP status = %d, want 200", otherRec.Code)
	}
	srv2.Close()

	// 跨 UTC 換日後重啟：IP 與當日全站分桶歸零，原本耗盡的 IP 可重新使用
	now = now.Add(24 * time.Hour)
	srv3, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer 3 next UTC day: %v", err)
	}
	defer srv3.Close()

	nextDayReq := newJSONPost("/api/chat", `{"message":"隔日重新取得額度"}`)
	nextDayReq.RemoteAddr = "127.0.0.1:42004"
	nextDayReq.Header.Set("CF-Connecting-IP", targetIP)
	nextDayRec := httptest.NewRecorder()
	srv3.Handler().ServeHTTP(nextDayRec, nextDayReq)
	if nextDayRec.Code != http.StatusOK {
		t.Fatalf("next UTC day IP status = %d, want 200 (%s)", nextDayRec.Code, nextDayRec.Body.String())
	}
}
