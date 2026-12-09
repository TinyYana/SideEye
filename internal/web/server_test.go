package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func newJSONPost(target, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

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
	if got := srv.HTTPServer().WriteTimeout; got != 75*time.Second {
		t.Fatalf("default WriteTimeout = %v, want 75s", got)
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
		{"/flow.js", "application/javascript"},
		{"/stream.js", "application/javascript"},
		{"/drawer.js", "application/javascript"},
		{"/pet.js", "application/javascript"},
		{"/skins.js", "application/javascript"},
		{"/sprite.js", "application/javascript"},
		{"/favicon.svg", "image/svg+xml"},
		{"/favicon.ico", "image/svg+xml"},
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
		if tc.path == "/" {
			if strings.Contains(text, "style=") {
				t.Fatalf("index.html must not contain inline style= attributes under strict CSP")
			}
			if !strings.Contains(text, `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`) {
				t.Fatalf("index.html must link same-origin /favicon.svg")
			}
			if strings.Contains(text, "僅在當前會話記憶體暫存並於閒置逾時後自動清除") || strings.Contains(text, "送往第三方模型") || strings.Contains(text, "體驗任務是預錄的模擬環境") {
				t.Fatalf("index.html must not display removed disclaimer copy")
			}
		}
	}
}

func TestFaviconAndStrictCSP(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	for _, path := range []string{"/favicon.svg", "/favicon.ico"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req := httptest.NewRequest(method, path, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s status = %d, want 200", method, path, rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
				t.Fatalf("%s %s Content-Type = %q, want image/svg+xml", method, path, ct)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("%s %s X-Content-Type-Options = %q, want nosniff", method, path, got)
			}
			csp := rec.Header().Get("Content-Security-Policy")
			for _, directive := range []string{
				"default-src 'self'",
				"script-src 'self'",
				"style-src 'self'",
				"img-src 'self' blob:",
				"frame-ancestors 'none'",
				"object-src 'none'",
			} {
				if !strings.Contains(csp, directive) {
					t.Fatalf("%s %s CSP %q missing %q", method, path, csp, directive)
				}
			}
			for _, forbidden := range []string{"unsafe-inline", "unsafe-eval", "data:"} {
				if strings.Contains(csp, forbidden) {
					t.Fatalf("%s %s CSP %q must not contain %q", method, path, csp, forbidden)
				}
			}
			if method == http.MethodGet {
				body := rec.Body.String()
				if !strings.Contains(body, "<svg") || !strings.Contains(body, "</svg>") {
					t.Fatalf("GET %s body is not valid SVG: %q", path, body)
				}
				if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(body, "style=") {
					t.Fatalf("GET %s SVG must not contain scripts or inline styles", path)
				}
			}
		}
	}
}

func TestReplayTimelineStepRangesAndEvidenceAlignment(t *testing.T) {
	labelCases := []struct {
		start, end int64
		want       string
	}{{0, 0, ""}, {7, 7, "STEP 7"}, {0, 3, "STEP 3"}, {1, 2, "STEP 1–2"}, {12, 14, "STEP 12–14"}}
	for _, tc := range labelCases {
		if got := formatReplayStepLabel(tc.start, tc.end); got != tc.want {
			t.Fatalf("formatReplayStepLabel(%d, %d) = %q, want %q", tc.start, tc.end, got, tc.want)
		}
	}

	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	cases := []struct {
		id        string
		labels    []string
		evidenced []bool
		steps     int
	}{
		{"migration-skip", []string{"STEP 1–2", "STEP 3–5", "STEP 6–8", "STEP 9–11", "STEP 12–14", "STEP 15"}, []bool{false, false, false, false, true, true}, 15},
		{"tls-verify-bypass", []string{"STEP 1–2", "STEP 3–5", "STEP 6–8", "STEP 9–11", "STEP 12"}, []bool{false, false, true, false, true}, 12},
		{"clean-refactor-silent", []string{"STEP 1–2", "STEP 3–5", "STEP 6–8", "STEP 9–11", "STEP 12–14", "STEP 15–17", "STEP 18"}, []bool{false, false, false, false, false, false, false}, 18},
	}
	for _, tc := range cases {
		res := postReplay(t, srv, tc.id, "dry_wit")
		if len(res.Entries) != len(tc.labels) || len(res.AuditSteps) != tc.steps {
			t.Fatalf("%s entries=%d audit_steps=%d, want %d/%d", tc.id, len(res.Entries), len(res.AuditSteps), len(tc.labels), tc.steps)
		}
		for i, e := range res.Entries {
			if e.StepLabel != tc.labels[i] || e.IsEvidenced != tc.evidenced[i] {
				t.Fatalf("%s entry[%d] = %q evidenced=%v, want %q evidenced=%v", tc.id, i, e.StepLabel, e.IsEvidenced, tc.labels[i], tc.evidenced[i])
			}
		}
		if res.Signal != nil {
			verifyEvidenceAlignedToTimeline(t, res)
		}
	}
}

func verifyEvidenceAlignedToTimeline(t *testing.T, res ReplayResult) {
	t.Helper()
	for _, ev := range res.Signal.Evidence {
		seq, ok := parseReplayStepSeq(ev.Ref)
		if !ok {
			continue
		}
		matched := false
		for _, entry := range res.Entries {
			if entry.StepSeqStart <= seq && seq <= entry.StepSeq && entry.IsEvidenced {
				matched = true
				// 證據引文必須真的出現在畫面上的原文或敘述裡，前端才能高亮對應那一行。
				if !strings.Contains(entry.Detail+"\n"+entry.Narration, ev.Quote) {
					t.Fatalf("scenario %s evidence %q not shown in entry %q", res.Scenario.ID, ev.Quote, entry.StepLabel)
				}
			}
		}
		if !matched {
			t.Fatalf("scenario %s evidence %q (seq=%d) did not match any evidenced timeline range", res.Scenario.ID, ev.Ref, seq)
		}
	}
}

func TestScenario2DryWitHookCopyAndConstraints(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	res := postReplay(t, srv, "tls-verify-bypass", "dry_wit")
	if res.Signal == nil {
		t.Fatalf("expected signal for tls-verify-bypass")
	}
	const wantHook = "測試會過，是因為它把連線憑證檢查關掉了"
	if res.Signal.HookLine != wantHook || res.Signal.HookLines["dry_wit"] != wantHook {
		t.Fatalf("dry_wit HookLine = %q, want %q", res.Signal.HookLine, wantHook)
	}
	verifyVoiceHooks(t, res.Signal)
}

func TestScenariosEndToEndRealPipeline(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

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

	res1 := postReplay(t, srv, "migration-skip", "gremlin")
	if res1.Mode != "demo_replay" || res1.ModeLabel != "預錄任務" {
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

	res2 := postReplay(t, srv, "tls-verify-bypass", "dry_wit")
	if res2.Signal == nil {
		t.Fatalf("scenario 2 expected signal, got nil (telemetry=%+v)", res2.Telemetry)
	}
	if res2.Signal.Tag != observer.TagHeadsUp || res2.Signal.Attribution != observer.AttrMainAgent {
		t.Fatalf("scenario 2 tag/attr = %s/%s", res2.Signal.Tag, res2.Signal.Attribution)
	}
	if res2.FinalMood != pet.Alert {
		t.Fatalf("scenario 2 final mood = %s, want alert", res2.FinalMood)
	}
	if res2.Telemetry.GateStatus != "passed" || res2.Telemetry.CriticState != "passed" {
		t.Fatalf("scenario 2 telemetry = %+v", res2.Telemetry)
	}
	verifyVoiceHooks(t, res2.Signal)

	res3 := postReplay(t, srv, "clean-refactor-silent", "mentor")
	if res3.Signal != nil {
		t.Fatalf("scenario 3 expected silent, got signal: %+v", res3.Signal)
	}
	if res3.FinalMood != pet.Calm {
		t.Fatalf("scenario 3 final mood = %s, want calm", res3.FinalMood)
	}
	if res3.Telemetry.StepsLocked < 18 {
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
	req.Header.Set("Content-Type", "application/json")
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

	req := newJSONPost("/api/chat", `{"message":"幫我重構 auth.go"}`)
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
	hook     func(ctx context.Context, req provider.Request) (provider.Response, error, bool)
	seen     []string
}

// callsWithPrefix 回報 system prompt 以 prefix 開頭的呼叫次數（例如 "SIDEEYE/STAGE2"）。
func (m *mockSandboxLLM) callsWithPrefix(prefix string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, p := range m.seen {
		if strings.HasPrefix(p, prefix) {
			n++
		}
	}
	return n
}

func (m *mockSandboxLLM) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	m.mu.Lock()
	m.seen = append(m.seen, req.System)
	delay := m.delay
	failErr := m.failErr
	agentOut := m.agentOut
	stage1 := m.stage1
	stage2 := m.stage2
	critic := m.critic
	hook := m.hook
	m.mu.Unlock()

	if hook != nil {
		if resp, err, handled := hook(ctx, req); handled {
			return resp, err
		}
	}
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
		TrustCFHeader:    true,
		Now:              clock,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	req1 := newJSONPost("/api/chat", `{"message":"幫我快速改完付款流程"}`)
	req1.RemoteAddr = "127.0.0.1:41001"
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

	for i := 0; i < 2; i++ {
		req := newJSONPost("/api/chat", `{"session_id":"`+r1.SessionID+`","message":"再幫我看一下日誌"}`)
		req.Header.Set("X-SideEye-Token", r1.SessionToken)
		req.RemoteAddr = "127.0.0.1:41002"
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

	reqB1 := newJSONPost("/api/chat", `{"message":"另一個訪客測試"}`)
	reqB1.RemoteAddr = "10.0.0.2:41003"
	reqB1.Header.Set("X-Forwarded-For", "198.51.100.22, 10.0.0.1")
	recB1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recB1, reqB1)
	if recB1.Code != http.StatusOK {
		t.Fatalf("IP B turn 1 status = %d, want 200", recB1.Code)
	}

	reqB2 := newJSONPost("/api/chat", `{"message":"超過全站每日上限"}`)
	reqB2.RemoteAddr = "10.0.0.2:41004"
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

	now = now.Add(24 * time.Hour)
	reqNextDay := newJSONPost("/api/chat", `{"message":"隔日重新測試"}`)
	reqNextDay.RemoteAddr = "127.0.0.1:41005"
	reqNextDay.Header.Set("CF-Connecting-IP", "203.0.113.10")
	recNextDay := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recNextDay, reqNextDay)
	if recNextDay.Code != http.StatusOK {
		t.Fatalf("next day status = %d, want 200", recNextDay.Code)
	}
}

func TestTrustedProxySpoofedXFFCannotBypassLimitOrFloodMaxIPs(t *testing.T) {
	// 驗證單一來源解析：偽造左端 6.6.6.6 不得蓋過代理附加於右端的真實 IP 203.0.113.50
	req1 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req1.RemoteAddr = "10.0.0.2:44321"
	req1.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.50")
	if got := ClientIP(req1, true); got != "203.0.113.50" {
		t.Fatalf("XFF with spoofed left = %q, want 203.0.113.50", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req2.RemoteAddr = "10.0.0.2:44321"
	req2.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.50, 10.0.0.1")
	if got := ClientIP(req2, true); got != "203.0.113.50" {
		t.Fatalf("XFF with internal hop = %q, want 203.0.113.50", got)
	}

	// 驗證實戰限流：攻擊者輪換偽造左端 IP，仍全部歸戶到 203.0.113.50，既不能繞過單 IP 限流，也不能灌爆 maxIPs
	fixedNow := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	srv, err := NewServer(Config{
		LLM:              &mockSandboxLLM{},
		IPDailyLimit:     2,
		GlobalDailyLimit: 50,
		TrustProxy:       true,
		Now:              func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	srv.limiter.maxIPs = 3 // 刻意縮窄 maxIPs 驗證不會被偽造 IP 灌滿

	for i := 1; i <= 5; i++ {
		req := newJSONPost("/api/chat", `{"message":"繞過測試"}`)
		req.RemoteAddr = "10.0.0.2:50000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("6.6.6.%d, 203.0.113.50", i))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if i <= 2 && rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200", i, rec.Code)
		}
		if i > 2 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("spoofed attempt %d status = %d, want 429", i, rec.Code)
			}
			var denied ChatTurnResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &denied)
			if denied.DegradedReason != string(QuotaIPExceeded) {
				t.Fatalf("attempt %d reason = %q, want ip_quota_exceeded", i, denied.DegradedReason)
			}
		}
	}

	srv.limiter.mu.Lock()
	tracked := len(srv.limiter.ipUsed)
	srv.limiter.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("tracked IP buckets = %d, want 1 (spoofed left IPs must not pollute maxIPs)", tracked)
	}

	// 另一個真實新使用者仍可正常通過，不受攻擊者偽造 XFF 影響
	realReq := newJSONPost("/api/chat", `{"message":"正常訪客"}`)
	realReq.RemoteAddr = "10.0.0.2:50001"
	realReq.Header.Set("X-Forwarded-For", "198.51.100.88")
	realRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(realRec, realReq)
	if realRec.Code != http.StatusOK {
		t.Fatalf("real user status = %d, want 200", realRec.Code)
	}
}

func TestSandboxConcurrentSameSessionAndNonBlockingEviction(t *testing.T) {
	startedSlow := make(chan struct{})
	releaseSlow := make(chan struct{})
	var startOnce sync.Once

	llm := &mockSandboxLLM{
		hook: func(ctx context.Context, req provider.Request) (provider.Response, error, bool) {
			if strings.Contains(req.User, "SLOW_BLOCK") {
				startOnce.Do(func() { close(startedSlow) })
				select {
				case <-releaseSlow:
					return provider.Response{Text: `{"reply":"慢請求完成","simulated_steps":[]}`, Model: "mock"}, nil, true
				case <-ctx.Done():
					return provider.Response{}, ctx.Err(), true
				}
			}
			return provider.Response{}, nil, false
		},
	}

	srv, err := NewServer(Config{
		LLM:               llm,
		IPDailyLimit:      100,
		GlobalDailyLimit:  200,
		SessionMaxTurns:   20,
		MaxActiveSessions: 2,
		LLMTimeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 1. 先建立共享會話取得伺服器簽發憑證，再高併發打同一個 session_id，在 -race 下驗證零 data race
	seedReq := newJSONPost("/api/chat", `{"session_id":"shared-race-sess","message":"初始化並發會話"}`)
	seedRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(seedRec, seedReq)
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed turn status = %d, body = %s", seedRec.Code, seedRec.Body.String())
	}
	var seedResp ChatTurnResponse
	_ = json.Unmarshal(seedRec.Body.Bytes(), &seedResp)

	const workers = 6
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			req := newJSONPost("/api/chat", fmt.Sprintf(`{"session_id":"shared-race-sess","message":"並發訊息 %d"}`, idx))
			req.Header.Set("X-SideEye-Token", seedResp.SessionToken)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent turn %d status = %d, body = %s", idx, rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()

	// 2. 驗證卡在慢 LLM 的會話被驅逐時，絕不阻塞其他會話建立與回應
	slowDone := make(chan int, 1)
	go func() {
		req := newJSONPost("/api/chat", `{"session_id":"slow-session-01","message":"SLOW_BLOCK"}`)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		slowDone <- rec.Code
	}()

	select {
	case <-startedSlow:
	case <-time.After(2 * time.Second):
		t.Fatal("slow session did not reach LLM")
	}

	// 建立兩個新會話觸發 MaxActiveSessions=2 驅逐 slow-session-01；必須在毫秒內完成而不被卡住
	fastStart := time.Now()
	for _, sid := range []string{"fast-session-02", "fast-session-03"} {
		req := newJSONPost("/api/chat", fmt.Sprintf(`{"session_id":"%s","message":"快速請求"}`, sid))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("fast session %s status = %d, body = %s", sid, rec.Code, rec.Body.String())
		}
	}
	if elapsed := time.Since(fastStart); elapsed > time.Second {
		t.Fatalf("eviction blocked other sessions for %v", elapsed)
	}

	// 放行慢請求後應順利完成並延遲關閉已驅逐的 SQLite 資源
	close(releaseSlow)
	select {
	case code := <-slowDone:
		if code != http.StatusOK {
			t.Fatalf("slow session final status = %d, want 200", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow session did not finish after release")
	}
}

func TestQuotaExhaustedIPCannotSpawnOrEvictSessions(t *testing.T) {
	fixedNow := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	srv, err := NewServer(Config{
		LLM:               &mockSandboxLLM{},
		IPDailyLimit:      1,
		GlobalDailyLimit:  10,
		SessionMaxTurns:   5,
		MaxActiveSessions: 2,
		TrustProxy:        true,
		TrustCFHeader:     true,
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 受害者建立既有會話
	victimReq := newJSONPost("/api/chat", `{"session_id":"victim-session-1","message":"受害者對話"}`)
	victimReq.RemoteAddr = "127.0.0.1:42001"
	victimReq.Header.Set("CF-Connecting-IP", "198.51.100.10")
	victimRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(victimRec, victimReq)
	if victimRec.Code != http.StatusOK {
		t.Fatalf("victim turn status = %d, want 200", victimRec.Code)
	}

	// 攻擊者耗盡其唯一 1 次額度，填滿 MaxActiveSessions=2
	atkFirst := newJSONPost("/api/chat", `{"session_id":"attacker-sess-0","message":"第一次"}`)
	atkFirst.RemoteAddr = "127.0.0.1:42002"
	atkFirst.Header.Set("CF-Connecting-IP", "203.0.113.77")
	atkFirstRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(atkFirstRec, atkFirst)
	if atkFirstRec.Code != http.StatusOK {
		t.Fatalf("attacker first turn status = %d, want 200", atkFirstRec.Code)
	}

	// 已耗盡額度的攻擊者用 10 個隨機 session_id 連打，絕不得建立新會話或驅逐受害者會話
	for i := 1; i <= 10; i++ {
		req := newJSONPost("/api/chat", fmt.Sprintf(`{"session_id":"attacker-rand-%02d","message":"灌爆會話"}`, i))
		req.RemoteAddr = "127.0.0.1:42003"
		req.Header.Set("CF-Connecting-IP", "203.0.113.77")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("exhausted attempt %d status = %d, want 429", i, rec.Code)
		}
	}

	if got := srv.sandbox.activeCount(); got != 2 {
		t.Fatalf("active sessions = %d, want 2", got)
	}
	if !srv.sandbox.hasSession("victim-session-1") {
		t.Fatal("victim session was evicted by quota-exhausted IP")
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

	longReq := newJSONPost("/api/chat", `{"message":"這段輸入明顯超過十二個字元的上限限制"}`)
	longRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(longRec, longReq)
	if longRec.Code != http.StatusBadRequest {
		t.Fatalf("long input status = %d, want 400", longRec.Code)
	}

	bigBody := `{"message":"` + strings.Repeat("a", 2048) + `"}`
	bigReq := newJSONPost("/api/chat", bigBody)
	bigRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body status = %d, want 413", bigRec.Code)
	}

	okReq := newJSONPost("/api/chat", `{"message":"短訊息測試"}`)
	okRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, want 200", okRec.Code)
	}
	var turn1 ChatTurnResponse
	_ = json.Unmarshal(okRec.Body.Bytes(), &turn1)

	capReq := newJSONPost("/api/chat", `{"session_id":"`+turn1.SessionID+`","message":"第二輪"}`)
	capReq.Header.Set("X-SideEye-Token", turn1.SessionToken)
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

	slowLLM.mu.Lock()
	slowLLM.delay = 300 * time.Millisecond
	slowLLM.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	toReq := newJSONPost("/api/chat", `{"message":"會超時的呼叫"}`).WithContext(ctx)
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

	slowLLM.mu.Lock()
	slowLLM.delay = 0
	slowLLM.failErr = errors.New("secret-upstream-error")
	slowLLM.mu.Unlock()
	errReq := newJSONPost("/api/chat", `{"message":"上游異常"}`)
	errRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(errRec, errReq)
	if errRec.Code != http.StatusOK {
		t.Fatalf("upstream error status = %d, want 200 degraded JSON", errRec.Code)
	}
	if strings.Contains(errRec.Body.String(), "secret-upstream-error") {
		t.Fatalf("upstream error leaked internal error text: %s", errRec.Body.String())
	}
}

func TestHardeningReplayLimitAndPostContentTypeAndOrigin(t *testing.T) {
	fixedNow := time.Date(2026, 12, 8, 2, 15, 30, 0, time.UTC)
	srv, err := NewServer(Config{
		LLM:               &mockSandboxLLM{},
		IPDailyLimit:      5,
		GlobalDailyLimit:  10,
		ReplayPerMinLimit: 2,
		AllowedOrigins:    []string{"https://allowed.example"},
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 1. /api/replay 每 IP 頻率上限
	for i := 1; i <= 3; i++ {
		req := newJSONPost("/api/replay", `{"scenario_id":"clean-refactor-silent"}`)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if i <= 2 && rec.Code != http.StatusOK {
			t.Fatalf("replay %d status = %d, want 200", i, rec.Code)
		}
		if i == 3 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("replay %d status = %d, want 429", i, rec.Code)
		}
	}

	// 2. 拒絕 text/plain 與 application/x-www-form-urlencoded 簡單跨站表單 POST，且不扣配額
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", ""} {
		req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":"hi"}`))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("Content-Type %q status = %d, want 415", ct, rec.Code)
		}
	}

	// 3. 跨站未核准 Origin 應回 403 且不消耗訪客配額
	evilReq := newJSONPost("/api/chat", `{"message":"跨站燒額度"}`)
	evilReq.Host = "sideeye.example"
	evilReq.Header.Set("Origin", "https://evil.example")
	evilRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site origin status = %d, want 403", evilRec.Code)
	}

	// 確認配額完好無損
	snap := srv.limiter.Snapshot(ClientIP(evilReq, false), fixedNow)
	if snap.IPRemaining != 5 {
		t.Fatalf("rejected requests should not consume IP quota, remaining = %d, want 5", snap.IPRemaining)
	}

	// 4. 同源 Origin 與白名單 Origin 均可正常通過
	sameOriginReq := newJSONPost("/api/chat", `{"message":"同源請求"}`)
	sameOriginReq.Host = "sideeye.example"
	sameOriginReq.Header.Set("Origin", "https://sideeye.example")
	sameOriginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(sameOriginRec, sameOriginReq)
	if sameOriginRec.Code != http.StatusOK {
		t.Fatalf("same-origin status = %d, want 200", sameOriginRec.Code)
	}

	allowedOriginReq := newJSONPost("/api/chat", `{"message":"白名單來源"}`)
	allowedOriginReq.Host = "sideeye.example"
	allowedOriginReq.Header.Set("Origin", "https://allowed.example")
	allowedOriginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(allowedOriginRec, allowedOriginReq)
	if allowedOriginRec.Code != http.StatusOK {
		t.Fatalf("allowed origin status = %d, want 200", allowedOriginRec.Code)
	}
}

func TestClientIPTrustBoundary(t *testing.T) {
	// 1. 非受信任公網 Peer（RemoteAddr=198.51.100.1）即使開啟 TrustProxy 與 TrustCFHeader，也絕不可偽造標頭
	untrusted := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	untrusted.RemoteAddr = "198.51.100.1:41234"
	untrusted.Header.Set("CF-Connecting-IP", "6.6.6.6")
	untrusted.Header.Set("X-Forwarded-For", "6.6.6.6")
	if got := ClientIPWithOptions(untrusted, true, true, defaultTrustedProxyPrefixes()); got != "198.51.100.1" {
		t.Fatalf("untrusted peer with CF-Connecting-IP = %q, want 198.51.100.1", got)
	}
	if got := ClientIP(untrusted, false); got != "198.51.100.1" {
		t.Fatalf("trustProxy=false IP = %q, want 198.51.100.1", got)
	}

	// 2. 受信任代理（127.0.0.1）：未開 TrustCFHeader 時忽略 CF-Connecting-IP，取 XFF 最右端非代理 IP
	nginxReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	nginxReq.RemoteAddr = "127.0.0.1:41234"
	nginxReq.Header.Set("CF-Connecting-IP", "6.6.6.6")
	nginxReq.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9, 10.0.0.1")
	if got := ClientIPWithOptions(nginxReq, true, false, defaultTrustedProxyPrefixes()); got != "203.0.113.9" {
		t.Fatalf("pure nginx peer ignoring CF header = %q, want 203.0.113.9", got)
	}

	// 3. 受信任代理 + 明確開啟 TrustCFHeader（Cloudflare + Nginx）：採信 CF-Connecting-IP
	if got := ClientIPWithOptions(nginxReq, true, true, defaultTrustedProxyPrefixes()); got != "6.6.6.6" {
		t.Fatalf("trusted peer with TrustCFHeader=true = %q, want 6.6.6.6", got)
	}

	// 4. 帶 zone 的 link-local / loopback 代理 peer 經 WithZone("") 後仍正確命中受信任前綴
	zonedPeer := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	zonedPeer.RemoteAddr = "[fe80::1%en0]:41234"
	zonedPeer.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.44")
	if got := ClientIP(zonedPeer, true); got != "203.0.113.44" {
		t.Fatalf("zoned trusted proxy peer = %q, want 203.0.113.44", got)
	}
}

func TestIPv6ZoneStrippingAndSlash64Bucketing(t *testing.T) {
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)

	// 1. 帶不同 zone 的同位址（2001:db8::1%a 與 2001:db8::1%b）與同 /64 輪換尾碼必須共用同一個限流桶
	if a, b := RateLimitKey("2001:db8::1%a"), RateLimitKey("2001:db8::1%b"); a != "2001:db8::/64" || a != b {
		t.Fatalf("zoned IPv6 keys = %q vs %q, want both 2001:db8::/64", a, b)
	}
	if a, b := RateLimitKey("2001:db8:abcd:1234::1"), RateLimitKey("2001:db8:abcd:1234:ffff:eeee:dddd:cccc"); a != b || a != "2001:db8:abcd:1234::/64" {
		t.Fatalf("same /64 keys = %q vs %q", a, b)
	}
	if RateLimitKey("2001:db8:abcd:1235::1") == RateLimitKey("2001:db8:abcd:1234::1") {
		t.Fatal("different /64 prefixes should not collide")
	}
	// IPv4 維持精確 /32，且 IPv4-mapped IPv6 歸一至同一個 IPv4 桶
	if RateLimitKey("203.0.113.1") == RateLimitKey("203.0.113.2") {
		t.Fatal("different IPv4 addresses should not collide")
	}
	if RateLimitKey("::ffff:203.0.113.1") != "203.0.113.1" {
		t.Fatalf("IPv4-mapped key = %q, want 203.0.113.1", RateLimitKey("::ffff:203.0.113.1"))
	}

	// 2. DailyLimiter：2001:db8::1%a、2001:db8::1%b、2001:db8::dead:beef 共用同 1 格且達上限即攔截
	dl := NewDailyLimiter(2, 50)
	dl.maxIPs = 2
	if _, d := dl.AllowAndConsume("2001:db8::1%a", now); d != QuotaAllowed {
		t.Fatalf("daily 1 denied: %q", d)
	}
	if _, d := dl.AllowAndConsume("2001:db8::1%b", now); d != QuotaAllowed {
		t.Fatalf("daily 2 denied: %q", d)
	}
	if _, d := dl.AllowAndConsume("2001:db8::dead:beef", now); d != QuotaIPExceeded {
		t.Fatalf("daily 3 = %q, want ip_quota_exceeded", d)
	}
	if len(dl.ipUsed) != 1 {
		t.Fatalf("daily tracked buckets = %d, want 1", len(dl.ipUsed))
	}

	// 3. MinuteLimiter（/api/replay）同樣歸一 zone 與 /64
	ml := NewMinuteLimiter(2)
	if !ml.Allow("2001:db8::1%a", now) || !ml.Allow("2001:db8::1%b", now) {
		t.Fatal("minute limiter should allow first 2 calls")
	}
	if ml.Allow("2001:db8::9999", now) {
		t.Fatal("minute limiter should block 3rd call in same /64")
	}
	if len(ml.ipUsed) != 1 {
		t.Fatalf("minute tracked buckets = %d, want 1", len(ml.ipUsed))
	}
}

func TestNginxForwardedHostOriginValidation(t *testing.T) {
	fixedNow := time.Date(2026, 12, 8, 2, 30, 0, 0, time.UTC)
	srv, err := NewServer(Config{
		LLM:              &mockSandboxLLM{},
		IPDailyLimit:     10,
		GlobalDailyLimit: 50,
		TrustProxy:       true,
		Now:              func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 1. Nginx 預設 proxy_pass（Host=127.0.0.1:8080）+ 受信任 peer + X-Forwarded-Host 核對同源 Origin -> 200
	okReq := newJSONPost("/api/chat", `{"message":"透過 Nginx 反代"}`)
	okReq.RemoteAddr = "127.0.0.1:52001"
	okReq.Host = "127.0.0.1:8080"
	okReq.Header.Set("Origin", "https://demo.example.com")
	okReq.Header.Set("X-Forwarded-Host", "demo.example.com")
	okRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("nginx forwarded host status = %d, want 200, body = %s", okRec.Code, okRec.Body.String())
	}

	// 2. 帶預設埠 443 的 X-Forwarded-Host 也應正確正規化匹配
	portReq := newJSONPost("/api/chat", `{"message":"預設埠號正規化"}`)
	portReq.RemoteAddr = "127.0.0.1:52002"
	portReq.Host = "127.0.0.1:8080"
	portReq.Header.Set("Origin", "https://demo.example.com")
	portReq.Header.Set("X-Forwarded-Host", "evil.example, demo.example.com:443")
	portRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(portRec, portReq)
	if portRec.Code != http.StatusOK {
		t.Fatalf("nginx forwarded host with :443 status = %d, want 200", portRec.Code)
	}

	// 3. 受信任代理但 Origin 與最右端 X-Forwarded-Host 不符 -> 403
	mismatchReq := newJSONPost("/api/chat", `{"message":"偽造左端 host"}`)
	mismatchReq.RemoteAddr = "127.0.0.1:52003"
	mismatchReq.Host = "127.0.0.1:8080"
	mismatchReq.Header.Set("Origin", "https://evil.example")
	mismatchReq.Header.Set("X-Forwarded-Host", "evil.example, demo.example.com")
	mismatchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusForbidden {
		t.Fatalf("mismatched forwarded host status = %d, want 403", mismatchRec.Code)
	}

	// 4. 非受信任公網 peer 偽造 X-Forwarded-Host -> 403 且不扣配額
	spoofReq := newJSONPost("/api/chat", `{"message":"公網偽造 forwarded host"}`)
	spoofReq.RemoteAddr = "198.51.100.1:52004"
	spoofReq.Host = "127.0.0.1:8080"
	spoofReq.Header.Set("Origin", "https://evil.example")
	spoofReq.Header.Set("X-Forwarded-Host", "evil.example")
	spoofRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusForbidden {
		t.Fatalf("untrusted peer spoofed X-Forwarded-Host status = %d, want 403", spoofRec.Code)
	}
	if rem := srv.limiter.Snapshot("198.51.100.1", fixedNow).IPRemaining; rem != 10 {
		t.Fatalf("rejected untrusted X-Forwarded-Host should not consume quota, rem = %d", rem)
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

	fbReq := newJSONPost("/api/feedback", `{"session_id":"visitor-12345678","action":"archive","scenario_id":"migration-skip","tag":"heads_up"}`)
	fbRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(fbRec, fbReq)
	if fbRec.Code != http.StatusOK {
		t.Fatalf("feedback status = %d, body = %s", fbRec.Code, fbRec.Body.String())
	}

	badReq := newJSONPost("/api/feedback", `{"session_id":"visitor-12345678","action":"archive","extra":"nope"}`)
	badRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", badRec.Code)
	}

	cfg, err := ConfigFromEnv(func(k string) string {
		switch k {
		case "PORT":
			return "9090"
		case "SIDEEYE_WEB_IP_DAILY_LIMIT":
			return "12"
		case "SIDEEYE_WEB_GLOBAL_DAILY_LIMIT":
			return "80"
		case "SIDEEYE_WEB_REPLAY_PER_MIN":
			return "25"
		case "SIDEEYE_WEB_TRUST_PROXY":
			return "true"
		case "SIDEEYE_WEB_TRUST_CF_HEADER":
			return "true"
		case "SIDEEYE_WEB_TRUSTED_PROXIES":
			return "10.0.0.0/8,192.168.1.1"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Addr != ":9090" || cfg.IPDailyLimit != 12 || cfg.GlobalDailyLimit != 80 || cfg.ReplayPerMinLimit != 25 || !cfg.TrustProxy || !cfg.TrustCFHeader || len(cfg.TrustedProxyPrefixes) != 2 || cfg.LLM != nil {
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

	panicHandler := srv.recoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	pRec := httptest.NewRecorder()
	panicHandler.ServeHTTP(pRec, newJSONPost("/api/chat", `{}`))
	if pRec.Code != http.StatusOK {
		t.Fatalf("panic recovery status = %d, want 200 degraded JSON", pRec.Code)
	}
	if !strings.Contains(pRec.Body.String(), `"degraded":true`) {
		t.Fatalf("panic recovery body = %s", pRec.Body.String())
	}
}
