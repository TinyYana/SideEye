package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

func TestEmitCodexStopOnly(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"codex stop", []string{"emit", "--source", "codex", "--event", "stop"}, `{"continue":true}`},
		{"codex prompt", []string{"emit", "--source", "codex", "--event", "prompt_submit"}, ""},
		{"omp stop", []string{"emit", "--source", "omp", "--event", "stop"}, ""},
		{"no flags", []string{"emit"}, ""},
		{"bad flag still exits 0", []string{"emit", "--nope"}, ""},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		if code := run(c.args, strings.NewReader(""), &out, &errb); code != 0 {
			t.Errorf("%s: exit = %d, want 0", c.name, code)
		}
		if got := strings.TrimSpace(out.String()); got != c.want {
			t.Errorf("%s: stdout = %q, want %q", c.name, got, c.want)
		}
	}
}

// 宿主不一定關閉 stdin 寫端；emit 不得等 EOF。
func TestEmitDoesNotWaitForStdinEOF(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	go pw.Write([]byte(`{"hook_event_name":"Stop"}`)) // 寫完但不關閉

	done := make(chan int, 1)
	var out bytes.Buffer
	go func() { done <- run([]string{"emit", "--source", "codex", "--event", "stop"}, pr, &out, io.Discard) }()
	select {
	case code := <-done:
		if code != 0 || strings.TrimSpace(out.String()) != `{"continue":true}` {
			t.Fatalf("code=%d stdout=%q", code, out.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("emit blocked waiting for stdin EOF")
	}
}

func TestRunRouting(t *testing.T) {
	for args, want := range map[string]int{"version": 0, "bogus": 2, "setup": 1, "eval": 1, "": 1} {
		var a []string
		if args != "" {
			a = []string{args}
		}
		if code := run(a, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}); code != want {
			t.Errorf("run(%q) = %d, want %d", args, code, want)
		}
	}
}
