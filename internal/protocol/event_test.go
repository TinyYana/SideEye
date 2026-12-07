package protocol

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func validEvent() Event {
	return Event{Source: "codex", SessionID: "s1", Type: EventTurnStop, CWD: "/repo", TS: time.Unix(1, 0)}
}

func TestEventValidate(t *testing.T) {
	if err := validEvent().Validate(); err != nil {
		t.Fatalf("valid event rejected: %v", err)
	}
	cases := map[string]func(*Event){
		"bad source":   func(e *Event) { e.Source = "Codex CLI" },
		"no session":   func(e *Event) { e.SessionID = "" },
		"bad type":     func(e *Event) { e.Type = "boom" },
		"no ts":        func(e *Event) { e.TS = time.Time{} },
		"prompt empty": func(e *Event) { e.Type = EventPromptSubmit },
		"tool empty":   func(e *Event) { e.Type = EventToolStep },
	}
	for name, mutate := range cases {
		e := validEvent()
		mutate(&e)
		if e.Validate() == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseEventRejectsUnknownFields(t *testing.T) {
	ok := `{"source":"omp","session_id":"s","type":"turn_stop","cwd":"/","ts":"2026-12-07T10:00:00Z"}`
	if _, err := ParseEvent(strings.NewReader(ok)); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(ok, `"cwd"`, `"extra":1,"cwd"`, 1)
	if _, err := ParseEvent(strings.NewReader(bad)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func validRuntime() Runtime {
	return Runtime{Version: 1, Addr: "127.0.0.1:49152", Token: strings.Repeat("a", 32), PID: 42, Started: time.Unix(1, 0)}
}

func TestRuntimeValidate(t *testing.T) {
	if err := validRuntime().Validate(); err != nil {
		t.Fatal(err)
	}
	rt := validRuntime()
	rt.Addr = "unix:/tmp/sideeye.sock"
	if err := rt.Validate(); err != nil {
		t.Errorf("unix addr: %v", err)
	}
	for name, addr := range map[string]string{"public": "0.0.0.0:80", "host": "example.com:80", "noport": "127.0.0.1"} {
		rt := validRuntime()
		rt.Addr = addr
		if rt.Validate() == nil {
			t.Errorf("%s addr accepted", name)
		}
	}
	rt = validRuntime()
	rt.Token = "short"
	if rt.Validate() == nil {
		t.Error("short token accepted")
	}
}

func TestLoadRuntimePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.json")
	body := `{"version":1,"addr":"127.0.0.1:1","token":"` + strings.Repeat("b", 32) + `","pid":1,"started":"2026-12-07T10:00:00Z"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntime(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntime(path); err == nil {
		t.Fatal("0644 runtime.json accepted")
	}
}

func TestBackgroundFilter(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	f := DefaultBackgroundFilter()
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"plain foreground", nil, false},
		{"orca interactive tty keeps ORCA_PANE_KEY", map[string]string{"ORCA_PANE_KEY": "p", "ORCA_TERMINAL_HANDLE": "h"}, false},
		{"explicit ignore", map[string]string{"SIDEEYE_IGNORE": "1"}, true},
		{"explicit ignore beats include list", map[string]string{"SIDEEYE_IGNORE": "1", "X": ""}, true},
		{"explicit include", map[string]string{"SIDEEYE_IGNORE": "0"}, false},
	}
	for _, c := range cases {
		if got := f.Skip(env(c.env)); got != c.want {
			t.Errorf("%s: Skip = %v, want %v", c.name, got, c.want)
		}
	}

	custom := BackgroundFilter{IgnoreEnv: []string{"MY_WORKER_MARK"}}
	if !custom.Skip(env(map[string]string{"MY_WORKER_MARK": "1"})) {
		t.Error("configured worker marker should skip")
	}
	if custom.Skip(env(map[string]string{"SIDEEYE_IGNORE": "0", "MY_WORKER_MARK": "1"})) {
		t.Error("SIDEEYE_IGNORE=0 must win over the configured list")
	}
}

func TestParseEventRejectsExtraJSON(t *testing.T) {
	ok := `{"source":"omp","session_id":"s","type":"turn_stop","cwd":"/","ts":"2026-12-07T10:00:00Z"}`
	for name, in := range map[string]string{"second object": ok + ok, "trailing junk": ok + " garbage"} {
		if _, err := ParseEvent(strings.NewReader(in)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	big := ok[:len(ok)-1] + `,"prompt":"` + strings.Repeat("x", MaxEventBytes) + `"}`
	if _, err := ParseEvent(strings.NewReader(big)); err == nil {
		t.Error("oversized event accepted")
	}
}

func TestRuntimeRejectsBadPort(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:http", "127.0.0.1:-1", "127.0.0.1:+49152", "127.0.0.1: 80"} {
		rt := validRuntime()
		rt.Addr = addr
		if rt.Validate() == nil {
			t.Errorf("%q accepted", addr)
		}
	}
}

func TestLoadRuntimeRejectsTrailingAndOversize(t *testing.T) {
	body := `{"version":1,"addr":"127.0.0.1:1","token":"` + strings.Repeat("b", 32) + `","pid":1,"started":"2026-12-07T10:00:00Z"}`
	for name, content := range map[string]string{
		"trailing": body + `{}`,
		"oversize": body + strings.Repeat(" ", MaxRuntimeBytes),
	} {
		path := filepath.Join(t.TempDir(), "runtime.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadRuntime(path); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
