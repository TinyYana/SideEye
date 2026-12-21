package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	charassets "github.com/TinyYana/SideEye/assets"
	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/observer"
	webassets "github.com/TinyYana/SideEye/web"
)

type staticAsset struct{ contentType, cache string }

// staticAssets 是公開提供的前端檔案白名單，其他路徑一律 404。
var staticAssets = map[string]staticAsset{
	"index.html":  {"text/html; charset=utf-8", "no-cache"},
	"styles.css":  {"text/css; charset=utf-8", "public, max-age=300"},
	"app.js":      {"application/javascript; charset=utf-8", "public, max-age=300"},
	"pet.js":      {"application/javascript; charset=utf-8", "public, max-age=300"},
	"flow.js":     {"application/javascript; charset=utf-8", "public, max-age=300"},
	"stream.js":   {"application/javascript; charset=utf-8", "public, max-age=300"},
	"drawer.js":   {"application/javascript; charset=utf-8", "public, max-age=300"},
	"native.js":   {"application/javascript; charset=utf-8", "public, max-age=300"},
	"skins.js":    {"application/javascript; charset=utf-8", "public, max-age=300"},
	"sprite.js":   {"application/javascript; charset=utf-8", "public, max-age=300"},
	"custom.js":   {"application/javascript; charset=utf-8", "public, max-age=300"},
	"theme.js":    {"application/javascript; charset=utf-8", "public, max-age=300"},
	"favicon.svg": {"image/svg+xml", "public, max-age=86400"},
	"favicon.ico": {"image/svg+xml", "public, max-age=86400"},
}

const cspHeader = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' blob:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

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

// testRunnerFactory 只供測試以替身回合執行器取代真實 omp；正式程式碼永遠是 nil。
var testRunnerFactory func(cfg Config, m *sandboxManager) turnRunner

// Server 封裝公開體驗殼的 HTTP handler、限流器、沙盒會話管理與匿名統計。
type Server struct {
	cfg           Config
	assets        fs.FS
	limiter       *DailyLimiter
	replayLimiter *MinuteLimiter
	lightLimiter  *MinuteLimiter // 回饋、觀察者紀錄與角色資訊這類輕量端點
	visitors      *visitorStore
	character     CharacterManifest
	characterFS   fs.FS
	replaySem     chan struct{}
	sandbox       *sandboxManager
	origins       map[string]bool
	logger        *slog.Logger
	mux           *http.ServeMux

	statsMu       sync.Mutex
	replayCount   int64
	liveTurnCount int64
	feedbackCount map[string]int64
}

// NewServer 建立公開體驗殼伺服器。
func NewServer(cfg Config) (*Server, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	limiter, err := NewPersistentDailyLimiter(DailyLimiterOptions{
		IPDailyLimit:          cfg.IPDailyLimit,
		GlobalDailyLimit:      cfg.GlobalDailyLimit,
		CampaignBudgetUSD:     cfg.CampaignBudgetUSD,
		DisableCampaignBudget: cfg.DisableCampaignBudget,
		CampaignMaxCalls:      cfg.CampaignMaxCalls,
		StatePath:             cfg.UsageStatePath,
		Now:                   cfg.Now,
		LogWriter:             cfg.LogWriter,
	})
	if err != nil {
		return nil, err
	}
	if cfg.LLM != nil {
		cfg.LLM = newMeteredProvider(cfg.LLM, limiter)
	}
	assets := cfg.Assets
	if assets == nil {
		assets = webassets.Assets
	}
	origins := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		origins[o] = true
	}
	charFS := cfg.CharacterFS
	if charFS == nil {
		if sub, err := fs.Sub(charassets.Characters, "characters/default"); err == nil {
			charFS = sub
		}
	}
	visitors := newVisitorStore(cfg.MaxVisitors, cfg.SessionTTL)
	sandbox := newSandboxManager(cfg, visitors)
	visitors.onEvict = sandbox.evictByToken
	logger := slog.New(slog.NewJSONHandler(cfg.LogWriter, nil))
	switch {
	case cfg.OmpBin != "":
		rt, err := newOmpRuntime(cfg, sandbox, logger)
		if err != nil {
			// 設定錯誤不讓整站起不來：記錄原因（不含金鑰與路徑）後降級到免金鑰回放。
			logger.Warn("omp_runtime_disabled", slog.String("reason", err.Error()))
		} else if rt != nil {
			rt.extraEnv = cfg.ompExtraEnv
			sandbox.runner = rt
		}
	case testRunnerFactory != nil && cfg.LLM != nil && !cfg.noTestRunner:
		sandbox.runner = testRunnerFactory(cfg, sandbox)
	}
	s := &Server{
		cfg:           cfg,
		lightLimiter:  NewMinuteLimiter(cfg.ReplayPerMinLimit * 2),
		visitors:      visitors,
		characterFS:   charFS,
		character:     loadCharacterManifest(charFS),
		assets:        assets,
		limiter:       limiter,
		replayLimiter: NewMinuteLimiter(cfg.ReplayPerMinLimit),
		replaySem:     make(chan struct{}, cfg.ReplayMaxConcurrency),
		sandbox:       sandbox,
		origins:       origins,
		logger:        logger,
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

// Close 釋放所有記憶體中的沙盒會話、資料庫連線與持久化狀態檔獨占鎖。
func (s *Server) Close() {
	if s.sandbox != nil {
		s.sandbox.Close()
		if rt, ok := s.sandbox.runner.(*ompRuntime); ok {
			rt.Close()
		}
	}
	if s.limiter != nil {
		_ = s.limiter.Close()
	}
}

// Handler 回傳套用結構化請求日誌、panic 防護、安全標頭與 CORS 後的 HTTP handler。
func (s *Server) Handler() http.Handler {
	return s.logMiddleware(s.recoverMiddleware(s.securityMiddleware(s.releaseRoute(s.mediaRoute(s.mux)))))
}

// HTTPServer 回傳已設定完整讀寫與連線逾時的 *http.Server。
// WriteTimeout 預留單輪最多 4 次序列模型呼叫（主代理 + Stage 1 + Stage 2 + Critic）與緩衝時間，下限強制為 75s。
func (s *Server) HTTPServer() *http.Server {
	writeTimeout := s.cfg.LLMTimeout*4 + 15*time.Second
	if writeTimeout < MinWriteTimeout {
		writeTimeout = MinWriteTimeout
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
	s.mux.HandleFunc("/api/remediate", s.handleRemediate)
	s.mux.HandleFunc("/api/observer-log", s.handleObserverLog)
	s.mux.HandleFunc("/api/character", s.handleCharacter)
	s.mux.HandleFunc("/assets/characters/default/", s.handleCharacterAsset)
	s.mux.HandleFunc("/", s.handleStatic)
}

type logMetaSetter interface {
	setLogMeta(mode, degradedReason string)
}

type logResponseWriter struct {
	http.ResponseWriter
	status         int
	wrote          bool
	mode           string
	degradedReason string
}

func (l *logResponseWriter) WriteHeader(code int) {
	if !l.wrote {
		l.status = code
		l.wrote = true
	}
	l.ResponseWriter.WriteHeader(code)
}

func (l *logResponseWriter) Write(p []byte) (int, error) {
	if !l.wrote {
		l.status = http.StatusOK
		l.wrote = true
	}
	return l.ResponseWriter.Write(p)
}

func (l *logResponseWriter) Unwrap() http.ResponseWriter {
	return l.ResponseWriter
}

func (l *logResponseWriter) setLogMeta(mode, degradedReason string) {
	if mode != "" {
		l.mode = mode
	}
	if degradedReason != "" {
		l.degradedReason = degradedReason
	}
}

func setLogMeta(w http.ResponseWriter, mode, degradedReason string) {
	if s, ok := w.(logMetaSetter); ok {
		s.setLogMeta(mode, degradedReason)
	}
}

func (s *Server) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lrw := &logResponseWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if s.logger == nil {
				return
			}
			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", lrw.status),
				slog.Int64("latency_ms", time.Since(start).Milliseconds()),
			}
			if lrw.mode != "" {
				attrs = append(attrs, slog.String("mode", lrw.mode))
			}
			if lrw.degradedReason != "" {
				attrs = append(attrs, slog.String("degraded_reason", lrw.degradedReason))
			}
			s.logger.LogAttrs(r.Context(), slog.LevelInfo, "http_request", attrs...)
		}()
		next.ServeHTTP(lrw, r)
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				setLogMeta(w, "degraded", "internal_unavailable")
				writeJSON(w, http.StatusOK, map[string]any{
					"mode":            "degraded",
					"degraded":        true,
					"degraded_reason": "internal_unavailable",
					"message":         "服務暫時出了問題，稍後再試，或先看預錄的體驗任務",
					"suggest_replay":  true,
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	csp := cspHeader
	if len(s.cfg.FrameAncestors) > 0 {
		csp = strings.Replace(cspHeader, "frame-ancestors 'none'", "frame-ancestors 'self' "+strings.Join(s.cfg.FrameAncestors, " "), 1)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		if csp == cspHeader {
			h.Set("X-Frame-Options", "DENY")
		}
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		if origin := r.Header.Get("Origin"); origin != "" && s.origins[origin] {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, X-SideEye-Token")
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
	snap := s.limiter.Snapshot(ip, now)
	persistBroken := s.limiter.IsPersistBroken()
	minLiveReserve := 0.0
	if !s.cfg.DisableCampaignBudget {
		if cb, ok := s.sandbox.runner.(costBounder); ok {
			minLiveReserve = cb.turnCostUpperBound(false)
		} else {
			minLiveReserve = TurnCostUpperBoundUSD(s.cfg.AgentMaxTokens, s.cfg.MaxInputRunes, 256, false)
		}
	}
	campaignDenial := s.limiter.CampaignDenial(now, minLiveReserve)
	liveAvailable := s.cfg.LLM != nil && s.sandbox.runner != nil && !snap.CampaignExhausted && !persistBroken && campaignDenial == QuotaAllowed
	degradedReason := ""
	if s.cfg.LLM == nil {
		degradedReason = "no_api_key"
	} else if s.sandbox.runner == nil {
		degradedReason = "no_omp"
	} else if persistBroken || campaignDenial == QuotaPersistFailed {
		degradedReason = string(QuotaPersistFailed)
	} else if snap.CampaignBudgetExceeded || campaignDenial == QuotaCampaignBudgetExceeded {
		degradedReason = string(QuotaCampaignBudgetExceeded)
	} else if snap.CampaignCallsExceeded || campaignDenial == QuotaCampaignCallsExceeded {
		degradedReason = string(QuotaCampaignCallsExceeded)
	}
	mode := "replay_fallback"
	if liveAvailable {
		mode = "live_omp"
	}
	payload := map[string]any{
		"mode":                mode,
		"live_chat_enabled":   liveAvailable,
		"live_chat_available": liveAvailable,
		"max_input_runes":     s.cfg.MaxInputRunes,
		"session_max_turns":   s.cfg.SessionMaxTurns,
		"llm_timeout_seconds": int(s.cfg.LLMTimeout / time.Second),
		"quota":               snap,
		"stats":               s.statsSnapshot(),
		"media_available":     s.mediaAvailable(),
		"releases_available":  s.releasesAvailable(),
	}
	if degradedReason != "" {
		payload["degraded_reason"] = degradedReason
	}
	writeJSON(w, http.StatusOK, payload)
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
	ScenarioID     string `json:"scenario_id"`
	Voice          string `json:"voice,omitempty"`
	Sensitivity    string `json:"sensitivity,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
	Observe        *bool  `json:"observe,omitempty"`
	SideEyeEnabled *bool  `json:"sideeye_enabled,omitempty"`
}

func resolveObserve(sideEyeEnabled, observe *bool) bool {
	if sideEyeEnabled != nil {
		return *sideEyeEnabled
	}
	if observe != nil {
		return *observe
	}
	return true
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
	req.Sensitivity = strings.TrimSpace(req.Sensitivity)
	if req.ScenarioID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "請指定 scenario_id")
		return
	}
	observe := resolveObserve(req.SideEyeEnabled, req.Observe)
	s.serveReplay(w, r, req.ScenarioID, req.Voice, req.Sensitivity, strings.TrimSpace(req.SessionID), observe, false)
}

type chatRequest struct {
	SessionID      string `json:"session_id,omitempty"`
	Message        string `json:"message"`
	Voice          string `json:"voice,omitempty"`
	Observe        *bool  `json:"observe,omitempty"`         // false 時 SideEye 關閉，不啟動審查管線
	SideEyeEnabled *bool  `json:"sideeye_enabled,omitempty"` // 與 observe 同義，優先採用
	// 訪客自訂：送進 SideEye Core 的審查上下文，只影響旁觀者，不碰 omp 沙盒與預算
	CustomTone   string `json:"custom_tone,omitempty"`
	Sensitivity  string `json:"sensitivity,omitempty"`
	ProjectRules string `json:"project_rules,omitempty"`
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
		writeJSONError(w, http.StatusBadRequest, "input_too_long", "訊息太長，縮短一點再送")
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

	prefs, err := observer.ParsePreferences(req.Sensitivity, req.CustomTone, req.ProjectRules)
	if err != nil {
		var pe *observer.PrefError
		if errors.As(err, &pe) {
			writeJSONError(w, http.StatusBadRequest, pe.Code, pe.Msg)
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "自訂設定不合法")
		return
	}
	prefs.Voice = voice

	s.runLiveTurn(w, r, liveTurn{sessionID: sessionID, msg: msg, voice: voice, observe: resolveObserve(req.SideEyeEnabled, req.Observe), stream: r.URL.Query().Get("stream") == "1", prefs: &prefs})
}

type liveTurn struct {
	sessionID   string
	msg         string
	voice       string
	observe     bool
	remediation bool
	stream      bool                  // ?stream=1：以 NDJSON 即時串流事件，最後一行是 done
	prefs       *observer.Preferences // 非 nil 時覆寫這個會話的旁觀者偏好；補修回合為 nil，沿用上一輪
}

// runLiveTurn 是自由對話與補修共用的回合流程：先唯讀確認輪數，再扣配額，最後才建立或取得會話並執行。
func (s *Server) runLiveTurn(w http.ResponseWriter, r *http.Request, lt liveTurn) {
	sessionID, msg, voice := lt.sessionID, lt.msg, lt.voice
	ip := s.clientIP(r)
	now := s.cfg.Now().UTC()
	presented := strings.TrimSpace(r.Header.Get("X-SideEye-Token"))

	var existingTok string
	if sessionID != "" {
		if exists, tok, st := s.visitors.verifyIfExists(sessionID, presented, now); exists {
			if st != authOK {
				writeSessionAuthError(w, st)
				return
			}
			existingTok = tok
		}
		if exists, st := s.sandbox.verifyIfExists(sessionID, presented, now); exists && st != authOK {
			writeSessionAuthError(w, st)
			return
		}
	}

	if s.cfg.LLM == nil {
		setLogMeta(w, "degraded", "no_api_key")
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "no_api_key",
			Message:        "自由對話目前沒有接上模型，先試試預錄的體驗任務",
			SuggestReplay:  true,
			SessionID:      sessionID,
			SessionToken:   existingTok,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, now),
		})
		return
	}

	if s.sandbox.runner == nil {
		setLogMeta(w, "degraded", "no_omp")
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "no_omp",
			Message:        "即時主代理還沒開，先試試預錄的體驗任務",
			SuggestReplay:  true,
			SessionID:      sessionID,
			SessionToken:   existingTok,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, now),
		})
		return
	}

	// 唯讀檢查既有會話是否已達輪數上限：不建立新會話、不開 SQLite、不驅逐他人，也不白扣每日配額。
	if turnsUsed, exists := s.sandbox.sessionTurns(sessionID, now); exists && turnsUsed >= s.cfg.SessionMaxTurns {
		setLogMeta(w, "degraded", "session_limit_exceeded")
		writeJSON(w, http.StatusTooManyRequests, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "session_limit_exceeded",
			Message:        "這段對話的輪數用完了，可以改試體驗任務，或重新整理開一段新的",
			SuggestReplay:  true,
			SessionID:      sessionID,
			SessionToken:   existingTok,
			TurnsUsed:      turnsUsed,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, now),
		})
		return
	}

	// 配額核准與全階段成本上界預留必須早於 getOrCreate，避免併發超賣或超額 IP 建立 SQLite 擠掉他人會話。
	// 真實 omp 行程很重（單一行程數百 MB），先等併發名額，再扣配額。
	if sl, ok := s.sandbox.runner.(slotLimiter); ok {
		release, got := sl.tryAcquire(r.Context())
		if !got {
			setLogMeta(w, "degraded", "omp_busy")
			writeJSON(w, http.StatusTooManyRequests, ChatTurnResponse{
				Mode:           "degraded",
				Degraded:       true,
				DegradedReason: "omp_busy",
				Message:        "主代理現在都在忙，等一下再試，或先看預錄的體驗任務",
				SuggestReplay:  true,
				SessionID:      sessionID,
				SessionToken:   existingTok,
				TurnsMax:       s.cfg.SessionMaxTurns,
				Quota:          s.limiter.Snapshot(ip, now),
			})
			return
		}
		defer release()
		now = s.cfg.Now().UTC()
	}
	reserveUSD := 0.0
	if !s.cfg.DisableCampaignBudget {
		if cb, ok := s.sandbox.runner.(costBounder); ok {
			reserveUSD = cb.turnCostUpperBound(lt.observe)
		} else {
			reserveUSD = TurnCostUpperBoundUSD(s.cfg.AgentMaxTokens, s.cfg.MaxInputRunes, len(msg), lt.observe)
		}
	}
	quota, denial, settleTurn, err := s.limiter.AllowAndConsumeTurn(ip, now, reserveUSD)
	if err != nil {
		setLogMeta(w, "degraded", "internal_unavailable")
		writeJSON(w, http.StatusServiceUnavailable, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "internal_unavailable",
			Message:        "額度暫時記不下來，稍後再試，或先看預錄的體驗任務",
			SuggestReplay:  true,
			SessionID:      sessionID,
			SessionToken:   existingTok,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          quota,
		})
		return
	}
	meter := &turnMeter{}
	settleOnce := func() {
		calls, spent, unmeteredErr := meter.snapshot()
		settleTurn(spent, calls, unmeteredErr)
	}
	defer settleOnce()
	if denial != QuotaAllowed {
		s.writeQuotaDegraded(w, sessionID, existingTok, denial, quota)
		return
	}

	targetID := sessionID
	if targetID == "" {
		targetID = generateSessionID()
	}
	if exists, st := s.sandbox.verifyIfExists(targetID, presented, now); exists && st != authOK {
		writeSessionAuthError(w, st)
		return
	}
	tok, authSt := s.visitors.authorizeOrCreate(targetID, presented, now)
	if authSt != authCreated && authSt != authOK {
		writeSessionAuthError(w, authSt)
		return
	}
	sess, err := s.sandbox.getOrCreate(targetID, tok, now)
	if err != nil {
		if errors.Is(err, errSessionTokenMismatch) {
			writeSessionAuthError(w, authInvalidToken)
			return
		}
		settleOnce()
		setLogMeta(w, "degraded", "upstream_unavailable")
		writeJSON(w, http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "這段對話暫時開不起來，先看預錄的體驗任務吧",
			SuggestReplay:  true,
			SessionID:      targetID,
			SessionToken:   tok,
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, s.cfg.Now().UTC()),
		})
		return
	}
	defer sess.release()
	if lt.prefs != nil {
		sess.pipe.SetPreferences(sess.id, *lt.prefs)
	}
	turnCtx := withTurnMeter(r.Context(), meter)
	sw := newTurnStream(w, lt.stream, s.turnWriteWindow())
	resp, err := s.sandbox.runner.runTurn(turnCtx, sess, msg, voice, lt.observe, lt.remediation, sw.emit)
	s.sandbox.touch(sess.id, s.cfg.Now().UTC())
	settleOnce()
	if err != nil {
		setLogMeta(w, "degraded", "upstream_unavailable")
		sw.finish(http.StatusOK, ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "模型暫時連不上，稍後再試，或先看預錄的體驗任務",
			SuggestReplay:  true,
			SessionID:      sess.id,
			SessionToken:   tok,
			TurnsUsed:      sess.turnCount(),
			TurnsMax:       s.cfg.SessionMaxTurns,
			Quota:          s.limiter.Snapshot(ip, s.cfg.Now().UTC()),
		})
		return
	}
	// 不論正常回應或暫時性上游降級，只要已綁定會話都回傳同一把 token，避免首次失敗後前端拿不到憑證。
	resp.SessionToken = tok
	resp.Quota = s.limiter.Snapshot(ip, s.cfg.Now().UTC())
	if lt.remediation && !resp.Degraded {
		resp.Remediation = true
		// 只有審查明確判定沉默才算收斂；模型逾時、解析失敗或冷卻中被丟棄都不能當成已修好。
		resp.Converged = resp.Signal == nil && resp.Dropped == "silent"
		if resp.Converged {
			sess.lastSignal.Store(nil)
		}
	}
	if resp.Degraded {
		status := http.StatusOK
		if resp.DegradedReason == "session_limit_exceeded" {
			status = http.StatusTooManyRequests
		}
		setLogMeta(w, "degraded", resp.DegradedReason)
		sw.finish(status, resp)
		return
	}

	s.statsMu.Lock()
	s.liveTurnCount++
	s.statsMu.Unlock()
	setLogMeta(w, resp.Mode, "")
	sw.finish(http.StatusOK, resp)
}

func quotaDenialMessage(denial QuotaDenial) string {
	switch denial {
	case QuotaPersistFailed:
		return "額度暫時記不下來，稍後再試，或先看預錄的體驗任務"
	case QuotaCampaignBudgetExceeded, QuotaCampaignCallsExceeded:
		return "活動期間的自由對話額度用完了，先看預錄的體驗任務"
	case QuotaGlobalExceeded:
		return "今天全站的自由對話額度用完了，先看預錄的體驗任務"
	default:
		return "你今天的自由對話額度用完了，先看預錄的體驗任務"
	}
}

func (s *Server) writeQuotaDegraded(w http.ResponseWriter, sessionID, sessionToken string, denial QuotaDenial, quota QuotaSnapshot) {
	status := http.StatusTooManyRequests
	if denial == QuotaPersistFailed {
		status = http.StatusServiceUnavailable
	}
	setLogMeta(w, "degraded", string(denial))
	writeJSON(w, status, ChatTurnResponse{
		Mode:           "degraded",
		Degraded:       true,
		DegradedReason: string(denial),
		Message:        quotaDenialMessage(denial),
		SuggestReplay:  true,
		SessionID:      sessionID,
		SessionToken:   sessionToken,
		TurnsMax:       s.cfg.SessionMaxTurns,
		Quota:          quota,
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
	asset, ok := staticAssets[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	contentType := asset.contentType
	w.Header().Set("Cache-Control", asset.cache)
	if path == "favicon.ico" {
		path = "favicon.svg"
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
	setLogMeta(w, "error", code)
	writeJSON(w, status, map[string]string{
		"error_code": code,
		"message":    msg,
	})
}
