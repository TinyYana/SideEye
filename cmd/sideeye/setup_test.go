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
	tail := " 2>/dev/null || true"
	if os.PathSeparator == '\\' {
		tail = " 2>$null"
	}
	for _, event := range []string{"session_start", "prompt_submit", "tool_step", "stop", "session_end"} {
		if !bytes.Contains(data, []byte("--source claude --event "+event+tail)) {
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

// setup 寫絕對路徑、升級舊的裸命令 hook 時提醒重新信任，結尾提醒信任與 doctor（三步清單由安裝腳本與 README 負責，不重複印）。
func TestSetupWritesAbsolutePathUpgradesBareAndGuidesNextSteps(t *testing.T) {
	dir := t.TempDir()
	hooks := filepath.Join(dir, "codex", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(hooks), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":": sideeye-hook-form=1; sideeye emit --source codex --event stop","timeout":10}]}]}}`
	if err := os.WriteFile(hooks, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run(setupArgs(dir), strings.NewReader(""), &out, io.Discard); code != 0 {
		t.Fatalf("setup exit = %d", code)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(hooks)
	if strings.Count(string(data), "--event stop") != 1 || strings.Contains(string(data), "; sideeye emit") {
		t.Errorf("舊的裸命令要原地升級，不留兩筆：%s", data)
	}
	got := out.String()
	for _, want := range []string{"hook 命令指向：", "進 Codex 輸入 /hooks 重新信任", "sideeye doctor"} {
		if !strings.Contains(got, want) {
			t.Errorf("輸出缺少 %q：\n%s", want, got)
		}
	}
	if !strings.Contains(got, filepath.Base(exe)) || strings.Contains(got, "·") {
		t.Errorf("輸出應含執行檔位置且不含中點：\n%s", got)
	}
	out.Reset()
	run(setupArgs(dir), strings.NewReader(""), &out, io.Discard)
	if strings.Contains(out.String(), "重新信任") || !strings.Contains(out.String(), "確認 SideEye 的 hook 已信任") {
		t.Errorf("第二次沒有變更，不該要求重新信任：\n%s", out.String())
	}
}
