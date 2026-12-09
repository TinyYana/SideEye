package provider

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestIsOpenCodeBaseURL(t *testing.T) {
	cases := []struct {
		baseURL string
		want    bool
	}{
		{"https://opencode.ai/inference/go/openai/v1", true},
		{"HTTPS://OPENCODE.AI:443/v1", true},
		{"https://sub.opencode.ai:8443/v1", true},
		{"https://opencode.ai./v1", true},
		{"https://api.openai.com/v1", false},
		{"http://127.0.0.1:8080/v1", false},
		{"https://localhost/v1", false},
		{"https://notopencode.ai/v1", false},
		{"https://evil-opencode.ai/v1", false},
		{"https://opencode.ai.evil.com/v1", false},
		{"", false},
		{"ftp://opencode.ai/v1", false},
	}
	for _, c := range cases {
		if got := IsOpenCodeBaseURL(c.baseURL); got != c.want {
			t.Errorf("IsOpenCodeBaseURL(%q) = %v, want %v", c.baseURL, got, c.want)
		}
	}
}

// sessionHeaderRecorder 攔截 client 送出的請求，讓測試完全不連外網。
type sessionHeaderRecorder struct {
	mu      sync.Mutex
	headers []http.Header
}

func (r *sessionHeaderRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.headers = append(r.headers, req.Header.Clone())
	r.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"model":"m","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)),
		Request:    req,
	}, nil
}

func (r *sessionHeaderRecorder) snapshot() []http.Header {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]http.Header(nil), r.headers...)
}

func TestOpenAIAddsOpenCodeSessionHeader(t *testing.T) {
	const apiKey = "sk-test-key-not-the-session-id"
	for _, baseURL := range []string{
		"https://opencode.ai/inference/go/openai/v1",
		"HTTPS://SUB.OPENCODE.AI:8443/v1",
	} {
		t.Run(baseURL, func(t *testing.T) {
			rec := &sessionHeaderRecorder{}
			newClient := func() *Client {
				c, err := NewOpenAI(OpenAIConfig{
					BaseURL: baseURL, Model: "m", APIKey: apiKey,
					HTTPClient: &http.Client{Transport: rec},
				})
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			first, second := newClient(), newClient()
			for range 2 {
				if _, err := first.Complete(testContext(t), Request{User: "u"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := second.Complete(testContext(t), Request{User: "u"}); err != nil {
				t.Fatal(err)
			}

			headers := rec.snapshot()
			if len(headers) != 3 {
				t.Fatalf("captured %d requests, want 3", len(headers))
			}
			ids := make([]string, len(headers))
			for i, h := range headers {
				ids[i] = h.Get(OpenCodeSessionHeader)
				if ids[i] == "" {
					t.Fatalf("request %d has no %s header", i, OpenCodeSessionHeader)
				}
				if ids[i] == apiKey {
					t.Fatalf("request %d reused the API key as session id", i)
				}
			}
			if ids[0] != ids[1] {
				t.Errorf("same client changed session id: %q then %q", ids[0], ids[1])
			}
			if ids[0] == ids[2] {
				t.Errorf("different clients share session id %q", ids[0])
			}
		})
	}
}

func TestOpenAIOmitsOpenCodeSessionHeaderForOtherHosts(t *testing.T) {
	for _, baseURL := range []string{
		"https://api.openai.com/v1",
		"http://127.0.0.1:12345/v1",
	} {
		t.Run(baseURL, func(t *testing.T) {
			rec := &sessionHeaderRecorder{}
			client, err := NewOpenAI(OpenAIConfig{
				BaseURL: baseURL, Model: "m", APIKey: "k",
				HTTPClient: &http.Client{Transport: rec},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Complete(testContext(t), Request{User: "u"}); err != nil {
				t.Fatal(err)
			}
			headers := rec.snapshot()
			if len(headers) != 1 {
				t.Fatalf("captured %d requests, want 1", len(headers))
			}
			if values := headers[0].Values(OpenCodeSessionHeader); len(values) != 0 {
				t.Fatalf("%s sent to a non-opencode host: %q", OpenCodeSessionHeader, values)
			}
		})
	}
}
