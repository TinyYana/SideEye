package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/gui"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/sqliteuri"
)

// fakeApp 取代真正的桌寵：測試不開任何視窗，也不搶焦點。
type fakeApp struct {
	mu       sync.Mutex
	observed []string
	cards    []ledger.Card
	cleared  []string
	quit     chan struct{}
	quitOnce sync.Once
	runErr   error
	opts     gui.Options
	notices  []string
	murmurs  []string
}

func (f *fakeApp) Present(c ledger.Card) { f.mu.Lock(); f.cards = append(f.cards, c); f.mu.Unlock() }
func (f *fakeApp) DismissFinding(findingID string) {
	f.mu.Lock()
	f.cleared = append(f.cleared, findingID)
	f.mu.Unlock()
}
func (f *fakeApp) Observe(s string, _ pet.Mood) {
	f.mu.Lock()
	f.observed = append(f.observed, s)
	f.mu.Unlock()
}
func (f *fakeApp) Activity(string, pet.Activity) {}
func (f *fakeApp) Notice(text string, _ bool) {
	f.mu.Lock()
	f.notices = append(f.notices, text)
	f.mu.Unlock()
}
func (f *fakeApp) Murmur(text string) {
	f.mu.Lock()
	f.murmurs = append(f.murmurs, text)
	f.mu.Unlock()
}
func (f *fakeApp) Run() error {
	if f.runErr != nil {
		return f.runErr
	}
	<-f.quit
	return nil
}
func (f *fakeApp) Quit() { f.quitOnce.Do(func() { close(f.quit) }) }
func (f *fakeApp) saw(session string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.observed {
		if s == session {
			return true
		}
	}
	return false
}

// TestMain 保證測試不會真的開窗，也不會碰到真實的資料目錄。
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sideeye-cmd-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("SIDEEYE_HOME", dir)
	os.Setenv("SIDEEYE_RUNTIME", filepath.Join(dir, "runtime.json"))
	lookPath = func(string) (string, error) { return "", errors.New("測試環境不偵測本機 CLI") }
	newGUI = func(gui.Options) guiApp {
		return &fakeApp{quit: make(chan struct{}), runErr: errors.New("測試環境不開窗")}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestParseResidentFlags(t *testing.T) {
	cases := []struct {
		name       string
		defaultGUI bool
		args       []string
		wantGUI    bool
		wantCode   int
	}{
		{"serve 預設無 GUI", false, nil, false, 0},
		{"serve --pet", false, []string{"--pet"}, true, 0},
		{"serve --no-gui", false, []string{"--no-gui"}, false, 0},
		{"裸 sideeye 預設 GUI", true, nil, true, 0},
		{"裸 sideeye --no-gui", true, []string{"--no-gui"}, false, 0},
		{"裸 sideeye --pet", true, []string{"--pet"}, true, 0},
		{"兩者並用", true, []string{"--pet", "--no-gui"}, true, 2},
		{"未知旗標", false, []string{"--nope"}, false, 2},
		{"多餘參數", false, []string{"x"}, false, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, code := parseResident("t", c.defaultGUI, c.args, io.Discard)
			if code != c.wantCode || (code == 0 && o.gui != c.wantGUI) {
				t.Fatalf("gui=%v code=%d，預期 gui=%v code=%d", o.gui, code, c.wantGUI, c.wantCode)
			}
		})
	}
	o, _ := parseResident("t", true, []string{"--character", "/x", "--notes-dir", "/n", "--regressions-dir", "/r", "--review-every", "9"}, io.Discard)
	if o.character != "/x" || o.notesDir != "/n" || o.candidates != "/r" || o.reviewEvery != 9 {
		t.Errorf("旗標未套用：%+v", o)
	}
}

func testCore(t *testing.T) (*core, *observer.Gate, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	led, err := ledger.Open(filepath.Join(dir, "sideeye.db"), ledger.Options{NotesDir: filepath.Join(dir, "kb"), CandidatesDir: filepath.Join(dir, "reg")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { led.Close() })
	gate := observer.NewGate(time.Minute)
	p, err := pipeline.New(pipeline.Config{Store: store, Gate: gate})
	if err != nil {
		t.Fatal(err)
	}
	return &core{p: p, led: led}, gate, dir
}

func card() ledger.Card {
	return ledger.Card{SessionID: "s1", CWD: "/w", Signal: observer.Stage2{
		Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrMainAgent, Severity: "medium",
		Mood: pet.Alert, TopicKey: "skip-db", HookLine: "測試沒跑", Title: "跳過測試", ExplainMD: "說明",
		VerifyAction: "go test ./...", Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 2", Quote: "skip db tests"}},
	}}
}

func TestFeedbackFourExits(t *testing.T) {
	c, gate, dir := testCore(t)
	ctx := context.Background()
	if err := c.feedback(ctx, card(), ledger.Archive); err != nil {
		t.Fatal(err)
	}
	if names, _ := os.ReadDir(filepath.Join(dir, "kb")); len(names) != 1 {
		t.Errorf("歸檔應匯出一份 Markdown：%v", names)
	}
	if err := c.feedback(ctx, card(), ledger.FalsePositive); err != nil {
		t.Fatal(err)
	}
	if names, _ := os.ReadDir(filepath.Join(dir, "reg")); len(names) != 1 {
		t.Errorf("誤報應匯出一份回歸候選：%v", names)
	}
	if gate.Suppressed("skip-db") {
		t.Fatal("尚未按「我原本就知道」不該抑噪")
	}
	if err := c.feedback(ctx, card(), ledger.KnewThis); err != nil {
		t.Fatal(err)
	}
	if !gate.Suppressed("Skip-DB") {
		t.Error("按「我原本就知道」後該主題應進入抑噪名單")
	}
	for _, want := range []int64{10, 16, 16} {
		if err := c.feedback(ctx, card(), ledger.Dismiss); err != nil {
			t.Fatal(err)
		}
		if got := c.p.ReviewEvery("s1"); got != want {
			t.Errorf("忽略後間隔 %d，預期 %d", got, want)
		}
	}
}

func TestFeedbackFailureLeavesPipelineUntouched(t *testing.T) {
	c, gate, _ := testCore(t)
	c.led.Close()
	for _, a := range []ledger.Action{ledger.KnewThis, ledger.Dismiss} {
		if err := c.feedback(context.Background(), card(), a); err == nil {
			t.Fatalf("%s：帳本失敗應回傳錯誤", a)
		}
	}
	if gate.Suppressed("skip-db") || c.p.ReviewEvery("s1") != pipeline.DefaultReviewEvery {
		t.Error("帳本失敗時不可改動管線狀態")
	}
}

type recorder struct {
	moods   []pet.Mood
	cards   []ledger.Card
	murmurs []string
}

func (r *recorder) Present(c ledger.Card)         { r.cards = append(r.cards, c) }
func (r *recorder) Observe(_ string, m pet.Mood)  { r.moods = append(r.moods, m) }
func (r *recorder) Activity(string, pet.Activity) {}
func (r *recorder) Notice(string, bool)           {}
func (r *recorder) Murmur(text string)            { r.murmurs = append(r.murmurs, text) }

func TestDispatchObservesThenPresents(t *testing.T) {
	r := &recorder{}
	dispatch(pipeline.Result{SessionID: "s1", Mood: pet.SideEye}, r)
	if len(r.moods) != 1 || len(r.cards) != 0 || len(r.murmurs) != 0 {
		t.Fatalf("沒有訊號時只同步 mood：%+v", r)
	}
	dispatch(pipeline.Result{SessionID: "s1", Mood: pet.Calm, Murmur: "測試跑綠了，這刀改得還算老實"}, r)
	if len(r.murmurs) != 1 || r.murmurs[0] != "測試跑綠了，這刀改得還算老實" || len(r.cards) != 0 {
		t.Fatalf("murmur 應走輕量出口而非開卡：%+v", r)
	}
	sig := card().Signal
	dispatch(pipeline.Result{SessionID: "s1", CWD: "/w", Mood: pet.Alert, Signal: &sig, Murmur: "不該出現"}, r)
	if len(r.cards) != 1 || r.cards[0].SessionID != "s1" || r.cards[0].CWD != "/w" || r.cards[0].Signal.TopicKey != "skip-db" || len(r.murmurs) != 1 {
		t.Fatalf("訊號應連同 session 與 cwd 交給出口，且壓過 murmur：%+v", r)
	}
}

func TestEventLoopRestoresPersistedBackoff(t *testing.T) {
	c, _, _ := testCore(t)
	for i := 0; i < 2; i++ {
		other := card()
		other.SessionID = "s5"
		if _, err := c.led.Apply(context.Background(), other, ledger.Dismiss); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan protocol.Event)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.eventLoop(ctx, events, &recorder{}, io.Discard); close(done) }()
	events <- protocol.Event{Source: "codex", SessionID: "s5", Type: protocol.EventSessionStart}
	for deadline := time.Now().Add(5 * time.Second); c.p.ReviewEvery("s5") != 16 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("eventLoop 沒有隨 ctx 結束")
	}
	if got := c.p.ReviewEvery("s5"); got != 16 {
		t.Errorf("重啟後該 session 應沿用帳本的退避間隔 16，實際 %d", got)
	}
	if got := c.p.ReviewEvery("fresh"); got != pipeline.DefaultReviewEvery {
		t.Errorf("其他 session 維持預設：%d", got)
	}
}

// 端到端：真實事件伺服器與 emit，假 GUI。確認事件流到出口、ctx 結束會收尾並呼叫 Quit。
func TestResidentRunGUIWiring(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	app := &fakeApp{quit: make(chan struct{})}
	prev := newGUI
	newGUI = func(o gui.Options) guiApp { app.opts = o; return app }
	t.Cleanup(func() { newGUI = prev })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"), dbPath: filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6, gui: true,
		}, &errb)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for !app.saw("s9") && time.Now().Before(deadline) {
		run([]string{"emit", "--source", "codex", "--event", "session_start"}, strings.NewReader(`{"session_id":"s9"}`), io.Discard, io.Discard)
		time.Sleep(20 * time.Millisecond)
	}
	if !app.saw("s9") {
		t.Fatalf("事件沒有流到 GUI 出口；stderr=%s", errb.String())
	}
	if app.opts.Feedback == nil || app.opts.Ack == nil || app.opts.Loaded.Renderer == nil {
		t.Errorf("GUI 依賴未接線：%+v", app.opts)
	}
	// 開場便箋、第一次 session_start 的連線便箋，以及 doctor --ping 走真實本機 IPC 送到桌寵。
	rt, err := protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
	if err != nil {
		t.Fatal(err)
	}
	if code, err := localCall(rt, http.MethodPost, protocol.NotifyTestPath, nil, time.Second); err != nil || code != http.StatusNoContent {
		t.Fatalf("notify-test = %d %v", code, err)
	}
	waitFor(t, "ping 便箋", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return len(app.notices) >= 3
	})
	app.mu.Lock()
	notices := append([]string(nil), app.notices...)
	app.mu.Unlock()
	if notices[0] != noticeStartup || notices[1] != noticeSession("codex") || notices[len(notices)-1] != noticePing {
		t.Errorf("便箋順序應是開場、連上 Codex、連線正常：%q", notices)
	}
	if app.opts.Loaded.Renderer.Name() != "sprite" || app.opts.Loaded.FellBack || app.opts.Loaded.Err != nil {
		t.Errorf("未帶 --character 應直接載入內嵌預設角色包：%+v", app.opts.Loaded)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit = %d；stderr=%s", code, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 結束後沒有收尾")
	}
	select {
	case <-app.quit:
	default:
		t.Error("收尾時應呼叫 GUI 的 Quit")
	}
	if _, err := os.Stat(os.Getenv("SIDEEYE_RUNTIME")); err == nil {
		t.Error("結束後 runtime.json 應被清除")
	}
}

func TestResidentRunHeadlessStopsOnContext(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	ctx, cancel := context.WithCancel(context.Background())
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{runtimePath: os.Getenv("SIDEEYE_RUNTIME"), dbPath: filepath.Join(dir, "sideeye.db"), reviewEvery: 6}, &errb)
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit = %d；stderr=%s", code, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("無 GUI 模式沒有隨 ctx 結束")
	}
}

func TestResidentRunGUIFailureExitsNonZero(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	var errb bytes.Buffer
	code := residentRun(context.Background(), residentOpts{runtimePath: os.Getenv("SIDEEYE_RUNTIME"), dbPath: filepath.Join(dir, "sideeye.db"), reviewEvery: 6, gui: true}, &errb)
	if code != 1 || !strings.Contains(errb.String(), "測試環境不開窗") {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
}

func TestResidentRunBadCharacterFallsBackToEmbeddedSprite(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	app := &fakeApp{quit: make(chan struct{})}
	gotGUI := make(chan struct{})
	prev := newGUI
	newGUI = func(o gui.Options) guiApp { app.opts = o; close(gotGUI); return app }
	t.Cleanup(func() { newGUI = prev })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
			gui:         true,
			character:   filepath.Join(dir, "missing-pack"),
		}, &errb)
	}()

	select {
	case <-gotGUI:
	case <-time.After(5 * time.Second):
		t.Fatalf("未初始化 GUI；stderr=%s", errb.String())
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit = %d；stderr=%s", code, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 結束後沒有收尾")
	}
	l := app.opts.Loaded
	if l.Renderer == nil || l.Renderer.Name() != "sprite" || !l.FellBack || l.Err == nil || l.Character == nil || l.Character.ID != "default" {
		t.Fatalf("壞 --character 應退回內嵌預設角色包並記錄錯誤：%+v", l)
	}
}

// --db 含 ?、#、% 時，稽核日誌與帳本都要開到同一個檔案，不能其中一個在 ? 處截斷路徑另建新檔。
func TestResidentRunURISpecialDBPathUsesOneFile(t *testing.T) {
	base := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	dir := filepath.Join(base, uriTestName("we?ird#dir", "we#ird dir"))
	db := filepath.Join(dir, uriTestName("sideeye?x%20#.db", "sideeye#x%20 .db"))
	ctx, cancel := context.WithCancel(context.Background())
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{runtimePath: os.Getenv("SIDEEYE_RUNTIME"), dbPath: db, reviewEvery: 6}, &errb)
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit = %d；stderr=%s", code, errb.String())
	}
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		t.Fatalf("資料庫檔案應存在：%v", err)
	}
	for _, truncated := range []string{filepath.Join(dir, "sideeye"), filepath.Join(base, "we")} {
		if _, err := os.Stat(truncated); !os.IsNotExist(err) {
			t.Fatalf("路徑被截斷，多出 %s", truncated)
		}
	}
	// 同一個檔案同時有稽核日誌（steps）與帳本（ledger_entries）的資料表。
	dsn, err := sqliteuri.DSN(db, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('steps','ledger_entries')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("稽核日誌與帳本應在同一個檔案：n=%d err=%v", n, err)
	}
	if names := dirNames(t, dir); len(names) < 1 {
		t.Fatalf("目錄內容 %v", names)
	}
}

// signalLLM 每次被呼叫都通知一次，然後回傳失敗。
type signalLLM struct{ called chan struct{} }

func (s signalLLM) Complete(context.Context, provider.Request) (provider.Response, error) {
	select {
	case s.called <- struct{}{}:
	default:
	}
	return provider.Response{}, provider.ErrCLITimeout
}

// stderr 是普通（非執行緒安全）的 bytes.Buffer：事件迴圈的失敗訊息與 ping 迴圈的通知同時寫入，
// 必須零 data race（以 -race 驗證），而且返回之前 ping 已經送達並寫完。
func TestResidentRunSerializesStderrAndWaitsForPingLoop(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	llm := signalLLM{called: make(chan struct{}, 1)}
	var errb bytes.Buffer // 刻意不加鎖
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"), dbPath: filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6, llm: llm,
		}, &errb)
	}()
	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})
	post := func(typ, prompt string) {
		body := `{"source":"codex","session_id":"s1","type":"` + typ + `","cwd":"/w","ts":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","prompt":"` + prompt + `"}`
		if code, err := localCall(rt, http.MethodPost, protocol.EventsPath, []byte(body), time.Second); err != nil || code >= 300 {
			t.Fatalf("送事件 %s：%d %v", typ, code, err)
		}
	}
	post(protocol.EventSessionStart, "")
	post(protocol.EventPromptSubmit, "做事")
	select {
	case <-llm.called:
	case <-time.After(5 * time.Second):
		t.Fatal("Stage 1 沒有被呼叫")
	}
	if code, err := localCall(rt, http.MethodPost, protocol.NotifyTestPath, nil, time.Second); err != nil || code != http.StatusNoContent {
		t.Fatalf("notify-test = %d %v", code, err)
	}
	cancel() // ping 可能還在佇列裡：收尾前必須送完
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("residentRun 沒有返回")
	}
	out := errb.String() // 返回之後讀取：兩條迴圈都已結束
	if !strings.Contains(out, "通知："+noticePing) || !strings.Contains(out, "審查沒有結果") {
		t.Fatalf("返回前 ping 與失敗訊息都該寫完：\n%s", out)
	}
}
