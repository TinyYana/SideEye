package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ompRuntimeOf(t *testing.T, env *ompTestEnv) *ompRuntime {
	t.Helper()
	rt, ok := env.srv.sandbox.runner.(*ompRuntime)
	if !ok {
		t.Fatalf("runner is %T, want *ompRuntime", env.srv.sandbox.runner)
	}
	return rt
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// 回合必須等預熱結束才啟動 omp：預熱沒完成前 omp 不得存在，完成後同一個請求才繼續。
func TestOmpTurnWaitsForPrewarmBeforeStartingOmp(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, func(c *Config) { c.OmpTurnTimeout = 20 * time.Second })
	rt := ompRuntimeOf(t, env)
	rt.prewarmDone = make(chan struct{}) // 模擬仍在冷預熱

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- env.chat(t, `{"message":"等預熱","sideeye_enabled":false}`, false, nil) }()

	select {
	case <-done:
		t.Fatal("turn returned while prewarm was still running")
	case <-time.After(400 * time.Millisecond):
	}
	if fileExists(env.dump) {
		t.Fatal("omp started while the cold prewarm was still running")
	}
	close(rt.prewarmDone)
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not continue after prewarm finished")
	}
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp.Mode != "live_omp" || resp.Degraded || !fileExists(env.dump) {
		t.Fatalf("turn must run normally after prewarm: %d %+v", rec.Code, resp)
	}
}

// 等待期間請求被取消：立即返回、不啟動 omp、不扣花費、不留下預留額度。
func TestOmpPrewarmWaitHonoursCancelWithoutLeakingReserve(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, func(c *Config) { c.OmpTurnTimeout = 30 * time.Second })
	rt := ompRuntimeOf(t, env)
	rt.prewarmDone = make(chan struct{}) // 永不關閉

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := newJSONPost("/api/chat", `{"message":"取消","sideeye_enabled":false}`).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:40000"
	rec := httptest.NewRecorder()
	start := time.Now()
	env.srv.Handler().ServeHTTP(rec, req)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("cancelled wait took %v, must return promptly", d)
	}
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Degraded || resp.DegradedReason != "upstream_unavailable" || !resp.SuggestReplay {
		t.Fatalf("cancelled wait must degrade gracefully: %d %+v", rec.Code, resp)
	}
	if fileExists(env.dump) {
		t.Fatal("omp must not start after the wait was cancelled")
	}
	if resp.Quota.CampaignSpentUSD != 0 {
		t.Fatalf("reserve must settle to zero spend: %+v", resp.Quota)
	}
	// 名額已釋放：預熱結束後同一台伺服器可以正常跑下一個回合。
	close(rt.prewarmDone)
	rec = env.chat(t, `{"message":"之後正常","sideeye_enabled":false}`, false, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Mode != "live_omp" || resp.Degraded {
		t.Fatalf("slot leaked after cancelled wait: %d %+v", rec.Code, resp)
	}
}

// 預熱太久時以單回合時限為界：回合降級，不無限卡住。
func TestOmpPrewarmWaitIsBoundedByTurnTimeout(t *testing.T) {
	env := newOmpStubServer(t, "ok", nil, func(c *Config) { c.OmpTurnTimeout = 300 * time.Millisecond })
	ompRuntimeOf(t, env).prewarmDone = make(chan struct{})
	start := time.Now()
	rec := env.chat(t, `{"message":"逾時","sideeye_enabled":false}`, false, nil)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("wait took %v", d)
	}
	var resp ChatTurnResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Degraded || fileExists(env.dump) || resp.Quota.CampaignSpentUSD != 0 {
		t.Fatalf("expected a clean degrade: %+v", resp)
	}
}

// Close 取消預熱：整個行程群組（含 go 孫行程）被殺掉、prewarmDone 一定關閉、不留孤兒。
func TestOmpCloseCancelsPrewarmAndKillsItsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "child.pid")
	goBin := filepath.Join(dir, "go")
	script := "#!/bin/sh\nsleep 600 &\necho $! > " + pidfile + "\nwait\n"
	if err := os.WriteFile(goBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := newOmpStubServer(t, "ok", nil, func(c *Config) {
		c.ompNoPrewarm = false
		c.OmpGoBin = goBin
	})
	rt := ompRuntimeOf(t, env)
	var pid int
	for i := 0; i < 100 && pid == 0; i++ {
		if b, err := os.ReadFile(pidfile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("stub go prewarm never started")
	}
	select {
	case <-rt.prewarmDone:
		t.Fatal("prewarmDone closed while prewarm still running")
	default:
	}
	env.srv.Close()
	select {
	case <-rt.prewarmDone:
	default:
		t.Fatal("prewarmDone must be closed once Close returns")
	}
	if !processGone(pid) {
		t.Fatalf("prewarm grandchild %d survived Close", pid)
	}
}
