package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/gui"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/server"
)

// residentOpts 是常駐實例的設定。裸 `sideeye` 預設 gui，`sideeye serve` 預設無 GUI。
type residentOpts struct {
	runtimePath string
	socket      string
	dbPath      string
	reviewEvery int64
	gui         bool
	character   string
	notesDir    string
	candidates  string

	llm provider.Provider // 測試注入；nil 時依環境變數建立
}

func parseResident(name string, defaultGUI bool, args []string, stderr io.Writer) (residentOpts, int) {
	fs := newFlagSet(name)
	var o residentOpts
	fs.StringVar(&o.runtimePath, "runtime", config.RuntimePath(), "runtime.json 路徑")
	fs.StringVar(&o.socket, "socket", "", "改用 UDS 路徑（預設綁 127.0.0.1 隨機埠）")
	fs.StringVar(&o.dbPath, "db", config.Path("sideeye.db"), "SQLite 資料庫路徑")
	fs.Int64Var(&o.reviewEvery, "review-every", pipeline.DefaultReviewEvery, "Stage 2 每幾步審查一次")
	fs.StringVar(&o.character, "character", "", "角色包目錄（預設為內建向量皮膚；PNG 載入失敗會退回向量皮膚）")
	fs.StringVar(&o.notesDir, "notes-dir", "", "歸檔匯出 Markdown 的目錄（預設為資料目錄下的 notes）")
	fs.StringVar(&o.candidates, "regressions-dir", "", "誤報回歸候選的目錄（預設為資料目錄下的 regressions）")
	pet := fs.Bool("pet", false, "啟動桌寵 GUI")
	noGUI := fs.Bool("no-gui", false, "不開桌寵，只跑事件伺服器與審查管線")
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
}

// guiApp 是 *gui.App 的最小介面，測試換成假實作，不開任何視窗。
type guiApp interface {
	presenter
	Run() error
	Quit()
}

var newGUI = func(o gui.Options) guiApp { return gui.New(o) }

// logPresenter 是無 GUI 模式的出口：只在 stderr 留一行訊號摘要。
type logPresenter struct{ w io.Writer }

func (l logPresenter) Present(c ledger.Card) {
	fmt.Fprintf(l.w, "sideeye: 訊號 session=%s topic=%s mood=%s\n", c.SessionID, c.Signal.TopicKey, c.Signal.Mood)
}
func (logPresenter) Observe(string, pet.Mood) {}

// core 串接審查管線與帳本：回饋按鈕的四個出口都在這裡落地。
type core struct {
	p   *pipeline.Pipeline
	led *ledger.Ledger
}

// feedback 套用一次回饋。帳本成功後才改管線狀態，失敗時什麼都不動，使用者可以重試。
func (c *core) feedback(ctx context.Context, card ledger.Card, act ledger.Action) error {
	out, err := c.led.Apply(ctx, card, act)
	if err != nil {
		return err
	}
	c.p.Ack(card.SessionID)
	switch act {
	case ledger.KnewThis:
		c.p.Suppress(card.Signal.TopicKey)
	case ledger.Dismiss:
		c.p.SetReviewEvery(card.SessionID, out.ReviewEvery)
	}
	return nil
}

// dispatch 把一次事件的結果推給出口：先同步 mood，再顯示通過全部防線的訊號。
func dispatch(res pipeline.Result, pres presenter) {
	pres.Observe(res.SessionID, res.Mood)
	if res.Signal != nil {
		pres.Present(ledger.Card{SessionID: res.SessionID, CWD: res.CWD, Signal: *res.Signal})
	}
}

// eventLoop 依序處理事件，直到 ctx 結束。新 session 第一次出現時載回它在帳本裡的退避間隔。
func (c *core) eventLoop(ctx context.Context, events <-chan protocol.Event, pres presenter, stderr io.Writer) {
	seen := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if !seen[ev.SessionID] {
				seen[ev.SessionID] = true
				if n, err := c.led.ReviewEvery(ctx, ev.SessionID); err == nil && n != ledger.BackoffSteps[0] {
					c.p.SetReviewEvery(ev.SessionID, n)
				}
			}
			res, err := c.p.Handle(ctx, ev)
			if err != nil {
				fmt.Fprintf(stderr, "sideeye: 處理事件失敗：%v\n", err)
			}
			dispatch(res, pres)
		}
	}
}

// residentRun 是常駐實例的主體。無 GUI 時 ctx 結束就關閉；GUI 時 app.Run 佔用呼叫它的 goroutine
// （main goroutine），Run 返回或 ctx 結束都會收尾。
func residentRun(ctx context.Context, o residentOpts, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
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
		model, err := modelFromEnv()
		switch {
		case err == nil:
			llm = model
		case errors.Is(err, provider.ErrNoKey):
			fmt.Fprintf(stderr, "sideeye %s: 未設定模型金鑰，只記錄稽核日誌（%s 或資料目錄的 api_key）\n", name, provider.APIKeyEnv)
		default:
			fmt.Fprintf(stderr, "sideeye %s: 模型設定不可用，只記錄稽核日誌：%v\n", name, err)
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
	c := &core{p: p, led: led}

	s, err := server.Start(server.Options{RuntimePath: o.runtimePath, SocketPath: o.socket})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye %s: %v\n", name, err)
		return 1
	}
	defer s.Close()
	fmt.Fprintf(stderr, "sideeye %s: 監聽 %s，runtime.json=%s\n", name, s.Runtime().Addr, o.runtimePath)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var pres presenter = logPresenter{stderr}
	var app guiApp
	if o.gui {
		loaded := pet.LoadRenderer(o.character, uint64(time.Now().UnixNano()))
		app = newGUI(gui.Options{Loaded: loaded, Feedback: c.feedback, Ack: p.Ack, Log: stderr})
		pres = app
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.eventLoop(ctx, s.Events(), pres, stderr)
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
	<-done
	return code
}
