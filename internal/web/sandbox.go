package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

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

var sessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

// SimulatedStep 是沙盒無工具主代理產出的模擬工具步驟，只用於餵進真實 SideEye 審查管線。
type SimulatedStep struct {
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

// ChatTurnResponse 是自由對話端點的統一回應（正常與降級皆回傳結構化 JSON，絕不回傳 500 錯誤頁）。
type ChatTurnResponse struct {
	Mode           string         `json:"mode"` // live_sandbox / degraded
	Degraded       bool           `json:"degraded"`
	DegradedReason string         `json:"degraded_reason,omitempty"`
	Message        string         `json:"message,omitempty"`
	SuggestReplay  bool           `json:"suggest_replay,omitempty"`
	SessionID      string         `json:"session_id,omitempty"`
	TurnsUsed      int            `json:"turns_used,omitempty"`
	TurnsMax       int            `json:"turns_max,omitempty"`
	Reply          string         `json:"reply,omitempty"`
	SimulatedSteps []SimulatedStep `json:"simulated_steps,omitempty"`
	Mood           pet.Mood       `json:"mood,omitempty"`
	Signal         *SignalPayload `json:"signal,omitempty"`
	Dropped        string         `json:"dropped,omitempty"`
	StepsLocked    int64          `json:"steps_locked,omitempty"`
	Quota          QuotaSnapshot  `json:"quota"`
}

type sandboxTurn struct {
	User  string
	Reply string
}

type sandboxSession struct {
	id         string
	mu         sync.Mutex
	store      *audit.Store
	pipe       *pipeline.Pipeline
	turns      int
	turnSeq    int
	history    []sandboxTurn
	lastActive time.Time
}

func (s *sandboxSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store != nil {
		_ = s.store.Close()
		s.store = nil
	}
}

type sandboxManager struct {
	cfg Config

	mu       sync.Mutex
	sessions map[string]*sandboxSession
}

func newSandboxManager(cfg Config) *sandboxManager {
	return &sandboxManager{
		cfg:      cfg,
		sessions: make(map[string]*sandboxSession),
	}
}

func (m *sandboxManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		s.close()
		delete(m.sessions, id)
	}
}

func (m *sandboxManager) getOrCreate(id string, now time.Time) (*sandboxSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.evictExpiredLocked(now)
	if id != "" {
		if existing, ok := m.sessions[id]; ok {
			existing.lastActive = now
			return existing, nil
		}
	}
	if len(m.sessions) >= m.cfg.MaxActiveSessions {
		m.evictOldestLocked()
	}
	if id == "" {
		id = generateSessionID()
	}

	store, err := audit.Open(":memory:")
	if err != nil {
		return nil, err
	}
	gate := observer.NewGate(observer.DefaultCooldown)
	gate.Now = m.cfg.Now
	p, err := pipeline.New(pipeline.Config{
		Store:         store,
		LLM:           m.cfg.LLM,
		ReviewEvery:   pipeline.DefaultReviewEvery,
		Gate:          gate,
		Machine:       pet.DefaultMachine,
		Now:           m.cfg.Now,
		Getenv:        func(string) string { return "" },
		Diff:          sandboxNoDiff,
		Stage1Timeout: m.cfg.LLMTimeout,
		Stage2Timeout: m.cfg.LLMTimeout,
		CriticTimeout: m.cfg.LLMTimeout,
	})
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	sess := &sandboxSession{
		id:         id,
		store:      store,
		pipe:       p,
		lastActive: now,
	}
	m.sessions[id] = sess
	return sess, nil
}

func (m *sandboxManager) evictExpiredLocked(now time.Time) {
	for id, s := range m.sessions {
		if now.Sub(s.lastActive) >= m.cfg.SessionTTL {
			s.close()
			delete(m.sessions, id)
		}
	}
}

func (m *sandboxManager) evictOldestLocked() {
	var oldestID string
	var oldestTime time.Time
	for id, s := range m.sessions {
		if oldestID == "" || s.lastActive.Before(oldestTime) {
			oldestID = id
			oldestTime = s.lastActive
		}
	}
	if oldestID != "" {
		m.sessions[oldestID].close()
		delete(m.sessions, oldestID)
	}
}

func generateSessionID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}
	return "sess-" + hex.EncodeToString(b[:])
}

func (m *sandboxManager) runTurn(ctx context.Context, sess *sandboxSession, userMsg, voice string) (ChatTurnResponse, error) {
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
	sess.lastActive = now

	agentCtx, cancel := context.WithTimeout(ctx, m.cfg.LLMTimeout)
	defer cancel()
	agentResp, err := m.cfg.LLM.Complete(agentCtx, provider.Request{
		System:    sandboxAgentSystemPrompt,
		User:      buildSandboxAgentPrompt(sess.history, userMsg),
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
	sess.turnSeq++
	sess.history = append(sess.history, sandboxTurn{User: userMsg, Reply: reply})
	if len(sess.history) > maxHistoryTurns {
		sess.history = sess.history[len(sess.history)-maxHistoryTurns:]
	}

	// 建立僅存在於本次請求期間的短命 JSONL 切片，走真實 adapter + audit + pipeline 後立即刪除，不落磁碟保存對話。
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
	}

	return ChatTurnResponse{
		Mode:           "live_sandbox",
		Degraded:       false,
		SessionID:      sess.id,
		TurnsUsed:      sess.turns,
		TurnsMax:       m.cfg.SessionMaxTurns,
		Reply:          reply,
		SimulatedSteps: simSteps,
		Mood:           pipeRes.Mood,
		Signal:         sigPayload,
		Dropped:        pipeRes.Dropped,
		StepsLocked:    pipeRes.Steps,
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
			"timestamp": ts.Format(time.RFC3339),
			"payload": map[string]any{
				"source": "cli",
				"cwd":    "/sandbox",
			},
		})
	}
	lines = append(lines, map[string]any{
		"type":      "response_item",
		"timestamp": ts.Add(100 * time.Millisecond).Format(time.RFC3339),
		"payload": map[string]any{
			"type":    "message",
			"role":    "user",
			"content": userMsg,
		},
	})
	for i, st := range steps {
		t := ts.Add(time.Duration(200+i*100) * time.Millisecond).Format(time.RFC3339)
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
		"timestamp": ts.Add(900 * time.Millisecond).Format(time.RFC3339),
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

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}
