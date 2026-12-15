package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckGoSandbox(t *testing.T) {
	dir := t.TempDir()
	if err := copyOmpTemplate(dir); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "extra.go")
	for _, s := range []string{"package p; import . `os`", `package p; import "net"`, `package p; import ( /* ) */ _ "net/http")`,
		"package p\n//go:linkname x y", "package p\n/*go:embed file*/", "package p\n//line a:1", "package p\n/*line x:1*/",
		"package p; func broken(", "package p //\x00", `package p; import "\x6fs"`, `package p; import "sandbox/inventory/../os"`} {
		if err := os.WriteFile(extra, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if CheckGoSandbox(dir) == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if err := os.WriteFile(extra, []byte("package inventory; import (_ `fmt`; _ \"sandbox/inventory/sub\")"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckGoSandbox(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nested/go.mod", "go.work", "go.work.sum", ".hidden", "x.FOR", "x.S", "x.syso", "x.SWIGCXX", "x.txt"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		data := []byte("module sandbox/b")
		if name == "x.txt" {
			data = make([]byte, 256<<10+1)
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		if CheckGoSandbox(dir) == nil {
			t.Errorf("accepted %s", name)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(extra, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if CheckGoSandbox(dir) == nil {
		t.Fatal("accepted symlink")
	}
	for _, src := range []string{"module net", "module sandbox/x\nmodule sandbox/y", "module sandbox/x\nrequire y v1.0.0", "module sandbox/x\nreplace x => ..", "module sandbox/x\ngo 1.22\ntool x"} {
		if _, err := sandboxModulePath([]byte(src)); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}

func TestWebCredentialsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "llm_api_key"), []byte("  synthetic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "override"} {
		values := map[string]string{"CREDENTIALS_DIRECTORY": dir, "LLM_API_KEY": key}
		cfg, err := ConfigFromEnv(func(k string) string { return values[k] })
		if key == "" {
			key = "synthetic"
		}
		if err != nil || cfg.Upstream == nil || cfg.Upstream.apiKey != key {
			t.Fatal("unexpected credential selection")
		}
	}
}

func TestWebMissingBwrap(t *testing.T) {
	values := map[string]string{"SIDEEYE_WEB_REQUIRE_BWRAP": "true", "SIDEEYE_WEB_BWRAP_BIN": filepath.Join(t.TempDir(), "missing")}
	if err := CheckEnv(func(k string) string { return values[k] }, io.Discard); err == nil || !strings.Contains(err.Error(), "bwrap") {
		t.Fatal("missing bwrap must fail check-env")
	}
}

func TestOmpProxySanitizesErrors(t *testing.T) {
	for _, status := range []int{401, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "45")
				w.Header().Set("X-Organization", "private")
				w.Header().Set("Trailer", "X-Account")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"private"}`)
				w.Header().Set("X-Account", "private")
			}))
			defer up.Close()
			p, err := newOmpProxy(NewOmpUpstream(up.URL+"/v1", "model", "synthetic"))
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			key, _ := p.register()
			req, _ := http.NewRequest(http.MethodPost, p.baseURL()+"/chat/completions", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status || int64(len(body)) != resp.ContentLength || resp.Header.Get("Retry-After") != "45" || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" || resp.Header.Get("X-Organization") != "" || len(resp.Trailer) != 0 || string(body) != `{"error":{"message":"Upstream request failed","type":"upstream_error","param":null,"code":null}}` {
				t.Fatal("unexpected proxy response")
			}
		})
	}
}

func TestOmpPeriodicCleanup(t *testing.T) {
	var elapsed atomic.Int64
	now := time.Now()
	env := newOmpStubServer(t, "ok", nil, func(c *Config) {
		c.Now = func() time.Time { return now.Add(time.Duration(elapsed.Load())) }
		c.SessionTTL = time.Minute
	})
	rec := env.chat(t, `{"message":"hello","sideeye_enabled":false}`, false, nil)
	var resp ChatTurnResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.SessionID == "" {
		t.Fatal("session missing")
	}
	dir := filepath.Join(env.root, resp.SessionID)
	orphan, err := newOmpBox(env.root, "sess-orphan001")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, orphan.dir} {
		if err := os.Chtimes(d, now, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	rt := ompRuntimeOf(t, env)
	rt.wg.Add(1)
	go func() { defer rt.wg.Done(); rt.sweepLoop(10 * time.Millisecond) }()
	waitGone := func(d string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(d); os.IsNotExist(err) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("directory not removed")
	}
	waitGone(orphan.dir)
	if !fileExists(dir) {
		t.Fatal("removed live workspace")
	}
	elapsed.Store(int64(2 * time.Minute))
	waitGone(dir)
	env.srv.Close()
}
