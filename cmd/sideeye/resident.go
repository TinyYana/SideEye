package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/gui"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/server"
)

// residentOpts 是常駐實例的設定。裸 `sideeye` 預設 gui，`sideeye serve` 預設無 GUI。
type residentOpts struct {
	runtimePath    string
	socket         string
	dbPath         string
	reviewEvery    int64
	sensitivity    string
	sensitivitySet bool
	gui            bool
	openControl    bool
	character      string
	notesDir       string
	candidates     string

	llm provider.Provider // 測試注入；nil 時依環境變數建立
}

func parseResident(name string, defaultGUI bool, args []string, stderr io.Writer) (residentOpts, int) {
	fs := newFlagSet(name)
	var o residentOpts
	fs.StringVar(&o.runtimePath, "runtime", config.RuntimePath(), "runtime.json 路徑")
	fs.StringVar(&o.socket, "socket", "", "改用 UDS 路徑（預設綁 127.0.0.1 隨機埠）")
	fs.StringVar(&o.dbPath, "db", config.Path("sideeye.db"), "SQLite 資料庫路徑")
	fs.Int64Var(&o.reviewEvery, "review-every", pipeline.DefaultReviewEvery, "Stage 2 每幾步審查一次")
	fs.StringVar(&o.sensitivity, "sensitivity", observer.SensitivityMid, "介入靈敏度：conservative（克制，關閉日常點評）、balanced（平衡，預設）、proactive（積極）")
	fs.StringVar(&o.character, "character", "", "角色包目錄（預設與載入失敗皆使用內嵌預設角色包）")
	fs.StringVar(&o.notesDir, "notes-dir", "", "歸檔匯出 Markdown 的目錄（預設為資料目錄下的 notes）")
	fs.StringVar(&o.candidates, "regressions-dir", "", "誤報回歸候選的目錄（預設為資料目錄下的 regressions）")
	pet := fs.Bool("pet", false, "啟動桌寵 GUI")
	noGUI := fs.Bool("no-gui", false, "不開桌寵，只跑事件伺服器與審查管線")
	fs.BoolVar(&o.openControl, "open-control", false, "啟動桌寵後直接展開狀態與引導小卡")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "sideeye %s: %v\n", name, err)
		return o, 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "sideeye %s: 不認得的參數 %q\n", name, fs.Arg(0))
		return o, 2
	}
	if *pet && *noGUI {
		fmt.Fprintf(stderr, "sideeye %s: --pet 與 --no-gui 不能同時使用\n", name)
		return o, 2
	}
	if _, err := observer.ParsePreferences(o.sensitivity, "", ""); err != nil {
		fmt.Fprintf(stderr, "sideeye %s: --sensitivity 只接受 conservative、balanced 或 proactive\n", name)
		return o, 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "sensitivity" {
			o.sensitivitySet = true
		}
	})
	o.gui = defaultGUI
	if *pet {
		o.gui = true
	}
	if *noGUI {
		o.gui = false
	}
	return o, 0
}

// presenter 是審查結果的出口：桌寵 GUI 或無頭的記錄器。
type presenter interface {
	Present(ledger.Card)
	Observe(session string, mood pet.Mood)
	// Activity 回報宿主 agent 這一輪的進度；桌寵用來低調側看，不出氣泡。
	Activity(session string, act pet.Activity)
	// Notice 顯示約 3 秒自動消失的便箋（開場確認、doctor --ping）；glance 為 true 時同時側目。
	Notice(text string, glance bool)
	// Murmur 顯示約 4.5 秒自動淡出的回合結束角色碎念：無警告點、不可點開卡片。
	Murmur(text string)
}

// 便箋文字。開場與連線確認保留活人搭檔口吻，其餘時候只在回合結束或真風險出聲。
const (
	noticeStartup = "就定位了，你先忙，它偷懶我會叫你"
	noticePing    = "連上了，放它跑吧，有偷懶我會叫你"
)

func noticeSession(source string) string {
	return "盯上 " + sourceName(source) + " 了，你忙你的"
}

// sourceName 是 session 來源在便箋裡的顯示名稱。
func sourceName(source string) string {
	switch source {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	case "omp":
		return "OMP"
	}
	return source
}

// guiApp 是 *gui.App 的最小介面，測試換成假實作，不開任何視窗。
type guiApp interface {
	presenter
	DismissFinding(findingID string)
	Run() error
	Quit()
}

var newGUI = func(o gui.Options) guiApp { return gui.New(o) }

// logPresenter 是無 GUI 模式的出口：只在 stderr 留一行訊號摘要。
type logPresenter struct{ w io.Writer }

func (l logPresenter) Present(c ledger.Card) {
	fmt.Fprintf(l.w, "sideeye: 訊號 session=%s topic=%s mood=%s\n", c.SessionID, c.Signal.TopicKey, c.Signal.Mood)
}
func (logPresenter) Observe(string, pet.Mood)      {}
func (logPresenter) Activity(string, pet.Activity) {}
func (l logPresenter) Notice(text string, _ bool)  { fmt.Fprintf(l.w, "sideeye: 通知：%s\n", text) }
func (l logPresenter) Murmur(text string)          { fmt.Fprintf(l.w, "sideeye: 碎念：%s\n", text) }

// syncWriter 序列化對同一個 io.Writer 的寫入。事件迴圈、ping 迴圈與桌寵回呼會同時寫 stderr，
// 呼叫端傳進來的往往是不保證執行緒安全的普通 Writer（測試用的 bytes.Buffer 也一樣）。
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// core 串接審查管線與帳本：回饋按鈕的四個出口與即時偏好／模型熱重載都在這裡落地。
type core struct {
	p   *pipeline.Pipeline
	led *ledger.Ledger

	mu    sync.RWMutex
	prefs observer.Preferences
	llm   provider.Provider
}

func (c *core) getPrefs() observer.Preferences {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.prefs
}

func (c *core) setPrefs(prefs observer.Preferences) {
	c.mu.Lock()
	c.prefs = prefs
	c.mu.Unlock()
	if c.p != nil {
		c.p.SetDefaultPreferences(prefs)
	}
}

func (c *core) getLLM() provider.Provider {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.llm
}

func (c *core) setLLM(llm provider.Provider) {
	c.mu.Lock()
	c.llm = llm
	c.mu.Unlock()
	if c.p != nil {
		c.p.SetLLM(llm)
	}
}

// feedback 套用一次回饋。帳本成功後才改管線狀態，失敗時什麼都不動，使用者可以重試。
func (c *core) feedback(ctx context.Context, card ledger.Card, act ledger.Action) error {
	out, err := c.led.Apply(ctx, card, act)
	if err != nil {
		return err
	}
	c.p.AckAlert(card.SessionID, card.AlertGen)
	switch act {
	case ledger.KnewThis:
		c.p.Suppress(card.Signal.TopicKey)
	case ledger.Dismiss:
		c.p.SetReviewEvery(card.SessionID, out.ReviewEvery)
	}
	return nil
}

// dispatch 把一次事件的結果推給出口：先同步 mood，再顯示通過全部防線的訊號；
// 無真風險但回合結束有角色碎念時，透過 Murmur 顯示約 4.5 秒輕量氣泡。
func dispatch(res pipeline.Result, pres presenter) {
	pres.Observe(res.SessionID, res.Mood)
	if res.Signal != nil {
		pres.Present(ledger.Card{SessionID: res.SessionID, CWD: res.CWD, AlertGen: res.AlertGen, Signal: *res.Signal})
		return
	}
	if res.Murmur != "" {
		pres.Murmur(res.Murmur)
	}
}

// activityOf 把事件類型對應到桌寵的專注狀態；沒有對應的事件回傳 false。
func activityOf(eventType string) (pet.Activity, bool) {
	switch eventType {
	case protocol.EventSessionStart, protocol.EventPromptSubmit, protocol.EventToolStep:
		return pet.ActWorking, true
	case protocol.EventTurnStop:
		return pet.ActFinished, true
	case protocol.EventSessionEnd:
		return pet.ActLeft, true
	}
	return 0, false
}

// pingLoop 把 doctor --ping 的測試通知直接交給桌寵，直到 ctx 結束。
// 它獨立於 eventLoop：事件迴圈在等模型審查（可能幾十秒）時，ping 仍要立刻出現，不然 doctor 回報「已送出」
// 而使用者看不到氣泡。presenter 的方法本來就要能被多個 goroutine 呼叫（GUI 回呼、事件迴圈）。
func pingLoop(ctx context.Context, pings <-chan struct{}, pres presenter) {
	for {
		select {
		case <-ctx.Done():
			select { // 已經排進來的 ping 在收尾前補送，不因關機就悄悄丟掉
			case <-pings:
				pres.Notice(noticePing, true)
			default:
			}
			return
		case <-pings:
			pres.Notice(noticePing, true)
		}
	}
}

// eventLoop 依序處理事件，直到 ctx 結束。新 session 第一次出現時載回它在帳本裡的退避間隔。
func (c *core) eventLoop(ctx context.Context, events <-chan protocol.Event, pres presenter, stderr io.Writer) {
	seen := map[string]bool{}
	greeted := false
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if !seen[ev.SessionID] {
				seen[ev.SessionID] = true
				if prefs := c.getPrefs(); !prefs.IsDefault() {
					c.p.SetPreferences(ev.SessionID, prefs)
				}
				if n, err := c.led.ReviewEvery(ctx, ev.SessionID); err == nil && n != ledger.BackoffSteps[0] {
					c.p.SetReviewEvery(ev.SessionID, n)
				}
			}
			act, hasAct := activityOf(ev.Type)
			// 提問與工具步驟會先呼叫模型審查，可能等上幾十秒：已確認是前景的 session 先擺出專注的樣子。
			if hasAct && act == pet.ActWorking && ev.Type != protocol.EventSessionStart && !c.p.Ignored(ev.SessionID) {
				pres.Activity(ev.SessionID, act)
			}
			res, err := c.p.Handle(ctx, ev)
			if err != nil {
				fmt.Fprintf(stderr, "sideeye: 處理事件失敗：%v\n", err)
			}
			if res.Cause != nil {
				// 模型呼叫失敗、逾時或回覆無法解析。沒有這一行，使用者只會看到桌寵從來不說話。
				fmt.Fprintf(stderr, "sideeye: 審查沒有結果（session %s，%s）：%s\n", res.SessionID, res.Dropped, causeText(res.Dropped, res.Cause))
			}
			if res.Ignored {
				pres.Activity(ev.SessionID, pet.ActLeft) // 第一個事件就是提問或工具步驟的背景 worker：撤回先前擺出的專注
			} else if hasAct {
				pres.Activity(ev.SessionID, act)
			}
			if ev.Type == protocol.EventSessionStart && !res.Ignored && !greeted {
				greeted = true
				pres.Notice(noticeSession(ev.Source), false)
			}
			dispatch(res, pres)
		}
	}
}

// newFeedbackHandlers 建立 HTTP /v1/feedback 與桌面 GUI 共用的單一回饋入口：
// 由 liveState 原子認領 FindingID 並對併發寫入進行 singleflight 同步，
// 僅第一個認領者寫入帳本；寫入成功才通知 dismiss 並讓併發 GUI 視為已消費安全關卡，
// 寫入失敗時雙方皆收到錯誤，GUI 保持卡片開啟可供重試。
func newFeedbackHandlers(
	live *liveState,
	apply func(context.Context, ledger.Card, ledger.Action) error,
	dismiss func(string),
) (func(context.Context, string, ledger.Action) error, func(context.Context, ledger.Card, ledger.Action) error) {
	submitFeedback := func(ctx context.Context, findingID string, act ledger.Action) error {
		if err := live.ClaimFeedback(ctx, findingID, act, apply); err != nil {
			return err
		}
		if dismiss != nil {
			dismiss(findingID)
		}
		return nil
	}
	guiFeedbackFn := func(ctx context.Context, card ledger.Card, act ledger.Action) error {
		err := submitFeedback(ctx, card.FindingID, act)
		if errors.Is(err, errFindingAlreadyHandled) {
			return nil
		}
		return err
	}
	return submitFeedback, guiFeedbackFn
}

// residentRun 是常駐實例的主體。無 GUI 時 ctx 結束就關閉；GUI 時 app.Run 佔用呼叫它的 goroutine
// （main goroutine），Run 返回或 ctx 結束都會收尾。
func residentRun(ctx context.Context, o residentOpts, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	stderr = &syncWriter{w: stderr} // 之後所有執行緒共用這一個
	name := "serve"
	if o.gui {
		name = "sideeye"
	}
	store, err := audit.Open(o.dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: 開啟資料庫：%v\n", name, err)
		return 1
	}
	defer store.Close()
	led, err := ledger.Open(o.dbPath, ledger.Options{NotesDir: o.notesDir, CandidatesDir: o.candidates})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: 開啟帳本：%v\n", name, err)
		return 1
	}
	defer led.Close()

	cfgFile, err := config.Load(config.Path("config.toml"))
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: 設定檔不合法，只套用預設值：%v\n", name, err)
		cfgFile = config.File{}
	}
	llm := o.llm
	if llm == nil {
		b, err := selectBackend(stderr)
		if err != nil {
			fmt.Fprintf(stderr, "sideeye %s: 只記錄稽核日誌，沒有可用的推理後端：%s\n", name, causeText("provider", err))
		} else {
			llm = b.Provider
			fmt.Fprintf(stderr, "sideeye %s: 推理後端：%s\n", name, b.summary())
		}
	}
	p, err := pipeline.New(pipeline.Config{
		Store:       store,
		LLM:         llm,
		ReviewEvery: o.reviewEvery,
		Filter:      protocol.BackgroundFilter{IgnoreEnv: cfgFile.Filter.IgnoreEnv},
	})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: %v\n", name, err)
		return 1
	}
	topics, err := led.SuppressedTopics(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: 載入抑噪名單失敗：%v\n", name, err)
	}
	for _, t := range topics {
		p.Suppress(t)
	}
	sens := o.sensitivity
	if !o.sensitivitySet && cfgFile.Preferences.Sensitivity != "" {
		sens = cfgFile.Preferences.Sensitivity
	}
	prefs, _ := observer.ParsePreferences(sens, "", "")
	if cfgFile.Preferences.Voice != "" {
		prefs.Voice = cfgFile.Preferences.Voice
	}
	p.SetDefaultPreferences(prefs)
	c := &core{p: p, led: led, prefs: prefs, llm: llm}
	live := newLiveState(o.character)
	var inner presenter = logPresenter{stderr}
	var app guiApp
	var pres presenter
	submitFeedback, guiFeedbackFn := newFeedbackHandlers(live, c.feedback, func(findingID string) {
		if app != nil {
			app.DismissFinding(findingID)
		}
	})
	if o.gui {
		loaded := pet.LoadRenderer(o.character, uint64(time.Now().UnixNano()))
		ctrlActions := newControlActions(c, func() presenter { return pres }, stderr, o.llm != nil)
		app = newGUI(gui.Options{
			Loaded:             loaded,
			Feedback:           guiFeedbackFn,
			Ack:                p.Ack,
			AckAlert:           p.AckAlert,
			Control:            ctrlActions,
			OpenControlOnStart: o.openControl,
			Log:                stderr,
		})
		inner = app
	}

	s, err := server.Start(server.Options{
		RuntimePath:     o.runtimePath,
		SocketPath:      o.socket,
		TUIStateHandler: live.handleTUIState,
		FeedbackHandler: live.handleFeedback(submitFeedback),
	})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: %v\n", name, err)
		return 1
	}
	defer s.Close()
	fmt.Fprintf(stderr, "sideeye %s: 監聽 %s，runtime.json=%s\n", name, s.Runtime().Addr, o.runtimePath)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pres = multiPresenter{live: live, items: []presenter{live, inner}}
	if o.gui {
		pres.Notice(noticeStartup, false)
	} else {
		live.Notice(noticeStartup, false)
	}
	var loops sync.WaitGroup // 事件迴圈與 ping 迴圈都收尾完才返回，ping 不會在回傳前被丟下
	loops.Add(2)
	go func() {
		defer loops.Done()
		c.eventLoop(ctx, s.Events(), pres, stderr)
	}()
	go func() {
		defer loops.Done()
		pingLoop(ctx, s.Pings(), pres)
	}()

	code := 0
	if app != nil {
		runDone := make(chan struct{})
		go func() { // ctx 結束要求事件迴圈退出；迴圈已自行結束就不再呼叫 Quit
			select {
			case <-ctx.Done():
				app.Quit()
			case <-runDone:
			}
		}()
		if err := app.Run(); err != nil {
			fmt.Fprintf(stderr, "sideeye: 桌寵結束：%v\n", err)
			code = 1
		}
		close(runDone)
	} else {
		<-ctx.Done()
	}
	cancel()
	s.Close()
	loops.Wait()
	return code
}
