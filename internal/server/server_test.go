package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/protocol"
)

func startTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.RuntimePath == "" {
		opts.RuntimePath = filepath.Join(t.TempDir(), "runtime.json")
	}
	s, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func eventBody(t *testing.T) []byte {
	t.Helper()
	body, err := json.Marshal(protocol.Event{
		Source: "codex", SessionID: "s1", Type: protocol.EventTurnStop,
		CWD: "/repo", TS: time.Unix(1, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func post(t *testing.T, client *http.Client, url, token string, body []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestServerAcceptsAuthenticatedEvent(t *testing.T) {
	s := startTestServer(t, Options{})
	rt, err := protocol.LoadRuntime(s.runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + rt.Addr + protocol.EventsPath
	resp := post(t, client, url, rt.Token, eventBody(t))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}
	select {
	case ev := <-s.Events():
		if ev.Source != "codex" || ev.SessionID != "s1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("event not delivered")
	}
}

func TestServerRejectsUnauthorized(t *testing.T) {
	s := startTestServer(t, Options{})
	rt := s.Runtime()
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + rt.Addr + protocol.EventsPath
	for name, token := range map[string]string{
		"missing":      "",
		"wrong":        strings.Repeat("x", len(rt.Token)),
		"short prefix": "Bearer",
		"wrong scheme": "Basic " + rt.Token,
	} {
		if resp := post(t, client, url, token, eventBody(t)); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, resp.StatusCode)
		}
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("unauthorized event delivered: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestServerRejectsBadRequests(t *testing.T) {
	s := startTestServer(t, Options{})
	rt := s.Runtime()
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + rt.Addr + protocol.EventsPath

	get, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	get.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err := client.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", resp.StatusCode)
	}

	for name, body := range map[string][]byte{
		"invalid json":  []byte(`{`),
		"unknown field": []byte(`{"source":"codex","session_id":"s","type":"turn_stop","cwd":"/","ts":"2026-12-07T10:00:00Z","extra":1}`),
		"invalid event": []byte(`{"source":"codex","session_id":"","type":"turn_stop","cwd":"/","ts":"2026-12-07T10:00:00Z"}`),
		"oversize":      []byte(`{"prompt":"` + strings.Repeat("x", protocol.MaxEventBytes) + `"}`),
	} {
		resp := post(t, client, url, rt.Token, body)
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("%s: status = %d, want 4xx", name, resp.StatusCode)
		}
		if name == "oversize" && resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("oversize: status = %d, want 413", resp.StatusCode)
		}
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("invalid event delivered: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestServerDropsWhenQueueFull(t *testing.T) {
	s := startTestServer(t, Options{QueueSize: 1})
	rt := s.Runtime()
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + rt.Addr + protocol.EventsPath
	for range 3 {
		if resp := post(t, client, url, rt.Token, eventBody(t)); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	}
	if s.Dropped() == 0 {
		t.Fatal("full queue did not drop anything")
	}
}

func TestServerUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	s := startTestServer(t, Options{SocketPath: sock})
	rt := s.Runtime()
	if rt.Addr != "unix:"+sock {
		t.Fatalf("addr = %q", rt.Addr)
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 600", perm)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		},
	}
	resp := post(t, client, "http://sideeye"+protocol.EventsPath, rt.Token, eventBody(t))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestServerCloseRemovesRuntime(t *testing.T) {
	s := startTestServer(t, Options{})
	path := s.runtimePath
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("runtime.json still exists: %v", err)
	}
}

func TestStartRejectsMissingRuntimePath(t *testing.T) {
	if _, err := Start(Options{}); err == nil {
		t.Fatal("empty runtime path accepted")
	}
}

func TestServerRefusesNonSocketPath(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "s.sock")
	if err := os.WriteFile(sock, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Start(Options{RuntimePath: filepath.Join(dir, "runtime.json"), SocketPath: sock})
	if err == nil {
		t.Fatal("non-socket path accepted")
	}
	got, err := os.ReadFile(sock)
	if err != nil || string(got) != "keep" {
		t.Fatalf("non-socket path changed: %q err=%v", got, err)
	}
}

func TestServerReplacesStaleSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	ln.Close() // 留下沒有 listener 的 socket 檔
	if _, err := os.Lstat(sock); err != nil {
		t.Fatalf("stale socket missing: %v", err)
	}
	rtPath := filepath.Join(dir, "runtime.json")
	rt := protocol.Runtime{Version: 1, Addr: "unix:" + sock, Token: strings.Repeat("a", 43), PID: 1 << 30, Started: time.Now()}
	if err := protocol.SaveRuntime(rtPath, rt); err != nil {
		t.Fatal(err)
	}
	s := startTestServer(t, Options{RuntimePath: rtPath, SocketPath: sock})
	if s.Runtime().Addr != "unix:"+sock {
		t.Fatalf("addr = %q", s.Runtime().Addr)
	}
}

func TestServerRefusesUnclaimedStaleSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	ln.Close()
	if _, err := Start(Options{RuntimePath: filepath.Join(dir, "runtime.json"), SocketPath: sock}); err == nil {
		t.Fatal("unclaimed stale socket was reclaimed")
	}
	if _, err := os.Lstat(sock); err != nil {
		t.Fatalf("unclaimed stale socket was removed: %v", err)
	}
}

func TestServerOwnershipLock(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "runtime.json")
	first, err := Start(Options{RuntimePath: rt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(Options{RuntimePath: rt}); err == nil {
		t.Fatal("second instance acquired the same runtime lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Start(Options{RuntimePath: rt})
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
}

func TestServerClosePreservesReplacedResources(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	rtPath := filepath.Join(dir, "runtime.json")
	s, err := Start(Options{RuntimePath: rtPath, SocketPath: sock})
	if err != nil {
		t.Fatal(err)
	}
	other := protocol.Runtime{Version: 1, Addr: "127.0.0.1:1", Token: strings.Repeat("q", 43), PID: 999, Started: time.Now()}
	if err := protocol.SaveRuntime(rtPath, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sock, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := protocol.LoadRuntime(rtPath)
	if err != nil || got.Token != other.Token {
		t.Fatalf("runtime replaced by Close: %+v err=%v", got, err)
	}
	if content, err := os.ReadFile(sock); err != nil || string(content) != "keep" {
		t.Fatalf("socket path replaced by Close: %q err=%v", content, err)
	}
}

func TestServerSocketLockAcrossRuntimePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	first, err := Start(Options{RuntimePath: filepath.Join(dir, "one.json"), SocketPath: sock})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := Start(Options{RuntimePath: filepath.Join(dir, "two.json"), SocketPath: sock}); err == nil {
		t.Fatal("second instance acquired the same socket lock")
	}
}

func TestServerClosePreservesInPlaceRuntimeReplacement(t *testing.T) {
	dir := t.TempDir()
	rtPath := filepath.Join(dir, "runtime.json")
	s, err := Start(Options{RuntimePath: rtPath})
	if err != nil {
		t.Fatal(err)
	}
	other := protocol.Runtime{Version: 1, Addr: "127.0.0.1:1", Token: strings.Repeat("q", 43), PID: 999, Started: time.Now()}
	body, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rtPath, body, 0o600); err != nil { // 同 inode 就地改寫
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rtPath); err != nil {
		t.Fatalf("Close removed another instance's in-place runtime: %v", err)
	}
}

func TestServerRefusesStaleSocketWithLiveOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("UDS 只在 Unix 測試")
	}
	dir, err := os.MkdirTemp("", "sideeye")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	ln.Close()
	rtPath := filepath.Join(dir, "runtime.json")
	rt := protocol.Runtime{Version: 1, Addr: "unix:" + sock, Token: strings.Repeat("a", 43), PID: os.Getpid(), Started: time.Now()}
	if err := protocol.SaveRuntime(rtPath, rt); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(Options{RuntimePath: rtPath, SocketPath: sock}); err == nil {
		t.Fatal("stale socket with a live owner was reclaimed")
	}
	if _, err := os.Lstat(sock); err != nil {
		t.Fatalf("stale socket was removed: %v", err)
	}
}

func call(t *testing.T, method, url, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// health 與 notify-test 都要 Bearer Token；notify-test 只合併成一個待處理訊號，不進事件佇列。
func TestHealthAndNotifyTestNeedToken(t *testing.T) {
	s := startTestServer(t, Options{})
	rt := s.Runtime()
	base := "http://" + rt.Addr
	if got := call(t, http.MethodGet, base+protocol.HealthPath, "").StatusCode; got != http.StatusUnauthorized {
		t.Errorf("health 沒帶 token = %d", got)
	}
	if got := call(t, http.MethodPost, base+protocol.NotifyTestPath, "wrong").StatusCode; got != http.StatusUnauthorized {
		t.Errorf("notify-test 錯 token = %d", got)
	}
	if got := call(t, http.MethodPost, base+protocol.HealthPath, rt.Token).StatusCode; got != http.StatusMethodNotAllowed {
		t.Errorf("health 只收 GET：%d", got)
	}
	if got := call(t, http.MethodGet, base+protocol.NotifyTestPath, rt.Token).StatusCode; got != http.StatusMethodNotAllowed {
		t.Errorf("notify-test 只收 POST：%d", got)
	}
	select {
	case <-s.Pings():
		t.Fatal("沒有成功的 notify-test 不該有訊號")
	default:
	}

	req, _ := http.NewRequest(http.MethodGet, base+protocol.HealthPath, nil)
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		OK  bool `json:"ok"`
		PID int  `json:"pid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.OK || body.PID != rt.PID {
		t.Fatalf("health 回應：%+v %v", body, err)
	}

	for range 3 {
		if got := call(t, http.MethodPost, base+protocol.NotifyTestPath, rt.Token).StatusCode; got != http.StatusNoContent {
			t.Fatalf("notify-test = %d", got)
		}
	}
	<-s.Pings()
	select {
	case <-s.Pings():
		t.Fatal("連續多次要合併成一個訊號")
	default:
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("notify-test 不該產生事件：%+v", ev)
	default:
	}
}
