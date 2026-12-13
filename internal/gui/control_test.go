package gui

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/pet"
)

type controlHarness struct {
	*App
	petWin, cardWin *stubWindow
	tt              *ui.Tester
	queue           []func()
	openedURLs      []string
	copiedTexts     []string
	quitCalled      bool
	mu              sync.Mutex
}

func newControlHarness(t *testing.T, snap ControlSnapshot, actions *ControlActions) *controlHarness {
	t.Helper()
	h := &controlHarness{
		petWin:  &stubWindow{x: 1100, y: 644, visible: true},
		cardWin: &stubWindow{},
	}
	if actions == nil {
		actions = &ControlActions{}
	}
	if actions.Inspect == nil {
		actions.Inspect = func(context.Context) ControlSnapshot { return snap }
	}
	if actions.OpenURL == nil {
		actions.OpenURL = func(u string) error {
			h.mu.Lock()
			h.openedURLs = append(h.openedURLs, u)
			h.mu.Unlock()
			return nil
		}
	}
	if actions.WriteClipboard == nil {
		actions.WriteClipboard = func(s string) error {
			h.mu.Lock()
			h.copiedTexts = append(h.copiedTexts, s)
			h.mu.Unlock()
			return nil
		}
	}
	h.App = New(Options{Control: actions, Log: io.Discard})
	h.controlSnap = snap
	h.runMain = func(fn func()) { fn() }
	h.later = func(fn func()) { h.queue = append(h.queue, fn) }
	h.refresh = func() {}
	h.ctrl = pet.NewController(pet.ControllerConfig{
		Renderer: pet.NewOrbRenderer(1), Pet: h.petWin, Card: h.cardWin, Env: stubEnv{},
		Work: pet.IRect{X: 0, Y: 0, W: 1440, H: 900},
		Hooks: pet.Hooks{
			OpenCard:      h.openCard,
			OpenControl:   h.openControl,
			ControlClosed: h.controlClosed,
		},
	})
	h.closeCard = func() { h.ctrl.CardClosed(pet.CloseButton) }
	if !h.ctrl.Click(time.Unix(10, 0)) {
		t.Fatal("無未讀風險時點擊應開啟狀態小卡")
	}
	h.wg.Wait()
	h.flush()
	h.tt = ui.NewTester(h.cardView, h.cardWin.w, h.cardWin.h)
	h.tt.Frame()
	return h
}

func (h *controlHarness) flush() {
	for len(h.queue) > 0 {
		fn := h.queue[0]
		h.queue = h.queue[1:]
		fn()
	}
}

func (h *controlHarness) rebuild() {
	h.wg.Wait()
	h.flush()
	h.tt.SetSize(h.cardWin.w, h.cardWin.h)
	h.tt.Frame()
}

func TestControlCardEmptyMachineActions(t *testing.T) {
	snap := ControlSnapshot{
		Version:      "0.4.0",
		ModelSummary: "尚未設定模型來源",
		Sensitivity:  "balanced",
		Voice:        "dry_wit",
	}
	var pasted string
	actions := &ControlActions{
		Inspect:       func(context.Context) ControlSnapshot { return snap },
		ReadClipboard: func() (string, error) { return "sk-clip-12345678", nil },
		ApplyClipboard: func(_ context.Context, raw string) (ControlSnapshot, string, error) {
			pasted = raw
			next := snap
			next.ModelReady = true
			next.CustomKeyActive = true
			next.ModelSummary = "已設定自訂 API 金鑰（sk-****5678）"
			snap = next
			return next, "已安全寫入金鑰並即時熱重載審查模型", nil
		},
	}
	h := newControlHarness(t, snap, actions)
	for _, want := range []string{
		"SideEye", "v0.4.0", "尚待接上 Coding Agent",
		"尚未偵測到 Codex、Claude Code 或 Oh My Pi",
		"開啟線上雲端沙盒版", "複製 omp 安裝指令",
		"從剪貼簿填入 API Key", "測試連線",
		"複製實測任務提示詞", "介入靈敏度", "說話語氣", "離開 SideEye",
	} {
		if !h.tt.HasText(want) {
			t.Errorf("空機小卡缺少 %q：%v", want, h.tt.Texts())
		}
	}

	if err := h.tt.Click("開啟線上雲端沙盒版"); err != nil {
		t.Fatalf("點擊開啟線上雲端沙盒版：%v", err)
	}
	h.rebuild()
	if len(h.openedURLs) != 1 || h.openedURLs[0] != CloudSandboxURL {
		t.Errorf("未開啟正確雲端沙盒網址：%v", h.openedURLs)
	}

	if err := h.tt.Click("複製 omp 安裝指令"); err != nil {
		t.Fatalf("點擊複製 omp 安裝指令：%v", err)
	}
	h.rebuild()
	if len(h.copiedTexts) != 1 || h.copiedTexts[0] != OMPInstallCmd {
		t.Errorf("複製內容不符：%v", h.copiedTexts)
	}
	if !h.tt.HasText("已複製") {
		t.Errorf("複製後按鈕應回饋已複製：%v", h.tt.Texts())
	}

	if err := h.tt.Click("從剪貼簿填入 API Key"); err != nil {
		t.Fatalf("點擊從剪貼簿填入 API Key：%v", err)
	}
	h.rebuild()
	if pasted != "sk-clip-12345678" || !h.tt.HasText("已設定自訂 API 金鑰（sk-****5678）") || !h.tt.HasText("清除自訂金鑰") {
		t.Errorf("貼入金鑰未更新狀態：pasted=%q texts=%v", pasted, h.tt.Texts())
	}
}

func TestControlCardReadyMountToggleAndPreferences(t *testing.T) {
	snap := ControlSnapshot{
		Version:         "0.4.0",
		AnyHostDetected: true,
		MountedCount:    1,
		Hosts: []ControlHost{
			{Kind: "codex", Label: "Codex CLI", Detected: true, Mounted: true},
			{Kind: "claude", Label: "Claude Code", Detected: true, Mounted: false},
			{Kind: "omp", Label: "Oh My Pi", Detected: false, Mounted: false},
		},
		ModelReady:   true,
		ModelSummary: "自動沿用本機 codex（免填金鑰）",
		Sensitivity:  "balanced",
		Voice:        "dry_wit",
	}
	var installed, uninstalled, tested bool
	var gotSens, gotVoice string
	actions := &ControlActions{
		Inspect: func(context.Context) ControlSnapshot { return snap },
		InstallHooks: func(context.Context) (ControlSnapshot, string, error) {
			installed = true
			next := snap
			next.MountedCount = 2
			next.Hosts = slices.Clone(snap.Hosts)
			next.Hosts[1].Mounted = true
			snap = next
			return next, "已掛載完成，新工作階段生效", nil
		},
		UninstallHooks: func(context.Context) (ControlSnapshot, string, error) {
			uninstalled = true
			next := snap
			next.MountedCount = 0
			next.Hosts = slices.Clone(snap.Hosts)
			next.Hosts[0].Mounted = false
			next.Hosts[1].Mounted = false
			snap = next
			return next, "已解除 SideEye hooks，原有設定完整保留", nil
		},
		TestConnection: func(context.Context) (string, error) {
			tested = true
			return "連線正常，模型回應 0.4s", nil
		},
		SavePreferences: func(_ context.Context, sens, voice string) (ControlSnapshot, error) {
			gotSens, gotVoice = sens, voice
			next := snap
			next.Sensitivity, next.Voice = sens, voice
			snap = next
			return next, nil
		},
	}
	h := newControlHarness(t, snap, actions)
	for _, want := range []string{"已就緒，旁觀待命中", "Codex CLI", "Claude Code", "一鍵掛載", "解除掛載", "自動沿用本機 codex（免填金鑰）"} {
		if !h.tt.HasText(want) {
			t.Errorf("就緒小卡缺少 %q：%v", want, h.tt.Texts())
		}
	}

	if err := h.tt.Click("一鍵掛載"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if !installed {
		t.Error("未觸發 InstallHooks")
	}

	if err := h.tt.Click("解除掛載"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if !uninstalled {
		t.Error("未觸發 UninstallHooks")
	}

	if err := h.tt.Click("測試連線"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if !tested || !h.tt.HasText("連線正常，模型回應 0.4s") {
		t.Errorf("測試連線未更新回饋：tested=%v texts=%v", tested, h.tt.Texts())
	}

	if err := h.tt.Click("積極"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if err := h.tt.Click("毒舌"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if gotSens != "proactive" || gotVoice != "gremlin" {
		t.Errorf("偏好切換未送出正確值：sens=%q voice=%q", gotSens, gotVoice)
	}

	if err := h.tt.Click("複製實測任務提示詞"); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if len(h.copiedTexts) != 1 || h.copiedTexts[0] != TestPromptText {
		t.Errorf("實測提示詞複製內容不符：%v", h.copiedTexts)
	}

	// Esc 應可收合狀態小卡
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	h.flush()
	if h.cardWin.visible || h.ctrl.ControlOpen() {
		t.Error("Esc 應關閉狀態小卡")
	}
}

func TestWindowsCJKFontPathsIncludeTraditionalChineseFallbacks(t *testing.T) {
	paths := windowsCJKFontPaths(`C:\Windows`)
	joined := strings.Join(paths, "\n")
	for _, want := range []string{`C:\Windows\Fonts\msjh.ttc`, `C:\Windows\Fonts\msjhbd.ttc`, `C:\Windows\Fonts\msjh.ttf`, `C:\Windows\Fonts\YuGothM.ttc`, `C:\Windows\Fonts\msyh.ttc`, `C:\Windows\Fonts\simsun.ttc`} {
		if !strings.Contains(joined, want) {
			t.Errorf("Windows 繁中字型保底清單缺少 %q：%v", want, paths)
		}
	}
}

func TestFailedActionStillInspects(t *testing.T) {
	h := newControlHarness(t, ControlSnapshot{}, nil)
	h.opts.Control.Inspect = func(context.Context) ControlSnapshot { return ControlSnapshot{Version: "updated"} }
	h.runControlSnapshotAction("", func(context.Context) (ControlSnapshot, string, error) {
		return ControlSnapshot{}, "", io.ErrUnexpectedEOF
	})
	h.wg.Wait()
	if h.controlSnap.Version != "updated" || !h.controlErr || h.controlStatus != io.ErrUnexpectedEOF.Error() {
		t.Fatal("missing partial update or error")
	}
}
