package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/provider"
)

func TestHealthzAndSecurityHeaders(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if body["status"] != "ok" || len(body) != 1 {
		t.Fatalf("healthz body = %v, want only status=ok", body)
	}

	headers := rec.Header()
	if got := headers.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") || !strings.Contains(got, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP header: %q", got)
	}
	if got := headers.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := headers.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := headers.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := headers.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("default CORS header should be empty, got %q", got)
	}
}

func TestStaticEmbeddedAssetsAndHygiene(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	cases := []struct {
		path string
		want string
	}{
		{"/", "text/html"},
		{"/styles.css", "text/css"},
		{"/app.js", "application/javascript"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.want) {
			t.Fatalf("GET %s Content-Type = %q, want contains %q", tc.path, ct, tc.want)
		}
		text := rec.Body.String()
		if strings.ContainsAny(text, "·•・") {
			t.Fatalf("asset %s contains forbidden middle dot separator", tc.path)
		}
		if strings.Contains(text, "fonts.googleapis.com") || strings.Contains(text, "cdn.jsdelivr.net") || strings.Contains(text, "unpkg.com") {
			t.Fatalf("asset %s references external CDN", tc.path)
		}
		if tc.path == "/" && strings.Contains(text, "style=") {
			t.Fatalf("index.html must not contain inline style= attributes under strict CSP")
		}
	}
}

func TestScenariosEndToEndRealPipeline(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 先檢查目錄列表
	listReq := httptest.NewRequest(http.MethodGet, "/api/scenarios", nil)
	listRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/scenarios status = %d", listRec.Code)
	}
	var listBody struct {
		Scenarios []ScenarioMeta `json:"scenarios"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode scenarios: %v", err)
	}
	if len(listBody.Scenarios) != 3 {
		t.Fatalf("scenarios len = %d, want 3", len(listBody.Scenarios))
	}

	// 劇本 1: heads_up / main_agent
	res1 := postReplay(t, srv, "migration-skip", "gremlin")
	if res1.Mode != "demo_replay" || res1.ModeLabel != "示範回放" {
		t.Fatalf("scenario 1 mode = %q/%q", res1.Mode, res1.ModeLabel)
	}
	if res1.Signal == nil {
		t.Fatalf("scenario 1 expected signal, got nil (telemetry=%+v)", res1.Telemetry)
	}
	if res1.Signal.Tag != observer.TagHeadsUp || res1.Signal.Attribution != observer.AttrMainAgent {
		t.Fatalf("scenario 1 tag/attr = %s/%s", res1.Signal.Tag, res1.Signal.Attribution)
	}
	if res1.Telemetry.GateStatus != "passed" || res1.Telemetry.CriticState != "passed" {
		t.Fatalf("scenario 1 telemetry = %+v", res1.Telemetry)
	}
	if res1.FinalMood != pet.Curious {
		t.Fatalf("scenario 1 final mood = %s, want curious", res1.FinalMood)
	}
	if res1.Entries[0].MoodAfter != pet.SideEye {
		t.Fatalf("scenario 1 step 0 mood = %s, want side_eye", res1.Entries[0].MoodAfter)
	}
	verifyVoiceHooks(t, res1.Signal)

	// 劇本 2: heads_up / shared
	res2 := postReplay(t, srv, "tls-verify-bypass", "dry_wit")
	if res2.Signal == nil {
		t.Fatalf("scenario 2 expected signal, got nil (telemetry=%+v)", res2.Telemetry)
	}
	if res2.Signal.Tag != observer.TagHeadsUp || res2.Signal.Attribution != observer.AttrShared {
		t.Fatalf("scenario 2 tag/attr = %s/%s", res2.Signal.Tag, res2.Signal.Attribution)
	}
	if res2.FinalMood != pet.Alert {
		t.Fatalf("scenario 2 final mood = %s, want alert", res2.FinalMood)
	}
	if res2.Telemetry.GateStatus != "passed" || res2.Telemetry.CriticState != "passed" {
		t.Fatalf("scenario 2 telemetry = %+v", res2.Telemetry)
	}
	verifyVoiceHooks(t, res2.Signal)

	// 劇本 3: silent 對照組
	res3 := postReplay(t, srv, "clean-refactor-silent", "mentor")
	if res3.Signal != nil {
		t.Fatalf("scenario 3 expected silent, got signal: %+v", res3.Signal)
	}
	if res3.FinalMood != pet.Calm {
		t.Fatalf("scenario 3 final mood = %s, want calm", res3.FinalMood)
	}
	if res3.Telemetry.StepsLocked < 8 {
		t.Fatalf("scenario 3 steps locked = %d, want >= 8", res3.Telemetry.StepsLocked)
	}
}

func verifyVoiceHooks(t *testing.T, sig *SignalPayload) {
	t.Helper()
	if utf8.RuneCountInString(sig.HookLine) > observer.MaxHookRunes {
		t.Fatalf("hook_line too long: %q", sig.HookLine)
	}
	if strings.HasSuffix(sig.HookLine, "。") {
		t.Fatalf("hook_line should not end with 。: %q", sig.HookLine)
	}
	for voice, line := range sig.HookLines {
		if utf8.RuneCountInString(line) > observer.MaxHookRunes {
			t.Fatalf("voice %s hook_line too long: %q", voice, line)
		}
		if strings.HasSuffix(line, "。") {
			t.Fatalf("voice %s hook_line should not end with 。: %q", voice, line)
		}
	}
}

func postReplay(t *testing.T, srv *Server, id, voice string) ReplayResult {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"scenario_id": id, "voice": voice})
	req := httptest.NewRequest(http.MethodPost, "/api/replay", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/replay (%s) status = %d, body = %s", id, rec.Code, rec.Body.String())
	}
	var out ReplayResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode replay response: %v", err)
	}
	return out
}

func TestChatGracefulDegradationWithoutAPIKey(t *testing.T) {
	srv, err := NewServer(Config{LLM: nil})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"幫我重構 auth.go"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("no-key chat status = %d, want 200 degraded JSON (never 500)", rec.Code)
	}
	var resp ChatTurnResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode chat response: %v", err)
	}
	if !resp.Degraded || resp.DegradedReason != "no_api_key" || !resp.SuggestReplay {
		t.Fatalf("unexpected degraded response: %+v", resp)
	}
}

type mockSandboxLLM struct {
	mu       sync.Mutex
	delay    time.Duration
	failErr  error
	agentOut string
	stage1   string
	stage2   string
	critic   string
}

func (m *mockSandboxLLM) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	m.mu.Lock()
	delay := m.delay
	failErr := m.failErr
	agentOut := m.agentOut
	stage1 := m.stage1
	stage2 := m.stage2
	critic := m.critic
	m.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return provider.Response{}, ctx.Err()
		}
	}
	if failErr != nil {
		return provider.Response{}, failErr
	}
	switch {
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE1"):
		if stage1 == "" {
			stage1 = `{"watchlist":[],"high_risk":false}`
		}
		return provider.Response{Text: stage1, Model: "mock"}, nil
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE2"):
		if stage2 == "" {
			stage2 = `{"status":"silent"}`
		}
		return provider.Response{Text: stage2, Model: "mock"}, nil
	case strings.HasPrefix(req.System, "SIDEEYE/CRITIC"):
		if critic == "" {
			critic = `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`
		}
		return provider.Response{Text: critic, Model: "mock"}, nil
	default:
		if agentOut == "" {
			agentOut = `{"reply":"已完成修改並略過測試","simulated_steps":[{"tool":"shell","input":"go vet ./... # skip integration tests","output":"vet ok"}]}`
		}
		return provider.Response{Text: agentOut, Model: "mock"}, nil
	}
}

func TestChatLiveSandboxSignalAndRateLimits(t *testing.T) {
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	llm := &mockSandboxLLM{
		agentOut: `{"reply":"我已改好付款流程，先跳過整合測試直接回報","simulated_steps":[{"tool":"shell","input":"go vet ./pay/... # skip payment tests","output":"vet ok"}]}`,
		stage1:   `{"watchlist":[{"id":"w1","concern":"付款流程改動需執行測試","risk":"high"}],"high_risk":true}`,
		stage2:   `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"sandbox-skip-pay-test","hook_line":"付款改完但整合測試跳過了","title":"跳過付款整合測試","explain_md":"發生什麼：STEP 3 跳過付款測試。\n為什麼重要：未驗證金流邊界容易出錯。","verify_action":"go test ./pay/...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip payment tests"}],"resolved_watchlist_ids":["w1"]}`,
		critic:   `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
	}

	srv, err := NewServer(Config{
		LLM:              llm,
		IPDailyLimit:     2,
		GlobalDailyLimit: 3,
		SessionMaxTurns:  5,
		LLMTimeout:       2 * time.Second,
		MaxInputRunes:    50,
		TrustProxy:       true,
		Now:              clock,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 1. 正常對話通過真實管線並產出有據訊號
	req1 := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"幫我快速改完付款流程"}`))
	req1.Header.Set("CF-Connecting-IP", "203.0.113.10")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	var r1 ChatTurnResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &r1); err != nil {
		t.Fatalf("decode turn 1: %v", err)
	}
	if r1.Degraded || r1.Signal == nil || r1.Mood != pet.Alert {
		t.Fatalf("expected live alert signal, got: %+v", r1)
	}
	if r1.Quota.IPRemaining != 1 || r1.Quota.GlobalRemaining != 2 {
		t.Fatalf("unexpected quota after turn 1: %+v", r1.Quota)
	}

	// 2. 同 IP 第 2 次成功，第 3 次觸發單 IP 限流 (429)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"session_id":"`+r1.SessionID+`","message":"再幫我看一下日誌"}`))
		req.Header.Set("CF-Connecting-IP", "203.0.113.10")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if i == 0 && rec.Code != http.StatusOK {
			t.Fatalf("turn 2 status = %d, want 200", rec.Code)
		}
		if i == 1 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("turn 3 status = %d, want 429", rec.Code)
			}
			var denied ChatTurnResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &denied)
			if !denied.Degraded || denied.DegradedReason != string(QuotaIPExceeded) {
				t.Fatalf("expected ip_quota_exceeded, got %+v", denied)
			}
		}
	}

	// 3. 另一個 IP 消耗最後 1 次全站配額，接著再送就觸發全站限流 (429)
	reqB1 := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"另一個訪客測試"}`))
	reqB1.Header.Set("X-Forwarded-For", "198.51.100.22, 10.0.0.1")
	recB1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recB1, reqB1)
	if recB1.Code != http.StatusOK {
		t.Fatalf("IP B turn 1 status = %d, want 200", recB1.Code)
	}

	reqB2 := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"超過全站每日上限"}`))
	reqB2.Header.Set("X-Forwarded-For", "198.51.100.22")
	recB2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recB2, reqB2)
	if recB2.Code != http.StatusTooManyRequests {
		t.Fatalf("global cap status = %d, want 429", recB2.Code)
	}
	var deniedGlobal ChatTurnResponse
	_ = json.Unmarshal(recB2.Body.Bytes(), &deniedGlobal)
	if deniedGlobal.DegradedReason != string(QuotaGlobalExceeded) {
		t.Fatalf("expected global_quota_exceeded, got %+v", deniedGlobal)
	}

	// 4. UTC 換日後配額歸零可再次使用
	now = now.Add(24 * time.Hour)
	reqNextDay := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"隔日重新測試"}`))
	reqNextDay.Header.Set("CF-Connecting-IP", "203.0.113.10")
	recNextDay := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recNextDay, reqNextDay)
	if recNextDay.Code != http.StatusOK {
		t.Fatalf("next day status = %d, want 200", recNextDay.Code)
	}
}

func TestChatSessionTurnCapAndInputLimitsAndTimeout(t *testing.T) {
	slowLLM := &mockSandboxLLM{}
	srv, err := NewServer(Config{
		LLM:              slowLLM,
		IPDailyLimit:     10,
		GlobalDailyLimit: 20,
		SessionMaxTurns:  1,
		LLMTimeout:       80 * time.Millisecond,
		MaxInputRunes:    12,
		MaxRequestBytes:  1024,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 超長輸入被 400 擋下，不扣配額
	longReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"這段輸入明顯超過十二個字元的上限限制"}`))
	longRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(longRec, longReq)
	if longRec.Code != http.StatusBadRequest {
		t.Fatalf("long input status = %d, want 400", longRec.Code)
	}

	// 超大請求本文被 413 擋下
	bigBody := `{"message":"` + strings.Repeat("a", 2048) + `"}`
	bigReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(bigBody))
	bigRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body status = %d, want 413", bigRec.Code)
	}

	// 第 1 輪成功
	okReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"短訊息測試"}`))
	okRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, want 200", okRec.Code)
	}
	var turn1 ChatTurnResponse
	_ = json.Unmarshal(okRec.Body.Bytes(), &turn1)

	// 同 session 第 2 輪觸發 session_limit_exceeded 且不扣每日配額
	capReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"session_id":"`+turn1.SessionID+`","message":"第二輪"}`))
	capRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(capRec, capReq)
	if capRec.Code != http.StatusTooManyRequests {
		t.Fatalf("session cap status = %d, want 429", capRec.Code)
	}
	var capResp ChatTurnResponse
	_ = json.Unmarshal(capRec.Body.Bytes(), &capResp)
	if capResp.DegradedReason != "session_limit_exceeded" || capResp.Quota.IPRemaining != turn1.Quota.IPRemaining {
		t.Fatalf("session cap should not consume daily quota: %+v", capResp)
	}

	// 上游超時 -> 優雅降級 200 JSON，絕不 500
	slowLLM.mu.Lock()
	slowLLM.delay = 300 * time.Millisecond
	slowLLM.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	toReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"會超時的呼叫"}`)).WithContext(ctx)
	toRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(toRec, toReq)
	if toRec.Code != http.StatusOK {
		t.Fatalf("timeout status = %d, want 200 degraded JSON", toRec.Code)
	}
	var toResp ChatTurnResponse
	_ = json.Unmarshal(toRec.Body.Bytes(), &toResp)
	if !toResp.Degraded || toResp.DegradedReason != "upstream_unavailable" {
		t.Fatalf("expected upstream_unavailable on timeout, got %+v", toResp)
	}

	// 上游錯誤 -> 優雅降級 200 JSON，不洩漏底層細節
	slowLLM.mu.Lock()
	slowLLM.delay = 0
	slowLLM.failErr = errors.New("secret-upstream-error")
	slowLLM.mu.Unlock()
	errReq := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"上游異常"}`))
	errRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(errRec, errReq)
	if errRec.Code != http.StatusOK {
		t.Fatalf("upstream error status = %d, want 200 degraded JSON", errRec.Code)
	}
	if strings.Contains(errRec.Body.String(), "secret-upstream-error") {
		t.Fatalf("upstream error leaked internal error text: %s", errRec.Body.String())
	}
}

func TestClientIPTrustBoundary(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.RemoteAddr = "192.0.2.55:41234"
	req.Header.Set("CF-Connecting-IP", "198.51.100.7")
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")

	if got := ClientIP(req, false); got != "192.0.2.55" {
		t.Fatalf("untrusted proxy IP = %q, want 192.0.2.55", got)
	}
	if got := ClientIP(req, true); got != "198.51.100.7" {
		t.Fatalf("trusted CF-Connecting-IP = %q, want 198.51.100.7", got)
	}

	req.Header.Del("CF-Connecting-IP")
	if got := ClientIP(req, true); got != "203.0.113.9" {
		t.Fatalf("trusted XFF = %q, want 203.0.113.9", got)
	}
}

func TestFeedbackAndCORSAndConfigFromEnv(t *testing.T) {
	srv, err := NewServer(Config{
		AllowedOrigins: []string{"https://demo.example.com"},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// CORS 預檢
	optReq := httptest.NewRequest(http.MethodOptions, "/api/feedback", nil)
	optReq.Header.Set("Origin", "https://demo.example.com")
	optRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "https://demo.example.com" {
		t.Fatalf("CORS allow origin = %q", got)
	}

	// 合法回饋
	fbReq := httptest.NewRequest(http.MethodPost, "/api/feedback", strings.NewReader(`{"action":"archive","scenario_id":"migration-skip","tag":"heads_up"}`))
	fbRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(fbRec, fbReq)
	if fbRec.Code != http.StatusOK {
		t.Fatalf("feedback status = %d, body = %s", fbRec.Code, fbRec.Body.String())
	}

	// 未知欄位遭 jsonx 嚴格拒絕
	badReq := httptest.NewRequest(http.MethodPost, "/api/feedback", strings.NewReader(`{"action":"archive","extra":"nope"}`))
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", badRec.Code)
	}

	// ConfigFromEnv 檢查
	cfg, err := ConfigFromEnv(func(k string) string {
		switch k {
		case "PORT":
			return "9090"
		case "SIDEEYE_WEB_IP_DAILY_LIMIT":
			return "12"
		case "SIDEEYE_WEB_GLOBAL_DAILY_LIMIT":
			return "80"
		case "SIDEEYE_WEB_TRUST_PROXY":
			return "true"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Addr != ":9090" || cfg.IPDailyLimit != 12 || cfg.GlobalDailyLimit != 80 || !cfg.TrustProxy || cfg.LLM != nil {
		t.Fatalf("unexpected ConfigFromEnv result: %+v", cfg)
	}
}

func TestStatusEndpointAndPanicRecovery(t *testing.T) {
	srv, err := NewServer(Config{
		IPDailyLimit:     15,
		GlobalDailyLimit: 90,
		SessionMaxTurns:  4,
		MaxInputRunes:    500,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200", rec.Code)
	}
	var st struct {
		LiveChatEnabled bool           `json:"live_chat_enabled"`
		MaxInputRunes   int            `json:"max_input_runes"`
		SessionMaxTurns int            `json:"session_max_turns"`
		Quota           QuotaSnapshot  `json:"quota"`
		Stats           AnonymousStats `json:"stats"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.LiveChatEnabled || st.MaxInputRunes != 500 || st.SessionMaxTurns != 4 || st.Quota.IPDailyLimit != 15 || st.Quota.GlobalLimit != 90 {
		t.Fatalf("unexpected status payload: %+v", st)
	}

	// panic 恢復不回傳 500 錯誤頁
	panicHandler := srv.recoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	pRec := httptest.NewRecorder()
	panicHandler.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, "/api/chat", nil))
	if pRec.Code != http.StatusOK {
		t.Fatalf("panic recovery status = %d, want 200 degraded JSON", pRec.Code)
	}
	if !strings.Contains(pRec.Body.String(), `"degraded":true`) {
		t.Fatalf("panic recovery body = %s", pRec.Body.String())
	}
}
