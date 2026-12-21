package web

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// slotLimiter 與 costBounder 是 turnRunner 的選用能力：即時併發名額與事前預留的成本上界。
type slotLimiter interface {
	tryAcquire(context.Context) (release func(), ok bool)
}

type costBounder interface {
	turnCostUpperBound(observe bool) float64
}

// turnStream 把一輪回合的事件以 NDJSON 逐行串流給前端（薄渲染層）。
// 串流是惰性開始的：回合在送出任何事件之前就降級（輪數上限、啟動失敗）時，仍回傳一般的 JSON 與正確狀態碼。
type turnStream struct {
	w       http.ResponseWriter
	enabled bool
	mu      sync.Mutex
	started bool
}

func newTurnStream(w http.ResponseWriter, enabled bool, window time.Duration) *turnStream {
	if window > 0 {
		// 單一請求延長寫入期限，而不是整體調高 WriteTimeout。
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(window))
	}
	return &turnStream{w: w, enabled: enabled}
}

func (t *turnStream) startLocked() {
	if t.started {
		return
	}
	t.started = true
	h := t.w.Header()
	h.Set("Content-Type", "application/x-ndjson; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // 反向代理不得緩衝串流
	t.w.WriteHeader(http.StatusOK)
}

func (t *turnStream) writeLocked(ev streamEvent) {
	_ = json.NewEncoder(t.w).Encode(ev)
	_ = http.NewResponseController(t.w).Flush()
}

func (t *turnStream) emit(ev streamEvent) {
	if !t.enabled {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.startLocked()
	t.writeLocked(ev)
}

// finish 送出最終結果：串流已開始就寫 done 事件，否則是一般 JSON 回應。
func (t *turnStream) finish(status int, resp ChatTurnResponse) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started {
		t.writeLocked(streamEvent{Event: "done", Result: &resp})
		return
	}
	writeJSON(t.w, status, resp)
}

// turnWriteWindow 是單輪回應的寫入期限：omp 時限加上觀察者三階段與緩衝。
func (s *Server) turnWriteWindow() time.Duration {
	if rt, ok := s.sandbox.runner.(*ompRuntime); ok {
		return rt.turnTimeout + 3*s.cfg.LLMTimeout + 30*time.Second
	}
	return 0
}
