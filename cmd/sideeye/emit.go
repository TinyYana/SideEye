package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter/claude"
	"github.com/TinyYana/SideEye/internal/adapter/codex"
	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/protocol"
)

const (
	// emitStdinTimeout 是 stdin 的總期限，不因分段資料而重設。
	emitStdinTimeout = 100 * time.Millisecond
	// emitTimeout 是轉發到常駐實例的硬上限。逾時就放棄，永不回報給宿主。
	emitTimeout = 150 * time.Millisecond
)

var eventFlags = map[string]string{
	"session_start": protocol.EventSessionStart,
	"prompt_submit": protocol.EventPromptSubmit,
	"tool_step":     protocol.EventToolStep,
	"stop":          protocol.EventTurnStop,
	"session_end":   protocol.EventSessionEnd,
}

// emit 永遠不阻斷宿主 agent：任何情況都 exit 0。
// 只有 Codex 的 Stop 需要回 {"continue":true}，其餘來源（含 Claude Code）與事件 stdout 保持空白，
// 因為 Claude Code 的 SessionStart、UserPromptSubmit 在 exit 0 時 stdout 會被注入對話。
func emit(args []string, stdin io.Reader, stdout, _ io.Writer) int {
	fs := newFlagSet("emit")
	source := fs.String("source", "", "事件來源，codex、omp 或 claude")
	event := fs.String("event", "", "事件類型，例如 stop")
	if err := fs.Parse(args); err != nil {
		return 0
	}
	src := strings.ToLower(strings.TrimSpace(*source))
	if src == "codex" && *event == "stop" {
		// 先輸出，讓 Stop hook 的回應不受轉發失敗影響。
		_, _ = io.WriteString(stdout, "{\"continue\":true}\n")
	}
	var raw []byte
	haveRaw := false
	flag := *event
	if flag == "" && src == "claude" {
		// 沒帶 --event 時由 Claude Code 的 hook_event_name 決定；此路徑需先讀 stdin。
		raw = readStdin(stdin, protocol.MaxEventBytes, emitStdinTimeout)
		flag, _ = claude.ParseHook(raw).EventFlag()
		haveRaw = true
	}
	eventType, ok := eventFlags[flag]
	if !ok || src == "" {
		return 0
	}
	cfg, err := config.Load(config.Path("config.toml"))
	if err != nil {
		// 設定壞掉不阻斷宿主；只套用 SIDEEYE_IGNORE 這一層。
		cfg = config.File{}
	}
	ignoreFlag := os.Getenv("SIDEEYE_IGNORE")
	filter := protocol.BackgroundFilter{IgnoreEnv: cfg.Filter.IgnoreEnv}
	// SIDEEYE_IGNORE 與 ignore_env 不必等 stdin；顯式包含（=0）則繼續。
	if filter.Skip(os.Getenv) {
		return 0
	}
	if !haveRaw {
		raw = readStdin(stdin, protocol.MaxEventBytes, emitStdinTimeout)
	}
	var sessionSource func() protocol.SourceClass
	var build func(string, string, time.Time) protocol.Event
	if src == "claude" {
		hook := claude.ParseHook(raw)
		sessionSource, build = hook.SessionSource, hook.Event
	} else {
		hook := codex.ParseHook(raw)
		sessionSource, build = hook.SessionSource, hook.Event
	}
	// 顯式納入優先於 SessionSource；不要為此開 transcript。
	if ignoreFlag != "0" && filter.SkipSource(os.Getenv, sessionSource()) {
		return 0
	}
	ev := build(src, eventType, time.Now().UTC())
	if err := ev.Validate(); err != nil {
		return 0
	}
	body, err := json.Marshal(ev)
	if err != nil || len(body) > protocol.MaxEventBytes {
		return 0
	}
	runtimePath := config.RuntimePath()
	if runtimePath == "" {
		return 0
	}
	rt, err := protocol.LoadRuntime(runtimePath)
	if err != nil {
		return 0
	}
	_ = postEvent(rt, body)
	return 0
}

type readDeadliner interface {
	SetReadDeadline(time.Time) error
}

// readStdin 在總期限內讀取上限大小的 stdin。支援 deadline 的 reader（真正的 os.Stdin 管線）
// 直接設讀取期限，超時不會留下卡在 Read 的 goroutine；其他 reader 用可取消的讀取 goroutine，
// 並在放棄時關閉 Closer 以解除阻塞。收到完整 JSON 就立即返回，不等宿主關閉寫端。
func readStdin(r io.Reader, max int, total time.Duration) []byte {
	if r == nil {
		return nil
	}
	if f, ok := r.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return nil // 互動終端沒有 payload，不必等
		}
	}
	if d, ok := r.(readDeadliner); ok {
		deadline := time.Now().Add(total)
		if err := d.SetReadDeadline(deadline); err == nil {
			defer d.SetReadDeadline(time.Time{})
			return readUntilComplete(r, max)
		}
	}
	if f, ok := r.(*os.File); ok {
		if out, ok := readFileWithPoll(f, max, total); ok {
			return out
		}
	}
	return readAsync(r, max, total)
}

func readUntilComplete(r io.Reader, max int) []byte {
	var out []byte
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			if len(out) > max {
				return nil
			}
			if json.Valid(out) {
				return out
			}
		}
		if err != nil {
			return out
		}
	}
}

func readAsync(r io.Reader, max int, total time.Duration) []byte {
	type chunk struct {
		data []byte
		err  error
	}
	ch := make(chan chunk, 1)
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }
	closer, _ := r.(io.Closer)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := r.Read(buf)
			var c chunk
			if n > 0 {
				c.data = append([]byte(nil), buf[:n]...)
			}
			c.err = err
			select {
			case ch <- c:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	finish := func() {
		stop()
		if closer != nil {
			_ = closer.Close()
		}
	}
	var out []byte
	timer := time.NewTimer(total)
	defer timer.Stop()
	for {
		select {
		case c := <-ch:
			if len(c.data) > 0 {
				out = append(out, c.data...)
				if len(out) > max {
					finish()
					return nil
				}
				if json.Valid(out) {
					finish()
					return out
				}
			}
			if c.err != nil {
				return out
			}
		case <-timer.C:
			finish()
			return out
		}
	}
}

// localClient 回傳連到常駐實例的 HTTP client 與 base URL（TCP loopback 或 UDS）。
// Bearer Token 只送原始本機端點，重新導向一律不跟隨。
func localClient(rt protocol.Runtime, timeout time.Duration) (*http.Client, string) {
	client := &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if sock, ok := strings.CutPrefix(rt.Addr, "unix:"); ok && sock != "" {
		client.Transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		}
		return client, "http://sideeye"
	}
	return client, "http://" + rt.Addr
}

// localCall 對常駐實例發一次帶 token 的請求，回傳狀態碼。
func localCall(rt protocol.Runtime, method, path string, body []byte, timeout time.Duration) (int, error) {
	client, base := localClient(rt, timeout)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, nil
}

func postEvent(rt protocol.Runtime, body []byte) error {
	_, err := localCall(rt, http.MethodPost, protocol.EventsPath, body, emitTimeout)
	return err
}
