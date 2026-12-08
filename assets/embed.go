// Package assets 把角色包以 embed 打包，讓執行檔可以直接提供預設角色。
package assets

import (
	"embed"
	"io/fs"
)

// Characters 內含 characters/default 完整角色包（character.json、差分圖與 keshin 分件），供 cmd/sideeye-web 使用。
//
//go:embed characters/default
var Characters embed.FS

// DefaultCharacter 只內嵌原生桌寵預設與保底所需的 character.json 與 6 張差分 PNG，不含 keshin 分件。
//
//go:embed characters/default/character.json characters/default/*.png
var DefaultCharacter embed.FS

// DefaultPack 回傳指向 characters/default 根目錄的輕量唯讀檔案系統。
func DefaultPack() (fs.FS, error) {
	return fs.Sub(DefaultCharacter, "characters/default")
}

// DefaultTUI 只內嵌同源半塊字符包 tui.json，供 cmd/sideeye tui-preview 輕量使用（不含 keshin 分件）。
//
//go:embed characters/default/tui.json
var DefaultTUI []byte
