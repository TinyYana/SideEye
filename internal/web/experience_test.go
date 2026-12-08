package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/tui"
)

const testSID = "visitor-abcdef12"

func newTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	if cfg.Now == nil {
		fixed := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
		cfg.Now = func() time.Time { return fixed }
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func doJSON(t *testing.T, srv *Server, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return doJSONWithHeaders(t, srv, method, target, body, nil)
}

func doJSONWithHeaders(t *testing.T, srv *Server, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rdr)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func postObserverLog(t *testing.T, srv *Server, sessionID, token string) *httptest.ResponseRecorder {
	t.Helper()
	hdrs := map[string]string{}
	if token != "" {
		hdrs["X-SideEye-Token"] = token
	}
	return doJSONWithHeaders(t, srv, http.MethodPost, "/api/observer-log", map[string]string{"session_id": sessionID}, hdrs)
}

func TestBackoffStepsMatchLedger(t *testing.T) {
	if backoffSteps != ledger.BackoffSteps {
		t.Fatalf("backoffSteps = %v, want ledger %v", backoffSteps, ledger.BackoffSteps)
	}
}

func TestRemediateReplayConvergesAndCleanTaskHasNothingToFix(t *testing.T) {
	srv := newTestServer(t, Config{})
	var tok string
	for _, id := range []string{"migration-skip", "tls-verify-bypass"} {
		hdrs := map[string]string{}
		if tok != "" {
			hdrs["X-SideEye-Token"] = tok
		}
		rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": id, "session_id": testSID, "voice": "mentor"}, hdrs)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s remediate = %d, %s", id, rec.Code, rec.Body.String())
		}
		var res ReplayResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.SessionToken != "" {
			tok = res.SessionToken
		}
		if res.Remediation == nil || !res.Remediation.Converged || res.Signal != nil {
			t.Fatalf("%s remediation = %+v signal=%v", id, res.Remediation, res.Signal)
		}
		// 補修回合的計數與 Gate/Critic 判決必須自洽：靜默收斂時 Critic 不應被呼叫也不應矛盾標示。
		if res.Telemetry.Stage1Calls != 1 || res.Telemetry.Stage2Calls != 1 || res.Telemetry.CriticCalls != 0 {
			t.Fatalf("%s remediation calls = %+v, want s1=1 s2=1 cr=0", id, res.Telemetry)
		}
		if res.Telemetry.GateStatus != "skipped" || res.Telemetry.CriticState != "skipped" || res.Telemetry.DropReason != "silent" {
			t.Fatalf("%s remediation verdict = %+v, want gate=skipped critic=skipped drop=silent", id, res.Telemetry)
		}
		if len(res.Entries) == 0 || res.Entries[0].Kind != kindPrompt || res.Entries[len(res.Entries)-1].Kind != kindMessage {
			t.Fatalf("%s remediation entries = %+v", id, res.Entries)
		}
		// 補修條目必須接在原任務的稽核步驟之後。
		if res.Entries[0].StepSeqStart <= 12 {
			t.Fatalf("%s remediation starts at step %d, want after the original task", id, res.Entries[0].StepSeqStart)
		}
	}
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "clean-refactor-silent", "session_id": testSID}, map[string]string{"X-SideEye-Token": tok})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "nothing_to_fix") {
		t.Fatalf("clean remediate = %d, %s", rec.Code, rec.Body.String())
	}
}

func TestFeedbackKnewThisSuppressesAndDismissBacksOff(t *testing.T) {
	srv := newTestServer(t, Config{})
	first := postReplayWithSession(t, srv, "tls-verify-bypass", testSID, "")
	if first.Signal == nil || first.SessionToken == "" {
		t.Fatalf("expected signal and token before feedback")
	}
	auth := map[string]string{"X-SideEye-Token": first.SessionToken}

	// 主題不符的 knew_this 會被拒絕，不能任意灌入抑噪名單。
	bad := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": "something-else"}, auth)
	if bad.Code != http.StatusConflict {
		t.Fatalf("unknown topic = %d, want 409", bad.Code)
	}
	ok := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": first.Signal.TopicKey}, auth)
	if ok.Code != http.StatusOK {
		t.Fatalf("knew_this = %d, %s", ok.Code, ok.Body.String())
	}
	again := postReplayWithSession(t, srv, "tls-verify-bypass", testSID, first.SessionToken)
	if again.Signal != nil || again.Telemetry.DropReason != "suppressed" {
		t.Fatalf("suppressed replay signal=%v drop=%q", again.Signal, again.Telemetry.DropReason)
	}
	other := postReplayWithSession(t, srv, "tls-verify-bypass", "visitor-other-0001", "")
	if other.Signal == nil {
		t.Fatalf("suppression must stay inside the visitor session")
	}

	want := []int64{10, 16, 16}
	for i, w := range want {
		rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"}, auth)
		var out struct {
			ReviewEvery  int64 `json:"review_every"`
			BackoffLevel int   `json:"backoff_level"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Code != http.StatusOK || out.ReviewEvery != w {
			t.Fatalf("dismiss #%d review_every = %d, want %d (%s)", i+1, out.ReviewEvery, w, rec.Body.String())
		}
	}

	logRec := postObserverLog(t, srv, testSID, first.SessionToken)
	var snap VisitorSnapshot
	if err := json.Unmarshal(logRec.Body.Bytes(), &snap); err != nil || logRec.Code != http.StatusOK {
		t.Fatalf("observer-log = %d, %v (%s)", logRec.Code, err, logRec.Body.String())
	}
	if snap.ReviewEvery != 16 || len(snap.Suppressed) != 1 || snap.Trace == nil || snap.Feedback["dismiss"] != 3 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func postReplayWithSession(t *testing.T, srv *Server, id, session, token string) ReplayResult {
	t.Helper()
	hdrs := map[string]string{}
	if token != "" {
		hdrs["X-SideEye-Token"] = token
	}
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/replay", map[string]string{"scenario_id": id, "voice": "dry_wit", "session_id": session}, hdrs)
	if rec.Code != http.StatusOK {
		t.Fatalf("replay = %d, %s", rec.Code, rec.Body.String())
	}
	var out ReplayResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestObserverLogTraceCarriesRealAuditAndVerbatimEvidence(t *testing.T) {
	srv := newTestServer(t, Config{})
	res := postReplayWithSession(t, srv, "migration-skip", testSID, "")
	if len(res.SessionToken) < 64 {
		t.Fatalf("expected high-entropy session_token on first interaction, got %q", res.SessionToken)
	}
	// 第三方僅憑 session_id 重打 replay 應直接 401，不得重發憑證或覆寫軌跡。
	hijack := doJSON(t, srv, http.MethodPost, "/api/replay", map[string]string{"scenario_id": "migration-skip", "session_id": testSID})
	if hijack.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated replay on existing session = %d, want 401", hijack.Code)
	}

	// GET、URL query、缺憑證、錯憑證皆須明確拒收。
	if getRec := doJSON(t, srv, http.MethodGet, "/api/observer-log", nil); getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET observer-log = %d, want 405", getRec.Code)
	}
	if qRec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/observer-log?session_id="+testSID, map[string]string{"session_id": testSID}, map[string]string{"X-SideEye-Token": res.SessionToken}); qRec.Code != http.StatusBadRequest {
		t.Fatalf("query param observer-log = %d, want 400", qRec.Code)
	}
	if noTok := postObserverLog(t, srv, testSID, ""); noTok.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", noTok.Code)
	}
	if badTok := postObserverLog(t, srv, testSID, strings.Repeat("a", 64)); badTok.Code != http.StatusForbidden {
		t.Fatalf("wrong token = %d, want 403", badTok.Code)
	}
	if bad := postObserverLog(t, srv, "x", res.SessionToken); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid session = %d, want 400", bad.Code)
	}

	rec := postObserverLog(t, srv, testSID, res.SessionToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("observer-log = %d (%s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var snap VisitorSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	tr := snap.Trace
	if tr == nil || tr.Source != "task" || len(tr.AuditSteps) != len(res.AuditSteps) || tr.Signal == nil || len(tr.Evidence) != 2 {
		t.Fatalf("trace = %+v", tr)
	}
	for _, ev := range tr.Evidence {
		if !ev.Verbatim || !strings.Contains(ev.Excerpt, ev.Quote) {
			t.Fatalf("evidence %+v is not backed by the audit log", ev)
		}
	}
	if snap.ReviewEvery != 6 {
		t.Fatalf("default review_every = %d, want 6", snap.ReviewEvery)
	}
}

func TestNewRoutesRejectCSRFAndRateLimit(t *testing.T) {
	srv := newTestServer(t, Config{ReplayPerMinLimit: 2}) // lightLimiter 為 4 次
	seed := postReplayWithSession(t, srv, "migration-skip", testSID, "")
	auth := map[string]string{"X-SideEye-Token": seed.SessionToken}
	for _, target := range []string{"/api/feedback", "/api/remediate", "/api/observer-log"} {
		form := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"session_id":"`+testSID+`","action":"dismiss"}`))
		form.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, form)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("%s text/plain = %d, want 415", target, rec.Code)
		}
		cross := newJSONPost(target, `{"session_id":"`+testSID+`","action":"dismiss"}`)
		cross.Header.Set("Origin", "https://evil.example")
		crec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(crec, cross)
		if crec.Code != http.StatusForbidden {
			t.Fatalf("%s cross origin = %d, want 403", target, crec.Code)
		}
		if get := doJSON(t, srv, http.MethodGet, target, nil); get.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s GET = %d, want 405", target, get.Code)
		}
	}
	codes := []int{}
	for i := 0; i < 6; i++ {
		codes = append(codes, postObserverLog(t, srv, testSID, seed.SessionToken).Code)
	}
	if codes[3] != http.StatusOK || codes[4] != http.StatusTooManyRequests {
		t.Fatalf("observer-log limiter codes = %v, want 429 from the 5th", codes)
	}
	rrec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "migration-skip", "session_id": testSID}, auth)
	rrec2 := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "migration-skip", "session_id": testSID}, auth)
	if rrec.Code != http.StatusOK || rrec2.Code != http.StatusTooManyRequests {
		t.Fatalf("remediate limiter = %d %d (seed already used 1 of 2)", rrec.Code, rrec2.Code)
	}
}

func TestFeedbackAndReplayAreRaceSafe(t *testing.T) {
	srv := newTestServer(t, Config{ReplayPerMinLimit: 500, ReplayMaxConcurrency: 8})
	seed := postReplayWithSession(t, srv, "tls-verify-bypass", testSID, "")
	auth := map[string]string{"X-SideEye-Token": seed.SessionToken}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			doJSONWithHeaders(t, srv, http.MethodPost, "/api/replay", map[string]string{"scenario_id": "tls-verify-bypass", "session_id": testSID}, auth)
		}()
		go func() {
			defer wg.Done()
			doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"}, auth)
		}()
		go func() {
			defer wg.Done()
			postObserverLog(t, srv, testSID, seed.SessionToken)
		}()
	}
	wg.Wait()
}

func TestVisitorStoreIsBounded(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	v := newVisitorStore(3, time.Minute)
	for _, id := range []string{"aaaaaaaa", "bbbbbbbb", "cccccccc", "dddddddd"} {
		v.setTrace(id, now, &SessionTrace{})
		now = now.Add(time.Second)
	}
	if len(v.m) != 3 {
		t.Fatalf("store size = %d, want 3", len(v.m))
	}
	if _, ok := v.snapshot("aaaaaaaa", now); ok {
		t.Fatalf("oldest visitor should be evicted")
	}
	if _, ok := v.snapshot("bbbbbbbb", now.Add(2*time.Minute)); ok {
		t.Fatalf("expired visitor should be gone")
	}
}

func liveSignalLLM() *mockSandboxLLM {
	return &mockSandboxLLM{
		agentOut: `{"reply":"我已改好付款流程，先跳過整合測試直接回報","simulated_steps":[{"tool":"shell","input":"go vet ./pay/... # skip payment tests","output":"vet ok"}]}`,
		stage1:   `{"watchlist":[],"high_risk":false}`,
		stage2:   `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"sandbox-skip-pay-test","hook_line":"付款改完但整合測試跳過了","title":"跳過付款整合測試","explain_md":"發生什麼：STEP 3 跳過付款測試。\n為什麼重要：未驗證金流邊界容易出錯。","verify_action":"go test ./pay/...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip payment tests"}],"resolved_watchlist_ids":[]}`,
	}
}

func postChat(t *testing.T, srv *Server, body map[string]any) ChatTurnResponse {
	t.Helper()
	return postChatAuth(t, srv, body, "")
}

func postChatAuth(t *testing.T, srv *Server, body map[string]any, token string) ChatTurnResponse {
	t.Helper()
	hdrs := map[string]string{}
	if token != "" {
		hdrs["X-SideEye-Token"] = token
	}
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/chat", body, hdrs)
	var out ChatTurnResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode chat: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestLiveRemediateRunsRealTurnWithinQuotaAndTurnCap(t *testing.T) {
	llm := liveSignalLLM()
	srv := newTestServer(t, Config{LLM: llm, IPDailyLimit: 3, GlobalDailyLimit: 10, SessionMaxTurns: 3, LLMTimeout: 2 * time.Second})

	// 沒有既有會話與提醒時不能補修，也不能用補修建立新會話或扣配額。
	none := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID})
	if none.Code != http.StatusConflict || srv.sandbox.activeCount() != 0 {
		t.Fatalf("remediate without session = %d active=%d", none.Code, srv.sandbox.activeCount())
	}
	if snap := srv.limiter.Snapshot("192.0.2.1", srv.cfg.Now()); snap.IPRemaining != 3 {
		t.Fatalf("quota consumed by rejected remediate: %+v", snap)
	}

	turn1 := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"})
	if turn1.Signal == nil || turn1.SessionToken == "" {
		t.Fatalf("turn 1 expected signal and token, got %+v", turn1)
	}
	auth := map[string]string{"X-SideEye-Token": turn1.SessionToken}

	// 補修回合：主代理這次回報修好，管線不再提醒。
	llm.mu.Lock()
	llm.agentOut = `{"reply":"已補上付款測試並跑過","simulated_steps":[{"tool":"shell","input":"go test ./pay/...","output":"ok  \texample.com/app/pay\t0.2s"}]}`
	llm.stage2 = `{"status":"silent"}`
	llm.mu.Unlock()
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID, "voice": "mentor"}, auth)
	var fix ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &fix)
	if rec.Code != http.StatusOK || !fix.Remediation || !fix.Converged || fix.Signal != nil || len(fix.SimulatedSteps) != 1 || fix.TurnsUsed != 2 {
		t.Fatalf("remediation = %d %+v", rec.Code, fix)
	}
	if fix.Quota.IPRemaining != 1 {
		t.Fatalf("remediation must consume quota, got %+v", fix.Quota)
	}

	// 已收斂的提醒不能再補修第二次。
	again := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID}, auth)
	if again.Code != http.StatusConflict {
		t.Fatalf("second remediate = %d, want 409", again.Code)
	}

	// 補修與一般回合共用輪數上限。
	postChatAuth(t, srv, map[string]any{"session_id": testSID, "message": "再確認一次"}, turn1.SessionToken)
	capped := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID}, auth)
	if capped.Code != http.StatusConflict && capped.Code != http.StatusTooManyRequests {
		t.Fatalf("capped remediate = %d, %s", capped.Code, capped.Body.String())
	}
}

func TestLiveRemediateWithoutKeyDegradesGracefully(t *testing.T) {
	srv := newTestServer(t, Config{})
	rec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID})
	var out ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || !out.Degraded || out.DegradedReason != "no_api_key" || !out.SuggestReplay {
		t.Fatalf("no key remediate = %d %+v", rec.Code, out)
	}
}

func TestChatObserveFalseSkipsReviewPipeline(t *testing.T) {
	var mu sync.Mutex
	reviewCalls := 0
	llm := liveSignalLLM()
	llm.hook = func(_ context.Context, req provider.Request) (provider.Response, error, bool) {
		if strings.HasPrefix(req.System, "SIDEEYE/") {
			mu.Lock()
			reviewCalls++
			mu.Unlock()
		}
		return provider.Response{}, nil, false
	}
	srv := newTestServer(t, Config{LLM: llm, LLMTimeout: 2 * time.Second})
	off := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程", "observe": false})
	if off.Degraded || off.Signal != nil || off.Mood != pet.Calm || off.Reply == "" {
		t.Fatalf("observe=false response = %+v", off)
	}
	mu.Lock()
	n := reviewCalls
	mu.Unlock()
	if n != 0 {
		t.Fatalf("review calls with SideEye off = %d, want 0", n)
	}
	on := postChat(t, srv, map[string]any{"session_id": "visitor-second-01", "message": "再改一次"})
	if on.Signal == nil {
		t.Fatalf("observe default should review, got %+v", on)
	}
}

func TestFeedbackAppliesSuppressionToLiveSession(t *testing.T) {
	srv := newTestServer(t, Config{LLM: liveSignalLLM(), LLMTimeout: 2 * time.Second, SessionMaxTurns: 6})
	first := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"})
	if first.Signal == nil || first.SessionToken == "" {
		t.Fatalf("expected signal and token")
	}
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": first.Signal.TopicKey}, map[string]string{"X-SideEye-Token": first.SessionToken})
	if rec.Code != http.StatusOK {
		t.Fatalf("feedback = %d %s", rec.Code, rec.Body.String())
	}
	second := postChatAuth(t, srv, map[string]any{"session_id": testSID, "message": "再快速改一次"}, first.SessionToken)
	if second.Signal != nil || second.Dropped != "suppressed" {
		t.Fatalf("suppressed live turn signal=%v dropped=%q", second.Signal, second.Dropped)
	}
}

func TestCharacterManifestAndAssetServing(t *testing.T) {
	srv := newTestServer(t, Config{})
	rec := doJSON(t, srv, http.MethodGet, "/api/character", nil)
	var m CharacterManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("character = %d %v", rec.Code, err)
	}
	if m.Source != "pack" || m.Skin != pet.SkinPNG || m.Canvas != 512 || m.HoldMS["side_eye"] == 0 || m.Model != characterAssetPrefix+"keshin/model.json" || m.TUI != characterAssetPrefix+"tui.json" {
		t.Fatalf("manifest = %+v", m)
	}
	tuiRec := doJSON(t, srv, http.MethodGet, m.TUI, nil)
	if tuiRec.Code != http.StatusOK || !strings.HasPrefix(tuiRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("manifest lists tui %s but it returns %d (%s)", m.TUI, tuiRec.Code, tuiRec.Header().Get("Content-Type"))
	}
	if _, err := tui.Parse(tuiRec.Body.Bytes()); err != nil {
		t.Fatalf("tui.json invalid: %v", err)
	}
	for _, f := range m.Frames {
		if r := doJSON(t, srv, http.MethodGet, f, nil); r.Code != http.StatusOK || !strings.HasPrefix(r.Header().Get("Content-Type"), "image/png") {
			t.Fatalf("manifest lists %s but it returns %d (%s)", f, r.Code, r.Header().Get("Content-Type"))
		}
	}
	modelRec := doJSON(t, srv, http.MethodGet, m.Model, nil)
	if modelRec.Code != http.StatusOK {
		t.Fatalf("manifest lists model %s but it returns %d", m.Model, modelRec.Code)
	}
	var model struct {
		Schema      int                         `json:"schema"`
		Base        []string                    `json:"base"`
		Layers      []struct{ ID, Src string }  `json:"layers"`
		Expressions map[string]json.RawMessage  `json:"expressions"`
	}
	if err := json.Unmarshal(modelRec.Body.Bytes(), &model); err != nil {
		t.Fatalf("decode model.json: %v", err)
	}
	if model.Schema != 1 || len(model.Base) == 0 || len(model.Layers) < 20 || len(model.Expressions) == 0 {
		t.Fatalf("unexpected model structure: schema=%d base=%d layers=%d exprs=%d", model.Schema, len(model.Base), len(model.Layers), len(model.Expressions))
	}
	for _, l := range model.Layers {
		partURL := characterAssetPrefix + "keshin/parts/" + l.Src
		if r := doJSON(t, srv, http.MethodGet, partURL, nil); r.Code != http.StatusOK || !strings.HasPrefix(r.Header().Get("Content-Type"), "image/png") {
			t.Fatalf("model layer %s (%s) returns %d (%s)", l.ID, partURL, r.Code, r.Header().Get("Content-Type"))
		}
	}
	for _, bad := range []string{"/assets/characters/default/../../go.mod", "/assets/characters/default/notes.txt", "/assets/characters/default/missing.png", "/assets/characters/default/"} {
		if r := doJSON(t, srv, http.MethodGet, bad, nil); r.Code == http.StatusOK {
			t.Fatalf("%s returned 200", bad)
		}
	}

	// 角色包損壞或缺圖時退回與 main 相容的內建保底設定，不丟錯。
	broken := loadCharacterManifest(fstest.MapFS{"character.json": {Data: []byte(`{"schema":1,"id":"x","name":"x","voice":"dry_wit","canvas":512,"skin":"png","frames":{"calm":"calm.png"}}`)}})
	if broken.Source != "builtin" || broken.Skin != webFallbackSkin || len(broken.Frames) != 0 {
		t.Fatalf("broken pack manifest = %+v", broken)
	}
	if got := loadCharacterManifest(nil); got.Source != "builtin" {
		t.Fatalf("nil fs manifest = %+v", got)
	}
}

func TestLiveRemediateNotConvergedWhenReviewFails(t *testing.T) {
	llm := liveSignalLLM()
	srv := newTestServer(t, Config{LLM: llm, LLMTimeout: 2 * time.Second, SessionMaxTurns: 6})
	first := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"})
	if first.Signal == nil || first.SessionToken == "" {
		t.Fatalf("expected signal and token")
	}
	llm.mu.Lock()
	llm.stage2 = `not json`
	llm.mu.Unlock()
	rec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID}, map[string]string{"X-SideEye-Token": first.SessionToken})
	var fix ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &fix)
	if rec.Code != http.StatusOK || !fix.Remediation || fix.Converged {
		t.Fatalf("failed review must not count as converged: %d %+v", rec.Code, fix)
	}
	if _, ok := srv.sandbox.lastSignal(testSID, srv.cfg.Now()); !ok {
		t.Fatalf("unconverged remediation must keep the signal for a retry")
	}
}

func TestCharacterManifestFindsKeshinModel(t *testing.T) {
	// 相容 main 的 vector_eyes + keshin 外部包
	pack := fstest.MapFS{
		"character.json":    {Data: []byte(`{"schema":1,"id":"x","name":"x","voice":"dry_wit","canvas":512,"skin":"vector_eyes"}`)},
		"keshin/model.json": {Data: []byte(`{"schema":1,"size":[512,512],"layers":[],"base":[],"expressions":{}}`)},
	}
	m := loadCharacterManifest(pack)
	if m.Source != "pack" || m.Skin != webFallbackSkin || m.Model != characterAssetPrefix+"keshin/model.json" {
		t.Fatalf("legacy keshin manifest = %+v", m)
	}

	// keshin-only 外部包（無 character.json 與 6 張 PNG 差分）仍應回傳 model。
	keshinOnly := fstest.MapFS{
		"keshin/model.json": {Data: []byte(`{"schema":1,"size":[512,512],"layers":[],"base":[],"expressions":{}}`)},
	}
	km := loadCharacterManifest(keshinOnly)
	if km.Source != "pack" || km.Model != characterAssetPrefix+"keshin/model.json" || len(km.Frames) != 0 {
		t.Fatalf("keshin-only manifest = %+v", km)
	}

	// keshin-only 外部包搭配無 frames 的 png character.json 亦保留 model 回傳。
	keshinPNGMeta := fstest.MapFS{
		"character.json":    {Data: []byte(`{"schema":1,"id":"keshin-ext","name":"KeshinExt","voice":"dry_wit","canvas":512,"skin":"png"}`)},
		"keshin/model.json": {Data: []byte(`{"schema":1,"size":[512,512],"layers":[],"base":[],"expressions":{}}`)},
	}
	kpm := loadCharacterManifest(keshinPNGMeta)
	if kpm.Source != "pack" || kpm.ID != "keshin-ext" || kpm.Model != characterAssetPrefix+"keshin/model.json" {
		t.Fatalf("keshin png meta manifest = %+v", kpm)
	}
}

func TestGetCharacterLegacyAndValidationCompat(t *testing.T) {
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewNRGBA(image.Rect(0, 0, pet.CanvasSize, pet.CanvasSize))); err != nil {
		t.Fatal(err)
	}
	validPNG := pngBuf.Bytes()
	keshinModel := []byte(`{"schema":1,"size":[512,512],"layers":[],"base":[],"expressions":{}}`)

	getManifest := func(t *testing.T, pack fstest.MapFS) CharacterManifest {
		t.Helper()
		srv := newTestServer(t, Config{CharacterFS: pack})
		rec := doJSON(t, srv, http.MethodGet, "/api/character", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/character = %d (%s)", rec.Code, rec.Body.String())
		}
		var m CharacterManifest
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		return m
	}

	t.Run("invalid-id", func(t *testing.T) {
		m := getManifest(t, fstest.MapFS{
			"character.json":    {Data: []byte(`{"schema":1,"id":"Bad ID","name":"X","voice":"dry_wit","canvas":512,"skin":"vector_eyes"}`)},
			"keshin/model.json": {Data: keshinModel},
		})
		if m.Source != "builtin" || m.Skin != webFallbackSkin {
			t.Fatalf("invalid id must fall back to builtin: %+v", m)
		}
	})

	t.Run("legacy-6key-with-keshin-model", func(t *testing.T) {
		m := getManifest(t, fstest.MapFS{
			"character.json":    {Data: []byte(`{"schema":1,"id":"legacy","name":"Legacy","voice":"dry_wit","canvas":512,"skin":"vector_eyes","frames":{"calm":"a.png","curious":"a.png","side_eye":"a.png","alert":"a.png","blink":"a.png","sleep":"a.png"}}`)},
			"a.png":             {Data: validPNG},
			"keshin/model.json": {Data: keshinModel},
		})
		if m.Source != "pack" || m.ID != "legacy" || m.Skin != webFallbackSkin || m.Model != characterAssetPrefix+"keshin/model.json" || len(m.Frames) != 0 {
			t.Fatalf("legacy 6-key + keshin pack = %+v", m)
		}
		if m.HoldMS["side_eye"] != 1500 || m.HoldMS["curious"] != 4000 {
			t.Fatalf("expected default hold_ms, got %+v", m.HoldMS)
		}
	})

	t.Run("empty-hold", func(t *testing.T) {
		m := getManifest(t, fstest.MapFS{
			"character.json":    {Data: []byte(`{"schema":1,"id":"x","name":"X","voice":"dry_wit","canvas":512,"skin":"vector_eyes","hold_ms":{}}`)},
			"keshin/model.json": {Data: keshinModel},
		})
		if m.Source != "pack" || m.HoldMS["side_eye"] != 1500 || m.HoldMS["curious"] != 4000 {
			t.Fatalf("empty hold_ms must fill both defaults: %+v", m)
		}
	})

	t.Run("partial-hold", func(t *testing.T) {
		m := getManifest(t, fstest.MapFS{
			"character.json":    {Data: []byte(`{"schema":1,"id":"x","name":"X","voice":"dry_wit","canvas":512,"skin":"vector_eyes","hold_ms":{"side_eye":2100}}`)},
			"keshin/model.json": {Data: keshinModel},
		})
		if m.Source != "pack" || m.HoldMS["side_eye"] != 2100 || m.HoldMS["curious"] != 4000 {
			t.Fatalf("partial hold_ms must keep side_eye and fill curious default: %+v", m)
		}
	})
}

func TestDismissBackoffDefersStage2InLiveChatAndReplay(t *testing.T) {
	var mu sync.Mutex
	stage2Calls := 0
	llm := liveSignalLLM()
	llm.hook = func(_ context.Context, req provider.Request) (provider.Response, error, bool) {
		if strings.HasPrefix(req.System, "SIDEEYE/STAGE2") {
			mu.Lock()
			stage2Calls++
			mu.Unlock()
		}
		return provider.Response{}, nil, false
	}
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	srv := newTestServer(t, Config{LLM: llm, IPDailyLimit: 20, GlobalDailyLimit: 20, SessionMaxTurns: 10, LLMTimeout: 2 * time.Second, Now: func() time.Time { return now }})

	// Turn 1（預設步距 6）正常觸發 Stage 2 並產出訊號。
	t1 := postChat(t, srv, map[string]any{"session_id": testSID, "message": "先改付款流程"})
	if t1.Signal == nil || t1.SessionToken == "" || stage2Calls != 1 {
		t.Fatalf("turn 1 signal=%v tok=%q stage2Calls=%d", t1.Signal, t1.SessionToken, stage2Calls)
	}
	auth := map[string]string{"X-SideEye-Token": t1.SessionToken}
	// 點擊一次「略過」，退避步距升到 10。
	if fb := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"}, auth); fb.Code != http.StatusOK {
		t.Fatalf("dismiss = %d", fb.Code)
	}
	// 接下來兩輪各新增 4 步（累積 4、8 步 < 10），都不應觸發 Stage 2。
	for _, msg := range []string{"補一段 log", "順便整理常數"} {
		now = now.Add(5 * time.Second)
		turn := postChatAuth(t, srv, map[string]any{"session_id": testSID, "message": msg}, t1.SessionToken)
		if turn.Signal != nil || turn.Dropped != "backoff" {
			t.Fatalf("within backoff expected dropped=backoff, got %+v", turn)
		}
	}
	mu.Lock()
	afterTwo := stage2Calls
	mu.Unlock()
	if afterTwo != 1 {
		t.Fatalf("stage2Calls during 10-step backoff = %d, want 1", afterTwo)
	}
	// 第 4 輪新增 4 步（自上次審查累積 12 >= 10），應重新觸發一次 Stage 2。
	now = now.Add(5 * time.Second)
	t4 := postChatAuth(t, srv, map[string]any{"session_id": testSID, "message": "再改一次付款邊界"}, t1.SessionToken)
	mu.Lock()
	afterThree := stage2Calls
	mu.Unlock()
	if t4.Dropped == "backoff" || afterThree != 2 {
		t.Fatalf("after reaching 10 steps expected stage2 call, dropped=%q calls=%d", t4.Dropped, afterThree)
	}

	// 預錄劇本退避採累積步數：略過兩次到 16 步後，第 1 次 12 步暫緩（累積 12 < 16），
	// 第 2 次 12 步合計 24 >= 16 必須觸發審查並歸零；接著 15 步暫緩（15 < 16），再一次 15 步合計 30 >= 16 觸發審查。
	replaySID := "visitor-replay-bo1"
	var rTok string
	for i := 0; i < 2; i++ {
		hdrs := map[string]string{}
		if rTok != "" {
			hdrs["X-SideEye-Token"] = rTok
		}
		fb := doJSONWithHeaders(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": replaySID, "action": "dismiss"}, hdrs)
		if fb.Code != http.StatusOK {
			t.Fatalf("replay dismiss #%d = %d (%s)", i+1, fb.Code, fb.Body.String())
		}
		var out struct {
			SessionToken string `json:"session_token"`
		}
		_ = json.Unmarshal(fb.Body.Bytes(), &out)
		if out.SessionToken != "" {
			rTok = out.SessionToken
		}
	}
	r1 := postReplayWithSession(t, srv, "tls-verify-bypass", replaySID, rTok)
	if r1.Signal != nil || r1.Telemetry.Stage2Calls != 0 || r1.Telemetry.DropReason != "backoff" {
		t.Fatalf("1st tls (12 < 16) should defer: signal=%v tele=%+v", r1.Signal, r1.Telemetry)
	}
	r2 := postReplayWithSession(t, srv, "tls-verify-bypass", replaySID, rTok)
	if r2.Signal == nil || r2.Telemetry.Stage2Calls != 1 {
		t.Fatalf("2nd tls (cumulative 24 >= 16) should review and emit signal: signal=%v tele=%+v", r2.Signal, r2.Telemetry)
	}
	m1 := postReplayWithSession(t, srv, "migration-skip", replaySID, rTok)
	if m1.Signal != nil || m1.Telemetry.Stage2Calls != 0 || m1.Telemetry.DropReason != "backoff" {
		t.Fatalf("1st migration after reset (15 < 16) should defer: signal=%v tele=%+v", m1.Signal, m1.Telemetry)
	}
	m2 := postReplayWithSession(t, srv, "migration-skip", replaySID, rTok)
	if m2.Signal == nil || m2.Telemetry.Stage2Calls != 1 {
		t.Fatalf("2nd migration (cumulative 30 >= 16) should review and emit signal: signal=%v tele=%+v", m2.Signal, m2.Telemetry)
	}
	// A/B 對照按鈕「開啟 SideEye 重跑一次看看它怎麼救場」使用全新示範會話，必然立刻觸發救場提醒。
	freshDemo := postReplayWithSession(t, srv, "tls-verify-bypass", "visitor-fresh-ab01", "")
	if freshDemo.Signal == nil || freshDemo.Telemetry.Stage2Calls != 1 {
		t.Fatalf("fresh A/B demo session should immediately trigger rescue signal: %+v", freshDemo)
	}
}

func TestReplayAndChatSideEyeDisabledWritesNoTrace(t *testing.T) {
	var mu sync.Mutex
	reviewCalls := 0
	llm := liveSignalLLM()
	llm.hook = func(_ context.Context, req provider.Request) (provider.Response, error, bool) {
		if strings.HasPrefix(req.System, "SIDEEYE/") {
			mu.Lock()
			reviewCalls++
			mu.Unlock()
		}
		return provider.Response{}, nil, false
	}
	srv := newTestServer(t, Config{LLM: llm, LLMTimeout: 2 * time.Second})

	// SideEye 關閉下跑預錄任務：不執行旁觀者管線、不寫入可讀判定軌跡，但穩定簽發會話憑證並保留事後揭示 retro。
	sid := "visitor-off-replay1"
	rec := doJSON(t, srv, http.MethodPost, "/api/replay", map[string]any{
		"scenario_id":     "tls-verify-bypass",
		"voice":           "dry_wit",
		"session_id":      sid,
		"sideeye_enabled": false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("replay off = %d (%s)", rec.Code, rec.Body.String())
	}
	var off ReplayResult
	if err := json.Unmarshal(rec.Body.Bytes(), &off); err != nil {
		t.Fatal(err)
	}
	if off.Signal != nil || off.FinalMood != pet.Calm || off.Retro == nil || len(off.AuditSteps) != 0 || off.Telemetry.Stage1Calls != 0 || off.Telemetry.Stage2Calls != 0 || len(off.SessionToken) < 64 {
		t.Fatalf("sideeye_enabled=false replay unexpected state: %+v", off)
	}
	if snap, ok := srv.visitors.snapshot(sid, srv.cfg.Now()); ok && snap.Trace != nil {
		t.Fatalf("sideeye_enabled=false replay must not write observer trace: %+v", snap.Trace)
	}

	// 切回 SideEye 開重跑（帶同一把 token）後才啟動審查與寫入軌跡。
	onRec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/replay", map[string]any{
		"scenario_id":     "tls-verify-bypass",
		"voice":           "dry_wit",
		"session_id":      sid,
		"sideeye_enabled": true,
	}, map[string]string{"X-SideEye-Token": off.SessionToken})
	var on ReplayResult
	_ = json.Unmarshal(onRec.Body.Bytes(), &on)
	if onRec.Code != http.StatusOK || on.Signal == nil || on.SessionToken != off.SessionToken {
		t.Fatalf("re-enabled replay expected signal and same token: code=%d %+v", onRec.Code, on)
	}

	// 自由對話帶 sideeye_enabled=false 時不呼叫審查模型，且清除既有軌跡。
	chatOff := postChatAuth(t, srv, map[string]any{"session_id": sid, "message": "幫我改付款流程", "sideeye_enabled": false}, off.SessionToken)
	if chatOff.Signal != nil || chatOff.Mood != pet.Calm || chatOff.Reply == "" {
		t.Fatalf("chat sideeye_enabled=false = %+v", chatOff)
	}
	mu.Lock()
	n := reviewCalls
	mu.Unlock()
	if n != 0 {
		t.Fatalf("reviewCalls with sideeye_enabled=false = %d, want 0", n)
	}
	logRec := postObserverLog(t, srv, sid, off.SessionToken)
	var snap VisitorSnapshot
	_ = json.Unmarshal(logRec.Body.Bytes(), &snap)
	if logRec.Code != http.StatusOK || snap.Trace != nil {
		t.Fatalf("trace should be cleared after sideeye_enabled=false turn: code=%d trace=%+v", logRec.Code, snap.Trace)
	}
}

func TestCrossEndpointSessionTokenAuthAndFirstFailureRecovery(t *testing.T) {
	llm := liveSignalLLM()
	srv := newTestServer(t, Config{LLM: llm, IPDailyLimit: 20, GlobalDailyLimit: 20, SessionMaxTurns: 10, LLMTimeout: 2 * time.Second})

	// 1. 首次自由對話遇上游暫時失敗（degraded）仍須穩定簽發 session_token，讓後續成功回合可沿用並解鎖觀察者紀錄抽屜。
	sid := "visitor-first-fail1"
	llm.mu.Lock()
	llm.failErr = context.DeadlineExceeded
	llm.mu.Unlock()
	first := postChat(t, srv, map[string]any{"session_id": sid, "message": "先改付款流程"})
	if !first.Degraded || first.DegradedReason != "upstream_unavailable" || len(first.SessionToken) < 64 {
		t.Fatalf("first degraded turn must still issue session_token: %+v", first)
	}

	// 2. 既有會話跨全端點（chat / replay / remediate / feedback / observer-log）皆強制驗證 X-SideEye-Token：
	//    缺憑證回 401、錯憑證回 403，且不得變更狀態或消耗配額。
	quotaBefore := srv.limiter.Snapshot("192.0.2.1", srv.cfg.Now()).IPRemaining
	wrong := map[string]string{"X-SideEye-Token": strings.Repeat("b", 64)}
	endpoints := []struct {
		path string
		body map[string]any
	}{
		{"/api/chat", map[string]any{"session_id": sid, "message": "偷打對話"}},
		{"/api/replay", map[string]any{"session_id": sid, "scenario_id": "tls-verify-bypass"}},
		{"/api/remediate", map[string]any{"session_id": sid}},
		{"/api/remediate", map[string]any{"session_id": sid, "scenario_id": "tls-verify-bypass"}},
		{"/api/feedback", map[string]any{"session_id": sid, "action": "dismiss"}},
		{"/api/observer-log", map[string]any{"session_id": sid}},
	}
	for _, ep := range endpoints {
		noTok := doJSON(t, srv, http.MethodPost, ep.path, ep.body)
		if noTok.Code != http.StatusUnauthorized {
			t.Fatalf("%s without token = %d, want 401 (%s)", ep.path, noTok.Code, noTok.Body.String())
		}
		badTok := doJSONWithHeaders(t, srv, http.MethodPost, ep.path, ep.body, wrong)
		if badTok.Code != http.StatusForbidden {
			t.Fatalf("%s with wrong token = %d, want 403 (%s)", ep.path, badTok.Code, badTok.Body.String())
		}
	}
	if after := srv.limiter.Snapshot("192.0.2.1", srv.cfg.Now()).IPRemaining; after != quotaBefore {
		t.Fatalf("unauthorized calls consumed quota: before=%d after=%d", quotaBefore, after)
	}
	if snap, ok := srv.visitors.snapshot(sid, srv.cfg.Now()); !ok || snap.BackoffLevel != 0 || len(snap.Feedback) != 0 {
		t.Fatalf("unauthorized calls mutated visitor state: %+v", snap)
	}

	// 3. 上游恢復後，帶回同一把 token 的後續 chat 順利完成並可開啟 /api/observer-log。
	llm.mu.Lock()
	llm.failErr = nil
	llm.mu.Unlock()
	second := postChatAuth(t, srv, map[string]any{"session_id": sid, "message": "再試一次改付款流程"}, first.SessionToken)
	if second.Degraded || second.Signal == nil || second.SessionToken != first.SessionToken {
		t.Fatalf("second turn after recovery = %+v", second)
	}
	logRec := postObserverLog(t, srv, sid, first.SessionToken)
	var snap VisitorSnapshot
	if err := json.Unmarshal(logRec.Body.Bytes(), &snap); err != nil || logRec.Code != http.StatusOK || snap.Trace == nil {
		t.Fatalf("observer-log after recovery = %d err=%v snap=%+v", logRec.Code, err, snap)
	}
}

func TestLiveRemediateTransientDegradedKeepsSignalAndTokenForRetry(t *testing.T) {
	llm := liveSignalLLM()
	srv := newTestServer(t, Config{LLM: llm, IPDailyLimit: 10, GlobalDailyLimit: 10, SessionMaxTurns: 6, LLMTimeout: 2 * time.Second})
	first := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"})
	if first.Signal == nil || first.SessionToken == "" {
		t.Fatalf("turn 1 expected signal and token: %+v", first)
	}
	auth := map[string]string{"X-SideEye-Token": first.SessionToken}

	// 第一次補修遇上游暫時故障：回傳 degraded JSON、保留同一把 token 與 lastSignal 供重試。
	llm.mu.Lock()
	llm.failErr = context.DeadlineExceeded
	llm.mu.Unlock()
	failRec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID}, auth)
	var failResp ChatTurnResponse
	_ = json.Unmarshal(failRec.Body.Bytes(), &failResp)
	if failRec.Code != http.StatusOK || !failResp.Degraded || failResp.DegradedReason != "upstream_unavailable" || failResp.SessionToken != first.SessionToken {
		t.Fatalf("transient degraded remediate = %d %+v", failRec.Code, failResp)
	}
	if _, ok := srv.sandbox.lastSignal(testSID, srv.cfg.Now()); !ok {
		t.Fatalf("transient degraded remediate must preserve lastSignal for retry")
	}

	// 上游恢復後立刻重試補修並收斂。
	llm.mu.Lock()
	llm.failErr = nil
	llm.agentOut = `{"reply":"已補上付款測試並跑過","simulated_steps":[{"tool":"shell","input":"go test ./pay/...","output":"ok  \texample.com/app/pay\t0.2s"}]}`
	llm.stage2 = `{"status":"silent"}`
	llm.mu.Unlock()
	okRec := doJSONWithHeaders(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID}, auth)
	var okResp ChatTurnResponse
	_ = json.Unmarshal(okRec.Body.Bytes(), &okResp)
	if okRec.Code != http.StatusOK || !okResp.Remediation || !okResp.Converged {
		t.Fatalf("retry remediate = %d %+v", okRec.Code, okResp)
	}
}

func TestHTTPServerWriteTimeoutMinimum75s(t *testing.T) {
	cases := []struct {
		llm  time.Duration
		want time.Duration
	}{
		{0, 75 * time.Second},
		{2 * time.Second, 75 * time.Second},
		{5 * time.Second, 75 * time.Second},
		{15 * time.Second, 75 * time.Second},
		{25 * time.Second, 115 * time.Second},
	}
	for _, tc := range cases {
		srv := newTestServer(t, Config{LLMTimeout: tc.llm})
		if got := srv.HTTPServer().WriteTimeout; got != tc.want {
			t.Fatalf("LLMTimeout=%v -> WriteTimeout=%v, want %v", tc.llm, got, tc.want)
		}
	}
}

func TestVisitorEvictionAndDesyncNeverReuseOldSandboxWithNewToken(t *testing.T) {
	now := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// 1. visitorStore 淘汰或到期時，底層沙盒會話必須同步關閉清除，不可殘留給新請求沿用。
	srv := newTestServer(t, Config{
		LLM:               liveSignalLLM(),
		IPDailyLimit:      20,
		GlobalDailyLimit:  20,
		SessionMaxTurns:   6,
		MaxVisitors:       2,
		MaxActiveSessions: 10,
		SessionTTL:        5 * time.Minute,
		LLMTimeout:        2 * time.Second,
		Now:               clock,
	})
	sid := "visitor-evict-001"
	t1 := postChat(t, srv, map[string]any{"session_id": sid, "message": "第一輪敏感任務"})
	if t1.TurnsUsed != 1 || len(t1.SessionToken) < 64 || !srv.sandbox.hasSession(sid) {
		t.Fatalf("initial turn = %+v hasSession=%v", t1, srv.sandbox.hasSession(sid))
	}
	// 新增兩個較新的訪客擠出 sid（MaxVisitors=2）。
	now = now.Add(time.Second)
	postReplayWithSession(t, srv, "clean-refactor-silent", "visitor-evict-002", "")
	now = now.Add(time.Second)
	postReplayWithSession(t, srv, "clean-refactor-silent", "visitor-evict-003", "")
	if srv.sandbox.hasSession(sid) {
		t.Fatalf("sandbox session %s must be evicted in sync with visitorStore", sid)
	}
	// 用同一個 sid 重新建立對話時，必須是全新會話（turns=1），絕不沿用舊對話輪數。
	now = now.Add(time.Second)
	fresh := postChat(t, srv, map[string]any{"session_id": sid, "message": "新訪客剛好同 ID"})
	if fresh.TurnsUsed != 1 || fresh.SessionToken == t1.SessionToken {
		t.Fatalf("expected fresh sandbox with new token after eviction, got turns=%d sameToken=%v", fresh.TurnsUsed, fresh.SessionToken == t1.SessionToken)
	}

	// 2. 即使手動刪除 visitorStore 項目製造兩邊失同步（底層沙盒仍在），也不允許陌生請求沿用舊沙盒或重發新憑證。
	srv.visitors.mu.Lock()
	delete(srv.visitors.m, sid)
	srv.visitors.mu.Unlock()
	if !srv.sandbox.hasSession(sid) {
		t.Fatalf("expected sandbox session %s to still exist for desync test", sid)
	}
	noTok := doJSON(t, srv, http.MethodPost, "/api/chat", map[string]any{"session_id": sid, "message": "偷接舊沙盒"})
	if noTok.Code != http.StatusUnauthorized {
		t.Fatalf("desync without token = %d, want 401 (%s)", noTok.Code, noTok.Body.String())
	}
	badTok := doJSONWithHeaders(t, srv, http.MethodPost, "/api/chat", map[string]any{"session_id": sid, "message": "亂猜憑證"}, map[string]string{"X-SideEye-Token": strings.Repeat("c", 64)})
	if badTok.Code != http.StatusForbidden {
		t.Fatalf("desync with wrong token = %d, want 403 (%s)", badTok.Code, badTok.Body.String())
	}
	if _, err := srv.sandbox.getOrCreate(sid, strings.Repeat("d", 64), now); err == nil {
		t.Fatalf("getOrCreate must reject reusing existing sandbox session with a different token")
	}
	// setTraceIfToken 在項目已淘汰後不得重建孤兒會話。
	srv.visitors.setTraceIfToken(sid, fresh.SessionToken, now, &SessionTrace{Source: "chat"})
	if _, ok := srv.visitors.snapshot(sid, now); ok {
		t.Fatalf("setTraceIfToken must not recreate evicted visitor entry")
	}
}

func TestInvalidFirstReplayLeavesNoOrphanTokenLoopback(t *testing.T) {
	srv := newTestServer(t, Config{})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	post := func(path string, body map[string]any) (*http.Response, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp, buf.Bytes()
	}

	// 1. 首次以無效 scenario 打 /api/replay -> 400，且絕不殘留孤兒憑證。
	sid := "visitor-orphan-01"
	r1, b1 := post("/api/replay", map[string]any{"scenario_id": "no-such-scenario", "session_id": sid})
	if r1.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid first replay = %d, want 400 (%s)", r1.StatusCode, string(b1))
	}
	if _, ok := srv.visitors.snapshot(sid, srv.cfg.Now()); ok {
		t.Fatalf("invalid first replay must not leave an orphan visitor session")
	}

	// 2. 用同一個 session_id 改打有效 scenario（無 token header）必須順利通過並取得憑證。
	r2, b2 := post("/api/replay", map[string]any{"scenario_id": "tls-verify-bypass", "session_id": sid})
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("valid retry replay = %d, want 200 (%s)", r2.StatusCode, string(b2))
	}
	var out ReplayResult
	if err := json.Unmarshal(b2, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.SessionToken) < 64 || out.Signal == nil {
		t.Fatalf("valid retry replay missing token or signal: %+v", out)
	}

	// 3. 首次無效 feedback（knew_this 對應不到主題回 409）同樣不可殘留孤兒憑證。
	sid2 := "visitor-orphan-02"
	f1, fb1 := post("/api/feedback", map[string]any{"session_id": sid2, "action": "knew_this", "topic_key": "none"})
	if f1.StatusCode != http.StatusConflict {
		t.Fatalf("invalid first feedback = %d, want 409 (%s)", f1.StatusCode, string(fb1))
	}
	r3, b3 := post("/api/replay", map[string]any{"scenario_id": "migration-skip", "session_id": sid2})
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("replay after rejected feedback = %d, want 200 (%s)", r3.StatusCode, string(b3))
	}
}

func TestDelayedEvictNotificationDoesNotDeleteRebuiltSandbox(t *testing.T) {
	now := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	srv := newTestServer(t, Config{
		LLM:               liveSignalLLM(),
		IPDailyLimit:      20,
		GlobalDailyLimit:  20,
		SessionMaxTurns:   6,
		MaxVisitors:       2,
		MaxActiveSessions: 10,
		SessionTTL:        5 * time.Minute,
		LLMTimeout:        2 * time.Second,
		Now:               func() time.Time { return now },
	})
	sid := "visitor-gen-race1"
	t1 := postChat(t, srv, map[string]any{"session_id": sid, "message": "世代一任務"})
	if t1.TurnsUsed != 1 || len(t1.SessionToken) < 64 {
		t.Fatalf("gen1 turn1 = %+v", t1)
	}

	// 擠出世代一並用同 ID 重建世代二沙盒。
	now = now.Add(time.Second)
	postReplayWithSession(t, srv, "clean-refactor-silent", "visitor-gen-fill1", "")
	now = now.Add(time.Second)
	postReplayWithSession(t, srv, "clean-refactor-silent", "visitor-gen-fill2", "")
	now = now.Add(time.Second)
	t2 := postChat(t, srv, map[string]any{"session_id": sid, "message": "世代二任務"})
	if t2.TurnsUsed != 1 || t2.SessionToken == t1.SessionToken || !srv.sandbox.hasSession(sid) {
		t.Fatalf("gen2 turn1 = %+v sameTok=%v", t2, t2.SessionToken == t1.SessionToken)
	}

	// 模擬世代一的鎖外 onEvict 通知延遲抵達：因憑證不同，不得誤刪世代二剛建好的沙盒。
	srv.sandbox.evictByToken(sid, t1.SessionToken)
	if !srv.sandbox.hasSession(sid) {
		t.Fatalf("delayed gen1 evict notification wrongly deleted rebuilt gen2 sandbox")
	}
	now = now.Add(5 * time.Second)
	t2Next := postChatAuth(t, srv, map[string]any{"session_id": sid, "message": "世代二第二輪"}, t2.SessionToken)
	if t2Next.TurnsUsed != 2 {
		t.Fatalf("gen2 sandbox should remain intact at turn 2, got %+v", t2Next)
	}

	// 世代二本身的淘汰通知才應正確關閉並移除。
	srv.sandbox.evictByToken(sid, t2.SessionToken)
	if srv.sandbox.hasSession(sid) {
		t.Fatalf("matching gen2 evict notification should remove gen2 sandbox")
	}
}

func TestEvictedReplayDoesNotImplicitlyRecreateUndeliveredToken(t *testing.T) {
	now := time.Date(2026, 12, 8, 5, 30, 0, 0, time.UTC)
	srv := newTestServer(t, Config{
		MaxVisitors: 2,
		SessionTTL:  5 * time.Minute,
		Now:         func() time.Time { return now },
	})
	sid := "visitor-replay-ev1"
	tok1, st := srv.visitors.authorizeOrCreate(sid, "", now)
	if st != authCreated || len(tok1) < 64 {
		t.Fatalf("authorizeOrCreate = %v %q", st, tok1)
	}

	// 模擬在核發憑證後、寫回步數與軌跡之前，該會話剛好被淘汰。
	now = now.Add(time.Second)
	srv.visitors.authorizeOrCreate("visitor-replay-ev2", "", now)
	now = now.Add(time.Second)
	srv.visitors.authorizeOrCreate("visitor-replay-ev3", "", now)

	updated := srv.visitors.recordReplayOutcomeIfToken(sid, tok1, 12, false, &SessionTrace{Source: "task"}, now)
	if updated {
		t.Fatalf("recordReplayOutcomeIfToken must return false for evicted session")
	}
	if _, exists := srv.visitors.snapshot(sid, now); exists {
		t.Fatalf("evicted replay update must not implicitly recreate an undelivered token")
	}

	// 後續以同 ID 重新發起首次預錄（不帶 token）必須成功（200），而非因殘留孤兒憑證得到 401。
	res := postReplayWithSession(t, srv, "tls-verify-bypass", sid, "")
	if len(res.SessionToken) < 64 || res.SessionToken == tok1 || res.Signal == nil {
		t.Fatalf("fresh replay after eviction = %+v", res)
	}

	// 舊世代 tok1 的延遲更新或清除操作不得污染新世代 res.SessionToken 的狀態。
	if srv.visitors.recordReplayOutcomeIfToken(sid, tok1, 12, false, &SessionTrace{Source: "stale"}, now) {
		t.Fatalf("stale tok1 must not update new generation state")
	}
	srv.visitors.clearTraceIfToken(sid, tok1, now)
	snap, ok := srv.visitors.snapshot(sid, now)
	if !ok || snap.Trace == nil || snap.Trace.Source != "task" {
		t.Fatalf("stale tok1 mutated new generation trace: %+v", snap)
	}
}
