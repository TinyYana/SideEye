// Package assets 把角色包以 embed 打包，讓 cmd/sideeye-web 的單一執行檔可以直接提供預設角色。
package assets

import "embed"

// Characters 內含 characters/default 角色包（character.json 與其差分圖、分件）。
//
//go:embed characters/default
var Characters embed.FS
