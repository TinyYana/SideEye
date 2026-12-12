package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/tui"
)

type tuiOpts struct {
	runtimePath string
	socket      string
	dbPath      string
	reviewEvery int64
	sensitivity string
	character   string
	compact     bool
	poll        time.Duration
}

type tuiScreenState struct {
	embedded     bool
	disconnected bool
	compact      bool
	expanded     bool
	toast        string
	toastErr     bool
}

func tuiCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("tui")
	var o tuiOpts
	fs.StringVar(&o.runtimePath, "runtime", config.RuntimePath(), "runtime.json 路徑")
	fs.StringVar(&o.socket, "socket", "", "改用 UDS 路徑（內建無頭模式用）")
	fs.StringVar(&o.dbPath, "db", config.Path("sideeye.db"), "SQLite 資料庫路徑（內建無頭模式用）")
	fs.Int64Var(&o.reviewEvery, "review-every", pipeline.DefaultReviewEvery, "Stage 2 每幾步審查一次")
	fs.StringVar(&o.sensitivity, "sensitivity", observer.SensitivityMid, "介入靈敏度：conservative、balanced 或 proactive")
	fs.StringVar(&o.character, "character", "", "角色包目錄")
	fs.BoolVar(&o.compact, "compact", false, "以精簡模式啟動")
	fs.DurationVar(&o.poll, "poll", 350*time.Millisecond, "狀態同步輪詢間隔")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "sideeye tui: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "sideeye tui: 不認得的參數 %q\n", fs.Arg(0))
		return 2
	}
	if _, err := observer.ParsePreferences(o.sensitivity, "", ""); err != nil {
		fmt.Fprintln(stderr, "sideeye tui: --sensitivity 只接受 conservative、balanced 或 proactive")
		return 2
	}
	if o.poll < 50*time.Millisecond {
		o.poll = 50 * time.Millisecond
	}

	ctx, stop := signal.NotifyContext(context.Background(), tuiExitSignals()...)
	defer stop()
	return runTUI(ctx, o, stdin, stdout, stderr)
}

func probeRuntime(rtPath string) (protocol.Runtime, bool) {
	rt, err := protocol.LoadRuntime(rtPath)
	if err != nil {
		return protocol.Runtime{}, false
	}
	code, err := localCall(rt, http.MethodGet, protocol.HealthPath, nil, 250*time.Millisecond)
	return rt, err == nil && code == http.StatusOK
}

func fetchTUIState(rt protocol.Runtime, cols int, compact, blink bool) (protocol.TUIState, error) {
	client, base := localClient(rt, 600*time.Millisecond)
	cFlag, bFlag := "0", "0"
	if compact {
		cFlag = "1"
	}
	if blink {
		bFlag = "1"
	}
	url := fmt.Sprintf("%s%s?cols=%d&compact=%s&blink=%s&hint=tui", base, protocol.TUIStatePath, cols, cFlag, bFlag)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return protocol.TUIState{}, err
	}
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err := client.Do(req)
	if err != nil {
		return protocol.TUIState{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return protocol.TUIState{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var st protocol.TUIState
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&st); err != nil {
		return protocol.TUIState{}, err
	}
	return st, nil
}

var errFeedbackStale = errors.New("訊號已處理或已過期")

func submitTUIFeedback(rt protocol.Runtime, findingID, action string) error {
	body, err := json.Marshal(protocol.FeedbackRequest{FindingID: findingID, Action: action})
	if err != nil {
		return err
	}
	code, err := localCall(rt, http.MethodPost, protocol.FeedbackPath, body, 2*time.Second)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || code == http.StatusConflict {
		return errFeedbackStale
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("HTTP %d", code)
	}
	return nil
}

func isTTYFile(v any) (*os.File, bool) {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return nil, false
	}
	st, err := f.Stat()
	if err != nil {
		return nil, false
	}
	return f, st.Mode()&os.ModeCharDevice != 0
}

func runTUI(ctx context.Context, o tuiOpts, stdin io.Reader, stdout, stderr io.Writer) int {
	rt, alive := probeRuntime(o.runtimePath)
	embedded := false
	var daemonCancel context.CancelFunc
	var daemonDone chan int
	var daemonErr bytes.Buffer

	if !alive {
		embedded = true
		var daemonCtx context.Context
		daemonCtx, daemonCancel = context.WithCancel(ctx)
		daemonDone = make(chan int, 1)
		go func() {
			daemonDone <- residentRun(daemonCtx, residentOpts{
				runtimePath: o.runtimePath,
				socket:      o.socket,
				dbPath:      o.dbPath,
				reviewEvery: o.reviewEvery,
				sensitivity: o.sensitivity,
				character:   o.character,
				gui:         false,
			}, &daemonErr)
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if next, ok := probeRuntime(o.runtimePath); ok {
				rt, alive = next, true
				break
			}
			select {
			case code := <-daemonDone:
				fmt.Fprintf(stderr, "sideeye tui: 內建旁聽服務啟動失敗（exit %d）：%s\n", code, strings.TrimSpace(daemonErr.String()))
				daemonCancel()
				return 1
			case <-ctx.Done():
				daemonCancel()
				return 0
			case <-time.After(40 * time.Millisecond):
			}
		}
		if !alive {
			daemonCancel()
			fmt.Fprintln(stderr, "sideeye tui: 內建旁聽服務逾時未就緒")
			return 1
		}
	}
	defer func() {
		if daemonCancel != nil {
			daemonCancel()
			select {
			case <-daemonDone:
			case <-time.After(3 * time.Second):
			}
		}
	}()

	inFile, inTTY := isTTYFile(stdin)
	outFile, outTTY := isTTYFile(stdout)
	if inTTY {
		if restore, err := termRaw(int(inFile.Fd())); err == nil {
			defer restore()
		}
	}
	if outTTY {
		_, _ = io.WriteString(stdout, "\x1b[?1049h\x1b[?25l")
		defer func() {
			_, _ = io.WriteString(stdout, "\x1b[0m\x1b[?25h\x1b[?1049l")
		}()
	}

	readSize := func() (int, int) {
		if outTTY {
			return termSize(int(outFile.Fd()))
		}
		return 80, 24
	}

	outFD := -1
	if outTTY {
		outFD = int(outFile.Fd())
	}
	resizeCh, stopResize := watchResize(outFD)
	defer stopResize()

	loopCtx, loopCancel := context.WithCancel(ctx)
	defer loopCancel()

	var keys chan byte
	if stdin != nil {
		keys = make(chan byte, 16)
		go func() {
			defer close(keys)
			buf := make([]byte, 32)
			for {
				n, err := stdin.Read(buf)
				if n > 0 {
					// 遇到 ANSI 逃逸序列（方向鍵等）整段略過，單獨 0x1b 視為 Esc。
					if buf[0] == 0x1b && n > 1 && (buf[1] == '[' || buf[1] == 'O') {
						continue
					}
					for i := 0; i < n; i++ {
						select {
						case keys <- buf[i]:
						case <-loopCtx.Done():
							return
						}
					}
				}
				if err != nil {
					return
				}
			}
		}()
	}

	screen := tuiScreenState{embedded: embedded, compact: o.compact}
	var toastUntil time.Time
	setToast := func(msg string, isErr bool) {
		screen.toast = msg
		screen.toastErr = isErr
		toastUntil = time.Now().Add(2500 * time.Millisecond)
	}

	var cur protocol.TUIState
	var openFinding *protocol.FindingSummary
	activeFinding := func() *protocol.FindingSummary {
		if screen.expanded && openFinding != nil {
			return openFinding
		}
		return cur.Finding
	}
	lastRendered := ""
	cols, rows := readSize()
	blinkUntil := time.Time{}
	nextBlink := time.Now().Add(4 * time.Second)

	refresh := func(force bool) {
		now := time.Now()
		if !toastUntil.IsZero() && now.After(toastUntil) {
			screen.toast = ""
			screen.toastErr = false
			toastUntil = time.Time{}
		}
		blink := false
		if cur.Finding == nil && !cur.Working && cur.Bubble.Kind == "" {
			if now.Before(blinkUntil) {
				blink = true
			} else if !now.Before(nextBlink) {
				blink = true
				blinkUntil = now.Add(220 * time.Millisecond)
				nextBlink = now.Add(4500 * time.Millisecond)
			}
		}
		effCompact := screen.compact || rows < 22 || cols < 52
		st, err := fetchTUIState(rt, cols, effCompact, blink)
		if err != nil {
			// 若外部 daemon 重啟，嘗試重讀 runtime.json。
			if next, ok := probeRuntime(o.runtimePath); ok {
				rt = next
				st, err = fetchTUIState(rt, cols, effCompact, blink)
			}
		}
		if err == nil {
			screen.disconnected = false
			cur = st
			if cur.Finding == nil && openFinding == nil {
				screen.expanded = false
			}
		} else {
			screen.disconnected = true
			screen.expanded = false
			openFinding = nil
			cur = protocol.TUIState{}
		}
		viewState := cur
		if screen.expanded && openFinding != nil {
			viewState.Finding = openFinding
		}
		frame := renderTUIScreen(viewState, cols, rows, screen)
		if force || frame != lastRendered {
			lastRendered = frame
			_, _ = io.WriteString(stdout, frame)
		}
	}

	refresh(true)
	ticker := time.NewTicker(o.poll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-resizeCh:
			cols, rows = readSize()
			refresh(true)
		case <-ticker.C:
			refresh(false)
		case b, ok := <-keys:
			if !ok {
				return 0
			}
			switch b {
			case 'q', 'Q', 0x03:
				return 0
			case '\r', '\n', ' ':
				if screen.expanded {
					screen.expanded = false
					openFinding = nil
					refresh(true)
				} else if cur.Finding != nil {
					cp := *cur.Finding
					openFinding = &cp
					screen.expanded = true
					refresh(true)
				}
			case 0x1b:
				if screen.expanded {
					screen.expanded = false
					openFinding = nil
					refresh(true)
				}
			case 'c', 'C':
				screen.compact = !screen.compact
				if screen.compact {
					setToast("已切換為精簡模式", false)
				} else {
					setToast("已切換為完整桌寵模式", false)
				}
				refresh(true)
			case 'd', 'D':
				if code, err := localCall(rt, http.MethodPost, protocol.NotifyTestPath, nil, 400*time.Millisecond); err != nil || code >= 300 {
					setToast("連線自檢失敗，請確認常駐服務狀態", true)
				} else {
					setToast("已送出連線自檢", false)
				}
				refresh(true)
			case '1', 'a', 'A':
				if handleTUIFeedback(rt, activeFinding(), "archive", "已歸檔並匯出筆記", &screen, setToast) {
					openFinding = nil
				}
				refresh(true)
			case '2', 'i', 'I':
				if handleTUIFeedback(rt, activeFinding(), "dismiss", "已忽略，之後放寬審查間隔", &screen, setToast) {
					openFinding = nil
				}
				refresh(true)
			case '3', 'k', 'K':
				if handleTUIFeedback(rt, activeFinding(), "knew_this", "已加入抑噪名單，之後不再提醒這題", &screen, setToast) {
					openFinding = nil
				}
				refresh(true)
			case '4', 'f', 'F':
				if handleTUIFeedback(rt, activeFinding(), "false_positive", "已記錄為誤報回歸樣本", &screen, setToast) {
					openFinding = nil
				}
				refresh(true)
			}
		}
	}
}

func handleTUIFeedback(rt protocol.Runtime, finding *protocol.FindingSummary, action, okMsg string, screen *tuiScreenState, setToast func(string, bool)) bool {
	if finding == nil {
		return false
	}
	if err := submitTUIFeedback(rt, finding.ID, action); err != nil {
		if errors.Is(err, errFeedbackStale) {
			screen.expanded = false
			setToast("此告警已處理或已過期，已重新同步", false)
			return true
		}
		setToast("回饋寫入失敗，請稍後再試", true)
		return false
	}
	screen.expanded = false
	setToast(okMsg, false)
	return true
}

// renderTUIScreen 將狀態快照與展開證據卡排版為無閃爍整頁 ANSI 畫面（嚴格符合 cols × rows，不折行、不捲屏）。
func renderTUIScreen(st protocol.TUIState, cols, rows int, screen tuiScreenState) string {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	const (
		reset   = "\x1b[0m"
		bold    = "\x1b[1m"
		dim     = "\x1b[38;2;148;163;184m"
		muted   = "\x1b[38;2;100;116;139m"
		mint    = "\x1b[38;2;125;211;182m"
		tomato  = "\x1b[38;2;229;77;46m"
		amber   = "\x1b[38;2;245;165;36m"
		cyan    = "\x1b[38;2;56;189;248m"
		ink     = "\x1b[38;2;241;245;249m"
		clearLn = "\x1b[K"
	)

	modeBadge := "已連線"
	if screen.embedded {
		modeBadge = "內建旁聽"
	}
	if screen.disconnected {
		modeBadge = "連線中斷"
	}
	moodText, moodColor := "待命", mint
	switch {
	case screen.disconnected:
		moodText, moodColor = "等待服務重連…", amber
	case st.Finding != nil:
		moodText, moodColor = "有告警待確認", tomato
	case st.Working || st.Mood == "side_eye":
		moodText, moodColor = "旁聽中", cyan
	case st.Bubble.Kind == "murmur":
		moodText, moodColor = "回合點評", mint
	case st.Bubble.Kind == "notice":
		moodText, moodColor = "連線通知", cyan
	}
	header := bold + ink + " SideEye" + reset + muted + "  [" + modeBadge + "]  " + reset + moodColor + "● " + moodText + reset
	rule := muted + strings.Repeat("─", cols) + reset

	var footer string
	if screen.disconnected {
		footer = dim + " 連線中斷，等待服務恢復…  [q] 離開" + reset
	} else if st.Finding != nil {
		if screen.expanded {
			footer = dim + " [Enter/Esc] 收合  [1/a] 歸檔  [2/i] 忽略  [3/k] 原本就知道  [4/f] 誤報  [q] 離開" + reset
		} else {
			footer = dim + " [Enter] 展開證據  [1/a] 歸檔  [2/i] 忽略  [3/k] 已知  [4/f] 誤報  [d] 自檢  [q] 離開" + reset
		}
	} else {
		footer = dim + " [d] 連線自檢  [c] 精簡切換  [q] 離開" + reset
	}
	if screen.toast != "" {
		toastColor := mint
		if screen.toastErr {
			toastColor = amber
		}
		footer = " " + toastColor + tui.SanitizeTerminalLine(screen.toast) + reset
	}

	var body []string
	if screen.disconnected {
		body = append(body, " "+amber+"● SideEye 服務連線中斷，等待重新連上 sideeye serve…"+reset)
	} else if screen.expanded && st.Finding != nil {
		ev := make([]tui.DetailEvidence, 0, len(st.Finding.Evidence))
		for _, item := range st.Finding.Evidence {
			ev = append(ev, tui.DetailEvidence{Ref: item.Ref, Quote: item.Quote})
		}
		cardLines := tui.RenderDetailCard(tui.DetailCardData{
			Tag:          st.Finding.Tag,
			Attribution:  st.Finding.Attribution,
			Severity:     st.Finding.Severity,
			Title:        st.Finding.Title,
			Explain:      st.Finding.ExplainMD,
			VerifyAction: st.Finding.VerifyAction,
			Evidence:     ev,
		}, cols)
		// 水平置中證據卡，視覺上與上方桌寵保持平衡。
		if len(cardLines) > 0 {
			cardW := tui.DisplayWidth(cardLines[0])
			if pad := (cols - cardW) / 2; pad > 0 {
				prefix := strings.Repeat(" ", pad)
				for i := range cardLines {
					cardLines[i] = prefix + cardLines[i]
				}
			}
		}
		// 終端夠高時同時保留半塊字符小人＋展開證據卡；較矮的分割窗只專心顯示證據卡避免裁切。
		availH := max(1, rows-4)
		if len(st.Lines) > 0 && len(st.Lines)+len(cardLines) <= availH {
			body = append(body, st.Lines...)
			if len(st.Lines)+1+len(cardLines) <= availH {
				body = append(body, "")
			}
			body = append(body, cardLines...)
		} else {
			body = append(body, cardLines...)
		}
	} else {
		body = append(body, st.Lines...)
	}

	lines := make([]string, 0, rows)
	if rows >= 5 {
		availH := rows - 4
		if len(body) > availH {
			body = body[:availH]
		}
		topPad := (availH - len(body)) / 2
		if topPad < 0 {
			topPad = 0
		}
		lines = append(lines, header, rule)
		for i := 0; i < topPad; i++ {
			lines = append(lines, "")
		}
		lines = append(lines, body...)
		for len(lines) < rows-2 {
			lines = append(lines, "")
		}
		lines = append(lines, rule, footer)
	} else {
		lines = append(lines, header)
		if rows >= 3 && len(body) > 0 {
			need := rows - 2
			if len(body) > need {
				body = body[:need]
			}
			lines = append(lines, body...)
		}
		for len(lines) < rows-1 {
			lines = append(lines, "")
		}
		if rows >= 2 {
			lines = append(lines, footer)
		}
	}
	if len(lines) > rows {
		lines = lines[:rows]
	}

	var sb strings.Builder
	sb.WriteString("\x1b[H")
	for i, l := range lines {
		sb.WriteString(tui.ClipANSI(l, cols))
		sb.WriteString(reset)
		sb.WriteString(clearLn)
		if i < len(lines)-1 {
			sb.WriteString("\r\n")
		}
	}
	return sb.String()
}
