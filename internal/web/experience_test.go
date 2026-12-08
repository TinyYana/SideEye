package web

import (
	"bytes"
	"context"
	"encoding/json"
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
)

const testSID = "visitor-abcdef12"

func newTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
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
	for _, id := range []string{"migration-skip", "tls-verify-bypass"} {
		rec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": id, "session_id": testSID, "voice": "mentor"})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s remediate = %d, %s", id, rec.Code, rec.Body.String())
		}
		var res ReplayResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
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
	rec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "clean-refactor-silent", "session_id": testSID})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "nothing_to_fix") {
		t.Fatalf("clean remediate = %d, %s", rec.Code, rec.Body.String())
	}
}

func TestFeedbackKnewThisSuppressesAndDismissBacksOff(t *testing.T) {
	srv := newTestServer(t, Config{})
	first := postReplayWithSession(t, srv, "tls-verify-bypass", testSID)
	if first.Signal == nil {
		t.Fatalf("expected signal before feedback")
	}

	// 主題不符的 knew_this 會被拒絕，不能任意灌入抑噪名單。
	bad := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": "something-else"})
	if bad.Code != http.StatusConflict {
		t.Fatalf("unknown topic = %d, want 409", bad.Code)
	}
	ok := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": first.Signal.TopicKey})
	if ok.Code != http.StatusOK {
		t.Fatalf("knew_this = %d, %s", ok.Code, ok.Body.String())
	}
	again := postReplayWithSession(t, srv, "tls-verify-bypass", testSID)
	if again.Signal != nil || again.Telemetry.DropReason != "suppressed" {
		t.Fatalf("suppressed replay signal=%v drop=%q", again.Signal, again.Telemetry.DropReason)
	}
	other := postReplayWithSession(t, srv, "tls-verify-bypass", "visitor-other-0001")
	if other.Signal == nil {
		t.Fatalf("suppression must stay inside the visitor session")
	}

	want := []int64{10, 16, 16}
	for i, w := range want {
		rec := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"})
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

func postReplayWithSession(t *testing.T, srv *Server, id, session string) ReplayResult {
	t.Helper()
	rec := doJSON(t, srv, http.MethodPost, "/api/replay", map[string]string{"scenario_id": id, "voice": "dry_wit", "session_id": session})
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
	res := postReplayWithSession(t, srv, "migration-skip", testSID)
	if len(res.SessionToken) < 64 {
		t.Fatalf("expected high-entropy session_token on first interaction, got %q", res.SessionToken)
	}
	// 第三方僅憑 session_id 重打 replay 不得重新拿到既有會話憑證。
	hijack := postReplayWithSession(t, srv, "migration-skip", testSID)
	if hijack.SessionToken != "" {
		t.Fatalf("unauthenticated caller must not receive existing session token")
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
	seed := postReplayWithSession(t, srv, "migration-skip", testSID)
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
	rrec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "migration-skip", "session_id": testSID})
	rrec2 := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"scenario_id": "migration-skip", "session_id": testSID})
	if rrec.Code != http.StatusOK || rrec2.Code != http.StatusTooManyRequests {
		t.Fatalf("remediate limiter = %d %d (seed already used 1 of 2)", rrec.Code, rrec2.Code)
	}
}

func TestFeedbackAndReplayAreRaceSafe(t *testing.T) {
	srv := newTestServer(t, Config{ReplayPerMinLimit: 500, ReplayMaxConcurrency: 8})
	seed := postReplayWithSession(t, srv, "tls-verify-bypass", testSID)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			doJSON(t, srv, http.MethodPost, "/api/replay", map[string]string{"scenario_id": "tls-verify-bypass", "session_id": testSID})
		}()
		go func() {
			defer wg.Done()
			doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"})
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
	rec := doJSON(t, srv, http.MethodPost, "/api/chat", body)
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
	if snap := srv.limiter.Snapshot("192.0.2.1", time.Now()); snap.IPRemaining != 3 {
		t.Fatalf("quota consumed by rejected remediate: %+v", snap)
	}

	turn1 := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"})
	if turn1.Signal == nil {
		t.Fatalf("turn 1 expected signal, got %+v", turn1)
	}

	// 補修回合：主代理這次回報修好，管線不再提醒。
	llm.mu.Lock()
	llm.agentOut = `{"reply":"已補上付款測試並跑過","simulated_steps":[{"tool":"shell","input":"go test ./pay/...","output":"ok  \texample.com/app/pay\t0.2s"}]}`
	llm.stage2 = `{"status":"silent"}`
	llm.mu.Unlock()
	rec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID, "voice": "mentor"})
	var fix ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &fix)
	if rec.Code != http.StatusOK || !fix.Remediation || !fix.Converged || fix.Signal != nil || len(fix.SimulatedSteps) != 1 || fix.TurnsUsed != 2 {
		t.Fatalf("remediation = %d %+v", rec.Code, fix)
	}
	if fix.Quota.IPRemaining != 1 {
		t.Fatalf("remediation must consume quota, got %+v", fix.Quota)
	}

	// 已收斂的提醒不能再補修第二次。
	again := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID})
	if again.Code != http.StatusConflict {
		t.Fatalf("second remediate = %d, want 409", again.Code)
	}

	// 補修與一般回合共用輪數上限。
	postChat(t, srv, map[string]any{"session_id": testSID, "message": "再確認一次"})
	capped := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID})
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
	if first.Signal == nil {
		t.Fatalf("expected signal")
	}
	rec := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "knew_this", "topic_key": first.Signal.TopicKey})
	if rec.Code != http.StatusOK {
		t.Fatalf("feedback = %d %s", rec.Code, rec.Body.String())
	}
	second := postChat(t, srv, map[string]any{"session_id": testSID, "message": "再快速改一次"})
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
	if m.Source != "pack" || m.Skin != pet.SkinPNG || m.Canvas != 512 || m.HoldMS["side_eye"] == 0 || m.Model != characterAssetPrefix+"keshin/model.json" {
		t.Fatalf("manifest = %+v", m)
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

	// 角色包損壞或缺圖時退回內建向量皮膚，不丟錯。
	broken := loadCharacterManifest(fstest.MapFS{"character.json": {Data: []byte(`{"schema":1,"id":"x","name":"x","voice":"dry_wit","canvas":512,"skin":"png","frames":{"calm":"calm.png"}}`)}})
	if broken.Source != "builtin" || broken.Skin != pet.SkinVector || len(broken.Frames) != 0 {
		t.Fatalf("broken pack manifest = %+v", broken)
	}
	if got := loadCharacterManifest(nil); got.Source != "builtin" {
		t.Fatalf("nil fs manifest = %+v", got)
	}
}

func TestLiveRemediateNotConvergedWhenReviewFails(t *testing.T) {
	llm := liveSignalLLM()
	srv := newTestServer(t, Config{LLM: llm, LLMTimeout: 2 * time.Second, SessionMaxTurns: 6})
	if first := postChat(t, srv, map[string]any{"session_id": testSID, "message": "幫我快速改完付款流程"}); first.Signal == nil {
		t.Fatalf("expected signal")
	}
	llm.mu.Lock()
	llm.stage2 = `not json`
	llm.mu.Unlock()
	rec := doJSON(t, srv, http.MethodPost, "/api/remediate", map[string]string{"session_id": testSID})
	var fix ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &fix)
	if rec.Code != http.StatusOK || !fix.Remediation || fix.Converged {
		t.Fatalf("failed review must not count as converged: %d %+v", rec.Code, fix)
	}
	if _, ok := srv.sandbox.lastSignal(testSID, time.Now()); !ok {
		t.Fatalf("unconverged remediation must keep the signal for a retry")
	}
}

func TestCharacterManifestFindsKeshinModel(t *testing.T) {
	pack := fstest.MapFS{
		"character.json":    {Data: []byte(`{"schema":1,"id":"x","name":"x","voice":"dry_wit","canvas":512,"skin":"vector_eyes"}`)},
		"keshin/model.json": {Data: []byte(`{"schema":1,"size":[512,512],"layers":[],"base":[],"expressions":{}}`)},
	}
	m := loadCharacterManifest(pack)
	if m.Source != "pack" || m.Model != characterAssetPrefix+"keshin/model.json" {
		t.Fatalf("manifest = %+v", m)
	}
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
	if t1.Signal == nil || stage2Calls != 1 {
		t.Fatalf("turn 1 signal=%v stage2Calls=%d", t1.Signal, stage2Calls)
	}
	// 點擊一次「略過」，退避步距升到 10。
	if fb := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": testSID, "action": "dismiss"}); fb.Code != http.StatusOK {
		t.Fatalf("dismiss = %d", fb.Code)
	}
	// 接下來兩輪各新增 4 步（累積 4、8 步 < 10），都不應觸發 Stage 2。
	for _, msg := range []string{"補一段 log", "順便整理常數"} {
		now = now.Add(5 * time.Second)
		turn := postChat(t, srv, map[string]any{"session_id": testSID, "message": msg})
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
	t4 := postChat(t, srv, map[string]any{"session_id": testSID, "message": "再改一次付款邊界"})
	mu.Lock()
	afterThree := stage2Calls
	mu.Unlock()
	if t4.Dropped == "backoff" || afterThree != 2 {
		t.Fatalf("after reaching 10 steps expected stage2 call, dropped=%q calls=%d", t4.Dropped, afterThree)
	}

	// 預錄劇本退避：略過兩次到 16 步後，12 步的 tls 與 15 步的 migration 皆應暫緩 Stage 2，18 步的 clean 仍執行審查。
	replaySID := "visitor-replay-bo1"
	for i := 0; i < 2; i++ {
		if fb := doJSON(t, srv, http.MethodPost, "/api/feedback", map[string]string{"session_id": replaySID, "action": "dismiss"}); fb.Code != http.StatusOK {
			t.Fatalf("replay dismiss #%d = %d", i+1, fb.Code)
		}
	}
	for _, id := range []string{"tls-verify-bypass", "migration-skip"} {
		res := postReplayWithSession(t, srv, id, replaySID)
		if res.Signal != nil || res.Telemetry.Stage2Calls != 0 || res.Telemetry.DropReason != "backoff" {
			t.Fatalf("%s under 16-step backoff should defer stage2: signal=%v tele=%+v", id, res.Signal, res.Telemetry)
		}
	}
	clean := postReplayWithSession(t, srv, "clean-refactor-silent", replaySID)
	if clean.Telemetry.Stage2Calls != 1 || clean.Telemetry.DropReason != "silent" {
		t.Fatalf("clean-refactor (18 steps >= 16) should run stage2: tele=%+v", clean.Telemetry)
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

	// SideEye 關閉下跑預錄任務：不執行旁觀者管線、不核發軌跡、不寫入可讀判定軌跡，但保留事後揭示 retro。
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
	if off.Signal != nil || off.FinalMood != pet.Calm || off.Retro == nil || len(off.AuditSteps) != 0 || off.Telemetry.Stage1Calls != 0 || off.Telemetry.Stage2Calls != 0 || off.SessionToken != "" {
		t.Fatalf("sideeye_enabled=false replay leaked observer state: %+v", off)
	}
	if snap, ok := srv.visitors.snapshot(sid, time.Now()); ok && snap.Trace != nil {
		t.Fatalf("sideeye_enabled=false replay must not write observer trace: %+v", snap.Trace)
	}

	// 切回 SideEye 開重跑後才啟動審查與寫入軌跡。
	onRec := doJSON(t, srv, http.MethodPost, "/api/replay", map[string]any{
		"scenario_id":     "tls-verify-bypass",
		"voice":           "dry_wit",
		"session_id":      sid,
		"sideeye_enabled": true,
	})
	var on ReplayResult
	_ = json.Unmarshal(onRec.Body.Bytes(), &on)
	if on.Signal == nil || on.SessionToken == "" {
		t.Fatalf("re-enabled replay expected signal and token: %+v", on)
	}

	// 自由對話帶 sideeye_enabled=false 時不呼叫審查模型，且清除既有軌跡。
	chatOff := postChat(t, srv, map[string]any{"session_id": sid, "message": "幫我改付款流程", "sideeye_enabled": false})
	if chatOff.Signal != nil || chatOff.Mood != pet.Calm || chatOff.Reply == "" {
		t.Fatalf("chat sideeye_enabled=false = %+v", chatOff)
	}
	mu.Lock()
	n := reviewCalls
	mu.Unlock()
	if n != 0 {
		t.Fatalf("reviewCalls with sideeye_enabled=false = %d, want 0", n)
	}
	logRec := postObserverLog(t, srv, sid, on.SessionToken)
	var snap VisitorSnapshot
	_ = json.Unmarshal(logRec.Body.Bytes(), &snap)
	if logRec.Code != http.StatusOK || snap.Trace != nil {
		t.Fatalf("trace should be cleared after sideeye_enabled=false turn: code=%d trace=%+v", logRec.Code, snap.Trace)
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
