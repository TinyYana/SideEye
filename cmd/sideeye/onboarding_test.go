package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/provider"
)

type okProbeProvider struct{}

func (okProbeProvider) Complete(context.Context, provider.Request) (provider.Response, error) {
	return provider.Response{Text: `{"ok":true}`}, nil
}

func TestOnboardingActionsEndToEnd(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("SIDEEYE_HOME", filepath.Join(tmpHome, ".sideeye"))
	t.Setenv("CODEX_HOME", filepath.Join(tmpHome, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmpHome, ".claude"))
	t.Setenv("OMP_HOME", filepath.Join(tmpHome, ".omp"))
	t.Setenv(provider.APIKeyEnv, "")
	t.Setenv(provider.ProviderEnv, "")
	t.Setenv(provider.BaseURLEnv, "")
	t.Setenv(provider.ModelEnv, "")

	oldLook := lookPath
	oldProbe := selectProbe
	t.Cleanup(func() {
		lookPath = oldLook
		selectProbe = oldProbe
	})
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	selectProbe = func(provider.Provider) provider.Provider { return okProbeProvider{} }

	c, _, _ := testCore(t)
	var notices []string
	pres := &noticeRecorder{onNotice: func(s string) { notices = append(notices, s) }}
	actions := newControlActions(c, func() presenter { return pres }, io.Discard, false)

	// 1. 空機狀態
	snap := actions.Inspect(context.Background())
	if snap.AnyHostDetected || snap.MountedCount != 0 || snap.ModelReady {
		t.Fatalf("空機狀態不符：%#v", snap)
	}

	// 2. 模擬偵測到 Codex 與既有 Orca hook，一鍵掛載再解除
	if err := os.MkdirAll(filepath.Join(tmpHome, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpHome, ".codex", "hooks.json"),
		[]byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"orca-keep"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, _, err := actions.InstallHooks(context.Background())
	if err != nil {
		t.Fatalf("InstallHooks: %v", err)
	}
	if !snap.AnyHostDetected || snap.MountedCount != 1 {
		t.Fatalf("掛載後應為 MountedCount=1：%#v", snap)
	}
	snap, _, err = actions.UninstallHooks(context.Background())
	if err != nil {
		t.Fatalf("UninstallHooks: %v", err)
	}
	if snap.MountedCount != 0 {
		t.Fatalf("解除掛載後應為 MountedCount=0：%#v", snap)
	}
	rawHooks, err := os.ReadFile(filepath.Join(tmpHome, ".codex", "hooks.json"))
	if err != nil || !strings.Contains(string(rawHooks), "orca-keep") {
		t.Fatalf("解除掛載不應動到 Orca hook：%s %v", rawHooks, err)
	}

	// 3. 貼入 API Key 熱重載 + 測試連線 + 清除金鑰
	snap, _, err = actions.ApplyClipboard(context.Background(), "LLM_API_KEY=sk-onboard-test9876\nLLM_BASE_URL=https://api.openai.com/v1\n")
	if err != nil {
		t.Fatalf("ApplyClipboard: %v", err)
	}
	if !snap.ModelReady || !snap.CustomKeyActive || !strings.Contains(snap.ModelSummary, "sk-****9876") {
		t.Fatalf("貼入金鑰後狀態不符：%#v", snap)
	}
	if c.getLLM() == nil {
		t.Fatal("貼入金鑰後應立即熱重載 LLM")
	}

	msg, err := actions.TestConnection(context.Background())
	if err != nil || !strings.Contains(msg, "連線正常") {
		t.Fatalf("TestConnection 失敗：msg=%q err=%v", msg, err)
	}
	if len(notices) == 0 || notices[0] != noticePing {
		t.Fatalf("TestConnection 應觸發桌寵確認氣泡：%v", notices)
	}

	snap, _, err = actions.ClearCustomKey(context.Background())
	if err != nil {
		t.Fatalf("ClearCustomKey: %v", err)
	}
	if snap.ModelReady || snap.CustomKeyActive || c.getLLM() != nil {
		t.Fatalf("清除金鑰後應回復無模型狀態：%#v", snap)
	}

	// 4. 偏好切換同步寫入 config.toml
	snap, err = actions.SavePreferences(context.Background(), "conservative", "mentor")
	if err != nil {
		t.Fatalf("SavePreferences: %v", err)
	}
	if snap.Sensitivity != "conservative" || snap.Voice != "mentor" {
		t.Fatalf("偏好快照不符：%#v", snap)
	}
	cfg, err := config.Load(config.Path("config.toml"))
	if err != nil || cfg.Preferences.Sensitivity != "conservative" || cfg.Preferences.Voice != "mentor" {
		t.Fatalf("config.toml 未寫入偏好：%+v err=%v", cfg, err)
	}
}

type noticeRecorder struct {
	recorder
	onNotice func(string)
}

func (n *noticeRecorder) Notice(text string, _ bool) {
	if n.onNotice != nil {
		n.onNotice(text)
	}
}

func TestClearKeyDropsProviderOnInvalidBackend(t *testing.T) {
	dir := isolatedHome(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	writeEnvFile(t, dir, "LLM_API_KEY=synthetic-value\n", 0600)
	t.Setenv(provider.ProviderEnv, "invalid")
	c := &core{}
	c.setLLM(okProbeProvider{})
	actions := newControlActions(c, nil, io.Discard, false)
	snap, _, err := actions.ClearCustomKey(t.Context())
	if err == nil || c.getLLM() != nil || snap.CustomKeyActive {
		t.Fatal("stale provider or missing error")
	}
	if _, err := os.Stat(filepath.Join(dir, config.EnvFileName)); !os.IsNotExist(err) {
		t.Fatal("key file remains")
	}
}
