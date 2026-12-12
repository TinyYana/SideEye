// Package server 是本機事件伺服器：只綁 loopback 或 UDS，Bearer Token 驗證，請求大小與讀取逾時都有上限。
// 事件以非阻擋方式放進佇列；接收端來不及處理時丟棄，永不讓宿主端卡住。
package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TinyYana/SideEye/internal/lockfile"
	"github.com/TinyYana/SideEye/internal/protocol"
)

// Options 設定常駐實例的監聽方式。SocketPath 非空時改用 UDS，否則綁 127.0.0.1 隨機埠。
type Options struct {
	RuntimePath     string
	SocketPath      string
	QueueSize       int
	TUIStateHandler http.HandlerFunc
	FeedbackHandler http.HandlerFunc
}

// Server 是執行中的本機事件伺服器。
type Server struct {
	ln              net.Listener
	http            *http.Server
	runtime         protocol.Runtime
	runtimePath     string
	runtimeInfo     os.FileInfo
	socketPath      string
	socketInfo      os.FileInfo
	locks           []*lockfile.Lock
	events          chan protocol.Event
	pings           chan struct{}
	tuiStateHandler http.HandlerFunc
	feedbackHandler http.HandlerFunc
	dropped         atomic.Uint64
	closeOnce       sync.Once
}

// Start 取得所有權鎖、監聽、寫入 0600 的 runtime.json，然後開始接收事件。
// 同一個 runtime.json 的啟動、發布與清理都在同一把跨程序鎖內完成。
func Start(opts Options) (*Server, error) {
	if opts.RuntimePath == "" {
		return nil, errors.New("RuntimePath 不可為空")
	}
	lockPaths := []string{opts.RuntimePath + ".lock"}
	if opts.SocketPath != "" {
		lockPaths = append(lockPaths, opts.SocketPath+".lock")
	}
	locks, err := acquireLocks(lockPaths)
	if err != nil {
		return nil, fmt.Errorf("取得所有權鎖：%w", err)
	}
	ok := false
	defer func() {
		if !ok {
			closeLocks(locks)
		}
	}()
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	ln, err := listen(opts.SocketPath, opts.RuntimePath)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:              ln,
		runtimePath:     opts.RuntimePath,
		socketPath:      opts.SocketPath,
		locks:           locks,
		events:          make(chan protocol.Event, queueSize(opts.QueueSize)),
		pings:           make(chan struct{}, 1),
		tuiStateHandler: opts.TUIStateHandler,
		feedbackHandler: opts.FeedbackHandler,
	}
	if opts.SocketPath != "" {
		s.socketInfo, err = os.Lstat(opts.SocketPath)
		if err != nil {
			ln.Close()
			return nil, err
		}
	}
	s.runtime = protocol.Runtime{
		Version: 1,
		Addr:    addrOf(ln, opts.SocketPath),
		Token:   token,
		PID:     os.Getpid(),
		Started: time.Now().UTC(),
	}
	if err := protocol.SaveRuntime(opts.RuntimePath, s.runtime); err != nil {
		ln.Close()
		s.removeOwnedSocket()
		return nil, err
	}
	s.runtimeInfo, err = os.Lstat(opts.RuntimePath)
	if err != nil {
		ln.Close()
		s.removeOwnedSocket()
		os.Remove(opts.RuntimePath)
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.EventsPath, s.handleEvent)
	mux.HandleFunc(protocol.HealthPath, s.handleHealth)
	mux.HandleFunc(protocol.NotifyTestPath, s.handleNotifyTest)
	mux.HandleFunc(protocol.TUIStatePath, s.handleTUIState)
	mux.HandleFunc(protocol.FeedbackPath, s.handleFeedback)
	s.http = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      2 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	go func() { _ = s.http.Serve(ln) }()
	ok = true
	return s, nil
}

func acquireLocks(paths []string) ([]*lockfile.Lock, error) {
	sort.Strings(paths)
	unique := paths[:0]
	for _, path := range paths {
		if len(unique) == 0 || unique[len(unique)-1] != path {
			unique = append(unique, path)
		}
	}
	locks := make([]*lockfile.Lock, 0, len(unique))
	for _, path := range unique {
		lock, err := lockfile.Acquire(path)
		if err != nil {
			closeLocks(locks)
			return nil, err
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

func closeLocks(locks []*lockfile.Lock) {
	for _, lock := range locks {
		lock.Close()
	}
}

func queueSize(n int) int {
	if n <= 0 {
		return 256
	}
	return n
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func listen(socketPath, runtimePath string) (net.Listener, error) {
	if socketPath == "" {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	if info, err := os.Lstat(socketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s 已存在但不是 socket，拒絕刪除", socketPath)
		}
		conn, dialErr := net.DialTimeout("unix", socketPath, 200*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			return nil, fmt.Errorf("%s 已有其他實例在使用", socketPath)
		}
		// 連線失敗不能證明 socket 是 SideEye 的殘留；必須有相符的 runtime.json 且原程序已死。
		if !sideEyeStaleSocket(socketPath, runtimePath) {
			return nil, fmt.Errorf("%s 無法確認是 SideEye 的殘留 socket，拒絕刪除", socketPath)
		}
		// 刪除前再次確認還是同一個 socket，避免誤刪剛被換上的路徑。
		cur, err := os.Lstat(socketPath)
		if err != nil || cur.Mode()&os.ModeSocket == 0 || !os.SameFile(info, cur) {
			return nil, fmt.Errorf("%s 在啟動期間被替換，拒絕刪除", socketPath)
		}
		if err := os.Remove(socketPath); err != nil {
			return nil, fmt.Errorf("移除殘留 socket：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		// 由 Close 依檔案身分刪除；預設的 unlink-on-close 會誤刪被換上的路徑。
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		if info, statErr := os.Lstat(socketPath); statErr == nil && info.Mode()&os.ModeSocket != 0 {
			os.Remove(socketPath)
		}
		return nil, err
	}
	return ln, nil
}

// sideEyeStaleSocket 只認可由同一個 runtime.json 記錄、且原程序已不存在的 UDS。
// 連線失敗本身不是所有權證明。
func sideEyeStaleSocket(socketPath, runtimePath string) bool {
	rt, err := protocol.LoadRuntime(runtimePath)
	if err != nil {
		return false
	}
	if rt.Addr != "unix:"+socketPath {
		return false
	}
	return !processAlive(rt.PID)
}

func addrOf(ln net.Listener, socketPath string) string {
	if socketPath != "" {
		return "unix:" + socketPath
	}
	return ln.Addr().String()
}

// Runtime 回傳寫入 runtime.json 的連線資訊。
func (s *Server) Runtime() protocol.Runtime { return s.runtime }

// Events 是已通過驗證的事件佇列。
func (s *Server) Events() <-chan protocol.Event { return s.events }

// Pings 在每次 doctor --ping 抵達時送出一個訊號；連續多次合併成一個，不會堆積。
func (s *Server) Pings() <-chan struct{} { return s.pings }

// Dropped 回傳因佇列滿而丟棄的事件數。
func (s *Server) Dropped() uint64 { return s.dropped.Load() }

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "只接受 POST", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sideeye"`)
		http.Error(w, "缺少或錯誤的 Bearer Token", http.StatusUnauthorized)
		return
	}
	body := http.MaxBytesReader(w, r.Body, protocol.MaxEventBytes)
	ev, err := protocol.ParseEvent(body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "事件過大", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "事件不合法", http.StatusBadRequest)
		return
	}
	select {
	case s.events <- ev:
	default:
		s.dropped.Add(1)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHealth 回答「你還活著嗎」。回應只含 pid 與啟動時間，不含 token。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "只接受 GET", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sideeye"`)
		http.Error(w, "缺少或錯誤的 Bearer Token", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"ok":true,"pid":%d,"started":%q}`+"\n", s.runtime.PID, s.runtime.Started.Format(time.RFC3339))
}

func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "只接受 POST", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sideeye"`)
		http.Error(w, "缺少或錯誤的 Bearer Token", http.StatusUnauthorized)
		return
	}
	select {
	case s.pings <- struct{}{}:
	default: // 已有一則待處理，合併
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTUIState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "只接受 GET", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sideeye"`)
		http.Error(w, "缺少或錯誤的 Bearer Token", http.StatusUnauthorized)
		return
	}
	if s.tuiStateHandler == nil {
		http.Error(w, "目前模式未啟用 TUI 狀態端點", http.StatusNotImplemented)
		return
	}
	s.tuiStateHandler(w, r)
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "只接受 POST", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sideeye"`)
		http.Error(w, "缺少或錯誤的 Bearer Token", http.StatusUnauthorized)
		return
	}
	if s.feedbackHandler == nil {
		http.Error(w, "目前模式未啟用回饋端點", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxFeedbackBytes)
	s.feedbackHandler(w, r)
}

func (s *Server) authorized(r *http.Request) bool {
	got, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.runtime.Token)) == 1
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || header[:len(prefix)] != prefix {
		return "", false
	}
	return header[len(prefix):], true
}

// Close 停止伺服器，並在仍持有所有權鎖時刪除自己的 runtime.json 與 socket。可重複呼叫。
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.http != nil {
			err = s.http.Close()
		}
		s.removeOwnedSocket()
		s.removeOwnRuntime()
		closeLocks(s.locks)
	})
	return err
}

// removeOwnedSocket 只在路徑仍是啟動時的同一個 socket 時才刪除。
// inode 可能被重用，所以型別也必須一致，避免刪掉換上的一般檔案。
func (s *Server) removeOwnedSocket() {
	if s.socketPath == "" || s.socketInfo == nil {
		return
	}
	cur, err := os.Lstat(s.socketPath)
	if err != nil || cur.Mode()&os.ModeSocket == 0 || !os.SameFile(s.socketInfo, cur) {
		return
	}
	os.Remove(s.socketPath)
}

func (s *Server) removeOwnRuntime() {
	if s.runtimePath == "" || s.runtimeInfo == nil {
		return
	}
	cur, err := os.Lstat(s.runtimePath)
	if err != nil || !os.SameFile(s.runtimeInfo, cur) {
		return
	}
	rt, err := protocol.LoadRuntime(s.runtimePath)
	if err != nil {
		return
	}
	if rt.Token == s.runtime.Token && rt.PID == s.runtime.PID {
		os.Remove(s.runtimePath)
	}
}
