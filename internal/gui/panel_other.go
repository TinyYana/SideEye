//go:build !darwin

package gui

// newPanelOps 在非 macOS 平台沒有要調整的原生屬性。
func newPanelOps(uintptr) panelOps { return nil }
