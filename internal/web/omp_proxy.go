package web

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// OmpUpstream 是 omp 背後真實模型服務的連線資訊。金鑰只存在 sideeye-web 行程內，
// 透過本機反向代理注入；任何格式化輸出都會遮蔽金鑰。
type OmpUpstream struct {
	BaseURL string
	Model   string
	apiKey  string
}

// NewOmpUpstream 建立上游設定。
func NewOmpUpstream(baseURL, model, apiKey string) *OmpUpstream {
	return &OmpUpstream{BaseURL: baseURL, Model: model, apiKey: apiKey}
}

func (u *OmpUpstream) String() string   { return "OmpUpstream{" + u.BaseURL + ", key=redacted}" }
func (u *OmpUpstream) GoString() string { return u.String() }
func (u *OmpUpstream) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"base_url": u.BaseURL, "api_key": "redacted"})
}

// ompProxy 是只綁 loopback 的 LLM 反向代理。omp 以 session 專屬隨機憑證呼叫它，
// 代理驗證後換成真實金鑰轉送到上游。因此 omp、它的擴充與它啟動的 go test 都拿不到真實金鑰，
// 也讀不到宿主行程的環境變數。只放行 POST /v1/chat/completions 與 GET /v1/models。
type ompProxy struct {
	ln       net.Listener
	srv      *http.Server
	upstream *url.URL
	apiKey   string
	model    string

	mu       sync.Mutex
	sessions map[string]*atomic.Int64 // 憑證 → 該 session 已轉送的聊天請求數
}

func newOmpProxy(up *OmpUpstream) (*ompProxy, error) {
	if up == nil || up.apiKey == "" || strings.TrimSpace(up.Model) == "" {
		return nil, errors.New("缺少上游模型設定")
	}
	target, err := url.Parse(strings.TrimRight(up.BaseURL, "/"))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return nil, errors.New("上游 base URL 不合法")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &ompProxy{ln: ln, upstream: target, apiKey: up.apiKey, model: up.Model, sessions: map[string]*atomic.Int64{}}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.Host = target.Host
			pr.Out.URL.Path = target.Path + "/chat/completions"
			pr.Out.URL.RawPath = ""
			pr.Out.Header = http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"text/event-stream, application/json"},
				"Authorization": {"Bearer " + p.apiKey},
				"User-Agent":    {"sideeye-web"},
			}
		},
		FlushInterval: -1, // SSE 即時轉送
		Transport: &http.Transport{
			Proxy:                 nil,
			ResponseHeaderTimeout: 45 * time.Second,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConns:          8,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		counter, ok := p.authorize(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		rewritten, err := rewriteChatModel(raw, p.model)
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(rewritten))
		r.ContentLength = int64(len(rewritten))
		r.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
		counter.Add(1)
		rp.ServeHTTP(w, r)
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := p.authorize(r); !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"id": p.model, "object": "model"}}})
	})
	p.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 1 << 16}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// baseURL 是寫進 omp models.yml 的本機位址。
func (p *ompProxy) baseURL() string { return fmt.Sprintf("http://%s/v1", p.ln.Addr().String()) }

// rewriteChatModel 把 outbound JSON 的 model 換成設定的 LLM_MODEL。
// omp 只認 models.yml 的固定 id，這裡是最後一道關口；其餘欄位以 RawMessage 原樣保留，
// 模型字串再經過 json.Marshal，換成含斜線（org/model）或其他字元的名稱都不會壞。
func rewriteChatModel(body []byte, model string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("請求 body 必須是 JSON 物件")
	}
	name, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	fields["model"] = name
	return json.Marshal(fields)
}

// register 為一個 session 發放憑證，回傳憑證與請求計數器（供預算對帳：請求數大於已回報 usage 數代表有未計量花費）。
func (p *ompProxy) register() (string, *atomic.Int64) {
	var b [24]byte
	_, _ = rand.Read(b[:])
	key := "se-" + base64.RawURLEncoding.EncodeToString(b[:])
	c := &atomic.Int64{}
	p.mu.Lock()
	p.sessions[key] = c
	p.mu.Unlock()
	return key, c
}

func (p *ompProxy) revoke(key string) {
	p.mu.Lock()
	delete(p.sessions, key)
	p.mu.Unlock()
}

func (p *ompProxy) authorize(r *http.Request) (*atomic.Int64, bool) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || h[:len(prefix)] != prefix {
		return nil, false
	}
	got := h[len(prefix):]
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, c := range p.sessions {
		if subtle.ConstantTimeCompare([]byte(key), []byte(got)) == 1 {
			return c, true
		}
	}
	return nil, false
}

func (p *ompProxy) Close() {
	_ = p.srv.Close()
	_ = p.ln.Close()
}
