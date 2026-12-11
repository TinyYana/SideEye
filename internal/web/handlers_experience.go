package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

const (
	characterAssetPrefix = "/assets/characters/default/"
	maxCharacterFile     = 2 << 20
	maxCharacterFiles    = 64
	maxModelJSONBytes    = 256 << 10
	webFallbackSkin      = "vector_eyes"
)

// CharacterManifest 告訴前端可用的角色皮膚。前端只讀這裡列出的檔案，缺圖時不會發出會 404 的請求。
type CharacterManifest struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Voice  string            `json:"voice"`
	Skin   string            `json:"skin"`
	Canvas int               `json:"canvas"`
	HoldMS map[string]int    `json:"hold_ms"`
	Frames map[string]string `json:"frames,omitempty"`
	Model  string            `json:"model,omitempty"`
	TUI    string            `json:"tui,omitempty"`
	Source string            `json:"source"` // pack 或 builtin
}

func builtinCharacter() CharacterManifest {
	return CharacterManifest{
		ID: "default", Name: "SideEye", Voice: "dry_wit", Skin: webFallbackSkin, Canvas: 512,
		HoldMS: map[string]int{"side_eye": 1500, "curious": 4000}, Source: "builtin",
	}
}

// loadCharacterManifest 把角色包複製到暫存目錄，交給 internal/pet 驗證契約，通過才採用；
// 針對 Web 端僅提供 keshin/model.json（不含 6 張整圖差分）的外部角色包亦保留相容回傳，
// 無法識別或損壞時退回與 main 相容的 builtin manifest。
func loadCharacterManifest(fsys fs.FS) CharacterManifest {
	fallback := builtinCharacter()
	if fsys == nil {
		return fallback
	}
	tmp, err := os.MkdirTemp("", "sideeye-web-character-")
	if err != nil {
		return fallback
	}
	defer os.RemoveAll(tmp)
	count := 0
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(tmp, filepath.FromSlash(p)), 0o700)
		}
		count++
		info, err := d.Info()
		if err != nil || count > maxCharacterFiles || info.Size() > maxCharacterFile {
			return errors.New("角色包檔案過多或過大")
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, filepath.FromSlash(p)), data, 0o600)
	})
	if err != nil {
		return fallback
	}
	modelURL := findKeshinModel(fsys)
	tuiURL := findTUIPack(fsys)
	c, err := pet.Load(tmp)
	if err != nil {
		if m, ok := loadWebKeshinManifest(tmp, fsys, modelURL, tuiURL, fallback); ok {
			return m
		}
		return fallback
	}
	return buildCharacterManifest(c, modelURL, tuiURL, fallback.HoldMS)
}

func buildCharacterManifest(c *pet.Character, modelURL, tuiURL string, defaultHold map[string]int) CharacterManifest {
	m := CharacterManifest{
		ID: c.ID, Name: c.Name, Voice: c.Voice, Skin: c.Skin, Canvas: c.Canvas,
		HoldMS: c.HoldMS, Model: modelURL, TUI: tuiURL, Source: "pack",
	}
	if m.HoldMS == nil {
		m.HoldMS = defaultHold
	}
	if c.Skin == pet.SkinPNG && len(c.Frames) > 0 {
		m.Frames = make(map[string]string, len(c.Frames))
		for name, file := range c.Frames {
			m.Frames[name] = characterAssetPrefix + path.Clean(file)
		}
	}
	return m
}

func findKeshinModel(fsys fs.FS) string {
	for _, name := range []string{"keshin/model.json", "model.json"} {
		info, err := fs.Stat(fsys, name)
		if err != nil || info.Size() > maxModelJSONBytes {
			continue
		}
		if data, err := fs.ReadFile(fsys, name); err == nil && json.Valid(data) {
			return characterAssetPrefix + name
		}
	}
	return ""
}

func findTUIPack(fsys fs.FS) string {
	info, err := fs.Stat(fsys, "tui.json")
	if err != nil || info.IsDir() || info.Size() > maxModelJSONBytes {
		return ""
	}
	if data, err := fs.ReadFile(fsys, "tui.json"); err == nil && json.Valid(data) {
		return characterAssetPrefix + "tui.json"
	}
	return ""
}

func loadWebKeshinManifest(tmp string, fsys fs.FS, modelURL, tuiURL string, fallback CharacterManifest) (CharacterManifest, bool) {
	data, err := fs.ReadFile(fsys, "character.json")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && modelURL != "" {
			return CharacterManifest{
				ID: fallback.ID, Name: fallback.Name, Voice: fallback.Voice,
				Skin: webFallbackSkin, Canvas: fallback.Canvas, HoldMS: fallback.HoldMS,
				Model: modelURL, TUI: tuiURL, Source: "pack",
			}, true
		}
		return CharacterManifest{}, false
	}
	if len(data) > pet.MaxCharacterBytes {
		return CharacterManifest{}, false
	}
	var c pet.Character
	if err := jsonx.DecodeBytes(data, &c); err != nil {
		return CharacterManifest{}, false
	}
	origSkin := c.Skin
	if origSkin != webFallbackSkin && !(origSkin == pet.SkinPNG && len(c.Frames) == 0 && modelURL != "") {
		return CharacterManifest{}, false
	}
	c.Skin = pet.SkinPNG
	if len(c.Frames) > 0 {
		rewritten, err := json.Marshal(&c)
		if err != nil {
			return CharacterManifest{}, false
		}
		if err := os.WriteFile(filepath.Join(tmp, "character.json"), rewritten, 0o600); err != nil {
			return CharacterManifest{}, false
		}
		parsed, err := pet.Load(tmp)
		if err != nil {
			return CharacterManifest{}, false
		}
		parsed.Skin = origSkin
		return buildCharacterManifest(parsed, modelURL, tuiURL, fallback.HoldMS), true
	}
	dummyFrames := make(map[string]string, len(pet.FrameNames))
	for _, name := range pet.FrameNames {
		dummyFrames[name] = name + ".png"
	}
	c.Frames = dummyFrames
	rewritten, err := json.Marshal(&c)
	if err != nil {
		return CharacterManifest{}, false
	}
	parsed, err := pet.Parse(rewritten)
	if err != nil {
		return CharacterManifest{}, false
	}
	parsed.Skin = origSkin
	parsed.Frames = nil
	return buildCharacterManifest(parsed, modelURL, tuiURL, fallback.HoldMS), true
}

func (s *Server) handleCharacter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 GET 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, s.character)
}

func (s *Server) handleCharacterAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, characterAssetPrefix)
	var contentType string
	switch strings.ToLower(path.Ext(name)) {
	case ".json":
		contentType = "application/json; charset=utf-8"
	case ".png":
		contentType = "image/png"
	}
	if s.characterFS == nil || contentType == "" || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(s.characterFS, name)
	if err != nil || info.IsDir() || info.Size() > maxCharacterFile {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(s.characterFS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func writeSessionAuthError(w http.ResponseWriter, status sessionAuthStatus) {
	if status == authMissingToken {
		writeJSONError(w, http.StatusUnauthorized, "missing_token", "缺少會話憑證")
		return
	}
	writeJSONError(w, http.StatusForbidden, "invalid_token", "這段對話已失效，重新整理再開一段")
}

// serveReplay 執行預錄任務或補修回合。先完成參數與劇本驗證及既有憑證檢查，確認成功才建立新會話憑證，
// 避免首次無效請求（4xx）殘留未交付的孤兒憑證。
func (s *Server) serveReplay(w http.ResponseWriter, r *http.Request, scenarioID, voice, sensitivity, sessionID string, observe, remediate bool) {
	if sessionID != "" && !sessionIDPattern.MatchString(sessionID) {
		writeJSONError(w, http.StatusBadRequest, "invalid_session", "session_id 格式不合法")
		return
	}
	if voice != "" && !ValidVoices[voice] {
		writeJSONError(w, http.StatusBadRequest, "invalid_voice", "不支援的語氣設定")
		return
	}
	if sensitivity != "" {
		if _, err := observer.ParsePreferences(sensitivity, "", ""); err != nil {
			var pe *observer.PrefError
			if errors.As(err, &pe) {
				writeJSONError(w, http.StatusBadRequest, pe.Code, pe.Msg)
				return
			}
			writeJSONError(w, http.StatusBadRequest, "invalid_sensitivity", "不支援的介入靈敏度")
			return
		}
	}
	def, ok := findScenario(scenarioID)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_scenario", "找不到劇本 "+scenarioID)
		return
	}
	if remediate && len(def.FixEvents) == 0 {
		writeJSONError(w, http.StatusConflict, "nothing_to_fix", ErrNothingToFix.Error())
		return
	}
	now := s.cfg.Now().UTC()
	presented := strings.TrimSpace(r.Header.Get("X-SideEye-Token"))
	if sessionID != "" {
		if exists, _, st := s.visitors.verifyIfExists(sessionID, presented, now); exists && st != authOK {
			writeSessionAuthError(w, st)
			return
		}
		if exists, st := s.sandbox.verifyIfExists(sessionID, presented, now); exists && st != authOK {
			writeSessionAuthError(w, st)
			return
		}
	}
	if !s.replayLimiter.Allow(s.clientIP(r), now) {
		writeJSONError(w, http.StatusTooManyRequests, "replay_rate_limited", "請求太頻繁，等一下再試")
		return
	}
	select {
	case s.replaySem <- struct{}{}:
		defer func() { <-s.replaySem }()
	default:
		writeJSONError(w, http.StatusTooManyRequests, "replay_busy", "現在人比較多，等一下再試")
		return
	}
	var (
		suppressed  []string
		reviewEvery int64
		priorSteps  int64
	)
	if sessionID != "" && observe {
		suppressed = s.visitors.suppressedTopics(sessionID, now)
		reviewEvery = s.visitors.reviewEvery(sessionID, now)
		priorSteps = s.visitors.pendingReplaySteps(sessionID, now)
	}
	res, err := RunScenarioWith(r.Context(), RunOptions{
		ScenarioID:   scenarioID,
		Voice:        voice,
		Sensitivity:  sensitivity,
		Now:          s.cfg.Now,
		Suppressed:   suppressed,
		ReviewEvery:  reviewEvery,
		PriorSteps:   priorSteps,
		SkipObserver: !observe && !remediate,
		Remediate:    remediate,
	})
	if err != nil {
		if errors.Is(err, ErrNothingToFix) {
			writeJSONError(w, http.StatusConflict, "nothing_to_fix", err.Error())
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid_scenario", err.Error())
		return
	}
	if sessionID != "" {
		tok, authSt := s.visitors.authorizeOrCreate(sessionID, presented, now)
		if authSt != authCreated && authSt != authOK {
			writeSessionAuthError(w, authSt)
			return
		}
		res.SessionToken = tok
		if !observe && !remediate {
			s.visitors.clearTraceIfToken(sessionID, tok, now)
		} else {
			reviewed := remediate || res.Telemetry.Stage2Calls > 0
			tr := buildTrace("task", scenarioID, res.AuditSteps, res.Signal, res.Telemetry)
			s.visitors.recordReplayOutcomeIfToken(sessionID, tok, res.Telemetry.StepsLocked, reviewed, tr, now)
		}
	}
	if !remediate {
		s.statsMu.Lock()
		s.replayCount++
		s.statsMu.Unlock()
	}
	setLogMeta(w, res.Mode, "")
	writeJSON(w, http.StatusOK, res)
}

type feedbackRequest struct {
	SessionID  string `json:"session_id"`
	Action     string `json:"action"`
	TopicKey   string `json:"topic_key,omitempty"`
	Tag        string `json:"tag,omitempty"`
	ScenarioID string `json:"scenario_id,omitempty"`
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 POST 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyJSONPost(w, r) {
		return
	}
	var req feedbackRequest
	if !s.decodeRequest(w, r, &req) {
		return
	}
	if !validFeedbackActions[req.Action] {
		writeJSONError(w, http.StatusBadRequest, "invalid_action", "不支援的回饋動作")
		return
	}
	if req.Tag != "" && req.Tag != observer.TagHeadsUp && req.Tag != observer.TagYouShouldKnow {
		writeJSONError(w, http.StatusBadRequest, "invalid_tag", "不支援的訊號標籤")
		return
	}
	if !sessionIDPattern.MatchString(req.SessionID) {
		writeJSONError(w, http.StatusBadRequest, "invalid_session", "session_id 格式不合法")
		return
	}
	now := s.cfg.Now().UTC()
	presented := strings.TrimSpace(r.Header.Get("X-SideEye-Token"))
	if exists, _, st := s.visitors.verifyIfExists(req.SessionID, presented, now); exists && st != authOK {
		writeSessionAuthError(w, st)
		return
	}
	if exists, st := s.sandbox.verifyIfExists(req.SessionID, presented, now); exists && st != authOK {
		writeSessionAuthError(w, st)
		return
	}
	if !s.lightLimiter.Allow(s.clientIP(r), now) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "操作太頻繁，等一下再試")
		return
	}
	snap, tok, authSt, reject := s.visitors.authorizeAndApplyFeedback(req.SessionID, presented, req.Action, req.TopicKey, now)
	if authSt != authCreated && authSt != authOK {
		writeSessionAuthError(w, authSt)
		return
	}
	if reject != "" {
		writeJSONError(w, http.StatusConflict, reject, "找不到對應的提醒主題")
		return
	}
	s.sandbox.applyFeedback(req.SessionID, snap)
	s.statsMu.Lock()
	s.feedbackCount[req.Action]++
	s.statsMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"recorded":          true,
		"action":            req.Action,
		"session_token":     tok,
		"suppressed_topics": snap.Suppressed,
		"backoff_level":     snap.BackoffLevel,
		"review_every":      snap.ReviewEvery,
		"stats":             s.statsSnapshot(),
	})
}

type remediateRequest struct {
	SessionID   string `json:"session_id"`
	ScenarioID  string `json:"scenario_id,omitempty"`
	Voice       string `json:"voice,omitempty"`
	Sensitivity string `json:"sensitivity,omitempty"`
}

// handleRemediate 觸發主代理補修回合。有 scenario_id 時重跑預錄任務並接上補修；
// 否則對既有沙盒會話最近的一則提醒實際呼叫模型補修，與自由對話共用配額與輪數上限。
func (s *Server) handleRemediate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 POST 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyJSONPost(w, r) {
		return
	}
	var req remediateRequest
	if !s.decodeRequest(w, r, &req) {
		return
	}
	req.SessionID, req.ScenarioID, req.Voice, req.Sensitivity = strings.TrimSpace(req.SessionID), strings.TrimSpace(req.ScenarioID), strings.TrimSpace(req.Voice), strings.TrimSpace(req.Sensitivity)
	if req.ScenarioID != "" {
		s.serveReplay(w, r, req.ScenarioID, req.Voice, req.Sensitivity, req.SessionID, true, true)
		return
	}
	if !sessionIDPattern.MatchString(req.SessionID) {
		writeJSONError(w, http.StatusBadRequest, "invalid_session", "session_id 格式不合法")
		return
	}
	voice := req.Voice
	if voice == "" {
		voice = "dry_wit"
	}
	if !ValidVoices[voice] {
		writeJSONError(w, http.StatusBadRequest, "invalid_voice", "不支援的語氣設定")
		return
	}
	now := s.cfg.Now().UTC()
	presented := strings.TrimSpace(r.Header.Get("X-SideEye-Token"))
	var existingTok string
	if exists, tok, st := s.visitors.verifyIfExists(req.SessionID, presented, now); exists {
		if st != authOK {
			writeSessionAuthError(w, st)
			return
		}
		existingTok = tok
	}
	if exists, st := s.sandbox.verifyIfExists(req.SessionID, presented, now); exists && st != authOK {
		writeSessionAuthError(w, st)
		return
	}
	if s.cfg.LLM == nil {
		s.runLiveTurn(w, r, liveTurn{sessionID: req.SessionID, voice: voice, observe: true, remediation: true})
		return
	}
	minRemReserve := 0.0
	if !s.cfg.DisableCampaignBudget {
		minRemReserve = TurnCostUpperBoundUSD(s.cfg.AgentMaxTokens, s.cfg.MaxInputRunes, 256, true)
	}
	if denial := s.limiter.CampaignDenial(now, minRemReserve); denial != QuotaAllowed {
		s.writeQuotaDegraded(w, req.SessionID, existingTok, denial, s.limiter.Snapshot(s.clientIP(r), now))
		return
	}
	sig, ok := s.sandbox.lastSignal(req.SessionID, now)
	if !ok {
		writeJSONError(w, http.StatusConflict, "nothing_to_fix", "這個對話目前沒有需要補修的提醒")
		return
	}
	s.runLiveTurn(w, r, liveTurn{sessionID: req.SessionID, msg: remediationPrompt(sig), voice: voice, observe: true, remediation: true})
}

func remediationPrompt(sig *SignalPayload) string {
	var b strings.Builder
	b.WriteString("請補修剛才被指出的問題：")
	b.WriteString(clipRunes(sig.Title, 80))
	if sig.WhatHappened != "" {
		b.WriteString("。")
		b.WriteString(clipRunes(sig.WhatHappened, 200))
	}
	if sig.VerifyAction != "" {
		b.WriteString("。請照這個方式查證並回報結果：")
		b.WriteString(clipRunes(sig.VerifyAction, 120))
	}
	return b.String()
}

type observerLogRequest struct {
	SessionID string `json:"session_id"`
}

func (s *Server) handleObserverLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 POST 請求")
		return
	}
	if r.URL.RawQuery != "" {
		writeJSONError(w, http.StatusBadRequest, "query_not_allowed", "憑證與會話識別不得透過 URL 傳遞")
		return
	}
	if !s.verifyJSONPost(w, r) {
		return
	}
	var req observerLogRequest
	if !s.decodeRequest(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.SessionID)
	if !sessionIDPattern.MatchString(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid_session", "session_id 格式不合法")
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-SideEye-Token"))
	if token == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing_token", "缺少會話憑證")
		return
	}
	now := s.cfg.Now().UTC()
	if !s.lightLimiter.Allow(s.clientIP(r), now) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "操作太頻繁，等一下再試")
		return
	}
	snap, ok := s.visitors.verifySnapshot(id, token, now)
	if !ok {
		writeJSONError(w, http.StatusForbidden, "invalid_token", "這段對話已失效，重新整理再開一段")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}
