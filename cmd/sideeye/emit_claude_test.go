package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/protocol"
)

// Claude Code 的 SessionStart、UserPromptSubmit 在 exit 0 時 stdout 會被注入對話，
// 所以任何 --source claude 事件 stdout 都必須是空的，也不可輸出 Codex 專用的 {"continue":true}。
func TestEmitClaudeNeverWritesStdout(t *testing.T) {
	isolate(t)
	for _, event := range []string{"session_start", "prompt_submit", "tool_step", "stop", "session_end", "bogus", ""} {
		for _, source := range []string{"claude", "CLAUDE", " Claude "} {
			var out bytes.Buffer
			code := run([]string{"emit", "--source", source, "--event", event}, strings.NewReader(`{"session_id":"s1"}`), &out, io.Discard)
			if code != 0 || out.Len() != 0 {
				t.Errorf("source=%q event=%q：exit=%d stdout=%q", source, event, code, out.String())
			}
		}
	}
}

func TestEmitClaudeForwardsNormalizedEvents(t *testing.T) {
	isolate(t)
	s := startServer(t)
	cases := []struct {
		args    []string
		payload string
		check   func(protocol.Event) bool
	}{
		{[]string{"--event", "prompt_submit"}, `{"session_id":"c1","cwd":"/repo","hook_event_name":"UserPromptSubmit","prompt":"fix it","transcript_path":"/t/c1.jsonl"}`,
			func(e protocol.Event) bool { return e.Type == protocol.EventPromptSubmit && e.Prompt == "fix it" }},
		{[]string{"--event", "tool_step"}, `{"session_id":"c1","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"tool_response":{"stdout":"x"}}`,
			func(e protocol.Event) bool {
				return e.Type == protocol.EventToolStep && e.Tool == "Bash" && e.Summary == `{"command":"ls"}`
			}},
		{[]string{"--event", "stop"}, `{"session_id":"c1","hook_event_name":"Stop"}`,
			func(e protocol.Event) bool { return e.Type == protocol.EventTurnStop }},
		{[]string{"--event", "session_end"}, `{"session_id":"c1","hook_event_name":"SessionEnd"}`,
			func(e protocol.Event) bool { return e.Type == protocol.EventSessionEnd }},
		// 沒帶 --event 時由 hook_event_name 決定。
		{nil, `{"session_id":"c1","hook_event_name":"SessionStart","cwd":"/repo"}`,
			func(e protocol.Event) bool { return e.Type == protocol.EventSessionStart }},
	}
	for i, c := range cases {
		args := append([]string{"emit", "--source", "Claude"}, c.args...)
		var out bytes.Buffer
		if code := run(args, strings.NewReader(c.payload), &out, io.Discard); code != 0 || out.Len() != 0 {
			t.Fatalf("case %d：exit=%d stdout=%q", i, code, out.String())
		}
		select {
		case ev := <-s.Events():
			if ev.Source != "claude" || ev.SessionID != "c1" || !c.check(ev) {
				t.Fatalf("case %d event = %+v", i, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("case %d 未轉發", i)
		}
	}
}

func TestEmitClaudeSubagentStopFilteredUnlessIncluded(t *testing.T) {
	isolate(t)
	s := startServer(t)
	payload := `{"session_id":"c1","hook_event_name":"SubagentStop"}`
	if code := run([]string{"emit", "--source", "claude", "--event", "stop"}, strings.NewReader(payload), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("SubagentStop 不應轉發：%+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
	t.Setenv("SIDEEYE_IGNORE", "0")
	if code := run([]string{"emit", "--source", "claude", "--event", "stop"}, strings.NewReader(payload), io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case ev := <-s.Events():
		if ev.Source != "claude" || ev.Type != protocol.EventTurnStop {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("SIDEEYE_IGNORE=0 應顯式納入")
	}
}
