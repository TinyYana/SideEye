package web

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/TinyYana/SideEye/internal/provider"
)

// proxyUpstreamRecorder 攔截代理送往上游的請求，讓測試完全不連外網。
type proxyUpstreamRecorder struct {
	mu      sync.Mutex
	headers []http.Header
}

func (r *proxyUpstreamRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.headers = append(r.headers, req.Header.Clone())
	r.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Request:    req,
	}, nil
}

func (r *proxyUpstreamRecorder) snapshot() []http.Header {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]http.Header(nil), r.headers...)
}

func postChatThroughProxy(t *testing.T, p *ompProxy, key, inboundSession string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, p.baseURL()+"/chat/completions", strings.NewReader(`{"model":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if inboundSession != "" {
		req.Header.Set(provider.OpenCodeSessionHeader, inboundSession)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status = %d", resp.StatusCode)
	}
}

func TestOmpProxyAddsOpenCodeSessionHeader(t *testing.T) {
	const (
		apiKey     = "real-upstream-key-opencode"
		attackerID = "attacker-chosen-session"
	)
	rec := &proxyUpstreamRecorder{}
	p, err := newOmpProxyWithTransport(NewOmpUpstream("https://opencode.ai/inference/go/openai/v1", "m", apiKey), rec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	keyA, _ := p.register()
	keyB, _ := p.register()

	postChatThroughProxy(t, p, keyA, attackerID)
	postChatThroughProxy(t, p, keyA, "")
	postChatThroughProxy(t, p, keyB, attackerID)

	headers := rec.snapshot()
	if len(headers) != 3 {
		t.Fatalf("upstream received %d requests, want 3", len(headers))
	}
	ids := make([]string, len(headers))
	for i, h := range headers {
		ids[i] = h.Get(provider.OpenCodeSessionHeader)
		if ids[i] == "" {
			t.Fatalf("request %d has no %s header", i, provider.OpenCodeSessionHeader)
		}
		if ids[i] == attackerID {
			t.Fatalf("request %d forwarded the inbound session id", i)
		}
	}
	if ids[0] != ids[1] {
		t.Errorf("same session changed upstream id: %q then %q", ids[0], ids[1])
	}
	if ids[0] == ids[2] {
		t.Errorf("different sessions share upstream id %q", ids[0])
	}
	for _, key := range []string{keyA, keyB, apiKey} {
		if ids[0] == key {
			t.Fatalf("upstream id reused a proxy key or API key: %q", key)
		}
	}
}

func TestOmpProxyOmitsOpenCodeSessionHeaderForOtherHosts(t *testing.T) {
	for _, baseURL := range []string{
		"https://api.openai.com/v1",
		"http://127.0.0.1:12345/v1",
	} {
		t.Run(baseURL, func(t *testing.T) {
			const apiKey = "real-upstream-key-other"
			rec := &proxyUpstreamRecorder{}
			p, err := newOmpProxyWithTransport(NewOmpUpstream(baseURL, "m", apiKey), rec)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			key, _ := p.register()

			postChatThroughProxy(t, p, key, "forged-session-id")

			headers := rec.snapshot()
			if len(headers) != 1 {
				t.Fatalf("upstream received %d requests, want 1", len(headers))
			}
			if values := headers[0].Values(provider.OpenCodeSessionHeader); len(values) != 0 {
				t.Fatalf("%s sent to %s: %q", provider.OpenCodeSessionHeader, baseURL, values)
			}
		})
	}
}
