package protocol

import (
	"encoding/json"
	"testing"
)

func TestParseSessionSource(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want SourceClass
		err  bool
	}{
		{"cli string", `"cli"`, SourceForeground, false},
		{"vscode string", `"vscode"`, SourceForeground, false},
		{"custom object", `{"custom":"atlas"}`, SourceForeground, false},
		{"custom empty object", `{"custom":{}}`, SourceForeground, false},
		{"subagent object", `{"subagent":{"other":"guardian"}}`, SourceBackground, false},
		{"internal object", `{"internal":{}}`, SourceBackground, false},
		{"unknown string", `"exec"`, SourceUnknown, false},
		{"unknown object", `{"other":1}`, SourceUnknown, false},
		{"string shape with known object variant name", `"subagent"`, SourceUnknown, false},
		{"empty", ``, SourceUnknown, true},
		{"null", `null`, SourceUnknown, true},
		{"two variants", `{"subagent":1,"internal":2}`, SourceUnknown, true},
		{"number", `3`, SourceUnknown, true},
	}
	for _, c := range cases {
		got, err := ParseSessionSource(json.RawMessage(c.raw))
		if (err != nil) != c.err {
			t.Errorf("%s: err = %v, want error %v", c.name, err, c.err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: class = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSkipSourcePriority(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	f := BackgroundFilter{IgnoreEnv: []string{"WORKER_MARK"}}
	cases := []struct {
		name   string
		env    map[string]string
		source SourceClass
		want   bool
	}{
		{"foreground included", nil, SourceForeground, false},
		{"background skipped", nil, SourceBackground, true},
		{"unknown included", nil, SourceUnknown, false},
		{"explicit ignore wins over foreground", map[string]string{"SIDEEYE_IGNORE": "1"}, SourceForeground, true},
		{"explicit include wins over background", map[string]string{"SIDEEYE_IGNORE": "0"}, SourceBackground, false},
		{"explicit include wins over ignore_env", map[string]string{"SIDEEYE_IGNORE": "0", "WORKER_MARK": "1"}, SourceForeground, false},
		{"ignore_env applies to interactive source", map[string]string{"WORKER_MARK": "1"}, SourceForeground, true},
		{"empty ignore_env value does not match", map[string]string{"WORKER_MARK": ""}, SourceForeground, false},
		{"unlisted Orca pane key does not filter", map[string]string{"ORCA_PANE_KEY": "pane"}, SourceForeground, false},
	}
	for _, c := range cases {
		if got := f.SkipSource(env(c.env), c.source); got != c.want {
			t.Errorf("%s: SkipSource = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSkipWithoutSourceDoesNotFilterOnUnknown(t *testing.T) {
	if DefaultBackgroundFilter().Skip(func(string) string { return "" }) {
		t.Fatal("empty environment should be included")
	}
}
