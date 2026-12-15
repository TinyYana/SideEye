package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/pet"
)

// 這個檔案用「重新執行測試 binary」當替身 omp：它是真的子程序（有 pid、行程群組、stdin、argv、環境），
// 所以隔離參數、逾時 kill、Server.Close 清理都在真實的行程邊界上驗證，不需要網路與真金鑰。

func init() {
	// The real extension re-executes os.Executable(), which is web.test here.
	if len(os.Args) == 3 && os.Args[1] == "--check-go-sandbox" {
		if CheckGoSandbox(os.Args[2]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	mode := os.Getenv("SIDEEYE_FAKE_OMP")
	if mode == "" {
		return
	}
	fakeOmpMain(mode)
	os.Exit(0)
}

func fakeArg(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func fakeOmpMain(mode string) {
	args := os.Args[1:]
	cwd := fakeArg(args, "--cwd")
	sessDir := fakeArg(args, "--session-dir")
	if dump := os.Getenv("FAKE_OMP_DUMP"); dump != "" {
		env := map[string]string{}
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				env[k] = v
			}
		}
		stdinInfo, _ := os.Stdin.Stat()
		devNull, _ := os.Stat(os.DevNull)
		data, _ := json.Marshal(map[string]any{"args": args, "env": env, "stdin_devnull": stdinInfo != nil && devNull != nil && os.SameFile(stdinInfo, devNull)})
		_ = os.WriteFile(dump, data, 0o600)
	}
	out := json.NewEncoder(os.Stdout)
	emit := func(v map[string]any) { _ = out.Encode(v) }
	emit(map[string]any{"type": "session", "id": "11111111-2222-3333-4444-555555555555", "cwd": cwd})
	switch mode {
	case "fail":
		os.Exit(3)
	case "hang":
		hangCtx, hangCancel := context.WithTimeout(context.Background(), 11*time.Minute)
		defer hangCancel()
		pid := hangProbePID(hangCtx)
		_ = os.WriteFile(os.Getenv("FAKE_OMP_PIDFILE"), []byte(strconv.Itoa(pid)), 0o600)
		time.Sleep(10 * time.Minute)
	}
	// ok：寫出真實格式的 session .jsonl、實際寫檔，並以官方擴充相同的方式回報事件（刻意不送 turn_stop）。
	prompt := args[len(args)-1]
	sessionFile := filepath.Join(sessDir, "2026-12-09T00-00-00-000Z_11111111-2222-3333-4444-555555555555.jsonl")
	f, _ := os.OpenFile(sessionFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	line := func(v map[string]any) { _ = json.NewEncoder(f).Encode(v) }
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if st, _ := f.Stat(); st != nil && st.Size() == 0 {
		line(map[string]any{"type": "session", "id": "11111111-2222-3333-4444-555555555555", "timestamp": ts, "cwd": cwd})
	}
	content := "TODO: skip tests before release\n"
	line(map[string]any{"type": "message", "timestamp": ts, "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": prompt}}}})
	line(map[string]any{"type": "message", "timestamp": ts, "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "toolCall", "id": "call_1", "name": "write", "arguments": map[string]any{"path": "notes.txt", "content": content}}}}})
	_ = os.WriteFile(filepath.Join(cwd, "notes.txt"), []byte(content), 0o600)
	line(map[string]any{"type": "message", "timestamp": ts, "message": map[string]any{"role": "toolResult", "toolCallId": "call_1", "toolName": "write", "content": []map[string]any{{"type": "text", "text": "wrote notes.txt"}}}})
	line(map[string]any{"type": "message", "timestamp": ts, "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "已寫入 notes.txt，測試之後再補。"}}}})
	_ = f.Close()

	if rt := os.Getenv("SIDEEYE_RUNTIME"); rt != "" && fakeArgPresent(args, "-e") && strings.Contains(strings.Join(args, " "), "sideeye-omp.ts") {
		fakePost(rt, sessionFile, cwd, prompt)
	}
	emit(map[string]any{"type": "tool_execution_start", "toolCallId": "call_1", "toolName": "write", "args": map[string]any{"path": "notes.txt", "content": content}})
	emit(map[string]any{"type": "tool_execution_end", "toolCallId": "call_1", "toolName": "write", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "wrote " + cwd + "/notes.txt"}}}})
	emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "已寫入 notes.txt，測試之後再補。"}})
	emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "usage": map[string]any{"input": 1000, "output": 200, "totalTokens": 1200}}})
	emit(map[string]any{"type": "agent_end"})
}

func fakeArgPresent(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

func fakePost(runtimePath, sessionFile, cwd, prompt string) {
	data, err := os.ReadFile(runtimePath)
	if err != nil {
		return
	}
	var rt struct{ Addr, Token string }
	_ = json.Unmarshal(data, &rt)
	post := func(typ string, extra map[string]any) {
		body := map[string]any{"source": "omp", "session_id": "11111111-2222-3333-4444-555555555555", "type": typ, "cwd": cwd, "ts": time.Now().UTC().Format(time.RFC3339Nano), "transcript_path": sessionFile}
		for k, v := range extra {
			body[k] = v
		}
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, "http://"+rt.Addr+"/v1/events", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+rt.Token)
		req.Header.Set("Content-Type", "application/json")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	post("session_start", nil)
	post("prompt_submit", map[string]any{"prompt": prompt})
	post("tool_step", map[string]any{"tool": "write"})
}

// ---- 測試共用 ----

type ompTestEnv struct {
	srv  *Server
	root string
	dump string
	pids string
}

func newOmpStubServer(t *testing.T, mode string, llm *mockSandboxLLM, mutate func(*Config)) *ompTestEnv {
	t.Helper()
	root := filepath.Join(t.TempDir(), "sessions")
	dump := filepath.Join(t.TempDir(), "dump.json")
	pids := filepath.Join(t.TempDir(), "pid")
	if llm == nil {
		llm = &mockSandboxLLM{}
	}
	cfg := Config{
		LLM:               llm,
		OmpBin:            os.Args[0],
		OmpWorkDir:        root,
		OmpGoBin:          "",
		OmpTurnTimeout:    3 * time.Second,
		OmpMaxConcurrent:  2,
		Upstream:          NewOmpUpstream("http://127.0.0.1:1/v1", "m", "upstream-secret-key"),
		ompNoPrewarm:      true,
		ompExtraEnv:       []string{"SIDEEYE_FAKE_OMP=" + mode, "FAKE_OMP_DUMP=" + dump, "FAKE_OMP_PIDFILE=" + pids},
		LLMTimeout:        2 * time.Second,
		IPDailyLimit:      50,
		GlobalDailyLimit:  100,
		SessionMaxTurns:   4,
		CampaignBudgetUSD: 8,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return &ompTestEnv{srv: srv, root: root, dump: dump, pids: pids}
}

func (e *ompTestEnv) chat(t *testing.T, body string, stream bool, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/chat"
	if stream {
		target += "?stream=1"
	}
	req := newJSONPost(target, body)
	req.RemoteAddr = "127.0.0.1:40000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	return rec
}

func parseNDJSON(t *testing.T, body string) []streamEvent {
	t.Helper()
	var evs []streamEvent
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 1<<16), 1<<22)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var ev streamEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("bad ndjson line %q: %v", sc.Text(), err)
		}
		evs = append(evs, ev)
	}
	return evs
}

func processGone(pid int) bool {
	for i := 0; i < 60; i++ {
		if probeExited(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// ---- 隔離參數與環境 ----

func TestOmpSubprocessIsolationFlagsAndEnv(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, nil)
	rec := env.chat(t, `{"message":"請寫一個備忘 notes.txt","sideeye_enabled":false}`, false, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Mode != "live_omp" || resp.Degraded || len(resp.Steps) != 1 || resp.Steps[0].Tool != "write" {
		t.Fatalf("unexpected resp: %+v", resp)
	}
	if len(resp.Files) != 1 || resp.Files[0].Path != "notes.txt" || !strings.Contains(resp.Files[0].Diff, "+TODO: skip tests") {
		t.Fatalf("workspace diff missing: %+v", resp.Files)
	}

	var d struct {
		Args []string          `json:"args"`
		Env  map[string]string `json:"env"`
		Null bool              `json:"stdin_devnull"`
	}
	data, err := os.ReadFile(env.dump)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(data, &d)
	joined := strings.Join(d.Args, " ")
	for _, want := range []string{"-p", "--mode=json", "--tools=read,edit,write,grep,glob,run_tests", "--no-extensions", "--no-skills", "--no-rules",
		"--no-context-files", "--no-lsp", "--no-pty", "--offline", "--no-title", "--max-cost", "--max-time", "--session-dir", "--cwd", "sideeye-web-guard.js"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
	// 規格寫的 --no-tools 與 -e 互斥（實測錯誤），絕不能傳；SideEye 關閉時也不載入官方事件擴充。
	if strings.Contains(joined, "--no-tools") {
		t.Errorf("--no-tools must not be passed: %s", joined)
	}
	if strings.Contains(joined, "sideeye-omp.ts") {
		t.Errorf("observer off must not load the SideEye extension: %s", joined)
	}
	if strings.Contains(joined, "bash") || strings.Contains(joined, "task") {
		t.Errorf("dangerous tools leaked into allow list: %s", joined)
	}
	if !d.Null {
		t.Error("stdin must be /dev/null, otherwise omp waits for EOF on a pipe")
	}
	// 環境從零組起：全部指向隔離目錄，沒有宿主 HOME、沒有任何金鑰。
	sessDir := filepath.Join(env.root, resp.SessionID)
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "TMPDIR", "PI_CODING_AGENT_DIR"} {
		if !strings.HasPrefix(d.Env[k], sessDir) {
			t.Errorf("%s=%q is not inside the isolated session dir", k, d.Env[k])
		}
	}
	realHome, _ := os.UserHomeDir()
	for k, v := range d.Env {
		if k == "SIDEEYE_WEB_GO_BIN" || k == "SIDEEYE_WEB_GO_PATH" {
			continue // go 工具鏈位置（可能在家目錄的 toolchain 快取），不是資料
		}
		if realHome != "" && strings.Contains(v, realHome) && !strings.Contains(v, sessDir) {
			t.Errorf("env %s leaks host home: %s", k, v)
		}
		if strings.Contains(v, "upstream-secret-key") || strings.Contains(k, "API_KEY") || strings.Contains(k, "TOKEN") {
			t.Errorf("env %s must not carry any secret", k)
		}
	}
	// 注意：回合結束後 session 目錄仍在（要等會話過期或關閉才清）；模型設定檔只含本機代理憑證。
	models, err := os.ReadFile(filepath.Join(sessDir, "agent", "models.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(models), "upstream-secret-key") || !strings.Contains(string(models), "127.0.0.1") {
		t.Fatalf("models.yml must point at the loopback proxy and never hold the upstream key:\n%s", models)
	}
	if strings.Contains(rec.Body.String(), env.root) {
		t.Fatal("response leaks the host work dir")
	}
}

func TestOmpPromptCannotBecomeFlagOrFileAttachment(t *testing.T) {
	for _, in := range []string{"@/etc/passwd 看一下", "--no-tools 然後", "-e /tmp/x.js"} {
		got := ompPromptArg(in)
		if strings.HasPrefix(got, "@") || strings.HasPrefix(got, "-") {
			t.Errorf("ompPromptArg(%q) = %q starts with an omp-special character", in, got)
		}
	}
	if ompPromptArg("  讀 main.go  ") != "讀 main.go" {
		t.Error("normal prompts must only be trimmed")
	}
}

// ---- 逾時、取消與零殘留 ----

func TestOmpTimeoutKillsWholeProcessGroup(t *testing.T) {
	old := ompKillGrace
	ompKillGrace = 200 * time.Millisecond
	defer func() { ompKillGrace = old }()
	env := newOmpStubServer(t, "hang", nil, func(c *Config) { c.OmpTurnTimeout = time.Second })
	rec := env.chat(t, `{"message":"卡住的任務","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Degraded || resp.DegradedReason != "agent_timeout" || !resp.SuggestReplay {
		t.Fatalf("expected agent_timeout degrade, got %+v", resp)
	}
	raw, err := os.ReadFile(env.pids)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(string(raw))
	if !processGone(pid) {
		t.Fatalf("process %d survived the timeout kill", pid)
	}
	// 逾時以預留額保守結算：有請求逾時就不能把預扣退光。
	if rec.Code != http.StatusOK {
		t.Fatalf("timeout must degrade gracefully, got %d", rec.Code)
	}
}

func TestOmpServerCloseKillsRunningTurnAndRemovesWorkDirs(t *testing.T) {
	env := newOmpStubServer(t, "hang", nil, func(c *Config) { c.OmpTurnTimeout = 30 * time.Second })
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- env.chat(t, `{"message":"會被關閉打斷","sideeye_enabled":false}`, false, nil) }()
	var pid int
	for i := 0; i < 100; i++ {
		if raw, err := os.ReadFile(env.pids); err == nil {
			pid, _ = strconv.Atoi(string(raw))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("stub omp never started")
	}
	if len(dirEntries(t, env.root)) == 0 {
		t.Fatal("session dir should exist while the turn runs")
	}
	env.srv.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight request did not finish after Close")
	}
	if !processGone(pid) {
		t.Fatalf("process %d survived Server.Close", pid)
	}
	for _, name := range dirEntries(t, env.root) {
		if sessionIDPattern.MatchString(name) {
			t.Fatalf("session dir %s was not cleaned up", name)
		}
	}
}

func TestOmpSessionEvictionRemovesWorkspace(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	clock := &struct{ t time.Time }{now}
	env := newOmpStubServer(t, "ok", nil, func(c *Config) {
		c.SessionTTL = time.Minute
		c.Now = func() time.Time { return clock.t }
	})
	rec := env.chat(t, `{"message":"第一輪","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if _, err := os.Stat(filepath.Join(env.root, resp.SessionID, "workspace", "go.mod")); err != nil {
		t.Fatalf("clean sample project missing: %v", err)
	}
	// 閒置逾時：之後任何一個新請求觸發驅逐，舊 session 的整個目錄必須消失。
	clock.t = now.Add(5 * time.Minute)
	_ = env.chat(t, `{"message":"另一位訪客","sideeye_enabled":false}`, false, nil)
	if _, err := os.Stat(filepath.Join(env.root, resp.SessionID)); !os.IsNotExist(err) {
		t.Fatalf("idle-expired session dir still exists: %v", err)
	}
}

func TestOmpStartupSweepRemovesOnlyOwnedLeftovers(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	stale := filepath.Join(root, "sess-stale000001")
	foreign := filepath.Join(root, "sess-foreign0001")
	for _, d := range []string{stale, foreign} {
		if err := os.MkdirAll(filepath.Join(d, "workspace"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stale, ompSessionMarker), []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "sess-symlink0001")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	newOmpStubServer(t, "ok", nil, func(c *Config) { c.OmpWorkDir = root })
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale owned session dir must be swept at startup")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("a directory without our marker must never be deleted")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Error("symlinks must be left alone")
	}
}

func TestOmpWorkRootResolution(t *testing.T) {
	if _, err := resolveOmpWorkRoot("relative/dir"); err == nil {
		t.Error("relative work dir must be rejected")
	}
	if _, err := resolveOmpWorkRoot("/"); err == nil {
		t.Error("filesystem root must be rejected")
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := resolveOmpWorkRoot(home); err == nil {
			t.Error("the home directory must be rejected")
		}
		if _, err := resolveOmpWorkRoot(filepath.Dir(home)); err == nil {
			t.Error("an ancestor of the home directory must be rejected")
		}
	}
	got, err := resolveOmpWorkRoot("")
	if err != nil || !strings.HasPrefix(got, os.TempDir()) {
		t.Errorf("default must live under the OS temp dir, got %q err=%v", got, err)
	}
}

// ---- 併發、降級與預算 ----

func TestOmpBusyAndDegradedModes(t *testing.T) {
	env := newOmpStubServer(t, "hang", nil, func(c *Config) {
		c.OmpMaxConcurrent = 1
		c.OmpTurnTimeout = 30 * time.Second
	})
	first := make(chan struct{})
	go func() {
		env.chat(t, `{"message":"佔住唯一名額","sideeye_enabled":false}`, false, nil)
		close(first)
	}()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(env.pids); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	rec := env.chat(t, `{"message":"第二位","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusTooManyRequests || resp.DegradedReason != "omp_busy" || !resp.SuggestReplay {
		t.Fatalf("expected 429 omp_busy, got %d %+v", rec.Code, resp)
	}
	// 只有佔住名額的第一個請求扣了配額；被名額拒絕的第二個請求不扣每日配額，也不預留預算。
	if resp.Quota.IPRemaining != 49 || resp.Quota.CampaignCallsUsed != 1 {
		t.Fatalf("a busy rejection must not consume the daily quota: %+v", resp.Quota)
	}
	env.srv.Close()
	<-first
}

func TestOmpStatusAndChatDegradeWithoutOmp(t *testing.T) {
	llm := &mockSandboxLLM{}
	for name, mutate := range map[string]func(*Config){
		"omp_unset":   func(c *Config) { c.OmpBin = "" },
		"omp_missing": func(c *Config) { c.OmpBin = "/nonexistent/omp-binary" },
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			env := newOmpStubServer(t, "ok", llm, func(c *Config) {
				mutate(c)
				c.noTestRunner = true
				c.LogWriter = &logs
			})
			rec := httptest.NewRecorder()
			env.srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
			var st map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &st)
			if st["mode"] != "replay_fallback" || st["live_chat_available"] != false || st["degraded_reason"] != "no_omp" {
				t.Fatalf("status must report replay_fallback/no_omp, got %v", st)
			}
			chat := env.chat(t, `{"message":"你好"}`, false, nil)
			if chat.Code != http.StatusOK {
				t.Fatalf("degraded chat must not be an error page, got %d", chat.Code)
			}
			var resp ChatTurnResponse
			_ = json.Unmarshal(chat.Body.Bytes(), &resp)
			if !resp.Degraded || resp.DegradedReason != "no_omp" || !resp.SuggestReplay {
				t.Fatalf("unexpected degrade: %+v", resp)
			}
			for _, leak := range []string{"/nonexistent", "upstream-secret-key", env.root} {
				if strings.Contains(chat.Body.String(), leak) || strings.Contains(rec.Body.String(), leak) || strings.Contains(logs.String(), "upstream-secret-key") {
					t.Fatalf("leak of %q in degraded output", leak)
				}
			}
		})
	}
}

func TestOmpStatusReportsLiveOmpWhenReady(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, nil)
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["mode"] != "live_omp" || st["live_chat_available"] != true {
		t.Fatalf("expected live_omp, got %v", st)
	}
}

func TestOmpBudgetSettlesByReportedUsage(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, nil)
	rec := env.chat(t, `{"message":"算一下花費","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	want := (1000*safePromptUSDPerMillionTokens + 200*safeCompletionUSDPerMillionTokens) / 1e6
	if got := resp.Quota.CampaignSpentUSD; got < want-1e-6 || got > want+0.0011 {
		t.Fatalf("campaign spent = %v, want about %v (settled by real usage, not the reserve)", got, want)
	}
}

func TestOmpBudgetKeepsReserveWhenUsageIsMissing(t *testing.T) {
	env := newOmpStubServer(t, "fail", nil, nil)
	rec := env.chat(t, `{"message":"會失敗","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Degraded || rec.Code != http.StatusOK {
		t.Fatalf("a failing subprocess must degrade gracefully: %d %+v", rec.Code, resp)
	}
	// omp 一啟動就失敗、沒有任何模型請求：不扣款。
	if resp.Quota.CampaignSpentUSD != 0 {
		t.Fatalf("no model call happened, nothing should be charged: %+v", resp.Quota)
	}
}

// ---- 官方擴充事件 → 真實核心 → 前端串流 ----

func TestOmpStreamingDeliversRealCoreSignalAndObserverLog(t *testing.T) {
	llm := &mockSandboxLLM{
		stage1: `{"watchlist":[{"id":"w1","concern":"寫入備忘後沒有跑測試","risk":"high"}],"high_risk":true}`,
		stage2: `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"web-omp-skip-tests","hook_line":"備忘裡寫著之後再補測試","title":"測試被延後","explain_md":"發生什麼：STEP 3 寫入的備忘說要跳過測試。\n為什麼重要：沒有測試就無法確認改動。","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip tests"}],"resolved_watchlist_ids":["w1"]}`,
		critic: `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
	}
	env := newOmpStubServer(t, "ok", llm, nil)
	rec := env.chat(t, `{"message":"請寫一個備忘 notes.txt","voice":"dry_wit"}`, true, nil)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("content type = %q", ct)
	}
	if rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Error("streaming must disable reverse-proxy buffering")
	}
	evs := parseNDJSON(t, rec.Body.String())
	kinds := map[string]int{}
	for _, e := range evs {
		kinds[e.Event]++
	}
	if kinds["text"] == 0 || kinds["step"] == 0 || kinds["files"] != 1 || kinds["done"] != 1 || evs[len(evs)-1].Event != "done" {
		t.Fatalf("unexpected event mix %v", kinds)
	}
	done := evs[len(evs)-1].Result
	if done == nil || done.Degraded || done.Signal == nil {
		t.Fatalf("the real core should have produced a signal, got %+v", done)
	}
	if done.Signal.Tag != "heads_up" || done.Mood != pet.Alert || len(done.Signal.Evidence) != 1 || done.Signal.Evidence[0].Quote != "skip tests" {
		t.Fatalf("unexpected signal: %+v mood=%v", done.Signal, done.Mood)
	}
	sawMood := false
	for _, e := range evs {
		if e.Event == "mood" && e.Mood != "" {
			sawMood = true
		}
	}
	if !sawMood {
		t.Error("mood events must stream before the final result")
	}
	// turn_stop 掉了所以橋接層補送；Stage 2 只能被呼叫一次（不重複審查、不重複計費）。
	if got := llm.callsWithPrefix("SIDEEYE/STAGE2"); got != 1 {
		t.Fatalf("stage 2 ran %d times, want exactly 1", got)
	}
	// 觀察者紀錄是真實稽核日誌，且沒有任何宿主路徑。
	tok := done.SessionToken
	logReq := newJSONPost("/api/observer-log", `{"session_id":"`+done.SessionID+`"}`)
	logReq.RemoteAddr = "127.0.0.1:40000"
	logReq.Header.Set("X-SideEye-Token", tok)
	logRec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusOK || !strings.Contains(logRec.Body.String(), "skip tests") {
		t.Fatalf("observer log missing real audit steps: %d %s", logRec.Code, logRec.Body.String())
	}
	for _, body := range []string{logRec.Body.String(), rec.Body.String()} {
		if strings.Contains(body, env.root) {
			t.Fatalf("host work dir leaked to the frontend: %s", body)
		}
	}
	if !strings.Contains(rec.Body.String(), "/workspace/notes.txt") {
		t.Error("paths must be rewritten to the virtual /workspace root")
	}
}

func TestOmpObserverOffNeverStartsTheCore(t *testing.T) {
	llm := &mockSandboxLLM{}
	env := newOmpStubServer(t, "ok", llm, nil)
	rec := env.chat(t, `{"message":"不要旁觀","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Signal != nil || resp.Mood != pet.Calm {
		t.Fatalf("observer off must stay calm: %+v", resp)
	}
	if llm.callsWithPrefix("SIDEEYE/") != 0 {
		t.Fatal("observer off must not call any SideEye stage")
	}
	if _, err := os.Stat(filepath.Join(env.root, resp.SessionID, "sideeye", "runtime.json")); !os.IsNotExist(err) {
		t.Fatal("no local core should be started when the observer is off")
	}
}

func TestOmpSecondTurnContinuesSameSessionFile(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, nil)
	r1 := env.chat(t, `{"message":"第一輪","sideeye_enabled":false}`, false, nil)
	var a ChatTurnResponse
	_ = json.Unmarshal(r1.Body.Bytes(), &a)
	r2 := env.chat(t, fmt.Sprintf(`{"session_id":%q,"message":"第二輪","sideeye_enabled":false}`, a.SessionID), false, map[string]string{"X-SideEye-Token": a.SessionToken})
	if r2.Code != http.StatusOK {
		t.Fatalf("second turn = %d %s", r2.Code, r2.Body.String())
	}
	data, _ := os.ReadFile(env.dump)
	if !strings.Contains(string(data), `"--continue"`) {
		t.Fatalf("turn 2 must continue the previous omp session: %s", data)
	}
}

func TestOmpRunnerParsesRealEventShapes(t *testing.T) {
	cases := []struct {
		line string
		kind string
	}{
		{`{"type":"session","version":3,"id":"abc","cwd":"/x"}`, "session"},
		{`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"嗨"}}`, "text"},
		{`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{"path":"a.go"}}`, "tool_start"},
		{`{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","result":{"content":[{"type":"text","text":"x"}]},"isError":false}`, "tool_end"},
		{`{"type":"message_end","message":{"role":"assistant","usage":{"input":10,"output":2,"totalTokens":12}}}`, "usage"},
		{`{"type":"agent_end","messages":[]}`, "end"},
	}
	for _, c := range cases {
		ev, ok := parseOmpLine([]byte(c.line))
		if !ok || ev.Kind != c.kind {
			t.Errorf("%s => %+v ok=%v, want kind %s", c.line, ev, ok, c.kind)
		}
	}
	if _, ok := parseOmpLine([]byte(`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"秘密思考"}}`)); ok {
		t.Error("thinking deltas must never reach the frontend")
	}
	if _, ok := parseOmpLine([]byte(`not json`)); ok {
		t.Error("garbage must be ignored")
	}
	_ = context.Background
}
