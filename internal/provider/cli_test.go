package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 測試以自己的執行檔當作假 CLI（helper subprocess 模式）：SE_CLI_HELPER 有值時，TestMain 直接進入 helperMain，
// 不會碰任何真實 CLI 或外部 API，也不需要 shell，因此跨平台且可以用 -race。
const helperEnv = "SE_CLI_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		helperMain(mode)
		return
	}
	os.Exit(m.Run())
}

type helperReport struct {
	Args         []string `json:"args"`
	Stdin        string   `json:"stdin"`
	Cwd          string   `json:"cwd"`
	CwdEntries   []string `json:"cwd_entries"`
	SideEyeIgnor string   `json:"sideeye_ignore"`
	APIKeySet    bool     `json:"api_key_set"`
}

func helperMain(mode string) {
	switch mode {
	case "echo", "echo-file":
		stdin, _ := readAll(os.Stdin)
		cwd, _ := os.Getwd()
		entries, _ := os.ReadDir(cwd)
		rep := helperReport{Args: os.Args[1:], Stdin: stdin, Cwd: cwd,
			SideEyeIgnor: os.Getenv("SIDEEYE_IGNORE"), APIKeySet: os.Getenv(APIKeyEnv) != ""}
		for _, e := range entries {
			rep.CwdEntries = append(rep.CwdEntries, e.Name())
		}
		data, _ := json.Marshal(rep)
		if mode == "echo-file" { // codex：結果在 -o 檔案，stdout 不使用
			for i, a := range os.Args {
				if a == "-o" && i+1 < len(os.Args) {
					_ = os.WriteFile(os.Args[i+1], data, 0o600)
				}
			}
			fmt.Println("stdout-not-used")
			return
		}
		os.Stdout.Write(data)
	case "fence":
		fmt.Print("好的，結果如下：\n```json\n{\"status\":\"silent\",\"note\":\"a } b { c\"}\n```\n補充說明 {不是 JSON}\n")
	case "text":
		fmt.Print("\n  純文字回覆  \n\n")
	case "fail":
		fmt.Fprintln(os.Stderr, "token=TOP-SECRET-STDERR")
		fmt.Println("TOP-SECRET-STDOUT")
		os.Exit(3)
	case "big":
		fmt.Print(strings.Repeat("x", 4096))
	case "sleep":
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute) // 孫程序最多活一分鐘，即使整組回收失敗也不會永遠殘留
		defer cancel()
		child := exec.CommandContext(ctx, os.Args[0])
		child.Env = append(os.Environ(), helperEnv+"=sleepchild")
		child.Stdout = os.Stdout // 孫程序持有 stdout，沒有整組回收就會卡住 Wait
		_ = child.Start()
		_ = os.WriteFile(os.Getenv("SE_CLI_PIDFILE"), []byte(fmt.Sprintf("%d %d", os.Getpid(), child.Process.Pid)), 0o600)
		time.Sleep(time.Minute)
	case "sleepchild":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func readAll(f *os.File) (string, error) {
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String(), nil
		}
	}
}

func helperCLI(t *testing.T, name, mode, model string) *CLIProvider {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnv, mode)
	t.Setenv("GORACE", "atexit_sleep_ms=0") // race 版執行檔結束時預設多睡 1 秒
	p, err := NewCLI(CLIConfig{Name: name, Path: exe, Model: model, Timeout: 20 * time.Second, MaxOutputBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func complete(t *testing.T, p *CLIProvider, req Request) helperReport {
	t.Helper()
	resp, err := p.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	var rep helperReport
	if err := json.Unmarshal([]byte(resp.Text), &rep); err != nil {
		t.Fatalf("回應不是 helper 報告：%q", resp.Text)
	}
	return rep
}

func hasSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j, s := range seq {
			match = match && args[i+j] == s
		}
		if match {
			return true
		}
	}
	return false
}

func TestCLIForcesSideEyeIgnoreAndStripsKey(t *testing.T) {
	t.Setenv("SIDEEYE_IGNORE", "0")
	t.Setenv(APIKeyEnv, "sk-should-not-reach-cli")
	for _, name := range CLINames {
		mode := "echo"
		if name == CLICodex {
			mode = "echo-file"
		}
		rep := complete(t, helperCLI(t, name, mode, ""), Request{System: "SYS", User: "USER", JSON: true})
		if rep.SideEyeIgnor != "1" {
			t.Errorf("%s: SIDEEYE_IGNORE = %q，必須強制為 1", name, rep.SideEyeIgnor)
		}
		if rep.APIKeySet {
			t.Errorf("%s: LLM_API_KEY 不該傳給 CLI 子程序", name)
		}
	}
}

func TestCLIRunsInEmptyTempDirAndCleansUp(t *testing.T) {
	for _, name := range CLINames {
		mode := "echo"
		if name == CLICodex {
			mode = "echo-file"
		}
		rep := complete(t, helperCLI(t, name, mode, ""), Request{User: "USER", JSON: true})
		if !strings.HasPrefix(filepath.Base(rep.Cwd), "se-cli-") {
			t.Errorf("%s: cwd = %q，應為 se-cli-* 暫存目錄", name, rep.Cwd)
		}
		if len(rep.CwdEntries) != 0 {
			t.Errorf("%s: 暫存目錄一開始必須是空的：%v", name, rep.CwdEntries)
		}
		if _, err := os.Stat(rep.Cwd); !os.IsNotExist(err) {
			t.Errorf("%s: 呼叫後暫存目錄應已移除（err=%v）", name, err)
		}
	}
}

func TestCLIAssemblesFlagsPerCLIWithoutDefaultModel(t *testing.T) {
	req := Request{System: "SYS-PROMPT", User: "USER-PROMPT", Effort: EffortLow, JSON: true}

	omp := complete(t, helperCLI(t, CLIOmp, "echo", ""), req)
	for _, f := range []string{"-p", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-rules",
		"--no-context-files", "--no-lsp", "--no-title", "--system-prompt=SYS-PROMPT", "--thinking=low"} {
		if !hasSeq(omp.Args, f) {
			t.Errorf("omp 缺少 %s：%v", f, omp.Args)
		}
	}
	if !strings.HasPrefix(omp.Stdin, "USER-PROMPT") {
		t.Errorf("omp 的使用者訊息應走 stdin：%q", omp.Stdin)
	}

	claude := complete(t, helperCLI(t, CLIClaude, "echo", ""), req)
	for _, seq := range [][]string{{"-p"}, {"--no-session-persistence"}, {"--tools", ""}, {"--disable-slash-commands"},
		{"--strict-mcp-config"}, {"--setting-sources", ""}, {"--output-format", "text"},
		{"--system-prompt=SYS-PROMPT"}, {"--effort=low"}} {
		if !hasSeq(claude.Args, seq...) {
			t.Errorf("claude 缺少 %q：%v", seq, claude.Args)
		}
	}
	if hasSeq(claude.Args, "--bare") {
		t.Error("claude 不可用 --bare（會停用 OAuth 登入）")
	}

	codex := complete(t, helperCLI(t, CLICodex, "echo-file", ""), req)
	for _, seq := range [][]string{{"exec"}, {"--ephemeral"}, {"--ignore-user-config"}, {"--ignore-rules"}, {"-s", "read-only"},
		{"--skip-git-repo-check"}, {"-c", `model_reasoning_effort="low"`}, {"-"}} {
		if !hasSeq(codex.Args, seq...) {
			t.Errorf("codex 缺少 %q：%v", seq, codex.Args)
		}
	}
	// 呼叫後目錄已移除，無法 EvalSymlinks；macOS 的 /var 是 /private/var 的連結，去掉前綴再比。
	norm := func(p string) string { return strings.TrimPrefix(p, "/private") }
	if !hasSeq(codex.Args, "-C", norm(codex.Cwd)) && !hasSeq(codex.Args, "-C", codex.Cwd) {
		t.Errorf("codex 的 -C 應指向暫存目錄 %q：%v", codex.Cwd, codex.Args)
	}
	if !strings.Contains(codex.Stdin, "SYS-PROMPT") || !strings.Contains(codex.Stdin, "USER-PROMPT") {
		t.Errorf("codex 沒有 system 旗標，系統提示應併入 stdin：%q", codex.Stdin)
	}

	for name, rep := range map[string]helperReport{"omp": omp, "claude": claude, "codex": codex} {
		all := strings.Join(rep.Args, " ")
		if strings.Contains(all, DefaultModel) || strings.Contains(all, "--model") || hasSeq(rep.Args, "-m") {
			t.Errorf("%s: 未設 LLM_MODEL 時不可傳模型：%v", name, rep.Args)
		}
	}
}

func TestCLIPassesExplicitModelOnly(t *testing.T) {
	req := Request{User: "U", JSON: true}
	if rep := complete(t, helperCLI(t, CLIOmp, "echo", "my-model"), req); !hasSeq(rep.Args, "--model=my-model") {
		t.Errorf("omp: %v", rep.Args)
	}
	if rep := complete(t, helperCLI(t, CLIClaude, "echo", "my-model"), req); !hasSeq(rep.Args, "--model=my-model") {
		t.Errorf("claude: %v", rep.Args)
	}
	if rep := complete(t, helperCLI(t, CLICodex, "echo-file", "my-model"), req); !hasSeq(rep.Args, "-m", "my-model") {
		t.Errorf("codex: %v", rep.Args)
	}
}

func TestCLIMapsMaxEffortForCodex(t *testing.T) {
	rep := complete(t, helperCLI(t, CLICodex, "echo-file", ""), Request{User: "U", Effort: EffortMax, JSON: true})
	if !hasSeq(rep.Args, "-c", `model_reasoning_effort="xhigh"`) {
		t.Errorf("%v", rep.Args)
	}
}

func TestCLIExtractsJSONFromFenceAndProse(t *testing.T) {
	resp, err := helperCLI(t, CLIClaude, "fence", "").Complete(context.Background(), Request{User: "U", JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != `{"status":"silent","note":"a } b { c"}` {
		t.Fatalf("Text = %q", resp.Text)
	}
}

func TestCLIPlainTextIsTrimmedWhenNotJSON(t *testing.T) {
	resp, err := helperCLI(t, CLIOmp, "text", "").Complete(context.Background(), Request{User: "U"})
	if err != nil || resp.Text != "純文字回覆" {
		t.Fatalf("%q %v", resp.Text, err)
	}
	if _, err := helperCLI(t, CLIOmp, "text", "").Complete(context.Background(), Request{User: "U", JSON: true}); err == nil {
		t.Fatal("要求 JSON 但輸出沒有物件，應該失敗")
	}
}

func TestCLIFailureIsRedacted(t *testing.T) {
	_, err := helperCLI(t, CLIClaude, "fail", "").Complete(context.Background(), Request{User: "U", JSON: true})
	if err == nil {
		t.Fatal("非 0 結束碼應失敗")
	}
	msg := err.Error()
	if !errors.Is(err, ErrCLIExec) || msg != "cli_exec_error" {
		t.Errorf("錯誤應只是固定類別 cli_exec_error：%q", msg)
	}
	for _, leak := range []string{"TOP-SECRET-STDERR", "TOP-SECRET-STDOUT", "token="} {
		if strings.Contains(msg, leak) {
			t.Errorf("錯誤訊息洩漏 %q：%q", leak, msg)
		}
	}
}

func TestCLIRejectsOversizeOutput(t *testing.T) {
	_, err := helperCLI(t, CLIOmp, "big", "").Complete(context.Background(), Request{User: "U"})
	if !errors.Is(err, ErrCLIOutput) {
		t.Fatalf("err = %v", err)
	}
}

func TestCLIStartFailureIsRedacted(t *testing.T) {
	p, _ := NewCLI(CLIConfig{Name: CLIOmp, Path: filepath.Join(t.TempDir(), "missing-cli")})
	_, err := p.Complete(context.Background(), Request{User: "U"})
	if err == nil || strings.Contains(err.Error(), "missing-cli") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewCLIValidates(t *testing.T) {
	if _, err := NewCLI(CLIConfig{Name: "gemini", Path: "/x"}); err == nil {
		t.Error("未知 CLI 名稱應拒絕")
	}
	if _, err := NewCLI(CLIConfig{Name: CLIOmp}); err == nil {
		t.Error("空路徑應拒絕")
	}
	p, _ := NewCLI(CLIConfig{Name: CLIOmp, Path: "/x"})
	if _, err := p.Complete(context.Background(), Request{User: " "}); err == nil {
		t.Error("空 User 應拒絕")
	}
	if _, err := p.Complete(context.Background(), Request{User: "u", Effort: "turbo"}); err == nil {
		t.Error("未知檔位應拒絕")
	}
}

func TestExtractJSONObject(t *testing.T) {
	good := map[string]string{
		`{"a":1}`:                         `{"a":1}`,
		"```json\n{\"a\":{\"b\":2}}\n```": `{"a":{"b":2}}`,
		`前言 {壞的 然後 {"a":"}"} 後記`:          `{"a":"}"}`,
	}
	for in, want := range good {
		if got, err := extractJSONObject(in); err != nil || got != want {
			t.Errorf("%q → %q, %v（want %q）", in, got, err, want)
		}
	}
	for _, in := range []string{"", "沒有物件", `{"a":`, strings.Repeat("{", 100)} {
		if _, err := extractJSONObject(in); err == nil {
			t.Errorf("%q 應失敗", in)
		}
	}
}

// Fast 的呼叫（Stage 2）在 omp 與 claude 降一級：high 變 medium，max 變 high，low 不變。
// 不是 Fast 的呼叫（Critic，防幻覺的最後一層）維持原檔位。
func TestCLIEffortLoweredOnlyWhenFast(t *testing.T) {
	for _, c := range []struct {
		effort Effort
		fast   bool
		want   string
	}{{EffortLow, true, "low"}, {EffortHigh, true, "medium"}, {EffortMax, true, "high"},
		{EffortLow, false, "low"}, {EffortHigh, false, "high"}, {EffortMax, false, "max"}} {
		omp := complete(t, helperCLI(t, CLIOmp, "echo", ""), Request{User: "u", Effort: c.effort, Fast: c.fast})
		if !hasSeq(omp.Args, "--thinking="+c.want) {
			t.Errorf("omp %s fast=%v 應為 --thinking=%s：%v", c.effort, c.fast, c.want, omp.Args)
		}
		cl := complete(t, helperCLI(t, CLIClaude, "echo", ""), Request{User: "u", Effort: c.effort, Fast: c.fast})
		if !hasSeq(cl.Args, "--effort="+c.want) {
			t.Errorf("claude %s fast=%v 應為 --effort=%s：%v", c.effort, c.fast, c.want, cl.Args)
		}
	}
}

// 診斷輸出不得帶出使用者填的名稱：Name 可能是貼錯位置的金鑰。
func TestNewCLIRejectsNameWithoutEchoing(t *testing.T) {
	const sentinel = "sk-SENTINEL-CLI-NAME"
	_, err := NewCLI(CLIConfig{Name: sentinel, Path: "/opt/dev/bin/x"})
	if !errors.Is(err, ErrCLIInvalidName) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(SafeCause(err), sentinel) {
		t.Fatalf("錯誤回顯了名稱：%v", err)
	}
}

// 暫存目錄建立失敗時，os.MkdirTemp 的 PathError 會帶 TMPDIR；錯誤只能是固定類別。
func TestCLITempDirFailureNeverEchoesPath(t *testing.T) {
	const sentinel = "SENTINEL-TMPDIR-LEAK"
	bad := filepath.Join(t.TempDir(), sentinel, "missing")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, bad)
	}
	if _, probe := os.MkdirTemp("", "se-cli-*"); probe == nil || !strings.Contains(probe.Error(), sentinel) {
		t.Skipf("這個平台的 MkdirTemp 不使用 TMPDIR，無法重現 PathError：%v", probe)
	}
	p, err := NewCLI(CLIConfig{Name: CLIOmp, Path: "/opt/dev/bin/omp"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Complete(context.Background(), Request{User: "U"})
	if !errors.Is(err, ErrCLITempDir) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(SafeCause(err), sentinel) {
		t.Fatalf("錯誤回顯了暫存路徑：%v", err)
	}
}

// 白名單以外的錯誤（含路徑、使用者輸入、輸出）一律落到 provider_error；已知類別即使被包裝也只回固定字串。
func TestSafeCauseOnlyAllowlist(t *testing.T) {
	const sentinel = "SENTINEL-UNKNOWN"
	for _, err := range []error{
		errors.New(sentinel),
		fmt.Errorf("wrap %s: %w", sentinel, &os.PathError{Op: "open", Path: "/opt/dev/" + sentinel, Err: os.ErrNotExist}),
		nil,
	} {
		if got := SafeCause(err); got != "provider_error" {
			t.Errorf("SafeCause(%v) = %q", err, got)
		}
	}
	if got := SafeCause(fmt.Errorf("%s：%w", sentinel, ErrCLIExec)); got != "cli_exec_error" || strings.Contains(got, sentinel) {
		t.Errorf("包裝過的已知類別 = %q", got)
	}
}
