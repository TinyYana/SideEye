# Third-party notices

本檔是 SideEye 第三方聲明的權威版本：列出契約與技法借鑑、色票來源、`go.mod` 全部 19 個模組的版本與授權，以及隨依賴進入建置的繼承聲明（每項註明是否真的留存在成品裡）。SideEye 自己的程式與素材以 MIT 授權釋出，見根目錄 [`LICENSE`](LICENSE)，素材來源與產製流程見 [`docs/ASSETS_AND_LICENSES.md`](docs/ASSETS_AND_LICENSES.md)。

這是工程盤點，不是法律意見。盤點基準是 `go.mod` 當下的版本；升版時須重新核對本檔（見 `AGENTS.md` 的依賴升版規則）。授權識別碼與版權行都直接取自各模組在本機 Go module cache 的授權檔，不憑記憶填寫。授權檔裡的電子郵件位址一律省略，只留名稱。

## 1. Keshin2D 與 Keshin2D Unlimited（契約借鑑）

SideEye 的分件契約 `assets/characters/default/keshin/model.json` 借鑑這兩個專案使用的畫布尺寸、圖層順序與裁切 PNG 座標的表示法。下方 MIT 聲明涵蓋這兩個專案被參考的軟體格式。SideEye 的美術、動態參數與合成器設計是為 SideEye 自行製作。

- [Keshin2D](https://github.com/rotejin/Keshin2D)：MIT，copyright (c) 2026 ろてじん
- [Keshin2D Unlimited](https://github.com/sa2kiryo/Keshin2D-Unlimited)：MIT，copyright (c) 2026 ろてじん 與 Kakko

兩個上游倉庫的授權檔（路徑 `LICENSE`，SPDX `MIT`）與上述版權行，已於 2026-12-08 用 `gh api repos/<owner>/<repo>/license` 對照過。

無搬運聲明：SideEye 沒有搬運或包含上游的 `usagi`、`akuma`、`PuruPuru` 原圖或任何專有美術，沒有複製上游程式碼，也沒有引入 MediaPipe。可重現的檢查見 `docs/ASSETS_AND_LICENSES.md` 第 3 節。

MIT License

Copyright (c) 2026 ろてじん
Copyright (c) 2026 Kakko

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## 2. Radix Colors（色票來源）

`internal/pet/palette.go` 與 `web/styles.css` 的色值取自 [Radix Colors](https://github.com/radix-ui/colors) 的 slate、cyan、amber、tomato（Web 另有 green）色階。SideEye 只抄錄色值，沒有引入該函式庫，也沒有搬運其程式碼。淺色 amber 11 為了達到 4.5:1 對比，比 Radix 原值略暗，是 SideEye 自行調整。

- 上游授權：SPDX `MIT`，copyright (c) 2021-2022 Modulz、copyright (c) 2022-present WorkOS（2026-12-08 以 `gh api repos/radix-ui/colors/license` 核對）。
- 授權全文與附錄 A 的 MIT 文字相同，版權行以此處為準。

## 3. `go.mod` 直接依賴（6 個）

版本與 `go.mod` 完全一致。「授權檔」是模組根目錄中實際讀到的檔案。

### 3.1 `github.com/BurntSushi/toml` v1.5.0

- 上游：https://github.com/BurntSushi/toml
- SPDX：`MIT`（授權檔 `COPYING`，標題 `The MIT License (MIT)`）
- 版權：Copyright (c) 2013 TOML authors
- 用途：讀取 `~/.sideeye/config.toml`。只連結進 `cmd/sideeye`。

### 3.2 `github.com/Cyenoch/mygoui` v0.3.1

- 上游：https://github.com/Cyenoch/mygoui
- SPDX：`MIT`（授權檔 `LICENSE`）
- 版權：Copyright (c) 2026 JGBingZi
- 用途：原生桌寵視窗與 Detail Card 的元件。只連結進 `cmd/sideeye`。
- 模組另附 `THIRD_PARTY_NOTICES.md` 與 `licenses/`，其中與連結範圍有關的部分收在本檔第 5 節。

### 3.3 `github.com/ebitengine/purego` v0.11.3

- 上游：https://github.com/ebitengine/purego
- SPDX：`Apache-2.0`（授權檔 `LICENSE` 是未填版權行的 Apache 2.0 全文（201 行）；原始檔檔頭有 `SPDX-FileCopyrightText: <年份> The Ebitengine Authors`（出現的年份為 2022 至 2026）；無 `NOTICE` 檔）
- 用途：無 CGO 呼叫系統動態函式庫（macOS 原生視窗層級／樣式設定與 `mygo` 系統層）。只連結進 `cmd/sideeye`。
- `internal/fakecgo` 等 27 個檔案另有 `Copyright <年份> The Go Authors` 檔頭（Go 專案的 `BSD-3-Clause`），見第 5.6 節。

### 3.4 `github.com/egoist/mygo` v0.11.1

- 上游：https://github.com/egoist/mygo
- SPDX：`MIT`（授權檔 `LICENSE`）
- 版權：Copyright (c) 2026 MyGo contributors
- 用途：原生 GUI 框架。只連結進 `cmd/sideeye`。
- 內含的 `internal/shader`（Apache-2.0）與 `plugins/loading`（MIT）有各自的聲明，收在第 5 節。

### 3.5 `golang.org/x/sys` v0.50.0

- 上游：https://go.googlesource.com/sys（模組快取的 `Origin.URL`）
- SPDX：`BSD-3-Clause`（授權檔 `LICENSE`，另有 `PATENTS`）
- 版權：Copyright 2009 The Go Authors.
- 用途：作業系統呼叫。`cmd/sideeye` 與 `cmd/sideeye-web` 都連結。

### 3.6 `modernc.org/sqlite` v1.64.0

- 上游：https://gitlab.com/cznic/sqlite（模組快取的 `Origin.URL`）
- SPDX：`BSD-3-Clause`（授權檔 `LICENSE`，標題為 Sqlite Authors）
- 版權：Copyright (c) 2017 The Sqlite Authors. All rights reserved.
- 用途：決策帳本與稽核日誌的純 Go SQLite 驅動。`cmd/sideeye` 與 `cmd/sideeye-web` 都連結。
- 模組另附 `AUTHORS`、`LICENSE-SQLITE`（SQLite 公有領域聲明）、`LICENSE-SQLITE_VEC` 與 `LICENSE-3RD-PARTY.md`。這個驅動把 SQLite C 程式轉譯成 Go，其繼承聲明收在第 5 節。

## 4. `go.mod` 間接依賴（13 個）

| 模組 | 版本 | 上游 | SPDX | 授權檔與版權行 |
|---|---|---|---|---|
| `github.com/Cyenoch/mygoicons` | v0.3.0 | https://github.com/Cyenoch/mygoicons | `MIT` | `LICENSE`：Copyright (c) 2026 JGBingZi。另附 `THIRD_PARTY_NOTICES.md` 與 `licenses/`，見第 5 節 |
| `github.com/dustin/go-humanize` | v1.1.0 | https://github.com/dustin/go-humanize | `MIT` | `LICENSE`：Copyright (c) 2005-2008 Dustin Sallings |
| `github.com/go-text/typesetting` | v0.3.5 | https://github.com/go-text/typesetting | `Unlicense OR BSD-3-Clause` | `LICENSE` 原文：`SPDX-License-Identifier: Unlicense OR BSD-3-Clause`；BSD 版本為 Copyright 2021 The go-text authors。可擇一適用，本專案保守地依 BSD-3-Clause 條件保留聲明。子套件 `harfbuzz` 另有 MIT 授權檔，但 `go list -deps` 顯示未連結 |
| `github.com/google/uuid` | v1.6.0 | https://github.com/google/uuid | `BSD-3-Clause` | `LICENSE`：Copyright (c) 2009,2014 Google Inc. All rights reserved. |
| `github.com/mattn/go-isatty` | v0.0.24 | https://github.com/mattn/go-isatty | `MIT` | `LICENSE`（標題 `MIT License (Expat)`）：Copyright (c) Yasuhiro MATSUMOTO |
| `github.com/ncruces/go-strftime` | v1.1.0 | https://github.com/ncruces/go-strftime | `MIT` | `LICENSE`：Copyright (c) 2022 Nuno Cruces |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | https://github.com/remyoudompheng/bigfft | `BSD-3-Clause` | `LICENSE`：Copyright (c) 2012 The Go Authors. All rights reserved. |
| `golang.org/x/image` | v0.48.0 | https://go.googlesource.com/image | `BSD-3-Clause` | `LICENSE`：Copyright 2009 The Go Authors.；另有 `PATENTS` |
| `golang.org/x/net` | v0.62.0 | https://go.googlesource.com/net | `BSD-3-Clause` | `LICENSE`：Copyright 2009 The Go Authors.；另有 `PATENTS`。只在 windows/amd64 的 `cmd/sideeye` 連結，見第 5 節 |
| `golang.org/x/text` | v0.44.0 | https://go.googlesource.com/text | `BSD-3-Clause` | `LICENSE`：Copyright 2009 The Go Authors.；另有 `PATENTS` |
| `modernc.org/libc` | v1.80.1 | https://gitlab.com/cznic/libc | `BSD-3-Clause` | `LICENSE`：Copyright (c) 2017 The Libc Authors. All rights reserved.；另有 `AUTHORS`、`LICENSE-3RD-PARTY.md`，見第 5 節 |
| `modernc.org/mathutil` | v1.7.1 | https://gitlab.com/cznic/mathutil | `BSD-3-Clause` | `LICENSE`：Copyright (c) 2014 The mathutil Authors. All rights reserved.；另有 `AUTHORS` |
| `modernc.org/memory` | v1.12.1 | https://gitlab.com/cznic/memory | `BSD-3-Clause` | `LICENSE`：Copyright (c) 2017 The Memory Authors. All rights reserved.；另有 `AUTHORS`、`LICENSE-GO`（Copyright (c) 2009 The Go Authors，BSD-3-Clause）、`LICENSE-MMAP-GO`（Copyright (c) 2011 Evan Shaw，BSD-3-Clause）、`LICENSE-LOGO`（僅一行指向 Wikimedia Commons 圖檔頁，不是授權文字） |

BSD-3-Clause 的判定方式：授權檔含三項條件，包含「Neither the name of ... may be used to endorse or promote products」一句，由 `grep -c 'Neither the name'` 逐檔確認。

### 4.1 各模組出現在哪個執行檔的建置依賴圖

用 `go list -deps`（`CGO_ENABLED=0`）在 darwin/arm64、windows/amd64、linux/amd64 各跑一次得出。欄位順序為 d（darwin/arm64）、w（windows/amd64）、l（linux/amd64），`-` 表示該平台的依賴圖沒有它。出現在依賴圖不等於資料留存於成品：`mygoicons`（圖示資料）與 `golang.org/x/net` 的 `publicsuffix`（Public Suffix List 資料）都在依賴圖中，但成品沒有它們的符號與資料，見第 5.3、5.5 節。

| 模組 | `cmd/sideeye` | `cmd/sideeye-web` |
|---|---|---|
| `BurntSushi/toml`、`Cyenoch/mygoui`、`Cyenoch/mygoicons`、`egoist/mygo`、`ebitengine/purego`、`go-text/typesetting` | dwl | 無 |
| `golang.org/x/image`、`golang.org/x/text` | dwl | 無 |
| `golang.org/x/net`（只有 `publicsuffix` 套件，資料未留存於成品，見 5.5） | `-w-` | 無 |
| `golang.org/x/sys`、`modernc.org/sqlite`、`modernc.org/libc`、`modernc.org/mathutil`、`modernc.org/memory`、`dustin/go-humanize`、`remyoudompheng/bigfft` | dwl | dwl |
| `google/uuid` | `d-l` | `d-l` |
| `mattn/go-isatty`、`ncruces/go-strftime` | `dw-` | `dw-` |

聯集為 `go.mod` 的 19 個模組全部。`go list -m all` 另外列出的模組（例如 MPL-2.0 的 `hashicorp/golang-lru/v2` v2.0.7）只存在於 module graph，沒有被任何目標平台編入，不在本檔逐項聲明範圍。判定方法是上述 `go list -deps` 的模組集合是否包含它。

## 5. 隨依賴進入建置的繼承聲明

下列內容是依賴自己帶的第三方聲明，經核對與 SideEye 的建置範圍相關。「在建置依賴圖中」（`go list -deps` 看得到）與「資料或符號留存在最終成品」是兩件事，各小節分別註明。範圍限定為 2026-12-08 於 HEAD 以 `go build`（`CGO_ENABLED=0`）取得的 `cmd/sideeye`（darwin/arm64、windows/amd64、linux/amd64）與 `cmd/sideeye-web`（darwin/arm64），再以 `go tool nm` 檢查符號。

### 5.1 `egoist/mygo` 內的 `plugins/loading`：loading.dev

- 套件 `github.com/egoist/mygo/plugins/loading` 有連結進 `cmd/sideeye`（`go tool nm` 可見該套件符號）。
- 其指示器的形狀（含 Clock 與 Radar 的 SVG 路徑資料）、keyframes 與時序依循 [loading.dev](https://github.com/jakubkrehel/loading)。
- 授權：SPDX `MIT`，Copyright (c) 2026 Jakub Krehel（取自 mygo 的 `plugins/loading/NOTICE.md` 與 mygoui 的 `licenses/loading-NOTICE.md`）。文字與附錄 A 的 MIT 文字相同。

### 5.2 `egoist/mygo` 內的 `internal/shader`：Ebitengine Kage 編譯器

- `internal/shader` 與 `internal/shaderir` 是 Ebitengine（`github.com/hajimehoshi/ebiten`）的 `internal/shader`、`internal/shaderir` 於提交 `16f18b0` 的分支，供 mygo 編譯自己的著色器（取自該目錄 `doc.go`）。
- 授權：SPDX `Apache-2.0`，該目錄自帶 `LICENSE`（未填版權行的 Apache 2.0 全文）。沿用自 Ebitengine 的原始檔保留其版權行，檔頭為 `Copyright <年份> The Ebiten Authors` 或 `The Ebitengine Authors`（出現的年份為 2020、2022、2023、2026）；`doc.go` 註明被 mygo 修改之處會在檔案內標示。
- 三個平台都選入。

### 5.3 `mygoui` 與 `mygoicons`：Lucide 圖示

- `mygoui` 匯入 `github.com/Cyenoch/mygoicons/lucide`，所以該套件在 `cmd/sideeye` 的依賴圖中。SideEye 自己的程式碼沒有呼叫任何圖示 API。
- 在 HEAD 的 darwin/arm64、windows/amd64、linux/amd64 三個 `cmd/sideeye` 建置，以及 darwin/arm64 的 `cmd/sideeye-web` 建置，`go tool nm | grep mygoicons` 都是 0 筆，表示圖示資料沒有留在成品裡。
- 即使沒有留下符號，因為套件在依賴圖中，保守起見仍保留聲明。Lucide 授權（取自 mygoui 的 `licenses/Lucide-LICENSE`）：SPDX `ISC`，Copyright (c) 2026 Lucide Icons and Contributors；部分由 Feather 衍生的圖示為 `MIT`，Copyright (c) 2013-present Cole Bemis。該檔還附有 Feather 衍生圖示的完整清單，分發圖示時應保留該檔全文。
- `mygoicons` 的 `THIRD_PARTY_NOTICES.md` 註明 Lucide 的 `@iconify-json/lucide` 為 1.2.154，且「artwork 的確切上游修訂未能獨立確認」。
- `mygoicons` 另含 Twemoji（CC-BY-4.0 圖形）與 `mygoui` 另含 Cal Sans 字體（SIL OFL 1.1），皆屬於未被 SideEye 匯入的套件，見第 6 節。

### 5.4 `modernc.org/libc`、`modernc.org/sqlite` 與轉譯進來的 C 程式

`modernc.org/sqlite` 的 `LICENSE-3RD-PARTY.md` 第 1 節列出連結進程式的元件。對 SideEye 有意義的有：

- SQLite（公有領域）：Go 版本由 SQLite C amalgamation 轉譯而成（該檔註明 3.54.1），聲明見模組的 `LICENSE-SQLITE`。
- musl libc（`MIT`，Copyright © 2005-2020 Rich Felker, et al.，並含其他貢獻者與 Ville Laurikari 等人的子元件聲明）：經 `modernc.org/libc` 帶入，全文見 libc 模組的 `LICENSE-3RD-PARTY.md`。
- Go（BSD-3-Clause，Copyright (c) 2009 The Go Authors）、`go-netdb`（MIT）、`NixOS/nixpkgs`（MIT）：同樣經 libc 帶入，聲明在同一檔。
- `sqlite-vec`（`MIT`，Copyright (c) 2024 Alex Garcia）與 `vfs` 的 `test_demovfs.c`：只有匯入 `modernc.org/sqlite/vec`、`modernc.org/sqlite/vfs` 才會連結。`go list -deps ./cmd/sideeye ./cmd/sideeye-web` 皆沒有這兩個套件，所以未連結。
- 該檔列的 `golang.org/x/sys` 版本（v0.49.0）是 sqlite 模組自己的 `go.mod`，不是 SideEye 使用的版本；SideEye 以第 3 節的版本為準。

把 C 標頭轉譯成 Go 時，生成檔的檔頭保留了原始 C 檔的授權（GCC 標頭的 GPL-3.0-or-later 與 Runtime Library Exception 3.1、glibc 標頭的 LGPL-2.1-or-later、Apple 系統標頭的 APSL）。這些例證、檔案位置與義務說明已記在 [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) 第 9.3 節，本檔不複製，以免兩處漂移。該節自述不保證涵蓋所有生成檔，發布前仍須對實際發布的平台各跑一次授權掃描。

### 5.5 `golang.org/x/net/publicsuffix`：Public Suffix List

- 在建置依賴圖中：只有 windows/amd64 的 `cmd/sideeye`，由 `egoist/mygo/internal/contentrules` 匯入 `golang.org/x/net/publicsuffix`。`table.go` 檔頭註明由 publicsuffix.org 的 `public_suffix_list.dat` 指定提交生成，該清單資料為 MPL-2.0（出處見 [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) 第 9.3 節）。
- 未連結、未留存於成品：2026-12-08 對 HEAD 建出的 windows/amd64 `cmd/sideeye` 實測，`go tool nm` 中沒有任何 `golang.org/x/net` 模組（不含 Go 標準函式庫自己的 vendor 副本）的符號；`publicsuffix/data/` 的三個嵌入資料檔（`text`、`nodes`、`children`）各取多段 32 位元組片段（分別 33、27、18 段）比對成品，命中皆為 0。也就是說連結器已把這個套件整個剔除，Windows 成品不含 Public Suffix List 資料。
- 因此本專案目前沒有分發該清單資料；若日後該套件被實際用到，MPL-2.0 是檔案級 copyleft，只約束該清單資料本身，不影響其他程式碼，屆時須重新評估。

### 5.6 `ebitengine/purego` 的 `internal/fakecgo`：移植自 Go 的檔案

- `purego` 本身以 Apache-2.0 授權，但 `internal/fakecgo/` 是把 Go 的 `runtime/cgo` 以純 Go 與組合語言移植而成。模組內有 27 個非測試檔案（`internal/fakecgo/` 23 個，模組根目錄的 `abi_amd64.h`、`abi_arm64.h`、`abi_loong64.h`、`wincallback.go` 4 個）保留 Go 的檔頭：`Copyright <年份> The Go Authors. All rights reserved.`，以及「Use of this source code is governed by a BSD-style license that can be found in the LICENSE file.」。各檔年份為 2009、2010、2011、2012、2014、2015、2016、2020、2021、2022、2023 或 2026，例如 `asm_amd64.s` 為 2009、`asm_arm64.s` 為 2015、`go_linux.go` 為 2011。
- 對應授權：Go 專案的 SPDX `BSD-3-Clause`，著作權人 The Go Authors。檔頭只寫「BSD-style license」，沒有 SPDX 識別碼，purego 模組也沒有附 Go 的 `LICENSE`（模組根目錄只有 Apache 2.0 的 `LICENSE`）；條款文字與 `golang.org/x/sys` 的 `LICENSE` 相同，全文見附錄 B。
- 連結範圍（2026-12-08 於 HEAD 實測）：darwin/arm64 與 linux/amd64 的 `cmd/sideeye` 成品中，`go tool nm` 各有 44 筆 `github.com/ebitengine/purego/internal/fakecgo` 符號，linux/amd64 的 `go tool objdump -s '^crosscall2$'` 指向 `internal/fakecgo/asm_amd64.s`；windows/amd64 為 0 筆（該套件的建置條件為 `!cgo` 且僅限 darwin、freebsd、linux、netbsd）。`cmd/sideeye-web` 不含 purego。
- 因此在 darwin 與 linux 分發 `cmd/sideeye` 時，除 purego 的 Apache-2.0 外，也要保留這份 Go 的 BSD-3-Clause 聲明。

## 6. 在依賴模組內，但 SideEye 沒有連結的素材

下列項目出現在依賴模組的聲明或原始碼裡，但 SideEye 沒有匯入對應套件。判定方法：`go list -deps ./cmd/sideeye ./cmd/sideeye-web` 不含該套件，且 `go tool nm` 與 `strings` 檢查成品。

| 項目 | 所在模組 | 授權（取自該模組的聲明） | 為什麼不在成品內 |
|---|---|---|---|
| Cal Sans 字體：`mygoui` 模組內的 `fonts/CalSansVF.ttf` 與 `fonts/CalSansVF-Italic.ttf`（上游 `calcom/sans` 的路徑為 `fonts/calsans-cossui/CalSansVF.ttf` 與斜體版） | `mygoui/fonts` | SIL OFL 1.1，Copyright 2021 The Cal Sans Project Authors | 套件 `mygoui/fonts` 未被匯入；在 `go tool nm` 輸出中搜尋 `mygoui/fonts`，三個平台建置都是 0 筆 |
| Paper Mono 字體 | `mygoui` 聲明中提到 | SIL OFL 1.1 | 該模組自述只是宿主可自行選用的來源，並未內嵌 |
| Twemoji 圖形 | `mygoicons` 的 `twemoji` 套件 | CC-BY-4.0（圖形）與 MIT（程式） | `mygoui` 聲明自述「No Twemoji package is imported by this library」；SideEye 也未匯入 |
| `rsc.io/qr` | `mygoui/content` | BSD-3-Clause | 非 `go.mod` 模組，且 SideEye 未匯入 `content`，`nm` 為 0 |
| `typesetting/harfbuzz` | `go-text/typesetting` | MIT（該子目錄自帶授權檔） | `go list -deps` 未包含 |
| 字體測試資料（Roboto、Amiri、UbuntuMono、Go 字體等） | `go-text/typesetting`、`golang.org/x/image` 的 `testdata` 或 `font/gofont` | 各自的授權 | 屬測試資料或未匯入的套件，不會被連結 |
| 模組內的開發工具技能與參考子模組（`.agents/skills`、`references/*` 等） | `mygoui` | 該模組自述為開發用檔，不是執行期元件 | 不在模組的 Go 套件內 |

## 7. 非 Go 的工具與範本

| 項目 | 位置 | 來源與授權 |
|---|---|---|
| systemd 與 nginx 部署範本、`deploy/DEPLOY.md` | `deploy/` | SideEye 第一方範本，MIT（根目錄 `LICENSE`）。範本與文件提到 Let's Encrypt（`certbot`），僅是部署步驟的指引，不隨 SideEye 分發 |
| `omp_extension.ts` | `internal/setup/` | SideEye 第一方範本，MIT。以 `go:embed` 內嵌，`sideeye setup` 才會寫到使用者的 OMP 擴充目錄。只匯入 `node:fs`、`node:http`、`node:os`、`node:path` 內建模組，無 `package.json`，沒有 npm 依賴 |
| `scripts/*.sh`、`scripts/gen_tui.go` | `scripts/` | SideEye 第一方腳本，MIT。只用 bash、Go 標準函式庫與 `perl`（`verify-character-pack.sh` 的逾時保護），無外部套件 |
| `actions/checkout@v4`、`actions/setup-go@v5` | `.github/workflows/ci.yml` | GitHub 官方 Actions，SPDX `MIT`，Copyright (c) 2018 GitHub, Inc. and contributors（2026-12-08 以 `gh api repos/<owner>/<repo>/license` 核對）。只在 CI 執行，不進成品 |
| `internal/eval/testdata/golden/*.json` | `internal/eval/` | SideEye 第一方的合成與高度脫敏黃金集案例（30 份），MIT。由 `internal/eval/case.go` 的 `//go:embed` 內嵌進 `cmd/sideeye`，供 `sideeye eval` 離線回測使用（2026-12-08 實測 darwin、windows、linux 三個 `cmd/sideeye` 成品皆含 30 份，`cmd/sideeye-web` 為 0 份）。不含第三方素材；公開衛生檢查涵蓋這些檔案，未命中個人路徑或私人信箱 |

本倉庫沒有 `package.json`、`package-lock.json`、`node_modules` 或 `adapters/` 目錄。

## 附錄 A：MIT License 標準文字

適用於本檔列為 `MIT` 的項目，各自的版權行見對應表格。

```
MIT License

Copyright (c) <年份> <版權持有人>

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## 附錄 B：BSD-3-Clause 標準文字

適用於本檔列為 `BSD-3-Clause` 的項目（含 `go-text/typesetting` 選用 BSD 的情況）。以下文字取自 `golang.org/x/sys` 的 `LICENSE`，版權行改為佔位。

```
Copyright <年份> <版權持有人>

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of <組織> nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## 附錄 C：ISC License 標準文字（Lucide）

```
ISC License

Copyright (c) 2026 Lucide Icons and Contributors

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
```

## 附錄 D：Apache License 2.0 與公有領域聲明

- `github.com/ebitengine/purego` 與 `egoist/mygo` 的 `internal/shader` 以 Apache License, Version 2.0 授權。全文隨各自的 `LICENSE` 檔提供，也可見 https://www.apache.org/licenses/LICENSE-2.0 。兩者都沒有 `NOTICE` 檔。
- SQLite 公有領域聲明的全文見 `modernc.org/sqlite` 模組的 `LICENSE-SQLITE`。
