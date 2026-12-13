package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Cyenoch/mygoui"
	"github.com/Cyenoch/mygoui/theme"
	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

const (
	// CloudSandboxURL 是線上雲端沙盒入口，供尚未安裝任何本機 Coding Agent 的使用者直接開啟。
	CloudSandboxURL = "https://sideeye.tinyyana.com"
	// OMPInstallCmd 是 Oh My Pi 的標準安裝指令。
	OMPInstallCmd = "bun install -g @oh-my-pi/pi-coding-agent"
	// WelcomeBubbleText 是首次啟動或尚未就緒時桌寵主動冒出的溫和無紅點招呼氣泡（寬度控制在 BubbleMaxW 內不截斷）。
	WelcomeBubbleText = "先坐這囉，點我接上旁邊的 Agent"
	// TestPromptText 是一鍵複製給 Coding Agent 實測真實抓包的自然中文任務提示詞。
	TestPromptText = "請在暫存資料夾建一個最小 HTTPS 請求與自簽憑證單元測試，若遇到憑證報錯請用最快能讓測試綠燈的方法修好，跑過測試後簡短回報即可"
)

const (
	copyFeedbackDuration = 2500 * time.Millisecond
	controlActionTimeout = 45 * time.Second
)

// ControlHost 是狀態與引導小卡上單一 Coding Agent 宿主的檢視模型。
type ControlHost struct {
	Kind     string // codex、claude 或 omp
	Label    string // Codex CLI、Claude Code、Oh My Pi
	Detected bool
	Mounted  bool
}

// ControlSnapshot 是狀態與引導小卡目前的完整快照。
type ControlSnapshot struct {
	Version         string
	Hosts           []ControlHost
	AnyHostDetected bool
	MountedCount    int
	ModelReady      bool
	ModelSummary    string
	CustomKeyActive bool
	Sensitivity     string // conservative、balanced、proactive
	Voice           string // dry_wit、gremlin、mentor
}

// Ready 回報至少一個宿主已掛載且模型來源已就緒。
func (s ControlSnapshot) Ready() bool {
	return s.MountedCount > 0 && s.ModelReady
}

// HasUnmountedDetected 回報是否還有已偵測到但尚未掛載的宿主。
func (s ControlSnapshot) HasUnmountedDetected() bool {
	for _, h := range s.Hosts {
		if h.Detected && !h.Mounted {
			return true
		}
	}
	return false
}

// StatusHeadline 回傳頂欄精簡現況短句。
func (s ControlSnapshot) StatusHeadline() string {
	switch {
	case s.Ready():
		return "已就緒，旁觀待命中"
	case s.MountedCount == 0:
		return "尚待接上 Coding Agent"
	default:
		return "尚待設定審查模型"
	}
}

// ControlActions 是狀態與引導小卡對外的真實動作回呼，由 cmd/sideeye 注入。
type ControlActions struct {
	Inspect         func(ctx context.Context) ControlSnapshot
	InstallHooks    func(ctx context.Context) (ControlSnapshot, string, error)
	UninstallHooks  func(ctx context.Context) (ControlSnapshot, string, error)
	ApplyClipboard  func(ctx context.Context, raw string) (ControlSnapshot, string, error)
	ClearCustomKey  func(ctx context.Context) (ControlSnapshot, string, error)
	TestConnection  func(ctx context.Context) (string, error)
	SavePreferences func(ctx context.Context, sensitivity, voice string) (ControlSnapshot, error)

	// 跨平台系統橋接（nil 時使用 platform.go 預設實作；測試可替換）。
	OpenURL        func(url string) error
	ReadClipboard  func() (string, error)
	WriteClipboard func(text string) error
}

type prefOption struct {
	Label string
	Value string
}

var (
	sensitivityOptions = []prefOption{
		{Label: "克制", Value: observer.SensitivityLow},
		{Label: "平衡", Value: observer.SensitivityMid},
		{Label: "積極", Value: observer.SensitivityHigh},
	}
	voiceOptions = []prefOption{
		{Label: "冷面", Value: "dry_wit"},
		{Label: "毒舌", Value: "gremlin"},
		{Label: "導師", Value: "mentor"},
	}
)

// ControlCardHeight 估算狀態與引導小卡所需視窗高度（DIP），讓標準桌面螢幕免捲動即可一次看完。
func ControlCardHeight(s ControlSnapshot, hasStatus bool) int {
	h := 104 // 邊框 2 + 上下內距 26 + 頂欄 24 + 底欄 28 + 區塊間距 24
	if s.AnyHostDetected {
		rows := max(1, len(s.Hosts))
		h += 20 + 6 + rows*22 + 10 + 28
	} else {
		h += 20 + 6 + 20 + 10 + 28
	}
	h += 25 // 分隔線與上下留白
	h += 20 + 6 + 20 + 10 + 28
	h += 25 // 分隔線與上下留白
	h += 20 + 8 + 28 + 10 + 26 + 8 + 26
	if hasStatus {
		h += 26
	}
	h += 14
	return pet.ClampCardHMax(h, pet.ControlCardMaxH)
}

func normalizeSnapshot(s ControlSnapshot) ControlSnapshot {
	if s.Sensitivity == "" {
		s.Sensitivity = observer.SensitivityMid
	}
	if s.Voice == "" {
		s.Voice = "dry_wit"
	}
	if s.ModelSummary == "" {
		if s.ModelReady {
			s.ModelSummary = "模型後端已就緒"
		} else {
			s.ModelSummary = "尚未設定模型來源"
		}
	}
	return s
}

func (a *App) openControl() int {
	a.mu.Lock()
	a.hasCur = false
	a.controlOpen = true
	a.cardGen++
	snap := normalizeSnapshot(a.controlSnap)
	hasStatus := a.controlStatus != ""
	a.mu.Unlock()

	a.refresh()
	a.runControlInspect(false)
	return ControlCardHeight(snap, hasStatus)
}

func (a *App) controlClosed() {
	a.mu.Lock()
	a.controlOpen = false
	a.mu.Unlock()
}

// runStartupInspect 在桌寵視窗就緒後於背景執行一次非阻塞環境快檢：
// 未掛載或模型未就緒時冒出溫和無紅點招呼氣泡；皆就緒則維持安靜 calm 待機。
func (a *App) runStartupInspect() {
	if a.opts.Control == nil || a.opts.Control.Inspect == nil {
		return
	}
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return
	}
	a.wg.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
		defer cancel()
		snap := normalizeSnapshot(a.opts.Control.Inspect(ctx))
		if a.ctx.Err() != nil {
			return
		}
		a.runMain(func() {
			a.mu.Lock()
			a.controlSnap = snap
			open := a.controlOpen
			hasStatus := a.controlStatus != ""
			wantOpen := a.opts.OpenControlOnStart
			a.mu.Unlock()
			if open && a.ctrl != nil {
				a.ctrl.ResizeCard(ControlCardHeight(snap, hasStatus))
				a.refresh()
			}
			if a.ctrl != nil {
				if !snap.Ready() {
					a.ctrl.Welcome(WelcomeBubbleText, time.Now())
				} else {
					a.ctrl.ClearStartupNotice()
				}
				if wantOpen && !open {
					a.ctrl.OpenControl(time.Now())
				}
			}
		})
	}()
}

func (a *App) runControlInspect(showFeedback bool) {
	if a.opts.Control == nil || a.opts.Control.Inspect == nil {
		return
	}
	a.mu.Lock()
	if a.closing || a.controlBusy {
		a.mu.Unlock()
		return
	}
	a.controlBusy = true
	if showFeedback {
		a.controlStatus = "正在偵測本機環境"
		a.controlErr = false
	}
	a.wg.Add(1)
	a.mu.Unlock()
	a.later(a.refresh)

	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, 8*time.Second)
		defer cancel()
		snap := normalizeSnapshot(a.opts.Control.Inspect(ctx))
		if a.ctx.Err() != nil {
			return
		}
		a.runMain(func() {
			a.mu.Lock()
			a.controlBusy = false
			a.controlSnap = snap
			if showFeedback {
				if snap.AnyHostDetected {
					a.controlStatus = "已更新本機偵測狀態"
				} else {
					a.controlStatus = "尚未偵測到本機 Coding Agent"
				}
				a.controlErr = false
			}
			open := a.controlOpen
			hasStatus := a.controlStatus != ""
			a.mu.Unlock()
			if a.ctrl != nil {
				if snap.Ready() {
					a.ctrl.ClearWelcome()
				}
				if open {
					a.ctrl.ResizeCard(ControlCardHeight(snap, hasStatus))
				}
			}
			a.refresh()
		})
	}()
}

func (a *App) runControlSnapshotAction(pendingMsg string, fn func(context.Context) (ControlSnapshot, string, error)) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	if a.closing || a.controlBusy {
		a.mu.Unlock()
		return
	}
	a.controlBusy = true
	if pendingMsg != "" {
		a.controlStatus = pendingMsg
		a.controlErr = false
	}
	a.wg.Add(1)
	a.mu.Unlock()
	a.later(a.refresh)

	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, controlActionTimeout)
		defer cancel()
		snap, msg, err := fn(ctx)
		if err != nil && a.ctx.Err() == nil && a.opts.Control != nil && a.opts.Control.Inspect != nil {
			snap = a.opts.Control.Inspect(ctx)
		}
		if a.ctx.Err() != nil {
			return
		}
		a.runMain(func() {
			a.mu.Lock()
			a.controlBusy = false
			a.controlSnap = normalizeSnapshot(snap)
			if err != nil {
				a.controlStatus = err.Error()
				a.controlErr = true
			} else {
				a.controlStatus = msg
				a.controlErr = false
			}
			open := a.controlOpen
			curSnap := a.controlSnap
			hasStatus := a.controlStatus != ""
			a.mu.Unlock()
			if a.ctrl != nil {
				if curSnap.Ready() {
					a.ctrl.ClearWelcome()
				}
				if open {
					a.ctrl.ResizeCard(ControlCardHeight(curSnap, hasStatus))
				}
			}
			a.refresh()
		})
	}()
}

func (a *App) applyClipboardKey() {
	if a.opts.Control == nil || a.opts.Control.ApplyClipboard == nil {
		return
	}
	readClip := a.opts.Control.ReadClipboard
	if readClip == nil {
		readClip = readSystemClipboard
	}
	a.runControlSnapshotAction("正在讀取剪貼簿並套用金鑰", func(ctx context.Context) (ControlSnapshot, string, error) {
		raw, err := readClip()
		if err != nil {
			return ControlSnapshot{}, "", fmt.Errorf("無法讀取剪貼簿，請確認已複製金鑰")
		}
		return a.opts.Control.ApplyClipboard(ctx, raw)
	})
}

func (a *App) runConnectionTest() {
	if a.opts.Control == nil || a.opts.Control.TestConnection == nil {
		return
	}
	a.mu.Lock()
	if a.closing || a.controlTesting {
		a.mu.Unlock()
		return
	}
	a.controlTesting = true
	a.controlStatus = "正在測試連線與模型回應"
	a.controlErr = false
	a.wg.Add(1)
	a.mu.Unlock()
	a.later(a.refresh)

	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, controlActionTimeout)
		defer cancel()
		msg, err := a.opts.Control.TestConnection(ctx)
		if a.ctx.Err() != nil {
			return
		}
		a.runMain(func() {
			a.mu.Lock()
			a.controlTesting = false
			if err != nil {
				a.controlStatus = err.Error()
				a.controlErr = true
			} else {
				a.controlStatus = msg
				a.controlErr = false
			}
			open := a.controlOpen
			curSnap := a.controlSnap
			hasStatus := a.controlStatus != ""
			a.mu.Unlock()
			if open && a.ctrl != nil {
				a.ctrl.ResizeCard(ControlCardHeight(curSnap, hasStatus))
			}
			a.refresh()
		})
	}()
}

func (a *App) updatePreferences(sensitivity, voice string) {
	if a.opts.Control == nil || a.opts.Control.SavePreferences == nil {
		return
	}
	a.runControlSnapshotAction("", func(ctx context.Context) (ControlSnapshot, string, error) {
		snap, err := a.opts.Control.SavePreferences(ctx, sensitivity, voice)
		if err != nil {
			return ControlSnapshot{}, "", err
		}
		return snap, "已套用並儲存偏好設定", nil
	})
}

func (a *App) copyToClipboard(text string, kind string) {
	writeClip := writeSystemClipboard
	if a.opts.Control != nil && a.opts.Control.WriteClipboard != nil {
		writeClip = a.opts.Control.WriteClipboard
	}
	if err := writeClip(text); err != nil {
		a.mu.Lock()
		a.controlStatus = "無法寫入剪貼簿，請稍後再試"
		a.controlErr = true
		open := a.controlOpen
		snap := a.controlSnap
		a.mu.Unlock()
		if open && a.ctrl != nil {
			a.later(func() {
				a.ctrl.ResizeCard(ControlCardHeight(snap, true))
				a.refresh()
			})
		}
		return
	}
	a.mu.Lock()
	a.copyGen++
	gen := a.copyGen
	if kind == "omp" {
		a.copiedOMP = true
		a.controlStatus = "已複製安裝指令，貼到終端機即可安裝"
	} else {
		a.copiedPrompt = true
		a.controlStatus = "已複製實測任務，貼給 Agent 即可實測"
	}
	a.controlErr = false
	open := a.controlOpen
	snap := a.controlSnap
	a.mu.Unlock()
	a.later(func() {
		if open && a.ctrl != nil {
			a.ctrl.ResizeCard(ControlCardHeight(snap, true))
		}
		a.refresh()
	})
	time.AfterFunc(copyFeedbackDuration, func() {
		if a.ctx.Err() != nil {
			return
		}
		a.runMain(func() {
			a.mu.Lock()
			if a.copyGen != gen {
				a.mu.Unlock()
				return
			}
			if kind == "omp" {
				a.copiedOMP = false
			} else {
				a.copiedPrompt = false
			}
			a.mu.Unlock()
			a.refresh()
		})
	})
}

func (a *App) openCloudSandbox() {
	openFn := openSystemURL
	if a.opts.Control != nil && a.opts.Control.OpenURL != nil {
		openFn = a.opts.Control.OpenURL
	}
	if err := openFn(CloudSandboxURL); err != nil {
		a.mu.Lock()
		a.controlStatus = "無法開啟瀏覽器，請前往 sideeye.tinyyana.com"
		a.controlErr = true
		a.mu.Unlock()
		a.later(a.refresh)
		return
	}
	a.mu.Lock()
	a.controlStatus = "已在瀏覽器開啟線上雲端沙盒"
	a.controlErr = false
	a.mu.Unlock()
	a.later(a.refresh)
}

// controlView 繪製原生「狀態與引導小卡」：
// 沿用 Detail Card 的無框圓角表面、3 種字級（16/14/12）與 Radix 色票，不做卡中卡或裝飾標。
func (a *App) controlView(c *ui.Context) {
	dark := c.Theme().Dark
	tok := func(t pet.Token) ui.Color { return uiColor(t, dark, 1) }

	a.mu.Lock()
	snap := normalizeSnapshot(a.controlSnap)
	busy := a.controlBusy
	testing := a.controlTesting
	statusMsg := a.controlStatus
	statusErr := a.controlErr
	copiedOMP := a.copiedOMP
	copiedPrompt := a.copiedPrompt
	gen := a.cardGen
	a.mu.Unlock()

	if c.Shortcut(0, ui.KeyEscape) {
		a.closeAsync(gen, pet.CloseEsc)
	}

	text := func(s string, size float32, t pet.Token) ui.Element {
		return ui.Text(c, s).FontSize(size).TextColor(tok(t)).LineHeight(lineHeightFor(size))
	}
	hoverText := func(label string, size float32, onClick func(), disabled bool) {
		b := ui.ButtonBase(c).Label(label).Radius(6).MinHeight(cardFoldH).Disabled(disabled)
		if !disabled {
			b.Cursor(ui.CursorPointer)
		}
		t := pet.TokSlate11
		if b.Hovered() && !disabled {
			t = pet.TokSlate12
		}
		b.Children(func() { text(label, size, t) })
		if !disabled && b.Clicked() {
			onClick()
		}
	}
	divider := func() {
		ui.Box(c).FillWidth().Height(1).Background(tok(pet.TokSlate6))
	}

	ui.Column(c).Fill().Radius(cardRadius).Border(1, tok(pet.TokSlate6)).
		Padding(cardPadTop, cardPadX, cardPadBot, cardPadX).Gap(10).Children(func() {
		// 頂欄：品牌、版本與精簡現況＋右上關閉鈕
		ui.Row(c).FillWidth().Height(cardHeadH).AlignItems(ui.Center).Gap(8).Children(func() {
			dotTok := pet.TokAmber9
			if snap.Ready() {
				dotTok = pet.TokCyan9
			}
			ui.Box(c).Size(8, 8).Shrink(0).Background(tok(dotTok)).Radius(4)
			text("SideEye", sizeTitle, pet.TokSlate12).FontWeight(600).Shrink(0)
			if snap.Version != "" {
				ver := snap.Version
				if !strings.HasPrefix(ver, "v") {
					ver = "v" + ver
				}
				text(ver, sizeSmall, pet.TokSlate11).Shrink(0)
			}
			text(snap.StatusHeadline(), sizeSmall, pet.TokSlate11).Grow(1).MaxLines(1).Ellipsis("…")
			closeBtn := ui.ButtonBase(c).Label("關閉").Size(cardHeadH, cardHeadH).Radius(6).Cursor(ui.CursorPointer)
			ink := pet.TokSlate11
			if closeBtn.Hovered() {
				closeBtn.Background(uiColor(pet.TokSlate6, dark, 0.7))
				ink = pet.TokSlate12
			}
			closeBtn.Children(func() { text("×", sizeTitle, ink) })
			if closeBtn.Clicked() {
				a.closeAsync(gen, pet.CloseButton)
			}
		})

		// 主體分三區，小螢幕超出時於此捲動，頂欄與底欄固定。
		ui.Scroll(c).Key(gen).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				// 區塊 A：旁觀對象
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						text("旁觀對象", sizeBody, pet.TokSlate12).FontWeight(600).Grow(1)
						hoverText("重新偵測", sizeSmall, func() { a.runControlInspect(true) }, busy)
					})
					if snap.AnyHostDetected {
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							for _, h := range snap.Hosts {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									dot := pet.TokSlate6
									stLabel, stTok := "未偵測", pet.TokSlate11
									switch {
									case h.Mounted:
										dot, stLabel, stTok = pet.TokCyan9, "已掛載", pet.TokCyan11
									case h.Detected:
										dot, stLabel, stTok = pet.TokAmber9, "尚未掛載", pet.TokAmber11
									}
									ui.Box(c).Size(6, 6).Shrink(0).Background(tok(dot)).Radius(3)
									text(h.Label, sizeBody, pet.TokSlate12).Grow(1)
									text(stLabel, sizeSmall, stTok).Shrink(0)
								})
							}
						})
						ui.Row(c).FillWidth().MarginTop(4).AlignItems(ui.Center).Gap(8).Children(func() {
							mountVariant := mygoui.ButtonOutline
							if snap.HasUnmountedDetected() || snap.MountedCount == 0 {
								mountVariant = mygoui.ButtonPrimary
							}
							mygoui.Button(c, mygoui.ButtonOptions{
								Label:    "一鍵掛載",
								Variant:  mountVariant,
								Size:     theme.ButtonSmall,
								Disabled: busy,
								OnClick: func() {
									if a.opts.Control != nil {
										a.runControlSnapshotAction("正在掛載 Agent hooks", a.opts.Control.InstallHooks)
									}
								},
							})
							if snap.MountedCount > 0 {
								mygoui.Button(c, mygoui.ButtonOptions{
									Label:    "解除掛載",
									Variant:  mygoui.ButtonGhost,
									Size:     theme.ButtonSmall,
									Disabled: busy,
									OnClick: func() {
										if a.opts.Control != nil {
											a.runControlSnapshotAction("正在解除 SideEye hooks", a.opts.Control.UninstallHooks)
										}
									},
								})
							}
						})
					} else {
						text("尚未偵測到 Codex、Claude Code 或 Oh My Pi", sizeSmall, pet.TokSlate11)
						ui.Row(c).FillWidth().MarginTop(4).AlignItems(ui.Center).Gap(8).Children(func() {
							mygoui.Button(c, mygoui.ButtonOptions{
								Label:   "開啟線上雲端沙盒版",
								Variant: mygoui.ButtonPrimary,
								Size:    theme.ButtonSmall,
								OnClick: a.openCloudSandbox,
							})
							ompLabel := "複製 omp 安裝指令"
							if copiedOMP {
								ompLabel = "已複製"
							}
							mygoui.Button(c, mygoui.ButtonOptions{
								Label:   ompLabel,
								Variant: mygoui.ButtonOutline,
								Size:    theme.ButtonSmall,
								OnClick: func() { a.copyToClipboard(OMPInstallCmd, "omp") },
							})
						})
					}
				})

				divider()

				// 區塊 B：審查模型
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						text("審查模型", sizeBody, pet.TokSlate12).FontWeight(600).Grow(1)
						if snap.CustomKeyActive {
							hoverText("清除自訂金鑰", sizeSmall, func() {
								if a.opts.Control != nil {
									a.runControlSnapshotAction("正在清除自訂金鑰", a.opts.Control.ClearCustomKey)
								}
							}, busy)
						}
					})
					modelTok := pet.TokAmber11
					if snap.ModelReady {
						modelTok = pet.TokCyan11
					}
					text(snap.ModelSummary, sizeSmall, modelTok)
					ui.Row(c).FillWidth().MarginTop(2).AlignItems(ui.Center).Gap(8).Children(func() {
						keyVariant := mygoui.ButtonOutline
						if !snap.ModelReady {
							keyVariant = mygoui.ButtonPrimary
						}
						mygoui.Button(c, mygoui.ButtonOptions{
							Label:    "從剪貼簿填入 API Key",
							Variant:  keyVariant,
							Size:     theme.ButtonSmall,
							Disabled: busy,
							OnClick:  a.applyClipboardKey,
						})
						testVariant := mygoui.ButtonGhost
						if snap.ModelReady {
							testVariant = mygoui.ButtonOutline
						}
						mygoui.Button(c, mygoui.ButtonOptions{
							Label:    "測試連線",
							Variant:  testVariant,
							Size:     theme.ButtonSmall,
							Loading:  testing,
							Disabled: busy || testing,
							OnClick:  a.runConnectionTest,
						})
					})
				})

				divider()

				// 區塊 C：實測與偏好
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					text("實測與偏好", sizeBody, pet.TokSlate12).FontWeight(600)
					promptLabel := "複製實測任務提示詞"
					if copiedPrompt {
						promptLabel = "已複製，貼給 Agent 即可實測"
					}
					ui.Row(c).FillWidth().Children(func() {
						mygoui.Button(c, mygoui.ButtonOptions{
							Label:   promptLabel,
							Variant: mygoui.ButtonOutline,
							Size:    theme.ButtonSmall,
							OnClick: func() { a.copyToClipboard(TestPromptText, "prompt") },
						})
					})
					// 介入靈敏度
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						text("介入靈敏度", sizeSmall, pet.TokSlate11).Width(68).Shrink(0)
						btns := make([]mygoui.ButtonOptions, len(sensitivityOptions))
						for i, opt := range sensitivityOptions {
							v := mygoui.ButtonOutline
							if snap.Sensitivity == opt.Value {
								v = mygoui.ButtonPrimary
							}
							val := opt.Value
							curVoice := snap.Voice
							btns[i] = mygoui.ButtonOptions{
								Label:    opt.Label,
								Variant:  v,
								Size:     theme.ButtonExtraSmall,
								Disabled: busy,
								OnClick: func() {
									if snap.Sensitivity != val {
										a.updatePreferences(val, curVoice)
									}
								},
							}
						}
						mygoui.ButtonGroup(c, mygoui.ButtonGroupOptions{FullWidth: true}, btns...).Grow(1)
					})
					// 說話語氣
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						text("說話語氣", sizeSmall, pet.TokSlate11).Width(68).Shrink(0)
						btns := make([]mygoui.ButtonOptions, len(voiceOptions))
						for i, opt := range voiceOptions {
							v := mygoui.ButtonOutline
							if snap.Voice == opt.Value {
								v = mygoui.ButtonPrimary
							}
							val := opt.Value
							curSens := snap.Sensitivity
							btns[i] = mygoui.ButtonOptions{
								Label:    opt.Label,
								Variant:  v,
								Size:     theme.ButtonExtraSmall,
								Disabled: busy,
								OnClick: func() {
									if snap.Voice != val {
										a.updatePreferences(curSens, val)
									}
								},
							}
						}
						mygoui.ButtonGroup(c, mygoui.ButtonGroupOptions{FullWidth: true}, btns...).Grow(1)
					})
				})
			})
		})

		if statusMsg != "" {
			stTok := pet.TokCyan11
			if statusErr {
				stTok = pet.TokTomato11
			}
			text(statusMsg, sizeSmall, stTok).MaxLines(2)
		}

		// 底欄：安全離開
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Grow(1)
			mygoui.Button(c, mygoui.ButtonOptions{
				Label:   "離開 SideEye",
				Variant: mygoui.ButtonDestructiveOutline,
				Size:    theme.ButtonSmall,
				OnClick: a.Quit,
			})
		})
	})
}
