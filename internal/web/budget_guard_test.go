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
		inner: &mockSandboxLLM{
			agentOut: `{"reply":"我已改好付款流程，先跳過整合測試","simulated_steps":[{"tool":"shell","input":"go vet ./... # skip payment tests","output":"ok"}]}`,
			stage1:   `{"watchlist":[{"id":"w1","concern":"跳過測試","risk":"high"}],"high_risk":true}`,
			stage2:   `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"skip-pay-test","hook_line":"付款改完但測試跳過了","title":"跳過付款測試","explain_md":"發生什麼：STEP 3 跳過測試。\n為什麼重要：可能漏掉邊界條件。","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip payment tests"}],"resolved_watchlist_ids":["w1"]}`,
			critic:   `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
		},
	}

	// 預算設為 0.005 USD：第 1 輪（無 usage 保守估計約 0.014 USD）完成後即觸頂，第 2 輪必遭阻擋。
	cfg := Config{
		LLM:               llm,
		IPDailyLimit:      10,
		GlobalDailyLimit:  20,
		CampaignBudgetUSD: 0.005,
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
		{"unknown_field", `{"version":1,"day":"2026-12-08","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z","extra":1}`},
		{"bad_version", `{"version":99,"day":"2026-12-08","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"bad_day", `{"version":1,"day":"2026-99-99","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"negative_spent", `{"version":1,"day":"2026-12-08","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":-1,"updated_at":"2026-12-08T00:00:00Z"}`},
		{"negative_calls", `{"version":1,"day":"2026-12-08","global_daily_used":0,"campaign_calls":-2,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`},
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
			if err := os.WriteFile(p, []byte(`{"version":1,"day":"2026-12-08","global_daily_used":0,"campaign_calls":0,"campaign_spent_usd":0,"updated_at":"2026-12-08T00:00:00Z"}`), 0o000); err != nil {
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
