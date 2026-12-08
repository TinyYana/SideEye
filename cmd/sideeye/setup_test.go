package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 所有 setup 測試都只用 t.TempDir() 與合成資料，絕不碰真實的 ~/.claude。
func setupArgs(dir string, extra ...string) []string {
	return append([]string{"setup",
		"--codex-home", filepath.Join(dir, "codex"),
		"--omp-home", filepath.Join(dir, "omp"),
		"--claude-home", filepath.Join(dir, "claude"),
	}, extra...)
}

func TestSetupClaudeHomeFlagInstallsAndRemoves(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "claude", "settings.json")
	original := `{"theme":"dark","hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-me"}]}]}}`
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run(setupArgs(dir), strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("setup exit = %d stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "Claude Code hooks：已更新（"+settings+"）") {
		t.Fatalf("輸出缺少 Claude Code 狀態：%q", out.String())
	}
	data, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"session_start", "prompt_submit", "tool_step", "stop", "session_end"} {
		if !bytes.Contains(data, []byte("--source claude --event "+event+" 2>/dev/null || true")) {
			t.Errorf("settings.json 缺少 %s", event)
		}
	}
	out.Reset()
	if code := run(setupArgs(dir), strings.NewReader(""), &out, &errb); code != 0 || !strings.Contains(out.String(), "Claude Code hooks：已是最新") {
		t.Fatalf("第二次 setup 應冪等：exit=%d out=%q", code, out.String())
	}
	if code := run(setupArgs(dir, "--remove"), strings.NewReader(""), io.Discard, io.Discard); code != 0 {
		t.Fatalf("remove exit = %d", code)
	}
	after, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(after, &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(original), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("remove 後應回到原本設定：%s", after)
	}
}

func TestSetupInvalidClaudeSettingsFailsWithoutOverwriting(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"hooks": {`), 0o600); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	if code := run(setupArgs(dir), strings.NewReader(""), io.Discard, &errb); code != 1 {
		t.Fatalf("壞 JSON 應 exit 1，實際 %d", code)
	}
	if !strings.Contains(errb.String(), "未做任何修改") {
		t.Fatalf("錯誤訊息：%q", errb.String())
	}
	if data, _ := os.ReadFile(settings); string(data) != `{"hooks": {` {
		t.Fatalf("壞檔被覆蓋：%q", data)
	}
}
