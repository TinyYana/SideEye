package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/gui"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/setup"
)

const controlProbeTimeout = 20 * time.Second

// newControlActions 串接原生「狀態與引導小卡」的所有真實功能：
// 本機環境偵測、可逆掛載／解除、剪貼簿金鑰熱重載、連線自檢與偏好同步寫入 config.toml。
func newControlActions(c *core, getPres func() presenter, stderr io.Writer, injectedLLM bool) *gui.ControlActions {
	inspect := func(_ context.Context) gui.ControlSnapshot {
		hosts := setup.InspectHosts(setup.CodexHome(), setup.ClaudeHome(), setup.OMPHome(), lookPath)
		outHosts := make([]gui.ControlHost, 0, len(hosts))
		anyDetected := false
		mounted := 0
		for _, h := range hosts {
			det := h.Detected()
			if det {
				anyDetected = true
			}
			if h.Mounted {
				mounted++
			}
			outHosts = append(outHosts, gui.ControlHost{
				Kind:     string(h.Kind),
				Label:    h.Label,
				Detected: det,
				Mounted:  h.Mounted,
			})
		}
		ready, summary, customKey := modelStatus(stderr)
		if !ready && injectedLLM && c.getLLM() != nil {
			ready = true
			summary = "已載入指定模型後端"
		}
		prefs := c.getPrefs()
		sens := prefs.Sensitivity
		if sens == "" {
			sens = observer.SensitivityMid
		}
		voice := prefs.Voice
		if voice == "" {
			voice = "dry_wit"
		}
		return gui.ControlSnapshot{
			Version:         version,
			Hosts:           outHosts,
			AnyHostDetected: anyDetected,
			MountedCount:    mounted,
			ModelReady:      ready,
			ModelSummary:    summary,
			CustomKeyActive: customKey,
			Sensitivity:     sens,
			Voice:           voice,
		}
	}

	reloadBackend := func() (backend, error) {
		c.setLLM(nil)
		b, err := selectBackend(stderr)
		if err != nil {
			return backend{}, err
		}
		c.setLLM(b.Provider)
		return b, nil
	}

	return &gui.ControlActions{
		Inspect: inspect,
		InstallHooks: func(ctx context.Context) (gui.ControlSnapshot, string, error) {
			opts := setup.Options{Executable: setup.ResolveHookExecutable()}
			sum, err := setup.InstallDetected(setup.CodexHome(), setup.ClaudeHome(), setup.OMPHome(), lookPath, opts)
			if err != nil {
				return gui.ControlSnapshot{}, "", fmt.Errorf("掛載失敗，請檢查設定檔權限或格式")
			}
			snap := inspect(ctx)
			if sum.Count == 0 {
				return snap, "尚未偵測到可掛載的 Coding Agent", nil
			}
			if sum.Codex.Changed {
				return snap, "已掛載完成，使用 Codex 請進 Codex 輸入 /hooks 信任", nil
			}
			return snap, "已掛載完成，新工作階段生效", nil
		},
		UninstallHooks: func(ctx context.Context) (gui.ControlSnapshot, string, error) {
			_, err := setup.Uninstall(setup.CodexHome(), setup.ClaudeHome(), setup.OMPHome(), setup.Options{})
			if err != nil {
				return gui.ControlSnapshot{}, "", fmt.Errorf("解除掛載失敗，請檢查設定檔權限")
			}
			return inspect(ctx), "已解除 SideEye hooks，原有設定完整保留", nil
		},
		ApplyClipboard: func(ctx context.Context, raw string) (gui.ControlSnapshot, string, error) {
			parsed, err := config.ParseEnvClipboard(raw)
			if err != nil {
				return gui.ControlSnapshot{}, "", err
			}
			if err := config.SaveEnvFile(config.Home(), parsed); err != nil {
				return gui.ControlSnapshot{}, "", fmt.Errorf("無法寫入 ~/.sideeye/env，請檢查檔案格式、大小與權限")
			}
			if _, err := reloadBackend(); err != nil {
				return inspect(ctx), "", fmt.Errorf("已寫入金鑰但後端不可用：%s", causeText("provider", err))
			}
			return inspect(ctx), "已安全寫入金鑰並即時熱重載審查模型", nil
		},
		ClearCustomKey: func(ctx context.Context) (gui.ControlSnapshot, string, error) {
			if err := config.ClearEnvAPIKey(config.Home()); err != nil {
				return gui.ControlSnapshot{}, "", fmt.Errorf("無法清除自訂金鑰")
			}
			b, err := reloadBackend()
			snap := inspect(ctx)
			if err != nil && !errors.Is(err, provider.ErrNoBackend) {
				return snap, "", fmt.Errorf("已清除自訂金鑰，但後端不可用：%s", causeText("provider", err))
			}
			if err == nil && b.Kind == provider.KindCLI {
				return snap, fmt.Sprintf("已清除自訂金鑰，改回沿用本機 %s", b.CLI), nil
			}
			return snap, "已清除自訂金鑰", nil
		},
		TestConnection: func(ctx context.Context) (string, error) {
			if getPres != nil {
				if pres := getPres(); pres != nil {
					pres.Notice(noticePing, true)
				}
			}
			llm := c.getLLM()
			if llm == nil {
				return "桌寵連線正常，尚未設定審查模型", nil
			}
			probeCtx, cancel := context.WithTimeout(ctx, controlProbeTimeout)
			defer cancel()
			start := time.Now()
			_, err := selectProbe(llm).Complete(probeCtx, provider.Request{
				System:    "你是連線測試。只輸出 {\"ok\":true}。",
				User:      "ping",
				Effort:    provider.EffortLow,
				JSON:      true,
				MaxTokens: 16,
			})
			took := time.Since(start).Round(100 * time.Millisecond)
			if err != nil {
				return "", fmt.Errorf("桌寵連線正常，模型探測失敗（%s）：%s", took, causeText("provider", err))
			}
			return fmt.Sprintf("連線正常，模型回應 %s", took), nil
		},
		SavePreferences: func(ctx context.Context, sensitivity, voice string) (gui.ControlSnapshot, error) {
			prefs, err := observer.ParsePreferences(sensitivity, "", "")
			if err != nil {
				return gui.ControlSnapshot{}, err
			}
			switch voice {
			case "", "dry_wit", "gremlin", "mentor":
				prefs.Voice = voice
			default:
				return gui.ControlSnapshot{}, fmt.Errorf("不支援的說話語氣")
			}
			c.setPrefs(prefs)
			if err := config.SavePreferences(config.Path("config.toml"), prefs.Sensitivity, prefs.Voice); err != nil {
				return inspect(ctx), fmt.Errorf("已套用到本次執行，但寫入設定檔失敗")
			}
			return inspect(ctx), nil
		},
	}
}
