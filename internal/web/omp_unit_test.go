package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
)

// 本機代理：只認 session 憑證、只放行固定路徑，真實金鑰只出現在送往上游的請求。
func TestOmpProxyInjectsKeyAndRestrictsAccess(t *testing.T) {
	const realKey = "real-upstream-key-do-not-leak"
	var gotAuth, gotPath string
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	p, err := newOmpProxy(NewOmpUpstream(upstream.URL+"/v1", "m", realKey))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	key, counter := p.register()
	if strings.Contains(key, realKey) {
		t.Fatal("session key must not embed the real key")
	}
	do := func(method, path, auth string) *http.Response {
		req, _ := http.NewRequest(method, strings.TrimSuffix(p.baseURL(), "/v1")+path, strings.NewReader(`{}`))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	if r := do("POST", "/v1/chat/completions", ""); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %d", r.StatusCode)
	}
	if r := do("POST", "/v1/chat/completions", "Bearer "+realKey); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("the real key must not authenticate against the proxy: %d", r.StatusCode)
	}
	if r := do("POST", "/v1/embeddings", "Bearer "+key); r.StatusCode != http.StatusNotFound {
		t.Errorf("non-allowlisted path: %d", r.StatusCode)
	}
	if r := do("GET", "/v1/chat/completions", "Bearer "+key); r.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET on chat: %d", r.StatusCode)
	}
	if hits.Load() != 0 {
		t.Fatalf("rejected requests reached upstream (%d)", hits.Load())
	}
	if r := do("POST", "/v1/chat/completions", "Bearer "+key); r.StatusCode != http.StatusOK {
		t.Fatalf("authorized request: %d", r.StatusCode)
	}
	if gotAuth != "Bearer "+realKey || gotPath != "/v1/chat/completions" {
		t.Errorf("upstream saw auth=%q path=%q", gotAuth, gotPath)
	}
	if counter.Load() != 1 {
		t.Errorf("counter = %d, want 1", counter.Load())
	}
	p.revoke(key)
	if r := do("POST", "/v1/chat/completions", "Bearer "+key); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("revoked key still works: %d", r.StatusCode)
	}
	if s := NewOmpUpstream("https://x/v1", "m", realKey).String(); strings.Contains(s, realKey) {
		t.Errorf("upstream String leaks key: %s", s)
	}
}

func TestResolveOmpWorkRootRejectsUnsafeRoots(t *testing.T) {
	home, _ := os.UserHomeDir()
	for name, in := range map[string]string{"relative": "rel/dir", "root": "/", "home": home, "home_parent": filepath.Dir(home)} {
		if in == "" {
			continue
		}
		if _, err := resolveOmpWorkRoot(in); err == nil {
			t.Errorf("%s (%q) must be rejected", name, in)
		}
	}
	if got, err := resolveOmpWorkRoot(""); err != nil || !filepath.IsAbs(got) {
		t.Errorf("default root: %q %v", got, err)
	}
}

func TestOmpBoxLifecycleMarkerAndSweep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	if err := prepareOmpWorkRoot(root); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(root); fi.Mode().Perm() != 0o700 {
		t.Errorf("root perm = %v", fi.Mode().Perm())
	}
	b, err := newOmpBox(root, "sess-aaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.workspace(), "go.mod")); err != nil {
		t.Errorf("sample project missing: %v", err)
	}
	if _, err := newOmpBox(root, "../escape"); err == nil {
		t.Error("path-like session id must be rejected")
	}
	// 另一個實例（不同 nonce）不能刪掉這個目錄
	if err := removeOmpSessionDir(root, b.dir, "other-nonce"); err == nil {
		t.Error("nonce mismatch must refuse deletion")
	}
	// 不是我們的目錄（沒有 marker）不刪，即使名稱合法
	foreign := filepath.Join(root, "sess-bbbbbbbb")
	if err := os.Mkdir(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := removeOmpSessionDir(root, foreign, ""); err == nil {
		t.Error("directory without marker must not be deleted")
	}
	// 工作根目錄之外的路徑一律拒絕
	outside := t.TempDir()
	if err := removeOmpSessionDir(root, outside, ""); err == nil {
		t.Error("outside path must be rejected")
	}
	// 啟動清掃：只清有 marker 的 session 目錄，其餘不動
	n, err := sweepOmpWorkRoot(root, time.Now(), 0)
	if err != nil || n != 1 {
		t.Errorf("sweep removed %d err=%v, want 1", n, err)
	}
	if _, err := os.Stat(b.dir); !os.IsNotExist(err) {
		t.Error("box dir must be gone after sweep")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("foreign directory must survive the sweep")
	}
}

func TestPrepareOmpWorkRootRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	_ = os.Mkdir(real, 0o700)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlink unavailable")
	}
	if err := prepareOmpWorkRoot(link); err == nil {
		t.Error("symlinked work root must be rejected")
	}
}

func TestDiffSnapshotsReportsRealChanges(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package a\n\nfunc A() int { return 1 }\n")
	write("gone.txt", "bye\n")
	_ = os.Mkdir(filepath.Join(dir, ".git"), 0o700)
	write(".git/ignored", "x")
	before := snapshotWorkspace(dir)
	if _, ok := before[".git/ignored"]; ok {
		t.Fatal("hidden directories must be skipped")
	}
	write("a.go", "package a\n\nfunc A() int { return 2 }\n")
	write("new.go", "package a\n")
	_ = os.Remove(filepath.Join(dir, "gone.txt"))
	diffs := diffSnapshots(before, snapshotWorkspace(dir))
	kinds := map[string]string{}
	for _, d := range diffs {
		kinds[d.Path] = d.Kind
		if d.Path == "a.go" && (!strings.Contains(d.Diff, "-func A() int { return 1 }") || !strings.Contains(d.Diff, "+func A() int { return 2 }")) {
			t.Errorf("modified diff wrong:\n%s", d.Diff)
		}
	}
	if kinds["a.go"] != "modified" || kinds["new.go"] != "added" || kinds["gone.txt"] != "deleted" || len(diffs) != 3 {
		t.Errorf("unexpected diffs: %v", kinds)
	}
}

// LLM_MODEL 可能換成任何 OpenAI-compatible 模型（含 org/model 這種帶斜線的名稱）。
// omp 只送 models.yml 的固定 id，代理必須把它改寫成設定值，其餘 JSON 欄位與 SSE 串流不能受影響。
func TestOmpProxyForwardsConfiguredModel(t *testing.T) {
	const realKey = "real-upstream-key-model-rewrite"
	for _, model := range []string{provider.DefaultModel, "my-model", "vendor/model-x"} {
		t.Run(strings.NewReplacer("/", "_", ":", "_").Replace(model), func(t *testing.T) {
			got := make(chan map[string]json.RawMessage, 1)
			var gotPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
					http.Error(w, "bad body", http.StatusBadRequest)
					return
				}
				got <- fields
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: one\n\n")
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, "data: two\n\n")
			}))
			defer upstream.Close()

			p, err := newOmpProxy(NewOmpUpstream(upstream.URL+"/v1", model, realKey))
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			key, counter := p.register()

			payload := `{"model":"` + ompModelID + `","messages":[{"role":"user","content":"hi"}],"stream":true,"x-extra":{"n":1}}`
			req, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(p.baseURL(), "/v1")+"/v1/chat/completions", strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			stream, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("proxy status = %d", resp.StatusCode)
			}
			if gotPath != "/v1/chat/completions" {
				t.Errorf("upstream path = %q", gotPath)
			}
			if !strings.Contains(string(stream), "data: one") || !strings.Contains(string(stream), "data: two") {
				t.Errorf("SSE chunks lost: %q", stream)
			}
			if counter.Load() != 1 {
				t.Errorf("counter = %d, want 1", counter.Load())
			}

			fields := <-got
			if name := string(fields["model"]); name != `"`+model+`"` {
				t.Errorf("upstream model = %s, want %q", name, model)
			}
			var want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(payload), &want); err != nil {
				t.Fatal(err)
			}
			name, _ := json.Marshal(model)
			want["model"] = name
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(fields)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("forwarded body changed:\ngot  %s\nwant %s", gotJSON, wantJSON)
			}

			// omp 先問模型清單時也要看到同一個設定值。
			req, _ = http.NewRequest(http.MethodGet, strings.TrimSuffix(p.baseURL(), "/v1")+"/v1/models", nil)
			req.Header.Set("Authorization", "Bearer "+key)
			resp, err = http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var list struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
				t.Fatal(err)
			}
			if len(list.Data) != 1 || list.Data[0].ID != model {
				t.Errorf("/v1/models = %+v, want id %q", list.Data, model)
			}
		})
	}
}
