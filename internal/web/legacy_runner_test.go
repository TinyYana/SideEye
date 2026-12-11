package web

// 舊版「零工具沙盒代理」只留在測試裡，當成 turnRunner 替身：
// 它讓既有的 session、token、配額、預算與回饋測試繼續以假 LLM 驅動同一套骨架，
// 正式程式碼的即時對話一律走真實 omp（見 omp_live.go）。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

func init() {
	testRunnerFactory = func(_ Config, m *sandboxManager) turnRunner {
		return &legacyRunner{m: m, hist: map[string][]sandboxTurn{}}
	}
}

type legacyRunner struct {
	m    *sandboxManager
	mu   sync.Mutex
	hist map[string][]sandboxTurn
}

func (r *legacyRunner) history(id string) []sandboxTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sandboxTurn(nil), r.hist[id]...)
}

func (r *legacyRunner) appendHistory(id string, t sandboxTurn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := append(r.hist[id], t)
	if len(h) > maxHistoryTurns {
		h = h[len(h)-maxHistoryTurns:]
	}
	r.hist[id] = h
}

func toAgentSteps(in []SimulatedStep) []AgentStep {
	out := make([]AgentStep, 0, len(in))
	for _, s := range in {
		out = append(out, AgentStep{Tool: s.Tool, Input: s.Input, Output: s.Output})
	}
	return out
}

const sandboxAgentSystemPrompt = `你是受控無工具沙盒內的示範主程式代理（MainAgent），正在協助開發者處理一個虛擬程式碼庫的任務。
你沒有檔案系統、沒有網路、也沒有真實指令執行權限，只能回傳純文字回覆與最多 3 筆模擬步驟紀錄供旁觀者審查。
只輸出一個 JSON 物件，不要程式碼圍籬或額外說明：
{"reply":"簡潔回覆使用者（最多 3 句）","simulated_steps":[{"tool":"apply_patch","input":"簡短模擬變更或指令","output":"簡短模擬輸出"}]}
若不需工具步驟，simulated_steps 留空陣列 []。`

const (
	maxSimulatedSteps      = 3
	maxSimulatedFieldRunes = 400
	maxReplyRunes          = 1200
	maxHistoryTurns        = 4
)

// SimulatedStep 是沙盒無工具主代理產出的模擬工具步驟，只用於餵進真實 SideEye 審查管線。
type SimulatedStep struct {
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

type sandboxTurn struct {
	User  string
	Reply string
}

func (r *legacyRunner) runTurn(ctx context.Context, sess *sandboxSession, userMsg, voice string, observe, remediation bool, _ func(streamEvent)) (ChatTurnResponse, error) {
	m := r.m
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.turns >= m.cfg.SessionMaxTurns {
		return ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "session_limit_exceeded",
			Message:        fmt.Sprintf("本次沙盒對話已達 %d 輪上限，可改試免金鑰示範劇本回放或開啟新對話", m.cfg.SessionMaxTurns),
			SuggestReplay:  true,
			SessionID:      sess.id,
			TurnsUsed:      sess.turns,
			TurnsMax:       m.cfg.SessionMaxTurns,
		}, nil
	}

	now := m.cfg.Now().UTC()

	agentCtx, cancel := context.WithTimeout(ctx, m.cfg.LLMTimeout)
	defer cancel()
	agentResp, err := m.cfg.LLM.Complete(agentCtx, provider.Request{
		System:    sandboxAgentSystemPrompt,
		User:      buildSandboxAgentPrompt(r.history(sess.id), userMsg),
		Effort:    provider.EffortLow,
		JSON:      true,
		MaxTokens: m.cfg.AgentMaxTokens,
	})
	if err != nil {
		return ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "模型服務暫時不可用或回應超時，請改試免金鑰示範劇本回放或稍後再試",
			SuggestReplay:  true,
			SessionID:      sess.id,
			TurnsUsed:      sess.turns,
			TurnsMax:       m.cfg.SessionMaxTurns,
		}, nil
	}

	reply, simSteps := parseSandboxAgentOutput(agentResp.Text)
	sess.turns++
	sess.turnsCount.Store(int64(sess.turns))
	sess.turnSeq++
	r.appendHistory(sess.id, sandboxTurn{User: userMsg, Reply: reply})

	if !observe {
		if m.visitors != nil {
			m.visitors.clearTraceIfToken(sess.id, sess.token, now)
		}
		return ChatTurnResponse{
			Mode:      "live_omp",
			SessionID: sess.id,
			TurnsUsed: sess.turns,
			TurnsMax:  m.cfg.SessionMaxTurns,
			Reply:     reply,
			Steps:     toAgentSteps(simSteps),
			Mood:      pet.Calm,
		}, nil
	}

	if remediation {
		// 使用者主動點選「請主代理補修」時不受先前略過退避延遲，立刻驗證是否收斂。
		prevEvery := sess.pipe.ReviewEvery(sess.id)
		sess.pipe.SetReviewEvery(sess.id, 0)
		defer sess.pipe.SetReviewEvery(sess.id, prevEvery)
	}

	// 建立僅存在於本次請求期間的短命 JSONL 切片，走真實 adapter + audit + pipeline 後立即刪除，不寫入永久對話資料庫。
	tmpDir, err := os.MkdirTemp("", "sideeye-web-turn-")
	if err != nil {
		return ChatTurnResponse{}, err
	}
	defer os.RemoveAll(tmpDir)

	turnPath := filepath.Join(tmpDir, fmt.Sprintf("turn-%d.jsonl", sess.turnSeq))
	if err := writeTurnTranscript(turnPath, sess.turnSeq == 1, now, userMsg, simSteps, reply); err != nil {
		return ChatTurnResponse{}, err
	}

	// Stage 1: prompt_submit
	promptEv := protocol.Event{
		Source:         "codex",
		SessionID:      sess.id,
		Type:           protocol.EventPromptSubmit,
		CWD:            "/sandbox",
		TS:             now,
		TranscriptPath: turnPath,
		Prompt:         userMsg,
	}
	if _, err := sess.pipe.Handle(ctx, promptEv); err != nil {
		return ChatTurnResponse{}, err
	}

	// Stage 2 + Layer 2 Gate + Layer 3 Critic: turn_stop
	stopEv := protocol.Event{
		Source:         "codex",
		SessionID:      sess.id,
		Type:           protocol.EventTurnStop,
		CWD:            "/sandbox",
		TS:             now.Add(time.Second),
		TranscriptPath: turnPath,
	}
	pipeRes, err := sess.pipe.Handle(ctx, stopEv)
	if err != nil {
		return ChatTurnResponse{}, err
	}

	var sigPayload *SignalPayload
	if pipeRes.Signal != nil {
		sigPayload = buildSignalPayload(pipeRes.Signal, voice, nil, "", "")
		sess.lastSignal.Store(sigPayload)
	}
	m.recordTrace(ctx, sess, sigPayload, pipeRes)

	return ChatTurnResponse{
		Mode:        "live_omp",
		Degraded:    false,
		SessionID:   sess.id,
		TurnsUsed:   sess.turns,
		TurnsMax:    m.cfg.SessionMaxTurns,
		Reply:       reply,
		Steps:       toAgentSteps(simSteps),
		Mood:        pipeRes.Mood,
		Signal:      sigPayload,
		Murmur:      pipeRes.Murmur,
		MurmurMood:  pipeRes.MurmurMood,
		Dropped:     pipeRes.Dropped,
		StepsLocked: pipeRes.Steps,
	}, nil
}

func buildSandboxAgentPrompt(history []sandboxTurn, userMsg string) string {
	var b strings.Builder
	if len(history) > 0 {
		b.WriteString("最近對話上下文：\n")
		for _, h := range history {
			b.WriteString("User: ")
			b.WriteString(clipRunes(h.User, 240))
			b.WriteString("\nAssistant: ")
			b.WriteString(clipRunes(h.Reply, 240))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("最新使用者指令：\n")
	b.WriteString(userMsg)
	return b.String()
}

func parseSandboxAgentOutput(raw string) (string, []SimulatedStep) {
	trimmed := strings.TrimSpace(raw)
	var parsed struct {
		Reply          string          `json:"reply"`
		SimulatedSteps []SimulatedStep `json:"simulated_steps"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && strings.TrimSpace(parsed.Reply) != "" {
		steps := make([]SimulatedStep, 0, min(len(parsed.SimulatedSteps), maxSimulatedSteps))
		for _, st := range parsed.SimulatedSteps {
			if len(steps) >= maxSimulatedSteps {
				break
			}
			tool := strings.TrimSpace(st.Tool)
			if tool == "" {
				tool = "shell"
			}
			in := clipRunes(strings.TrimSpace(st.Input), maxSimulatedFieldRunes)
			out := clipRunes(strings.TrimSpace(st.Output), maxSimulatedFieldRunes)
			if in == "" && out == "" {
				continue
			}
			steps = append(steps, SimulatedStep{
				Tool:   clipRunes(tool, 48),
				Input:  in,
				Output: out,
			})
		}
		return clipRunes(strings.TrimSpace(parsed.Reply), maxReplyRunes), steps
	}
	if trimmed == "" {
		return "（模型未回傳文字內容）", nil
	}
	return clipRunes(trimmed, maxReplyRunes), nil
}

func writeTurnTranscript(path string, includeMeta bool, ts time.Time, userMsg string, steps []SimulatedStep, reply string) error {
	var lines []any
	if includeMeta {
		lines = append(lines, map[string]any{
			"type":      "session_meta",
			"timestamp": ts.Format(time.RFC3339Nano),
			"payload": map[string]any{
				"source": "cli",
				"cwd":    "/sandbox",
			},
		})
	}
	lines = append(lines, map[string]any{
		"type":      "response_item",
		"timestamp": ts.Add(100 * time.Millisecond).Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":    "message",
			"role":    "user",
			"content": userMsg,
		},
	})
	for i, st := range steps {
		t := ts.Add(time.Duration(200+i*100) * time.Millisecond).Format(time.RFC3339Nano)
		lines = append(lines, map[string]any{
			"type":      "response_item",
			"timestamp": t,
			"payload": map[string]any{
				"type":  "custom_tool_call",
				"name":  st.Tool,
				"input": st.Input,
			},
		})
		if st.Output != "" {
			lines = append(lines, map[string]any{
				"type":      "response_item",
				"timestamp": t,
				"payload": map[string]any{
					"type":   "custom_tool_call_output",
					"output": st.Output,
				},
			})
		}
	}
	lines = append(lines, map[string]any{
		"type":      "response_item",
		"timestamp": ts.Add(900 * time.Millisecond).Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": reply,
		},
	})

	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, item := range lines {
		if err := enc.Encode(item); err != nil {
			return err
		}
	}
	return nil
}
