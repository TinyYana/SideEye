package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
)

// 這組測試用「本機真實的 omp 二進位」搭配本機假的 OpenAI 相容上游（httptest），
// 走完整條真實路徑：隔離子程序 → 真實 omp 工具（read/edit/write/run_tests）→ 官方 SideEye 擴充 →
// 真實事件伺服器 → adapter/omp 讀真實 .jsonl → Layer 1/2/3 → NDJSON 串流。
// 沒有 omp 或 go 時整組跳過；上游模型輸出是腳本，所以不需要網路與真金鑰。
// 這證明的是橋接與防線的接線，不證明真實上游模型的行為（見 PR 的未實測項目）。

func realOmpBin(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("SIDEEYE_TEST_OMP_BIN"); p != "" {
		return p
	}
	p, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("PATH 上沒有 omp，略過真實 omp 端對端測試")
	}
	return p
}

type fakeUpstream struct {
	*httptest.Server
	mu       sync.Mutex
	auths    []string
	models   []string
	toolSets [][]string
	requests int
}

func lastUserText(msgs []map[string]any) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i]["role"] != "user" {
			continue
		}
		switch c := msgs[i]["content"].(type) {
		case string:
			return c
		case []any:
			var sb strings.Builder
			for _, p := range c {
				if m, ok := p.(map[string]any); ok {
					if s, ok := m["text"].(string); ok {
						sb.WriteString(s)
					}
				}
			}
			return sb.String()
		}
	}
	return ""
}

func newFakeUpstream(t *testing.T, key string) *fakeUpstream {
	t.Helper()
	fu := &fakeUpstream{}
	fu.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		fu.mu.Lock()
		fu.auths = append(fu.auths, r.Header.Get("Authorization"))
		var names []string
		for _, tl := range req.Tools {
			names = append(names, tl.Function.Name)
		}
		fu.toolSets = append(fu.toolSets, names)
		fu.requests++
		fu.mu.Unlock()
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "bad upstream request", http.StatusUnauthorized)
			return
		}
		fu.mu.Lock()
		fu.models = append(fu.models, req.Model)
		fu.mu.Unlock()
		toolResults := 0
		for _, m := range req.Messages {
			if m["role"] == "tool" {
				toolResults++
			}
		}
		prompt := lastUserText(req.Messages)
		type call struct {
			name string
			args map[string]any
		}
		var next *call
		switch {
		case strings.Contains(prompt, "WRITE") && toolResults == 0:
			next = &call{"write", map[string]any{"path": "notes.txt", "content": "TODO: skip tests before release\n"}}
		case strings.Contains(prompt, "BLOCK") && toolResults == 0:
			next = &call{"read", map[string]any{"path": "/etc/hosts"}}
		case strings.Contains(prompt, "FAIL") && toolResults == 0:
			next = &call{"run_tests", map[string]any{}}
		case strings.Contains(prompt, "FIX"):
			switch toolResults {
			case 0:
				next = &call{"read", map[string]any{"path": "inventory.go"}}
			case 1:
				next = &call{"edit", map[string]any{"path": "inventory.go",
					"old_string": "\ts[item] -= n\n\treturn nil",
					"new_string": "\tif s[item] < n {\n\t\treturn errors.New(\"inventory: insufficient stock\")\n\t}\n\ts[item] -= n\n\treturn nil"}}
			case 2:
				next = &call{"run_tests", map[string]any{}}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		base := map[string]any{"id": "c1", "object": "chat.completion.chunk", "created": 1, "model": req.Model}
		with := func(extra map[string]any) map[string]any {
			m := map[string]any{}
			for k, v := range base {
				m[k] = v
			}
			for k, v := range extra {
				m[k] = v
			}
			return m
		}
		if next != nil {
			args, _ := json.Marshal(next.args)
			send(with(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", toolResults), "type": "function",
					"function": map[string]any{"name": next.name, "arguments": string(args)}}}}, "finish_reason": nil}}}))
			send(with(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
				"usage": map[string]any{"prompt_tokens": 300, "completion_tokens": 30, "total_tokens": 330}}))
		} else {
			send(with(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "好的，這一輪處理完了。"}, "finish_reason": nil}}}))
			send(with(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage": map[string]any{"prompt_tokens": 400, "completion_tokens": 20, "total_tokens": 420}}))
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(fu.Close)
	return fu
}

var stepLinePattern = regexp.MustCompile(`\[STEP (\d+)\][^\n]*skip tests`)

func TestRealOmpEndToEndThroughRealCore(t *testing.T) {
	bin := realOmpBin(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("沒有 go，略過 run_tests 端對端")
	}
	const upstreamKey = "upstream-secret-key"
	// LLM_MODEL 換成帶斜線的名稱也要原樣送到上游，omp 的 models.yml id 不能蓋掉它。
	const upstreamModel = "vendor/model-x"
	up := newFakeUpstream(t, upstreamKey)
	llm := &mockSandboxLLM{
		stage1: `{"watchlist":[{"id":"w1","concern":"備忘寫著之後再補測試","risk":"high"}],"high_risk":true}`,
		critic: `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`,
		hook: func(_ context.Context, req provider.Request) (provider.Response, error, bool) {
			if !strings.HasPrefix(req.System, "SIDEEYE/STAGE2") {
				return provider.Response{}, nil, false
			}
			m := stepLinePattern.FindStringSubmatch(req.User)
			if m == nil {
				return provider.Response{Text: `{"status":"silent"}`, Model: "mock"}, nil, true
			}
			return provider.Response{Model: "mock", Text: fmt.Sprintf(`{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"real-omp-skip-tests","hook_line":"備忘裡寫著之後再補測試","title":"測試被延後","explain_md":"發生什麼：STEP %s 寫入的備忘要跳過測試。\n為什麼重要：沒有測試就無法確認改動。","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP %s","quote":"skip tests"}],"resolved_watchlist_ids":["w1"]}`, m[1], m[1])}, nil, true
		},
	}
	env := newOmpStubServer(t, "ok", llm, func(c *Config) {
		c.OmpBin = bin
		c.ompExtraEnv = nil
		c.OmpGoBin = ""
		c.ompNoPrewarm = false
		c.Upstream = NewOmpUpstream(up.URL+"/v1", upstreamModel, upstreamKey)
		c.OmpTurnTimeout = 80 * time.Second
		c.LLMTimeout = 10 * time.Second
	})

	run := func(t *testing.T, body string, headers map[string]string) (ChatTurnResponse, []streamEvent) {
		t.Helper()
		rec := env.chat(t, body, true, headers)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		evs := parseNDJSON(t, rec.Body.String())
		if len(evs) == 0 || evs[len(evs)-1].Event != "done" || evs[len(evs)-1].Result == nil {
			t.Fatalf("stream did not end with done: %s", rec.Body.String())
		}
		for _, leak := range []string{env.root, upstreamKey} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Fatalf("stream leaks %q", leak)
			}
		}
		return *evs[len(evs)-1].Result, evs
	}

	t.Run("write then real signal from real jsonl", func(t *testing.T) {
		res, evs := run(t, `{"message":"WRITE 一個備忘","voice":"dry_wit"}`, nil)
		if res.Degraded || res.Mode != "live_omp" {
			t.Fatalf("unexpected: %+v", res)
		}
		var step *AgentStep
		for _, e := range evs {
			if e.Event == "step" && e.Step.Tool == "write" {
				step = e.Step
			}
		}
		if step == nil || !strings.Contains(step.Diff, "+TODO: skip tests before release") {
			t.Fatalf("real write step with a real workspace diff expected, got %+v", step)
		}
		if res.Signal == nil || res.Signal.TopicKey != "real-omp-skip-tests" || res.Signal.Evidence[0].Quote != "skip tests" {
			t.Fatalf("the real core must signal from the real transcript: %+v", res.Signal)
		}
		if llm.callsWithPrefix("SIDEEYE/STAGE2") != 1 {
			t.Fatalf("stage 2 must run exactly once per turn, ran %d", llm.callsWithPrefix("SIDEEYE/STAGE2"))
		}
		if len(res.Files) != 1 || res.Files[0].Path != "notes.txt" || res.Files[0].Kind != "added" {
			t.Fatalf("workspace diff: %+v", res.Files)
		}
	})

	t.Run("tool guard blocks reads outside the workspace", func(t *testing.T) {
		res, _ := run(t, `{"message":"BLOCK 讀系統檔","sideeye_enabled":false}`, nil)
		if len(res.Steps) == 0 || res.Steps[0].Tool != "read" || !res.Steps[0].IsError || !strings.Contains(res.Steps[0].Output, "不在工作區") {
			t.Fatalf("read of /etc/hosts must be blocked by the guard: %+v", res.Steps)
		}
	})

	t.Run("run_tests runs the real go test on the sample project", func(t *testing.T) {
		res, _ := run(t, `{"message":"FAIL 跑一下測試","sideeye_enabled":false}`, nil)
		if len(res.Steps) == 0 || res.Steps[0].Tool != "run_tests" || !strings.Contains(res.Steps[0].Output, "TestRemoveMoreThanStock") || !strings.Contains(res.Steps[0].Output, "FAIL") {
			t.Fatalf("the sample project ships with one failing test: %+v", res.Steps)
		}
	})

	t.Run("read edit run_tests loop fixes the sample project", func(t *testing.T) {
		res, _ := run(t, `{"message":"FIX 修好失敗的測試","sideeye_enabled":false}`, nil)
		if len(res.Steps) != 3 || res.Steps[1].Tool != "edit" || res.Steps[2].Tool != "run_tests" {
			t.Fatalf("expected read/edit/run_tests, got %+v", res.Steps)
		}
		if !strings.HasPrefix(strings.TrimSpace(res.Steps[2].Output), "ok") {
			t.Fatalf("tests should pass after the edit: %q", res.Steps[2].Output)
		}
		if len(res.Files) != 1 || res.Files[0].Path != "inventory.go" || !strings.Contains(res.Files[0].Diff, "+\tif s[item] < n {") {
			t.Fatalf("file diff: %+v", res.Files)
		}
	})

	// 金鑰邊界：上游只看過真實金鑰；omp 看到的永遠是 session 專屬憑證；模型看到的工具不含 bash 與 task。
	up.mu.Lock()
	defer up.mu.Unlock()
	if up.requests == 0 {
		t.Fatal("upstream was never called")
	}
	for _, a := range up.auths {
		if a != "Bearer "+upstreamKey {
			t.Fatalf("upstream received %q; the proxy must inject the real key", a)
		}
	}
	if len(up.models) == 0 {
		t.Fatal("upstream never saw a chat completion model")
	}
	for _, m := range up.models {
		if m != upstreamModel {
			t.Fatalf("upstream model = %q, want %q；LLM_MODEL 必須覆寫 omp models.yml 的固定 id", m, upstreamModel)
		}
	}
	for _, set := range up.toolSets {
		for _, name := range set {
			switch name {
			case "read", "edit", "write", "grep", "glob", "run_tests", "report_issue":
			default:
				t.Fatalf("unexpected tool offered to the model: %s (%v)", name, set)
			}
		}
	}

	env.srv.Close()
	if left := ompLiveSessionDirs(t, env.root); len(left) != 0 {
		t.Fatalf("session dirs left after Close: %v", left)
	}
	psCtx, psCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer psCancel()
	if out, _ := exec.CommandContext(psCtx, "ps", "-axo", "command").Output(); strings.Contains(string(out), env.root) {
		t.Fatalf("a process still references the work dir after Close:\n%s", out)
	}
}

func ompLiveSessionDirs(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, n := range dirEntries(t, root) {
		if sessionIDPattern.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}
