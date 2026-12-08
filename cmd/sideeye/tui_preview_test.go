package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestTUIPreviewCommandOutputsANSI(t *testing.T) {
	cases := [][]string{
		{"tui-preview"},
		{"tui-preview", "--pose", "idle_open"},
		{"tui-preview", "--pose", "side_eye"},
		{"tui-preview", "--mood", "alert"},
		{"tui-preview", "--all"},
	}
	for _, args := range cases {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 0 {
			t.Fatalf("%v exit = %d stderr=%q", args, code, errb.String())
		}
		s := out.String()
		if !strings.Contains(s, "\x1b[38;2;") || (!strings.Contains(s, "▀") && !strings.Contains(s, "▄")) {
			t.Fatalf("%v output missing 24-bit ANSI half-blocks", args)
		}
	}

	var out, errb bytes.Buffer
	if code := run([]string{"tui-preview", "--pose", "nonexistent"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("bad pose exit = %d, want 2", code)
	}
	if code := run([]string{"tui-preview", "--mood", "nonexistent"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("bad mood exit = %d, want 2", code)
	}
}
