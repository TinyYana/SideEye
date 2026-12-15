package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/web"
)

type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{
		conns:  make(chan net.Conn, 4),
		closed: make(chan struct{}),
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0}
}

func (l *pipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		client.Close()
		server.Close()
		return nil, errors.New("listener closed")
	case <-ctx.Done():
		client.Close()
		server.Close()
		return nil, ctx.Err()
	}
}

func TestServeUntilSignalGracefulShutdown(t *testing.T) {
	srv, err := web.NewServer(web.Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	httpSrv := srv.HTTPServer()
	ln := newPipeListener()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- serveUntilSignal(ctx, httpSrv, ln, &stderr)
	}()

	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{DialContext: ln.DialContext},
	}
	defer client.CloseIdleConnections()

	reqCtx, reqCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://sideeye.local/healthz", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveUntilSignal exit code = %d, stderr = %s", code, stderr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("伺服器未在逾時內完成關閉")
	}
}

func TestRunInvalidEnvReturnsExit2(t *testing.T) {
	var stderr bytes.Buffer
	code := run(func(k string) string {
		if k == "SIDEEYE_WEB_IP_DAILY_LIMIT" {
			return "not-a-number"
		}
		return ""
	}, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "SIDEEYE_WEB_IP_DAILY_LIMIT") {
		t.Fatalf("stderr 應說明錯誤的環境變數，實際：%q", stderr.String())
	}
}

func TestRunCheckEnvFlagsAndRedaction(t *testing.T) {
	dir := t.TempDir()
	secret := "sk-secret-value-must-never-appear"

	for _, flag := range []string{"--check-env", "check-env"} {
		var out bytes.Buffer
		code := runArgs([]string{flag}, func(k string) string {
			switch k {
			case "LLM_API_KEY":
				return secret
			case "SIDEEYE_WEB_USAGE_STATE_PATH":
				return filepath.Join(dir, "usage.json")
			case "SIDEEYE_WEB_TRUST_PROXY":
				return "true"
			case "SIDEEYE_WEB_ALLOWED_ORIGINS":
				return "https://sideeye.example.com"
			default:
				return ""
			}
		}, &out)
		if code != 0 {
			t.Fatalf("%s exit code = %d, want 0, output:\n%s", flag, code, out.String())
		}
		if strings.Contains(out.String(), secret) || strings.Contains(out.String(), "sk-secret") {
			t.Fatalf("%s leaked API key: %s", flag, out.String())
		}
		if !strings.Contains(out.String(), "api_key=configured") {
			t.Fatalf("%s output missing api_key=configured:\n%s", flag, out.String())
		}
	}

	// Replay-only mode passes check-env with exit 0
	var replayOut bytes.Buffer
	if code := runArgs([]string{"--check-env"}, func(string) string { return "" }, &replayOut); code != 0 {
		t.Fatalf("replay-only check-env exit = %d, want 0, output:\n%s", code, replayOut.String())
	}
	if !strings.Contains(replayOut.String(), "api_key=unset (replay-only mode)") {
		t.Fatalf("unexpected replay-only output:\n%s", replayOut.String())
	}

	// Failure returns exit 1
	var failOut bytes.Buffer
	if code := runArgs([]string{"--check-env"}, func(k string) string {
		if k == "SIDEEYE_WEB_CAMPAIGN_BUDGET_USD" {
			return "-10"
		}
		return ""
	}, &failOut); code != 1 {
		t.Fatalf("invalid check-env exit = %d, want 1", code)
	}

	// Unknown flag returns exit 2
	var badFlagOut bytes.Buffer
	if code := runArgs([]string{"--unknown-flag"}, func(string) string { return "" }, &badFlagOut); code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2", code)
	}
}

func TestRunExportStaticCLI(t *testing.T) {
	root := t.TempDir()

	out1 := filepath.Join(root, "dist1")
	var errOut1 bytes.Buffer
	if code := runArgs([]string{"--export-static", out1}, func(string) string { return "" }, &errOut1); code != 0 {
		t.Fatalf("--export-static exit = %d, want 0, stderr:\n%s", code, errOut1.String())
	}
	for _, rel := range []string{"index.html", "data/static-bundle.json", "assets/characters/default/keshin/model.json", "assets/characters/default/tui.json"} {
		if _, err := os.Stat(filepath.Join(out1, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing exported %s: %v", rel, err)
		}
	}

	out2 := filepath.Join(root, "dist2")
	var errOut2 bytes.Buffer
	if code := runArgs([]string{"--export-static=" + out2}, func(string) string { return "" }, &errOut2); code != 0 {
		t.Fatalf("--export-static=dir exit = %d, want 0, stderr:\n%s", code, errOut2.String())
	}
	if _, err := os.Stat(filepath.Join(out2, "data", "static-bundle.json")); err != nil {
		t.Fatalf("missing static-bundle.json in --export-static=dir: %v", err)
	}

	// Non-empty directory fails with exit 1 and keeps existing content
	if err := os.WriteFile(filepath.Join(out1, "keep.txt"), []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errNonEmpty bytes.Buffer
	if code := runArgs([]string{"--export-static", out1}, func(string) string { return "" }, &errNonEmpty); code != 1 {
		t.Fatalf("non-empty dir exit = %d, want 1", code)
	}

	// Missing or extra args fail with exit 2
	for _, badArgs := range [][]string{{"--export-static"}, {"--export-static", "   "}, {"--export-static="}, {"--export-static", "a", "b"}} {
		var out bytes.Buffer
		if code := runArgs(badArgs, func(string) string { return "" }, &out); code != 2 {
			t.Fatalf("args %v exit = %d, want 2", badArgs, code)
		}
	}
}

func TestStartupEnvClearsKeys(t *testing.T) {
	t.Setenv("LLM_API_KEY", "synthetic")
	t.Setenv("OPENAI_API_KEY", "synthetic")
	cfg, err := web.ConfigFromEnv(startupEnv())
	if err != nil || cfg.Upstream == nil || os.Getenv("LLM_API_KEY") != "" || os.Getenv("OPENAI_API_KEY") != "" {
		t.Fatal("configuration did not capture and clear keys")
	}
}

func TestCheckGoSandboxCommand(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	if code := runArgs([]string{"--check-go-sandbox", dir}, nil, &buf); code == 0 || strings.Count(buf.String(), "\n") != 1 {
		t.Fatal("invalid workspace must produce one diagnostic")
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module sandbox/test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if code := runArgs([]string{"--check-go-sandbox", dir}, nil, &buf); code != 0 || buf.Len() != 0 {
		t.Fatal("valid workspace rejected")
	}
}
