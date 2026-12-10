// Package web 提供公開體驗殼的靜態前端資源（HTML、CSS、Vanilla JS），以 embed.FS 打包進單一 Go 執行檔。
package web

import "embed"

// Assets 包含零外部相依的單頁靜態前端檔案。
//
//go:embed index.html styles.css app.js flow.js stream.js drawer.js native.js pet.js skins.js sprite.js custom.js theme.js favicon.svg install/install.sh install/install.ps1
var Assets embed.FS
