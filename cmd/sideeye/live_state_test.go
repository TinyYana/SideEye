package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

func TestLiveStateMurmurExpiryAndFeedback(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ls := newLiveState("")
	ls.now = func() time.Time { return now }

	ls.Murmur("測試跑綠了，這刀改得還算老實")
	s1 := ls.Snapshot(90, false, false, "omp")
	if s1.Bubble.Kind != "murmur" || s1.Bubble.Text != "測試跑綠了，這刀改得還算老實" || s1.Bubble.ExpiresAt == nil {
		t.Fatalf("murmur snapshot = %+v", s1.Bubble)
	}
	if len(s1.Lines) != 16 || s1.Compact {
		t.Fatalf("expected 16 full lines, got %d compact=%v", len(s1.Lines), s1.Compact)
	}

	// 超過 4.5 秒後 murmur 應自動清除並遞增 rev。
	now = now.Add(pet.MurmurHold + 100*time.Millisecond)
	s2 := ls.Snapshot(90, false, false, "omp")
	if s2.Bubble.Kind != "" || s2.Rev <= s1.Rev {
		t.Fatalf("murmur should expire and bump rev: s1.Rev=%d s2=%+v", s1.Rev, s2)
	}

	// Present 告警後，ApplyFeedback 應執行回呼並收起告警氣泡。
	ls.Present(card())
	s3 := ls.Snapshot(90, false, false, "omp")
	if s3.Finding == nil || s3.Finding.ID == "" || s3.Bubble.Kind != "alert" || s3.Frame != "alert" {
		t.Fatalf("alert snapshot = %+v", s3)
	}
	applied := false
	err := ls.ApplyFeedback(context.Background(), s3.Finding.ID, ledger.Archive, func(_ context.Context, c ledger.Card, act ledger.Action) error {
		applied = true
		if c.Signal.TopicKey != "skip-db" || act != ledger.Archive {
			t.Fatalf("unexpected feedback args: %+v %s", c, act)
		}
		return nil
	})
	if err != nil || !applied {
		t.Fatalf("ApplyFeedback err=%v applied=%v", err, applied)
	}
	s4 := ls.Snapshot(90, false, false, "omp")
	if s4.Finding != nil || s4.Bubble.Kind != "" || s4.Rev <= s3.Rev {
		t.Fatalf("finding should be cleared after feedback: %+v", s4)
	}
}

func TestLiveStateConcurrentRaceSafe(t *testing.T) {
	ls := newLiveState("")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				switch (id + j) % 5 {
				case 0:
					ls.Activity("s1", pet.ActWorking)
				case 1:
					ls.Murmur("改得還算乾淨")
				case 2:
					ls.Present(card())
				case 3:
					_ = ls.Snapshot(88, j%2 == 0, j%3 == 0, "omp")
				case 4:
					ls.ClearFinding("s1", "skip-db")
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestResidentServeExposesTUIStateAndFeedbackIPC(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 注入會產出 Stage 2 訊號的假模型，驗證真實無頭 serve IPC：/v1/tui-state 與 /v1/feedback。
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
		}, &errb)
	}()

	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})

	client, base := localClient(rt, 2*time.Second)

	// 1. 未帶 token 必須被 401 攔下。
	resp, err := client.Get(base + protocol.TUIStatePath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/tui-state = %d, want 401", resp.StatusCode)
	}

	// 2. 帶正確 Bearer token 應回傳開場便箋與渲染好的半塊字符陣列。
	req, _ := http.NewRequest(http.MethodGet, base+protocol.TUIStatePath+"?cols=90", nil)
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st protocol.TUIState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || st.Rev == 0 || len(st.Lines) != 16 || st.Bubble.Kind != "notice" {
		t.Fatalf("unexpected tui-state: code=%d rev=%d lines=%d bubble=%+v", resp.StatusCode, st.Rev, len(st.Lines), st.Bubble)
	}

	// 3. /v1/feedback 對不存在的 finding_id 回 404，對非法 action 回 400。
	code, err := localCall(rt, http.MethodPost, protocol.FeedbackPath, []byte(`{"finding_id":"nope","action":"archive"}`), time.Second)
	if err != nil || code != http.StatusNotFound {
		t.Fatalf("missing finding feedback = %d %v, want 404", code, err)
	}
	code, err = localCall(rt, http.MethodPost, protocol.FeedbackPath, []byte(`{"finding_id":"nope","action":"bad"}`), time.Second)
	if err != nil || code != http.StatusBadRequest {
		t.Fatalf("bad action feedback = %d %v, want 400", code, err)
	}

	cancel()
	if exit := <-done; exit != 0 {
		t.Fatalf("residentRun exit=%d stderr=%s", exit, errb.String())
	}
}
