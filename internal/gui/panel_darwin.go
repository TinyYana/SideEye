//go:build darwin

package gui

import "github.com/ebitengine/purego/objc"

// 只用整數、BOOL 與物件指標的 selector：arm64 與 amd64 都走一般暫存器，不經過 struct 回傳（NSRect 由 mygo 處理）。
var (
	selStyleMask       = objc.RegisterName("styleMask")
	selSetStyleMask    = objc.RegisterName("setStyleMask:")
	selSetLevel        = objc.RegisterName("setLevel:")
	selSetOpaque       = objc.RegisterName("setOpaque:")
	selSetBackground   = objc.RegisterName("setBackgroundColor:")
	selSetHasShadow    = objc.RegisterName("setHasShadow:")
	selInvalidateShade = objc.RegisterName("invalidateShadow")
	selClearColor      = objc.RegisterName("clearColor")
)

type nsWindow objc.ID

// newPanelOps 包裝 mygo Window.NativeHandle（macOS 上是 NSWindow*）。0 代表視窗不存在。
func newPanelOps(handle uintptr) panelOps {
	if handle == 0 {
		return nil
	}
	return nsWindow(handle)
}

func (w nsWindow) id() objc.ID { return objc.ID(w) }

func (w nsWindow) StyleMask() uint { return objc.Send[uint](w.id(), selStyleMask) }

func (w nsWindow) SetStyleMask(m uint) { w.id().Send(selSetStyleMask, m) }

func (w nsWindow) SetLevel(l int) { w.id().Send(selSetLevel, l) }

func (w nsWindow) MakeClear() {
	clr := objc.ID(objc.GetClass("NSColor")).Send(selClearColor)
	w.id().Send(selSetOpaque, uintptr(0))
	w.id().Send(selSetBackground, clr)
	w.id().Send(selSetHasShadow, uintptr(0))
	w.id().Send(selInvalidateShade)
}
