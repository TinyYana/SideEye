//go:build darwin

package gui

import (
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// 用 NSNumber 驗證 panel_darwin.go 的整數引數與整數回傳走的呼叫慣例（不建立任何視窗，不碰 WindowServer）。
func TestObjcScalarCallingConvention(t *testing.T) {
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		t.Skipf("Foundation 不可用：%v", err)
	}
	num := objc.ID(objc.GetClass("NSNumber"))
	u := num.Send(objc.RegisterName("numberWithUnsignedInteger:"), uint(1<<7|1<<15))
	if got := objc.Send[uint](u, objc.RegisterName("unsignedIntegerValue")); got != 1<<7|1<<15 {
		t.Errorf("uint 往返 = %#x", got)
	}
	i := num.Send(objc.RegisterName("numberWithInteger:"), levelCard)
	if got := objc.Send[int](i, objc.RegisterName("integerValue")); got != levelCard {
		t.Errorf("int 往返 = %d", got)
	}
}
