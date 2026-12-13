package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/server"
	"github.com/TinyYana/SideEye/internal/setup"
)

// doctorEnv 準備隔離的家目錄、runtime 與假的可執行檔；所有 hooks 都寫在暫存目錄。
type doctorEnv struct {
	dir, exe           string
	codex, claude, omp string
	flags              []string
}

func newDoctorEnv(t *testing.T) *doctorEnv {
	t.Helper()
	isolatedHome(t)
	dir := t.TempDir()
	e := &doctorEnv{dir: dir, exe: filepath.Join(dir, "My Tools", "sideeye"),
		codex: filepath.Join(dir, "codex"), claude: filepath.Join(dir, "claude"), omp: filepath.Join(dir, "omp")}
	if err := os.MkdirAll(filepath.Dir(e.exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIDEEYE_RUNTIME", filepath.Join(dir, "runtime.json"))
	fakeCLIs(t, "omp")
	e.flags = []string{"--codex-home", e.codex, "--claude-home", e.claude, "--omp-home", e.omp}
	return e
}

func (e *doctorEnv) install(t *testing.T, exe string) {
	t.Helper()
	opts := setup.Options{Executable: exe, GOOS: "darwin"}
	if _, err := setup.SideEyeCodexHooks(e.codex, false, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.SideEyeClaudeHooks(e.claude, false, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.SideEyeOMPExtension(e.omp, false); err != nil {
		t.Fatal(err)
	}
}

func (e *doctorEnv) startServer(t *testing.T) *server.Server {
	t.Helper()
	s, err := server.Start(server.Options{RuntimePath: os.Getenv("SIDEEYE_RUNTIME")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func (e *doctorEnv) run(extra ...string) (int, string) {
	var out, errb bytes.Buffer
	code := run(append([]string{"doctor"}, append(e.flags, extra...)...), strings.NewReader(""), &out, &errb)
	return code, out.String()
}

func gotPing(s *server.Server) bool {
	select {
	case <-s.Pings():
		return true
	case <-time.After(300 * time.Millisecond):
		return false
	}
}

func TestDoctorHealthyEndToEnd(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	s := e.startServer(t)
	t.Setenv(provider.APIKeyEnv, "sk-TOPSECRET-should-never-print")
	code, out := e.run()
	if code != 0 {
		t.Fatalf("全部正常應回 0：%d\n%s", code, out)
	}
	for _, want := range []string{"正在執行，PID", "Codex：SessionStart、UserPromptSubmit、PostToolUse、Stop 都已掛上", "Claude Code：SessionStart、UserPromptSubmit、PostToolUse、Stop、SessionEnd 都已掛上", "OMP：擴充已安裝", "OpenAI-compatible API", "已請桌寵側目", "全部正常"} {
		if !strings.Contains(out, want) {
			t.Errorf("輸出缺少 %q\n%s", want, out)
		}
	}
	if !gotPing(s) {
		t.Error("預設在常駐存活時要送出確認通知")
	}
	for _, leak := range []string{"sk-TOPSECRET", s.Runtime().Token, "·"} {
		if strings.Contains(out, leak) {
			t.Errorf("輸出不該含 %q", leak)
		}
	}
}

func TestDoctorPingCanBeSkipped(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	s := e.startServer(t)
	t.Setenv(provider.APIKeyEnv, "k")
	code, out := e.run("--ping=false")
	if code != 0 || strings.Contains(out, "已請桌寵") || gotPing(s) {
		t.Fatalf("--ping=false 不該送通知：code=%d\n%s", code, out)
	}
	code, _ = e.run("--ping")
	if code != 0 || !gotPing(s) {
		t.Fatal("顯式 --ping 要送通知")
	}
}

func TestDoctorResidentNotRunning(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	t.Setenv(provider.APIKeyEnv, "k")
	code, out := e.run()
	if code != 1 || !strings.Contains(out, "在終端機執行 sideeye 就會啟動") || !strings.Contains(out, "略過") {
		t.Fatalf("常駐沒開要清楚指引且不崩潰：code=%d\n%s", code, out)
	}
	_, out = e.run("--ping")
	if !strings.Contains(out, "沒辦法請它說話") || !strings.Contains(out, "sideeye doctor --ping") {
		t.Errorf("顯式 --ping 要說明並給啟動指令：\n%s", out)
	}
}

func TestDoctorStaleRuntimeFile(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	t.Setenv(provider.APIKeyEnv, "k")
	s := e.startServer(t)
	rtPath := os.Getenv("SIDEEYE_RUNTIME")
	data, err := os.ReadFile(rtPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close() // 伺服器關了，runtime.json 被清掉；寫回去模擬異常結束的殘留
	if err := os.WriteFile(rtPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := e.run()
	if code != 1 || !strings.Contains(out, "連不上 PID") || !strings.Contains(out, "重新執行 sideeye") {
		t.Fatalf("殘留的 runtime.json 要說連不上：code=%d\n%s", code, out)
	}
}

func TestDoctorFlagsBareAndMissingHookExecutable(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.startServer(t)

	// 舊版裸命令，PATH 上找不到。
	e.install(t, "")
	code, out := e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "裸命令 sideeye，而且 PATH 上找不到") || !strings.Contains(out, "sideeye setup") {
		t.Fatalf("裸命令找不到要提示重跑 setup：code=%d\n%s", code, out)
	}

	// 裸命令但 PATH 找得到：仍要提醒改成絕對路徑。
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(name string) (string, error) {
		if name == "sideeye" {
			return "/usr/local/bin/sideeye", nil
		}
		return "/fake/bin/" + name, nil
	}
	if _, out := e.run("--ping=false"); !strings.Contains(out, "桌面 App 啟動的 agent 常常 PATH 不同") {
		t.Errorf("裸命令即使 PATH 找得到也要提醒：\n%s", out)
	}

	// 絕對路徑但檔案被刪了。
	lookPath = old
	fakeCLIs(t, "omp")
	e.install(t, e.exe) // 原地升級，不會留兩筆
	if err := os.Remove(e.exe); err != nil {
		t.Fatal(err)
	}
	code, out = e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "executable_missing") || strings.Contains(out, e.exe) {
		t.Fatalf("檔案被刪要指出：code=%d\n%s", code, out)
	}
	if strings.Count(out, "Codex 的 hook 指向的執行檔找不到") != 1 {
		t.Errorf("升級後 Codex 的 hook 只能指向一個位置：\n%s", out)
	}
}

func TestDoctorNotExecutableAndPartialHooks(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	if err := os.Chmod(e.exe, 0o644); err != nil {
		t.Fatal(err)
	}
	e.install(t, e.exe)
	if _, out := e.run("--ping=false"); strings.Contains(out, "沒有執行權限") != (runtime.GOOS != "windows") {
		t.Errorf("沒有執行權限要指出：\n%s", out)
	}

	// 只留 Stop：其他三個事件要逐一點名。
	path := filepath.Join(e.codex, "hooks.json")
	entry := func(event string) string {
		return `{"hooks":[{"type":"command","command":": sideeye-hook-form=1; '` + filepath.ToSlash(e.exe) + `' emit --source codex --event ` + event + `","timeout":10}]}`
	}
	one := `{"hooks":{"Stop":[` + entry("stop") + `]}}`
	if err := os.WriteFile(path, []byte(one), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := e.run("--ping=false"); !strings.Contains(out, "Codex 少了 SessionStart、UserPromptSubmit、PostToolUse 的 hook") {
		t.Errorf("缺的事件要逐一點名：\n%s", out)
	}
}

// 總數夠但事件不對（缺 Stop、PostToolUse 重複）不能被誤判為正常。
func TestDoctorChecksEveryRequiredEventNotTotals(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.install(t, e.exe)
	entry := func(event string) string {
		return `{"hooks":[{"type":"command","command":": sideeye-hook-form=1; '` + filepath.ToSlash(e.exe) + `' emit --source codex --event ` + event + `","timeout":10}]}`
	}
	crooked := `{"hooks":{"SessionStart":[` + entry("session_start") + `],"UserPromptSubmit":[` + entry("prompt_submit") +
		`],"PostToolUse":[` + entry("tool_step") + `,` + entry("tool_step") + `]}}`
	if err := os.WriteFile(filepath.Join(e.codex, "hooks.json"), []byte(crooked), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "Codex 少了 Stop 的 hook") || strings.Contains(out, "Codex：SessionStart、UserPromptSubmit、PostToolUse、Stop 都已掛上") {
		t.Fatalf("缺 Stop 要點名：code=%d\n%s", code, out)
	}

	// Claude 缺 SessionEnd 也要點名。
	claude := filepath.Join(e.claude, "settings.json")
	data, err := os.ReadFile(claude)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	delete(top["hooks"].(map[string]any), "SessionEnd")
	trimmed, _ := json.Marshal(top)
	if err := os.WriteFile(claude, trimmed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := e.run("--ping=false"); !strings.Contains(out, "Claude Code 少了 SessionEnd 的 hook") {
		t.Errorf("Claude 缺 SessionEnd 要點名：\n%s", out)
	}
}

func TestDoctorNothingMounted(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	code, out := e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "三家都沒掛") {
		t.Fatalf("全沒掛要指引 setup：code=%d\n%s", code, out)
	}
}

func TestDoctorBackendResolution(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	e.startServer(t)
	// 沒有金鑰、沒有 CLI：指引修法。
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	code, out := e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "LLM_API_KEY") || !strings.Contains(out, "登入本機 omp、claude 或 codex") {
		t.Fatalf("沒有後端要給修復指引：code=%d\n%s", code, out)
	}
	// 免金鑰沿用本機 CLI。
	fakeCLIs(t, "claude")
	if _, out := e.run("--ping=false"); !strings.Contains(out, "本機 claude CLI") {
		t.Errorf("應回報沿用本機 claude：\n%s", out)
	}
	// ~/.sideeye/env 的金鑰來源，但不印值。
	home := os.Getenv("SIDEEYE_HOME")
	writeEnvFile(t, home, provider.APIKeyEnv+"=sk-FILESECRET\n", 0o600)
	_, out = e.run("--ping=false")
	if !strings.Contains(out, "~/.sideeye/env") || strings.Contains(out, "sk-FILESECRET") {
		t.Errorf("應回報金鑰來自 ~/.sideeye/env 且不印值：\n%s", out)
	}
}

func TestDoctorLLMProbe(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	e.startServer(t)
	t.Setenv(provider.APIKeyEnv, "k")
	prev := selectProbe
	t.Cleanup(func() { selectProbe = prev })
	selectProbe = func(provider.Provider) provider.Provider {
		return failingLLM{provider.ErrCLITimeout}
	}
	code, out := e.run("--ping=false", "--llm")
	if code != 1 || !strings.Contains(out, "實際呼叫失敗") || !strings.Contains(out, "cli_timeout") {
		t.Fatalf("探測失敗要指出原因：code=%d\n%s", code, out)
	}
	selectProbe = func(provider.Provider) provider.Provider { return okLLM{} }
	code, out = e.run("--ping=false", "--llm")
	if code != 0 || !strings.Contains(out, "實際呼叫成功") {
		t.Fatalf("探測成功：code=%d\n%s", code, out)
	}
}

type okLLM struct{}

func (okLLM) Complete(context.Context, provider.Request) (provider.Response, error) {
	return provider.Response{Text: `{"ok":true}`}, nil
}

// 舊版常駐不認得 /v1/health（404）：說明是舊版，不要誤報成沒在跑。
func TestDoctorOldResidentWithoutHealthEndpoint(t *testing.T) {
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	t.Setenv(provider.APIKeyEnv, "k")
	old := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(old.Close)
	rt := protocol.Runtime{Version: 1, Addr: strings.TrimPrefix(old.URL, "http://"), Token: strings.Repeat("t", 40), PID: os.Getpid(), Started: time.Now().UTC()}
	if err := protocol.SaveRuntime(os.Getenv("SIDEEYE_RUNTIME"), rt); err != nil {
		t.Fatal(err)
	}
	code, out := e.run()
	if code != 1 || !strings.Contains(out, "還在跑，但是舊版") || !strings.Contains(out, "舊版桌寵不會回應確認") {
		t.Fatalf("舊版常駐要說明：code=%d\n%s", code, out)
	}
}

// 診斷輸出只能有欄位名稱與類別，不能回顯使用者填的值（可能是貼錯位置的金鑰）。
func TestBackendDiagnosticsNeverEchoConfigValues(t *testing.T) {
	const secret = "sk-LEAKCHECK-0123456789"
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	t.Setenv(provider.ProviderEnv, secret)
	t.Setenv(provider.ModelEnv, secret+"-model")

	code, out := e.run("--ping=false")
	if code == 0 || strings.Contains(out, secret) || !strings.Contains(out, "LLM_PROVIDER") {
		t.Fatalf("doctor 應回報欄位名稱且不含值，code=%d：\n%s", code, out)
	}
	var errb bytes.Buffer
	if line := setupBackendLine(&errb); strings.Contains(line+errb.String(), secret) {
		t.Fatalf("setup 後端行洩漏設定值：%s", line)
	}
}

func TestCauseTextHidesModelOutput(t *testing.T) {
	leak := errors.New(`status "sk-LEAKCHECK" 需為 silent 或 signal`)
	for _, dropped := range []string{"parse", "critic"} {
		if got := causeText(dropped, leak); strings.Contains(got, "LEAKCHECK") {
			t.Fatalf("%s 的原因不應回顯模型輸出：%s", dropped, got)
		}
	}
	if got := causeText("provider", fmt.Errorf("包了一層：%w", provider.ErrCLITimeout)); got != "cli_timeout" {
		t.Fatalf("已知的 provider 類別應保留：%s", got)
	}
}

// doctor --llm 遇到服務回了不合法內容：只報固定類別，不印回覆內容。
func TestDoctorLLMProbeInvalidHTTPResponseNeverEchoesPayload(t *testing.T) {
	const payload = "sk-LEAKCHECK-PAYLOAD"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{" + payload))
	}))
	t.Cleanup(srv.Close)
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	e.startServer(t)
	t.Setenv(provider.APIKeyEnv, "k")
	t.Setenv(provider.BaseURLEnv, srv.URL)
	code, out := e.run("--ping=false", "--llm")
	if code != 1 || !strings.Contains(out, "http_invalid_response") || strings.Contains(out, "LEAKCHECK") {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

// 引號沒有閉合的損壞命令、事件名寫錯（Stop 條目送 tool_step）、來源寫錯，doctor 都要標示異常，不能判為正常。
func TestDoctorFlagsBrokenQuotingAndWrongEventNames(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.install(t, e.exe)
	e.startServer(t)
	path := filepath.Join(e.codex, "hooks.json")
	good := func(event string) string {
		return `{"hooks":[{"type":"command","command":": sideeye-hook-form=1; '` + filepath.ToSlash(e.exe) + `' emit --source codex --event ` + event + `","timeout":10}]}`
	}
	write := func(stop, prompt string) {
		doc := `{"hooks":{"SessionStart":[` + good("session_start") + `],"UserPromptSubmit":[` + prompt + `],"PostToolUse":[` + good("tool_step") + `],"Stop":[` + stop + `]}}`
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 全部正確：作為對照，必須正常。
	write(good("stop"), good("prompt_submit"))
	if code, out := e.run("--ping=false"); code != 0 {
		t.Fatalf("全部正確卻被標異常：\n%s", out)
	}

	// Stop 條目實際送 tool_step。
	write(good("tool_step"), good("prompt_submit"))
	code, out := e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "Codex 的 Stop hook 的來源或事件與預期不符（hook_args_mismatch），應該是 emit --source codex --event stop") || strings.Contains(out, "--event tool_step") || !strings.Contains(out, "少了 Stop 的 hook") {
		t.Fatalf("Stop 送錯事件名要標異常：code=%d\n%s", code, out)
	}

	// 引號沒有閉合。
	broken := `{"hooks":[{"type":"command","command":": sideeye-hook-form=1; '` + filepath.ToSlash(e.exe) + ` emit --source codex --event prompt_submit","timeout":10}]}`
	write(good("stop"), broken)
	code, out = e.run("--ping=false")
	if code != 1 || !strings.Contains(out, "Codex 的 UserPromptSubmit hook 命令無法解析") || !strings.Contains(out, "少了 UserPromptSubmit 的 hook") {
		t.Fatalf("引號未閉合要標異常：code=%d\n%s", code, out)
	}

	// 來源寫成 claude。
	wrongSrc := strings.ReplaceAll(good("prompt_submit"), "--source codex", "--source claude")
	write(good("stop"), wrongSrc)
	if code, out = e.run("--ping=false"); code != 1 || !strings.Contains(out, "UserPromptSubmit hook 的來源或事件與預期不符（hook_args_mismatch）") {
		t.Fatalf("來源寫錯要標異常：code=%d\n%s", code, out)
	}
}

// 無效的 LLM_BASE_URL 與回畸形狀態行的服務：doctor --llm 只報固定類別。
func TestDoctorLLMProbeNeverEchoesBaseURLOrStatusLine(t *testing.T) {
	const sentinel = "SENTINEL-8f3a"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, _ = c.Read(make([]byte, 4096))
				_, _ = c.Write([]byte("HTTP/9.9 " + sentinel + "-BADSTATUS\r\n\r\n"))
			}()
		}
	}()
	for name, want := range map[string]struct{ base, code string }{
		"無效網址":  {sentinel + "-host/v1", "http_invalid_url"},
		"畸形狀態行": {"http://" + ln.Addr().String(), "http_transport_error"},
	} {
		e := newDoctorEnv(t)
		e.install(t, e.exe)
		e.startServer(t)
		t.Setenv(provider.APIKeyEnv, "k")
		t.Setenv(provider.BaseURLEnv, want.base)
		code, out := e.run("--ping=false", "--llm")
		if code != 1 || !strings.Contains(out, want.code) || strings.Contains(out, sentinel) || strings.Contains(out, "HTTP/9.9") || strings.Contains(out, ln.Addr().String()) {
			t.Fatalf("%s：code=%d\n%s", name, code, out)
		}
	}
}

// 尾端引號沒有閉合的 Stop、旗標被放到 -- 之後或夾了多餘參數的 Stop，都不能被判為健康。
func TestDoctorFlagsTrailingQuoteAndFlagsAfterDoubleDash(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.install(t, e.exe)
	e.startServer(t)
	path := filepath.Join(e.codex, "hooks.json")
	entry := func(event, command string) string {
		return `"` + event + `":[{"hooks":[{"type":"command","command":` + strconv.Quote(command) + `,"timeout":10}]}]`
	}
	exe := "'" + e.exe + "'"
	prefix := ": sideeye-hook-form=1; " + exe + " emit "
	write := func(stop string) {
		doc := `{"hooks":{` + entry("SessionStart", prefix+"--source codex --event session_start") + `,` +
			entry("UserPromptSubmit", prefix+"--source codex --event prompt_submit") + `,` +
			entry("PostToolUse", prefix+"--source codex --event tool_step") + `,` + entry("Stop", stop) + `}}`
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(prefix + "--source codex --event stop")
	if code, out := e.run("--ping=false"); code != 0 {
		t.Fatalf("對照組應正常：\n%s", out)
	}
	for name, stop := range map[string]string{
		"尾端單引號未閉合":    prefix + "--source codex --event stop 'oops",
		"尾端雙引號未閉合":    prefix + `--source codex --event stop "oops`,
		"旗標在 -- 之後":   prefix + "-- --source codex --event stop",
		"事件旗標在 -- 之後": prefix + "--source codex -- --event stop",
		"多餘尾段":        prefix + "--source codex --event stop --extra x",
		"旗標順序錯":       prefix + "--event stop --source codex",
	} {
		write(stop)
		code, out := e.run("--ping=false")
		if code != 1 || !strings.Contains(out, "Codex 的 Stop hook 命令") || !strings.Contains(out, "少了 Stop 的 hook") {
			t.Errorf("%s 應被標異常：code=%d\n%s", name, code, out)
		}
	}
}

// emit 之後夾未引用的換行、分號、管線或 &&：shell 會把後面當成另一條命令，doctor 不能判為健康。
func TestDoctorFlagsUnquotedShellSeparatorsAfterEmit(t *testing.T) {
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.install(t, e.exe)
	e.startServer(t)
	path := filepath.Join(e.codex, "hooks.json")
	entry := func(event, command string) string {
		return `"` + event + `":[{"hooks":[{"type":"command","command":` + strconv.Quote(command) + `,"timeout":10}]}]`
	}
	prefix := ": sideeye-hook-form=1; '" + e.exe + "' emit "
	write := func(stop string) {
		doc := `{"hooks":{` + entry("SessionStart", prefix+"--source codex --event session_start") + `,` +
			entry("UserPromptSubmit", prefix+"--source codex --event prompt_submit") + `,` +
			entry("PostToolUse", prefix+"--source codex --event tool_step") + `,` + entry("Stop", stop) + `}}`
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(prefix + "--source codex --event stop")
	if code, out := e.run("--ping=false"); code != 0 {
		t.Fatalf("對照組應正常：\n%s", out)
	}
	for name, stop := range map[string]string{
		"emit 後未引用換行": prefix + "\n--source codex --event stop",
		"事件後換行接命令":    prefix + "--source codex --event stop\ntouch /tmp/x",
		"分號":          prefix + "--source codex --event stop; touch /tmp/x",
		"管線":          prefix + "--source codex --event stop | cat",
		"&&":          prefix + "--source codex --event stop && touch /tmp/x",
		"背景 &":        prefix + "--source codex --event stop &",
	} {
		write(stop)
		code, out := e.run("--ping=false")
		if code != 1 || !strings.Contains(out, "Codex 的 Stop hook 命令") || !strings.Contains(out, "少了 Stop 的 hook") {
			t.Errorf("%s 應被標異常：code=%d\n%s", name, code, out)
		}
	}
}

// causeText 只認白名單：任意未知錯誤（可能含路徑、設定值或輸出）一律落到固定類別。
func TestCauseTextUnknownErrorFallsToFixedCategory(t *testing.T) {
	const sentinel = "SENTINEL-UNKNOWN-ERR"
	unknown := fmt.Errorf("開檔失敗 %s：%w", sentinel, &os.PathError{Op: "open", Path: "/opt/dev/" + sentinel, Err: os.ErrPermission})
	for _, dropped := range []string{"provider", "", "other"} {
		if got := causeText(dropped, unknown); got != "provider_error" || strings.Contains(got, sentinel) {
			t.Fatalf("dropped=%q：%q", dropped, got)
		}
	}
	if got := causeText("provider", provider.ErrCLITempDir); got != "cli_tempdir_error" {
		t.Fatalf("已知類別應保留：%q", got)
	}
}

// doctor --llm 走真實的 CLI provider，TMPDIR 指到含 sentinel 的不存在目錄：輸出不得出現 sentinel。
func TestDoctorLLMProbeTempDirFailureNeverEchoesPath(t *testing.T) {
	const sentinel = "SENTINEL-DOCTOR-TMPDIR"
	e := newDoctorEnv(t)
	e.install(t, e.exe)
	e.startServer(t)
	t.Setenv(provider.APIKeyEnv, "k")
	cli, err := provider.NewCLI(provider.CLIConfig{Name: provider.CLIOmp, Path: "/opt/dev/bin/omp"})
	if err != nil {
		t.Fatal(err)
	}
	prev := selectProbe
	t.Cleanup(func() { selectProbe = prev })
	selectProbe = func(provider.Provider) provider.Provider { return cli }
	bad := filepath.Join(t.TempDir(), sentinel, "missing")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, bad)
	}
	if _, probe := os.MkdirTemp("", "x-*"); probe == nil || !strings.Contains(probe.Error(), sentinel) {
		t.Skipf("這個平台的 MkdirTemp 不使用 TMPDIR：%v", probe)
	}
	code, out := e.run("--ping=false", "--llm")
	if strings.Contains(out, sentinel) || !strings.Contains(out, "cli_tempdir_error") || code != 1 {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

// doctorAll 跑 doctor 並回傳 exit code 與 stdout 加 stderr 的全部輸出。
func doctorAll(args ...string) (int, string) {
	var out, errb bytes.Buffer
	code := run(append([]string{"doctor"}, args...), strings.NewReader(""), &out, &errb)
	return code, out.String() + errb.String()
}

// 不覆寫 SIDEEYE_RUNTIME，SIDEEYE_HOME 與各 agent 的設定目錄都指向含哨兵的一般檔案：
// runtime.json、三家 hooks 與 env 檔的讀取失敗都只能是固定診斷碼，輸出不得有哨兵或原始 PathError。
func TestDoctorFilesInsteadOfDirsNeverEchoPaths(t *testing.T) {
	const sentinel = "SENTINEL-DOCTOR-FILE"
	isolatedHome(t)
	t.Setenv("SIDEEYE_RUNTIME", "")
	root := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(root, sentinel+"-"+name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv("SIDEEYE_HOME", mk("home"))
	if _, err := os.ReadFile(filepath.Join(mk("probe"), "runtime.json")); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Skipf("這個平台不會對「檔案當目錄」回非 NotExist 錯誤：%v", err)
	}
	code, out := doctorAll("--codex-home", mk("codex"), "--claude-home", mk("claude"), "--omp-home", mk("omp"), "--ping=false", "--llm")
	if code != 1 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	for _, want := range []string{"runtime_read_error", "hook_read_error"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少固定診斷碼 %s：\n%s", want, out)
		}
	}
	for _, leak := range []string{sentinel, root, "not a directory", "ENOTDIR", "lstat", "open ", "stat "} {
		if strings.Contains(out, leak) {
			t.Errorf("輸出帶出 %q：\n%s", leak, out)
		}
	}
}

// runtime.json 與 hooks 設定檔內容不合法（檔案內容含哨兵）：只報 runtime_invalid、hook_invalid，不回顯內容。
func TestDoctorInvalidFilesNeverEchoContents(t *testing.T) {
	const sentinel = "SENTINEL-DOCTOR-CONTENT"
	e := newDoctorEnv(t)
	garbage := []byte("{\"" + sentinel + "\": nope")
	if err := os.WriteFile(os.Getenv("SIDEEYE_RUNTIME"), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(e.codex, "hooks.json"), filepath.Join(e.claude, "settings.json")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, garbage, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out := doctorAll(append(e.flags, "--ping=false")...)
	if code != 1 || !strings.Contains(out, "runtime_invalid") || !strings.Contains(out, "hook_invalid") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	if strings.Contains(out, sentinel) || strings.Contains(out, e.dir) {
		t.Fatalf("輸出帶出檔案內容或路徑：\n%s", out)
	}
}

// 旗標解析錯誤不回顯使用者填的值（可能是貼錯位置的設定值）。
func TestDoctorFlagErrorNeverEchoesValue(t *testing.T) {
	const sentinel = "SENTINEL-DOCTOR-FLAG"
	code, out := doctorAll("--ping=" + sentinel)
	if code != 2 || strings.Contains(out, sentinel) || !strings.Contains(out, "doctor_flag_error") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	code, out = doctorAll("--" + sentinel)
	if code != 2 || strings.Contains(out, sentinel) {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

// hook 實際送的 source、event 是設定檔內容：與預期不符只報固定診斷，不把檔案裡的字串寫進輸出。
func TestDoctorHookArgsMismatchNeverEchoesFileValues(t *testing.T) {
	const srcSentinel, evSentinel = "SENTINEL-SRC", "SENTINEL-EVENT"
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	e.install(t, e.exe)
	path := filepath.Join(e.codex, "hooks.json")
	bad := func(src, ev string) string {
		return `{"hooks":[{"type":"command","command":": sideeye-hook-form=1; '` + filepath.ToSlash(e.exe) + `' emit --source ` + src + ` --event ` + ev + `","timeout":10}]}`
	}
	doc := `{"hooks":{"SessionStart":[` + bad(srcSentinel, "session_start") + `],"UserPromptSubmit":[` + bad("codex", evSentinel) + `]}}`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := doctorAll(append(e.flags, "--ping=false")...)
	if code != 1 || !strings.Contains(out, "hook_args_mismatch") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	if strings.Contains(out, srcSentinel) || strings.Contains(out, evSentinel) {
		t.Fatalf("輸出帶出設定檔裡的 source 或 event：\n%s", out)
	}
}

// hook 指向不存在、不是一般檔案、沒有執行權限的路徑：只報固定診斷，不顯示路徑；正常存在的執行檔仍顯示。
func TestDoctorHookExecutableDiagnosticsNeverEchoPath(t *testing.T) {
	const sentinel = "SENTINEL-EXE"
	e := newDoctorEnv(t)
	t.Setenv(provider.APIKeyEnv, "k")
	root := t.TempDir()
	missing := filepath.Join(root, sentinel+"-missing", "sideeye")
	dir := filepath.Join(root, sentinel+"-dir")
	noexec := filepath.Join(root, sentinel+"-noexec")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noexec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{missing: "executable_missing", dir: "executable_not_regular"}
	if runtime.GOOS != "windows" {
		cases[noexec] = "executable_not_executable"
	}
	for exe, want := range cases {
		e.install(t, exe)
		code, out := doctorAll(append(e.flags, "--ping=false")...)
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("%s：code=%d\n%s", want, code, out)
		}
		if strings.Contains(out, sentinel) || strings.Contains(out, "：hook 指向 ") {
			t.Errorf("%s：輸出帶出路徑或在驗證失敗時仍顯示指向：\n%s", want, out)
		}
	}
	// 對照：存在且可執行的執行檔仍顯示路徑。
	e.install(t, e.exe)
	_, out := doctorAll(append(e.flags, "--ping=false")...)
	if !strings.Contains(out, "Codex：hook 指向 ") || !strings.Contains(out, "My Tools") {
		t.Errorf("正常的執行檔路徑應維持顯示：\n%s", out)
	}
}
