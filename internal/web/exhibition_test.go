package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestExhibitionHeaders(t *testing.T) {
	for _, raw := range []string{"", "https://app.gather.town,https://*.gather.town", "https://app.gather.town:443 https://*.gather.town:8443"} {
		env := map[string]string{"SIDEEYE_WEB_FRAME_ANCESTORS": raw}
		cfg, err := ConfigFromEnv(func(k string) string { return env[k] })
		if err != nil || cfg.OmpQueueWait != 8*time.Second {
			t.Fatalf("config %q: %v, wait %v", raw, err, cfg.OmpQueueWait)
		}
		srv, err := NewServer(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		want, summary := cspHeader, "none"
		if raw != "" {
			summary = strings.ReplaceAll(raw, " ", ",")
			want = strings.Replace(cspHeader, "frame-ancestors 'none'", "frame-ancestors 'self' "+strings.ReplaceAll(raw, ",", " "), 1)
			if w.Header().Values("X-Frame-Options") != nil {
				t.Fatal("unexpected X-Frame-Options")
			}
		} else if w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal("missing DENY")
		}
		if got := w.Header().Get("Content-Security-Policy"); got != want {
			t.Fatalf("CSP = %q", got)
		}
		if out, err := checkEnvWith(t, env); err != nil || !strings.Contains(out, "frame_ancestors="+summary+"\n") {
			t.Fatalf("summary %q: %v", summary, err)
		}
	}
}

func TestExhibitionInvalidSettings(t *testing.T) {
	for _, raw := range []string{"*", "http://example.com", "https://*", "https://*.town", "https://*.*.town", "https://bad..town", "https://-bad.town", "https://bad-.town", "https://bad_host", "https://user@host", "https://host/", "https://host?", "https://host#x", "https://host:65536", "https://host:0", "https://host:", "https://host;script-src *", "https://host\nhttps://other", "https://ho st", "https://host\x00", "https://999.999.999.999"} {
		env := map[string]string{"SIDEEYE_WEB_FRAME_ANCESTORS": "https://app.gather.town," + raw}
		if _, err := checkEnvWith(t, env); err == nil || strings.Contains(err.Error(), raw) {
			t.Errorf("unsafe validation for %q", raw)
		}
		if _, err := NewServer(Config{FrameAncestors: []string{raw}}); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, raw := range []string{"-1s", "31s", "x", "0s", "30s"} {
		cfg, err := ConfigFromEnv(func(k string) string {
			if k == "SIDEEYE_WEB_OMP_QUEUE_WAIT" {
				return raw
			}
			return ""
		})
		d, _ := time.ParseDuration(raw)
		if (err == nil) != (raw == "0s" || raw == "30s") || (err == nil && cfg.OmpQueueWait != d) {
			t.Errorf("wait %q: %v", raw, err)
		}
	}
}

func TestOmpQueue(t *testing.T) {
	for _, action := range []string{"release", "timeout", "cancel", "shutdown", "full", "disabled"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, stop := context.WithCancel(t.Context())
				defer stop()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rt := ompRuntime{ctx: server, sem: make(chan struct{}, 1), queue: make(chan struct{}, 1), queueWait: 8 * time.Second}
				release, ok := rt.tryAcquire(ctx)
				if !ok {
					t.Fatal("free slot refused")
				}
				if action == "disabled" {
					rt.queueWait = 0
				}
				start := time.Now()
				result := make(chan bool, 1)
				go func() {
					done, ok := rt.tryAcquire(ctx)
					if ok {
						done()
					}
					result <- ok
				}()
				synctest.Wait()
				if action != "disabled" && len(rt.queue) != 1 {
					t.Fatal("request did not queue")
				}
				var elapsed time.Duration
				switch action {
				case "release":
					release()
				case "cancel":
					cancel()
				case "shutdown":
					stop()
				case "timeout":
					elapsed = rt.queueWait
				case "full":
					if _, ok := rt.tryAcquire(ctx); ok {
						t.Fatal("full queue accepted request")
					}
					cancel()
				}
				if got := <-result; got != (action == "release") || time.Since(start) != elapsed {
					t.Fatalf("acquired=%v after %v", got, time.Since(start))
				}
				if action != "release" {
					release()
				}
				if len(rt.queue) != 0 || len(rt.sem) != 0 {
					t.Fatal("leaked slot")
				}
			})
		})
	}
}
