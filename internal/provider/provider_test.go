package provider

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestLoadAPIKey(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{}
	getenv := func(name string) string { return env[name] }

	if _, err := LoadAPIKey(getenv, dir); !errors.Is(err, ErrNoKey) {
		t.Fatalf("missing key: %v", err)
	}
	env[APIKeyEnv] = "  env-key  "
	got, err := LoadAPIKey(getenv, dir)
	if err != nil || got != "env-key" {
		t.Fatalf("env key = %q, %v", got, err)
	}
	delete(env, APIKeyEnv)
	if err := os.WriteFile(filepath.Join(dir, "api_key"), []byte("file-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = LoadAPIKey(getenv, dir)
	if err != nil || got != "file-key" {
		t.Fatalf("file key = %q, %v", got, err)
	}
	env[APIKeyEnv] = "env-wins"
	got, _ = LoadAPIKey(getenv, dir)
	if got != "env-wins" {
		t.Fatalf("precedence = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "api_key"), []byte("  "), 0o600); err != nil {
		t.Fatal(err)
	}
	delete(env, APIKeyEnv)
	if _, err := LoadAPIKey(getenv, dir); !errors.Is(err, ErrNoKey) {
		t.Fatalf("blank file: %v", err)
	}
}

func TestOpenAIEffortMapping(t *testing.T) {
	cases := []struct {
		name   string
		effort Effort
		values EffortValues
		want   any
	}{
		{"low string", EffortLow, DefaultEffortValues(), "low"},
		{"high string", EffortHigh, DefaultEffortValues(), "high"},
		{"max string", EffortMax, DefaultEffortValues(), "max"},
		{"low numeric", EffortLow, NumericEffortValues(10, 80, 100), float64(10)},
		{"high numeric", EffortHigh, NumericEffortValues(10, 80, 100), float64(80)},
		{"max numeric", EffortMax, NumericEffortValues(10, 80, 100), float64(100)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requests := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
					t.Errorf("authorization = %q", got)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode body: %v", err)
					http.Error(w, "bad", http.StatusBadRequest)
					return
				}
				requests <- body
				_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":"{}"},"finish_reason":"stop"}]}`))
			}))
			t.Cleanup(server.Close)

			client, err := NewOpenAI(OpenAIConfig{
				BaseURL: server.URL, Model: "m", APIKey: "test-key",
				EffortValues: c.values,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Complete(testContext(t), Request{
				System: "s", User: "u", Effort: c.effort, JSON: true, MaxTokens: 32,
			}); err != nil {
				t.Fatal(err)
			}
			body := <-requests
			if got := body["reasoning_effort"]; got != c.want {
				t.Fatalf("reasoning_effort = %#v, want %#v", got, c.want)
			}
			if body["model"] != "m" {
				t.Fatalf("model = %#v", body["model"])
			}
			format, _ := body["response_format"].(map[string]any)
			if format["type"] != "json_object" {
				t.Fatalf("response_format = %#v", body["response_format"])
			}
			if body["stream"] != false {
				t.Fatalf("stream = %#v", body["stream"])
			}
		})
	}
}

func TestOpenAIUnknownEffortSendsNothing(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(testContext(t), Request{User: "u", Effort: "extreme"}); err == nil {
		t.Fatal("unknown effort accepted")
	}
	if hits.Load() != 0 {
		t.Fatalf("sent %d requests for unknown effort", hits.Load())
	}
}

func TestOpenAIErrorsDoNotLeakKey(t *testing.T) {
	const key = "super-secret-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key ` + key + `"}`))
	}))
	t.Cleanup(server.Close)
	client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("error leaked key: %v", err)
	}
}

func TestOpenAIRejectsMissingConfig(t *testing.T) {
	for name, cfg := range map[string]OpenAIConfig{
		"no base":  {Model: "m", APIKey: "k"},
		"no model": {BaseURL: "http://127.0.0.1:1", APIKey: "k"},
		"no key":   {BaseURL: "http://127.0.0.1:1", Model: "m"},
	} {
		if _, err := NewOpenAI(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSafeEndpointRedactsCredentials(t *testing.T) {
	got := safeEndpoint("https://user:secret@example.com/v1/chat/completions?token=secret-token#frag")
	for _, bad := range []string{"user", "secret", "secret-token", "#frag"} {
		if strings.Contains(got, bad) {
			t.Fatalf("safeEndpoint leaked %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "example.com/v1/chat/completions?redacted") {
		t.Fatalf("safeEndpoint = %q", got)
	}
}

func TestOpenAICallErrorRedactsEndpoint(t *testing.T) {
	client, err := NewOpenAI(OpenAIConfig{
		BaseURL: "https://user:secret@example.com/v1/chat/completions?token=secret-token",
		Model:   "m", APIKey: "k",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("dial " + r.URL.String() + ": boom")
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if err == nil {
		t.Fatal("transport error swallowed")
	}
	for _, bad := range []string{"user:secret", "secret-token"} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("call error leaked %q: %v", bad, err)
		}
	}
	if !strings.Contains(err.Error(), "模型呼叫失敗") {
		t.Fatalf("call error = %v", err)
	}
}

func TestSafeEndpointRedactsPathSecrets(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		keep     []string
		mustHide []string
	}{
		{
			"key path segment",
			"https://api.example.com/v1/keys/hunter2-value/usage",
			[]string{"api.example.com", "/v1/keys/redacted/usage"},
			[]string{"hunter2-value"},
		},
		{
			"opaque token segment",
			"https://api.example.com/v1/sk-proj-9f8e7d6c5b4a/chat",
			[]string{"api.example.com", "/v1/redacted/chat"},
			[]string{"sk-proj-9f8e7d6c5b4a"},
		},
		{
			"long hex segment",
			"https://api.example.com/v1/83c2a55f9b1f2ff83c2a55f9b1f2ff9/chat",
			[]string{"api.example.com", "/v1/redacted/chat"},
			[]string{"83c2a55f9b1f2ff83c2a55f9b1f2ff9"},
		},
		{
			"bearer path",
			"https://api.example.com/v1/bearer/hunter2-value/usage",
			[]string{"api.example.com", "/v1/bearer/redacted/usage"},
			[]string{"hunter2-value"},
		},
		{
			"access token path",
			"https://api.example.com/v1/access_token/hunter2-value/usage",
			[]string{"api.example.com", "/v1/access_token/redacted/usage"},
			[]string{"hunter2-value"},
		},
		{
			"telegram bot path",
			"https://api.telegram.org/bot123456:AAHfoo_bar-baz12345/sendMessage",
			[]string{"api.telegram.org", "/redacted/sendMessage"},
			[]string{"123456:AAHfoo_bar-baz12345"},
		},
	}
	for _, c := range cases {
		got := safeEndpoint(c.raw)
		for _, want := range c.keep {
			if !strings.Contains(got, want) {
				t.Errorf("%s: safeEndpoint = %q, missing %q", c.name, got, want)
			}
		}
		for _, bad := range c.mustHide {
			if strings.Contains(got, bad) {
				t.Errorf("%s: safeEndpoint leaked %q: %q", c.name, bad, got)
			}
		}
	}
}

func TestSafeEndpointKeepsNormalPath(t *testing.T) {
	got := safeEndpoint("https://api.example.com/v1/chat/completions")
	if got != "https://api.example.com/v1/chat/completions" {
		t.Fatalf("normal path changed: %q", got)
	}
}

func TestRedactEndpointTextRedactsPathSecrets(t *testing.T) {
	const secret = "9f8e7d6c5b4a1a2b"
	got := redactEndpointText("dial https://api.example.com/v1/keys/" + secret + "/usage: boom")
	if strings.Contains(got, secret) {
		t.Fatalf("redactEndpointText leaked %q: %q", secret, got)
	}
	if !strings.Contains(got, "api.example.com/v1/keys/redacted/usage") {
		t.Fatalf("redactEndpointText = %q", got)
	}
	if !strings.Contains(got, "boom") {
		t.Fatalf("redactEndpointText dropped the cause: %q", got)
	}
}

func TestRedactEndpointTextKeepsQueryPunctuation(t *testing.T) {
	const secret = "secret-token-value"
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			"quoted URL with colon",
			`Get "https://api.example.com/v1/chat/completions?token=` + secret + `": dial tcp`,
			`"https://api.example.com/v1/chat/completions?redacted": dial tcp`,
		},
		{
			"single quoted URL",
			`GET 'https://api.example.com/v1/chat/completions?access_token=` + secret + `': timeout`,
			`'https://api.example.com/v1/chat/completions?redacted': timeout`,
		},
		{
			"bare URL trailing colon",
			`dial https://api.example.com/v1/chat/completions?token=` + secret + `: boom`,
			`https://api.example.com/v1/chat/completions?redacted: boom`,
		},
	}
	for _, c := range cases {
		got := redactEndpointText(c.raw)
		if strings.Contains(got, secret) {
			t.Errorf("%s: leaked query secret: %q", c.name, got)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestOpenAICallErrorRedactsPathSecrets(t *testing.T) {
	const secret = "9f8e7d6c5b4a1a2b"
	client, err := NewOpenAI(OpenAIConfig{
		BaseURL: "https://api.example.com/v1/keys/" + secret,
		Model:   "m", APIKey: "k",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("dial " + r.URL.String() + ": boom")
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if err == nil {
		t.Fatal("transport error swallowed")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked path secret: %v", err)
	}
	if err.Error() != "模型呼叫失敗（http_transport_error）" {
		t.Fatalf("錯誤應只有固定類別：%v", err)
	}
}

func TestOpenAIDecodesUsageTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165}}`))
	}))
	t.Cleanup(server.Close)

	client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Complete(testContext(t), Request{User: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.PromptTokens != 120 || resp.Usage.CompletionTokens != 45 || resp.Usage.TotalTokens != 165 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestOpenAIPreservesUsageOnEmptyContentAndNon200(t *testing.T) {
	t.Run("empty_content_200", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":80,"completion_tokens":20,"total_tokens":100}}`))
		}))
		t.Cleanup(server.Close)

		client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Complete(testContext(t), Request{User: "hi"})
		if err == nil {
			t.Fatal("expected error on empty content")
		}
		if resp.Usage.PromptTokens != 80 || resp.Usage.CompletionTokens != 20 || resp.Usage.TotalTokens != 100 {
			t.Fatalf("expected usage preserved on empty content, got %+v", resp.Usage)
		}
	})

	t.Run("http_503_with_usage", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"overloaded"},"usage":{"prompt_tokens":50,"completion_tokens":10,"total_tokens":60}}`))
		}))
		t.Cleanup(server.Close)

		client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Complete(testContext(t), Request{User: "hi"})
		if err == nil {
			t.Fatal("expected error on 503")
		}
		if resp.Usage.PromptTokens != 50 || resp.Usage.CompletionTokens != 10 || resp.Usage.TotalTokens != 60 {
			t.Fatalf("expected usage preserved on 503, got %+v", resp.Usage)
		}
	})
}

// HTTP 200 但內容不是合法 JSON：錯誤只能是固定類別，不能把回覆裡的任何字元帶出去。
func TestOpenAIInvalidResponseErrorNeverEchoesPayload(t *testing.T) {
	const payload = "sk-LEAKCHECK-PAYLOAD"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + payload + `}}]`))
	}))
	t.Cleanup(server.Close)
	client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if !errors.Is(err, ErrInvalidResponse) || strings.Contains(err.Error(), "LEAKCHECK") || err.Error() != "http_invalid_response" {
		t.Fatalf("錯誤應是固定類別：%v", err)
	}
}

// 無效的 base URL 與畸形的 HTTP 狀態行：錯誤只能是固定類別，哨兵字串與原始狀態行都不能出現。
func TestOpenAITransportErrorsNeverEchoURLOrStatusLine(t *testing.T) {
	const sentinel = "SENTINEL-8f3a"
	for name, baseURL := range map[string]string{
		"缺 scheme":   sentinel + "-host/v1",
		"scheme 不支援": "ftp://" + sentinel + "/v1",
		"控制字元":       "http://" + sentinel + "\x7f.example/v1",
		"空 host":     "http:///" + sentinel,
	} {
		client, err := NewOpenAI(OpenAIConfig{BaseURL: baseURL, Model: "m", APIKey: "k"})
		if err != nil {
			t.Fatalf("%s：NewOpenAI：%v", name, err)
		}
		_, err = client.Complete(testContext(t), Request{User: "u"})
		if err == nil || strings.Contains(err.Error(), sentinel) {
			t.Fatalf("%s：錯誤不該含哨兵：%v", name, err)
		}
		if !errors.Is(err, ErrInvalidURL) && !errors.Is(err, ErrTransport) {
			t.Fatalf("%s：應是固定類別：%v", name, err)
		}
	}

	// 假 TCP server 回畸形狀態行。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("HTTP/9.9 " + sentinel + "-BADSTATUS\r\n\r\n"))
			}()
		}
	}()
	client, err := NewOpenAI(OpenAIConfig{BaseURL: "http://" + ln.Addr().String(), Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if !errors.Is(err, ErrTransport) || strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), "HTTP/9.9") {
		t.Fatalf("畸形狀態行應只報 http_transport_error：%v", err)
	}
}

// 讀本文階段的錯誤：畸形 trailer 不能把原字串帶出去；本文卡住逾時要回 http_timeout。
func TestOpenAIBodyReadErrorsAreFixedCategories(t *testing.T) {
	const sentinel = "SENTINEL-trailer-9c1e"
	serve := func(t *testing.T, reply func(c net.Conn)) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
					_, _ = c.Read(make([]byte, 8192))
					reply(c)
				}()
			}
		}()
		return "http://" + ln.Addr().String()
	}

	bad := serve(t, func(c net.Conn) {
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X\r\n\r\n0\r\n" + sentinel + "\r\n\r\n"))
	})
	client, err := NewOpenAI(OpenAIConfig{BaseURL: bad, Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if !errors.Is(err, ErrTransport) || strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), "malformed") {
		t.Fatalf("畸形 trailer 應只報 http_transport_error：%v", err)
	}

	stuck := serve(t, func(c net.Conn) {
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n{"))
		time.Sleep(1500 * time.Millisecond) // 本文只送一個字元就卡住
	})
	client, err = NewOpenAI(OpenAIConfig{BaseURL: stuck, Model: "m", APIKey: "k", HTTPClient: &http.Client{Timeout: 300 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u"})
	if !errors.Is(err, ErrTimeout) || strings.Contains(err.Error(), "Client.Timeout") {
		t.Fatalf("本文讀取逾時應報 http_timeout：%v", err)
	}
}

// 請求準備階段的錯誤（無效檔位、無法編碼的自訂檔位值）：只報固定類別，不回顯呼叫端或設定給的值。
func TestOpenAIRequestPrepErrorsNeverEchoValues(t *testing.T) {
	const sentinel = "SENTINEL-effort-4d2b"
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	t.Cleanup(server.Close)

	client, err := NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(testContext(t), Request{User: "u", Effort: Effort(sentinel)})
	if !errors.Is(err, ErrInvalidEffort) || err.Error() != "http_invalid_effort" {
		t.Fatalf("無效檔位應只報 http_invalid_effort：%v", err)
	}

	// 檔位合法但自訂映射值不可 JSON 編碼：chan、NaN 都會讓 json.Marshal 失敗，錯誤文字帶型別或數值細節。
	for name, bad := range map[string]any{"chan": make(chan int), "NaN": math.NaN(), "func": func() {}} {
		client, err := NewOpenAI(OpenAIConfig{
			BaseURL: server.URL, Model: "m", APIKey: "k",
			EffortValues: EffortValues{EffortLow: bad, Effort(sentinel): sentinel},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Complete(testContext(t), Request{User: "u", Effort: EffortLow})
		if !errors.Is(err, ErrEncode) || err.Error() != "http_encode_error" || strings.Contains(err.Error(), "json") {
			t.Fatalf("%s：應只報 http_encode_error：%v", name, err)
		}
	}
	// 檔位合法但映射沒有該值。
	client, _ = NewOpenAI(OpenAIConfig{BaseURL: server.URL, Model: "m", APIKey: "k", EffortValues: EffortValues{Effort(sentinel): sentinel}})
	if _, err = client.Complete(testContext(t), Request{User: "u", Effort: EffortHigh}); !errors.Is(err, ErrInvalidEffort) || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("缺映射值：%v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("請求準備失敗不該送出請求：%d", hits.Load())
	}
}
