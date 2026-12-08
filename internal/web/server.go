package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/observer"
	webassets "github.com/TinyYana/SideEye/web"
)

const cspHeader = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

var validFeedbackActions = map[string]bool{
	"archive":        true,
	"knew_this":      true,
	"false_positive": true,
	"dismiss":        true,
}

// AnonymousStats 只保存記憶體內的匿名計數，絕不寫入磁碟，也不紀錄任何對話或 IP。
type AnonymousStats struct {
	Replays   int64            `json:"replays"`
	LiveTurns int64            `json:"live_turns"`
	Feedback  map[string]int64 `json:"feedback"`
}

// Server 封裝公開體驗殼的 HTTP handler、限流器、沙盒會話管理與匿名統計。
type Server struct {
	cfg           Config
	assets        fs.FS
	limiter       *DailyLimiter
	replayLimiter *MinuteLimiter
	replaySem     chan struct{}
	sandbox       *sandboxManager
	origins       map[string]bool
	mux           *http.ServeMux

	statsMu       sync.Mutex
	replayCount   int64
	liveTurnCount int64
	feedbackCount map[string]int64
}

// NewServer 建立公開體驗殼伺服器。
func NewServer(cfg Config) (*Server, error) {
	cfg.normalize()
	assets := cfg.Assets
	if assets == nil {
		assets = webassets.Assets
	}
	origins := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		origins[o] = true
	}
	s := &Server{
		cfg:           cfg,
		assets:        assets,
		limiter:       NewDailyLimiter(cfg.IPDailyLimit, cfg.GlobalDailyLimit),
		replayLimiter: NewMinuteLimiter(cfg.ReplayPerMinLimit),
		replaySem:     make(chan struct{}, cfg.ReplayMaxConcurrency),
		sandbox:       newSandboxManager(cfg),
		origins:       origins,
		feedbackCount: map[string]int64{
			"archive":        0,
			"knew_this":      0,
			"false_positive": 0,
			"dismiss":        0,
		},
	}
	s.mux = http.NewServeMux()
	s.registerRoutes()
	return s, nil
}

// Close 釋放所有記憶體中的沙盒會話與資料庫連線。
func (s *Server) Close() {
	if s.sandbox != nil {
		s.sandbox.Close()
	}
}

// Handler 回傳套用安全標頭、CORS 與 panic 防護後的 HTTP handler。
func (s *Server) Handler() http.Handler {
	return s.recoverMiddleware(s.securityMiddleware(s.mux))
}

// HTTPServer 回傳已設定完整讀寫與連線逾時的 *http.Server。
// WriteTimeout 預留單輪最多 4 次序列模型呼叫（主代理 + Stage 1 + Stage 2 + Critic）與緩衝時間（預設 75s）。
func (s *Server) HTTPServer() *http.Server {
	writeTimeout := s.cfg.LLMTimeout*4 + 15*time.Second
	if writeTimeout < 45*time.Second {
		writeTimeout = 45 * time.Second
	}
	return &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/api/status", s.handleStatus)
	s.mux.HandleFunc("/api/scenarios", s.handleScenarios)
	s.mux.HandleFunc("/api/replay", s.handleReplay)
	s.mux.HandleFunc("/api/chat", s.handleChat)
	s.mux.HandleFunc("/api/feedback", s.handleFeedback)
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"mode":            "degraded",
					"degraded":        true,
					"degraded_reason": "internal_unavailable",
					"message":         "服務暫時異常，請切換免金鑰示範劇本回放或稍後再試",
					"suggest_replay":  true,
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", cspHeader)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		if origin := r.Header.Get("Origin"); origin != "" && s.origins[origin] {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, "/api/") {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	return ClientIPWithOptions(r, s.cfg.TrustProxy, s.cfg.TrustCFHeader, s.cfg.TrustedProxyPrefixes)
}

// verifyJSONPost 防禦簡單跨站表單 POST（text/plain、application/x-www-form-urlencoded）
// 與未核准的跨站 Origin，避免外部網站消耗訪客 IP 配額。
func (s *Server) verifyJSONPost(w http.ResponseWriter, r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !s.originAllowed(origin, r) {
			writeJSONError(w, http.StatusForbidden, "forbidden_origin", "不允許來自此來源的跨站請求")
			return false
		}
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type 必須為 application/json")
		return false
	}
	return true
}

func (s *Server) originAllowed(origin string, r *http.Request) bool {
	if s.origins[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	originHost := normalizeHostPort(u.Host, u.Scheme)
	if originHost == "" {
		return false
	}
	if reqHost := normalizeHostPort(r.Host, u.Scheme); reqHost != "" && originHost == reqHost {
		return true
	}
	if isTrustedProxyPeer(r, s.cfg.TrustProxy, s.cfg.TrustedProxyPrefixes) {
		if fwdHost := rightmostForwardedHost(r.Header.Values("X-Forwarded-Host")); fwdHost != "" {
			if norm := normalizeHostPort(fwdHost, u.Scheme); norm != "" && originHost == norm {
				return true
			}
		}
	}
	return false
}

func rightmostForwardedHost(vals []string) string {
	var parts []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	host := parts[len(parts)-1]
	if strings.ContainsAny(host, " \t\r\n/@\\") {
		return ""
	}
	return host
}

func normalizeHostPort(raw, scheme string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n/@\\") {
		return ""
	}
	u, err := url.Parse(scheme + "://" + raw)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 GET 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 GET 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ip := s.clientIP(r)
	now := s.cfg.Now().UTC()
	writeJSON(w, http.StatusOK, map[string]any{
		"live_chat_enabled":   s.cfg.LLM != nil,
		"max_input_runes":     s.cfg.MaxInputRunes,
		"session_max_turns":   s.cfg.SessionMaxTurns,
		"llm_timeout_seconds": int(s.cfg.LLMTimeout / time.Second),
		"quota":               s.limiter.Snapshot(ip, now),
		"stats":               s.statsSnapshot(),
	})
}

func (s *Server) handleScenarios(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 GET 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"scenarios": ScenarioCatalog(),
	})
}

type replayRequest struct {
	ScenarioID string `json:"scenario_id"`
	Voice      string `json:"voice,omitempty"`
}

func (s *Server) handleReplay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 POST 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyJSONPost(w, r) {
		return
	}
	var req replayRequest
	if !s.decodeRequest(w, r, &req) {
		return
	}
	req.ScenarioID = strings.TrimSpace(req.ScenarioID)
	req.Voice = strings.TrimSpace(req.Voice)
	if req.ScenarioID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "請指定 scenario_id")
		return
	}

	ip := s.clientIP(r)
	if !s.replayLimiter.Allow(ip, s.cfg.Now().UTC()) {
		writeJSONError(w, http.StatusTooManyRequests, "replay_rate_limited", "劇本回放請求過於頻繁，請稍候再試")
		return
	}
	select {
	case s.replaySem <- struct{}{}:
		defer func() { <-s.replaySem }()
	default:
		writeJSONError(w, http.StatusTooManyRequests, "replay_busy", "目前同時回放人數較多，請稍候再試")
		return
	}

	res, err := RunScenario(r.Context(), req.ScenarioID, req.Voice, s.cfg.Now)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_scenario", err.Error())
		return
	}
	s.statsMu.Lock()
	s.replayCount++
	s.statsMu.Unlock()
	writeJSON(w, http.StatusOK, res)
}

type chatRequest struct {
	SessionID string `json:"session_id,omitempty"`
	Message   string `json:"message"`
	Voice     string `json:"voice,omitempty"`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只允許 POST 請求")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyJSONPost(w, r) {
		return
	}
	var req chatRequest
	if !s.decodeRequest(w, r, &req) {
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeJSONError(w, http.StatusBadRequest, "empty_message", "請輸入訊息內容")
		return
	}
	if n := utf8.RuneCountInString(msg); n > s.cfg.MaxInputRunes {
		writeJSONError(w, http.StatusBadRequest, "input_too_long", "輸入超過長度上限")
		return
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = "dry_wit"
	}
	if !ValidVoices[voice] {
		writeJSONError(w, http.StatusBadRequest, "invalid_voice", "不支援的語氣設定")
		return
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID != "" && !sessionIDPattern.MatchString(sessionID) {
		writeJSONError(w, http.StatusBadRequest, "invalid_session", "session_id 格式不合法")
		return
	}

	ip := s.clientIP(r)
	now := s.cfg.Now().UTC()

	if s.cfg.LLM == nil {
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "no_api_key",
			Message:        "目前未設定模型金鑰，自由沙盒暫不開放，請改試免金鑰示範劇本回放",
			SuggestReplay:  true,
			SessionID:      sessionID,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, now),
		})
		return
	}

	// 唯讀檢查既有會話是否已達輪數上限：不建立新會話、不開 SQLite、不驅逐他人，也不白扣每日配額。
	if turnsUsed, exists := s.sandbox.sessionTurns(sessionID, now); exists && turnsUsed >= s.cfg.SessionMaxTurns {
		writeJSON(w, http.StatusTooManyRequests, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "session_limit_exceeded",
			Message:        "本次沙盒對話已達輪數上限，可改試免金鑰示範劇本回放或開啟新對話",
			SuggestReplay:  true,
			SessionID:      sessionID,
			TurnsUsed:      turnsUsed,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, now),
		})
		return
	}

	// 配額核准必須早於 getOrCreate，避免超額 IP 用隨機 session_id 建立 SQLite 並擠掉他人會話。
	quota, denial := s.limiter.AllowAndConsume(ip, now)
	if denial != QuotaAllowed {
		reasonMsg := "今日單一連線額度已用完，請改試免金鑰示範劇本回放"
		if denial == QuotaGlobalExceeded {
			reasonMsg = "全站今日自由對話額度已用完，請改試免金鑰示範劇本回放"
		}
		writeJSON(w, http.StatusTooManyRequests, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: string(denial),
			Message:        reasonMsg,
			SuggestReplay:  true,
			SessionID:      sessionID,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          quota,
		})
		return
	}

	sess, err := s.sandbox.getOrCreate(sessionID, now)
	if err != nil {
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "沙盒會話暫時無法建立，請改試免金鑰示範劇本回放",
			SuggestReplay:  true,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          quota,
		})
		return
	}
	defer sess.release()

	resp, err := s.sandbox.runTurn(r.Context(), sess, msg, voice)
	s.sandbox.touch(sess.id, s.cfg.Now().UTC())
	if err != nil {
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "模型服務暫時不可用，請改試免金鑰示範劇本回放或稍後再試",
			SuggestReplay:  true,
			SessionID:      sess.id,
			TurnsUsed:      sess.turnCount(),
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          quota,
		})
		return
	}
	resp.Quota = quota
	if resp.Degraded {
		status := http.StatusOK
		if resp.DegradedReason == "session_limit_exceeded" {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, resp)
		return
	}

	s.statsMu.Lock()
	s.liveTurnCount++
	s.statsMu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

type feedbackRequest struct {
	Action     string `json:"action"`
	ScenarioID string `json:"scenario_id,omitempty"`
	Tag        string `json:"tag,omitempty"`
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

	s.statsMu.Lock()
	s.feedbackCount[req.Action]++
	s.statsMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"recorded": true,
		"action":   req.Action,
		"stats":    s.statsSnapshot(),
	})
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, http.StatusNotFound, "not_found", "找不到端點")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	var contentType string
	switch path {
	case "index.html":
		contentType = "text/html; charset=utf-8"
		w.Header().Set("Cache-Control", "no-cache")
	case "styles.css":
		contentType = "text/css; charset=utf-8"
		w.Header().Set("Cache-Control", "public, max-age=300")
	case "app.js":
		contentType = "application/javascript; charset=utf-8"
		w.Header().Set("Cache-Control", "public, max-age=300")
	case "mascots.json":
		contentType = "application/json; charset=utf-8"
		w.Header().Set("Cache-Control", "public, max-age=300")
	case "favicon.svg":
		contentType = "image/svg+xml"
		w.Header().Set("Cache-Control", "public, max-age=86400")
	case "favicon.ico":
		path = "favicon.svg"
		contentType = "image/svg+xml"
		w.Header().Set("Cache-Control", "public, max-age=86400")
	default:
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(s.assets, path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) decodeRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBytes)
	if err := jsonx.DecodeOne(r.Body, s.cfg.MaxRequestBytes, dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(err.Error(), "超過上限") {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "body_too_large", "請求本文超過大小上限")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid_json", "請求格式不合法")
		return false
	}
	return true
}

func (s *Server) statsSnapshot() AnonymousStats {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	fb := make(map[string]int64, len(s.feedbackCount))
	for k, v := range s.feedbackCount {
		fb[k] = v
	}
	return AnonymousStats{
		Replays:   s.replayCount,
		LiveTurns: s.liveTurnCount,
		Feedback:  fb,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{
		"error_code": code,
		"message":    msg,
	})
}
