package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/server"
)

func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SIDEEYE_HOME", dir)
	t.Setenv("SIDEEYE_RUNTIME", filepath.Join(dir, "runtime.json"))
	t.Setenv("SIDEEYE_IGNORE", "")
	return dir
}

func TestEmitCodexStopOnly(t *testing.T) {
	isolate(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"codex stop", []string{"emit", "--source", "codex", "--event", "stop"}, `{"continue":true}`},
		{"codex prompt", []string{"emit", "--source", "codex", "--event", "prompt_submit"}, ""},
		{"omp stop", []string{"emit", "--source", "omp", "--event", "stop"}, ""},
		{"no flags", []string{"emit"}, ""},
		{"bad flag still exits 0", []string{"emit", "--nope"}, ""},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		if code := run(c.args, strings.NewReader(""), &out, &errb); code != 0 {
			t.Errorf("%s: exit = %d, want 0", c.name, code)
		}
		if got := strings.TrimSpace(out.String()); got != c.want {
			t.Errorf("%s: stdout = %q, want %q", c.name, got, c.want)
		}
	}
}

// 宿主不一定關閉 stdin 寫端；emit 不得等 EOF。
func TestEmitDoesNotWaitForStdinEOF(t *testing.T) {
	isolate(t)
	pr, pw := io.Pipe()
	defer pw.Close()
	go pw.Write([]byte(`{"hook_event_name":"Stop"}`)) // 寫完但不關閉

	done := make(chan int, 1)
	var out bytes.Buffer
	go func() { done <- run([]string{"emit", "--source", "codex", "--event", "stop"}, pr, &out, io.Discard) }()
	select {
	case code := <-done:
		if code != 0 || strings.TrimSpace(out.String()) != `{"continue":true}` {
			t.Fatalf("code=%d stdout=%q", code, out.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("emit blocked waiting for stdin EOF")
	}
}

func startServer(t *testing.T) *server.Server {
	t.Helper()
	path := os.Getenv("SIDEEYE_RUNTIME")
	s, err := server.Start(server.Options{RuntimePath: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestEmitForwardsEvent(t *testing.T) {
	isolate(t)
	s := startServer(t)
	var out, errb bytes.Buffer
	code := run([]string{"emit", "--source", "codex", "--event", "prompt_submit"}, strings.NewReader(
		`{"session_id":"s1","cwd":"/repo","prompt":"hello","transcript_path":"/tmp/x.jsonl"}`), &out, &errb)
	if code != 0 || out.Len() != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), errb.String())
	}
	select {
	case ev := <-s.Events():
		if ev.Source != "codex" || ev.SessionID != "s1" || ev.Type != protocol.EventPromptSubmit || ev.Prompt != "hello" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("event not forwarded")
	}
}

func TestEmitFailOpenWhenServerDown(t *testing.T) {
	isolate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	rt := protocol.Runtime{Version: 1, Addr: addr, Token: strings.Repeat("a", 43), PID: 1, Started: time.Now()}
	if err := protocol.SaveRuntime(os.Getenv("SIDEEYE_RUNTIME"), rt); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var out bytes.Buffer
	code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), &out, io.Discard)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if strings.TrimSpace(out.String()) != `{"continue":true}` {
		t.Fatalf("stdout = %q", out.String())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("emit took %v with no server", elapsed)
	}
}

func TestEmitIgnoresOversizedStdin(t *testing.T) {
	isolate(t)
	s := startServer(t)
	var out bytes.Buffer
	payload := `{"session_id":"s1","prompt":"` + strings.Repeat("x", protocol.MaxEventBytes) + `"}`
	if code := run([]string{"emit", "--source", "codex", "--event", "prompt_submit"}, strings.NewReader(payload), &out, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("oversized event forwarded: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEmitHonorsSideEyeIgnore(t *testing.T) {
	isolate(t)
	s := startServer(t)
	t.Setenv("SIDEEYE_IGNORE", "1")
	code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("ignored event forwarded: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEmitForwardsToUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	isolate(t)
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	s, err := server.Start(server.Options{RuntimePath: os.Getenv("SIDEEYE_RUNTIME"), SocketPath: sock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		if ev.SessionID != "s1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("event not forwarded over UDS")
	}
}

func TestEmitIgnoresRejectedToken(t *testing.T) {
	isolate(t)
	s := startServer(t)
	rt, err := protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
	if err != nil {
		t.Fatal(err)
	}
	rt.Token = strings.Repeat("z", 43)
	if err := protocol.SaveRuntime(os.Getenv("SIDEEYE_RUNTIME"), rt); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("rejected token event delivered: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEmitHonorsIgnoreEnv(t *testing.T) {
	dir := isolate(t)
	t.Setenv("MY_WORKER_MARK", "1")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[filter]\nignore_env = [\"MY_WORKER_MARK\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startServer(t)
	code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("ignore_env event forwarded: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEmitSIDEEYEIgnoreZeroOverridesIgnoreEnv(t *testing.T) {
	dir := isolate(t)
	t.Setenv("MY_WORKER_MARK", "1")
	t.Setenv("SIDEEYE_IGNORE", "0")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[filter]\nignore_env = [\"MY_WORKER_MARK\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startServer(t)
	code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case <-s.Events():
	case <-time.After(time.Second):
		t.Fatal("SIDEEYE_IGNORE=0 did not override ignore_env")
	}
}

func TestRunRouting(t *testing.T) {
	isolate(t) // 裸 sideeye 會走桌寵路徑；TestMain 已把 GUI 換成立即失敗的假實作
	for args, want := range map[string]int{"version": 0, "bogus": 2, "eval": 0, "": 1} {
		var a []string
		if args != "" {
			a = []string{args}
		}
		if code := run(a, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}); code != want {
			t.Errorf("run(%q) = %d, want %d", args, code, want)
		}
	}
}

func TestRunSetupUsesTempHomes(t *testing.T) {
	dir := t.TempDir()
	codexHome := filepath.Join(dir, "codex")
	ompHome := filepath.Join(dir, "omp")
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("OMP_HOME", ompHome)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
	var out, errb bytes.Buffer
	if code := run([]string{"setup"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("setup exit = %d stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "/hooks") {
		t.Fatalf("setup missing /hooks guidance: %q", out.String())
	}
	hooks, err := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(hooks, []byte(": sideeye-hook-form=1;")) {
		t.Fatal("hooks.json missing SideEye commands")
	}
	if _, err := os.Stat(filepath.Join(ompHome, "agent", "extensions", "sideeye-omp.ts")); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"setup"}, strings.NewReader(""), io.Discard, io.Discard); code != 0 {
		t.Fatalf("second setup exit = %d", code)
	}
	if code := run([]string{"setup", "--remove"}, strings.NewReader(""), io.Discard, io.Discard); code != 0 {
		t.Fatalf("remove exit = %d", code)
	}
	after, err := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(after, []byte(": sideeye-hook-form=1;")) {
		t.Fatal("remove left SideEye hooks")
	}
	if _, err := os.Stat(filepath.Join(ompHome, "agent", "extensions", "sideeye-omp.ts")); !os.IsNotExist(err) {
		t.Fatal("remove left OMP extension")
	}
}

func TestEmitDoesNotFollowRedirects(t *testing.T) {
	isolate(t)
	var targetHits, redirectHits atomic.Int64
	var sawBearer atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			sawBearer.Store(true)
		}
		http.Redirect(w, r, target.URL+protocol.EventsPath, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	u, err := url.Parse(redirect.URL)
	if err != nil {
		t.Fatal(err)
	}
	rt := protocol.Runtime{Version: 1, Addr: u.Host, Token: strings.Repeat("a", 43), PID: 1, Started: time.Now()}
	if err := protocol.SaveRuntime(os.Getenv("SIDEEYE_RUNTIME"), rt); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(`{"session_id":"s1"}`), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if redirectHits.Load() != 1 || targetHits.Load() != 0 {
		t.Fatalf("redirects: first=%d target=%d, want 1/0", redirectHits.Load(), targetHits.Load())
	}
	if !sawBearer.Load() {
		t.Fatal("Bearer token was not sent to the configured endpoint")
	}
}

func TestReadStdinStopsAtCompleteJSON(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	go pw.Write([]byte(`{"session_id":"s1"}`)) // 不關閉寫端
	start := time.Now()
	got := readStdin(pr, 1<<20, time.Second)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("readStdin waited for EOF: %v", elapsed)
	}
	if !json.Valid(got) {
		t.Fatalf("readStdin returned incomplete JSON: %q", got)
	}
}

func TestReadStdinUsesTotalDeadline(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() {
		for range 20 {
			if _, err := pw.Write([]byte(`{"session_id":`)); err != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	start := time.Now()
	_ = readStdin(pr, 1<<20, 60*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("idle-style deadline kept resetting: %v", elapsed)
	}
}

func TestReadStdinDeadlineLeavesNoBlockedGoroutine(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pw.Close()
	before := runtime.NumGoroutine()
	_ = readStdin(pr, 1<<20, 30*time.Millisecond)
	pr.Close()
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("goroutines grew from %d to %d", before, after)
	}
}

func transcriptWithSource(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	line := fmt.Sprintf(`{"type":"session_meta","payload":{"source":%s}}`+"\n", source)
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEmitDropsBackgroundSessionSource(t *testing.T) {
	isolate(t)
	s := startServer(t)
	path := transcriptWithSource(t, `{"subagent":{"other":"guardian"}}`)
	payload, err := json.Marshal(map[string]string{"session_id": "s1", "transcript_path": path, "source": "startup"})
	if err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"emit", "--source", "codex", "--event", "stop"}, bytes.NewReader(payload), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("background event forwarded: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestEmitExplicitIncludeOverridesBackground(t *testing.T) {
	isolate(t)
	s := startServer(t)
	t.Setenv("SIDEEYE_IGNORE", "0")
	path := transcriptWithSource(t, `{"subagent":{"other":"guardian"}}`)
	payload, err := json.Marshal(map[string]string{"session_id": "s1", "transcript_path": path})
	if err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"emit", "--source", "codex", "--event", "stop"}, bytes.NewReader(payload), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		if ev.SessionID != "s1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("SIDEEYE_IGNORE=0 did not override background source")
	}
}

func TestEmitBackgroundSourceFromHookPayload(t *testing.T) {
	isolate(t)
	s := startServer(t)
	payload := `{"session_id":"s1","source":{"subagent":{"other":"guardian"}}}`
	if code := run([]string{"emit", "--source", "codex", "--event", "stop"}, strings.NewReader(payload), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("hook source background forwarded: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}
