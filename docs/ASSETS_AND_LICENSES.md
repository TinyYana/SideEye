# 素材、來源與授權總清冊

這份清冊記錄 SideEye 使用的每一類素材：從哪裡來、怎麼做出來、誰持有著作權、用什麼授權。它是素材與授權的單一入口，第三方聲明與逐模組授權在 [`THIRD_PARTY_NOTICES.md`](../THIRD_PARTY_NOTICES.md)，這裡只放速覽並指過去，不複製會漂移的版本表。

這是工程盤點，不是法律意見；發布二進位前仍應由維護者再審一次。

## 0. 盤點基準與方法

- 基準：`origin/main` 的 `11b7fc710f76ff11b38c810e149c83755757c023`，盤點日期 2026-12-08。
- 每一項記錄都來自 repo 檔案、`git log`、`gh pr view`（PR #7、#11、#14）、`gh api repos/<owner>/<repo>/license`，以及本機 Go module cache 內各模組真實的授權檔。沒有查得到的事實一律標示「未另行記載」，不補編。
- 重現指令集中在第 8 節。

## 1. 專案授權與總覽

SideEye 的程式碼、角色圖、分件、字符包、腳本與部署範本，除第 6 節列出的第三方內容外，皆以 MIT 授權釋出。授權檔是根目錄 [`LICENSE`](../LICENSE)：`Copyright (c) 2026 TinyYana`。貢獻者以 DCO 簽署，提交的內容也以 MIT 釋出（見 [`CONTRIBUTING.md`](../CONTRIBUTING.md)）。

| 類別 | 內容 | 來源 | 著作權與授權 | 進入哪個成品 |
|---|---|---|---|---|
| 原創角色差分圖 | 6 張 512×512 PNG 與 `character.json` | 第一方（影像生成工具依文字描述產出原畫，離線修整） | Copyright (c) 2026 TinyYana，MIT | 原生 `cmd/sideeye` 與 `cmd/sideeye-web` 皆內嵌 |
| Web 2D 動態分件 | 26 張 PNG 與 `keshin/model.json` | 第一方，衍生自同一張原畫；契約格式借鑑 Keshin2D | Copyright (c) 2026 TinyYana，MIT；借鑑的契約格式見第 3 節 | 只有 `cmd/sideeye-web` |
| TUI 半塊字符包 | `tui.json`（28×32，7 個姿態） | 第一方，由 6 張 PNG 經 `scripts/gen_tui.go` 離線轉換 | Copyright (c) 2026 TinyYana，MIT | `cmd/sideeye`（`tui-preview`）與 `cmd/sideeye-web` |
| Web 前端 | `web/` 的 HTML、CSS、JS 與 `favicon.svg` | 第一方手寫；色值取自 Radix Colors | MIT；色票上游見 `THIRD_PARTY_NOTICES.md` 第 2 節 | `cmd/sideeye-web`（`embed.FS`） |
| 字體、音效、影片、外部 CDN | 無 | 見第 5 節稽核 | 不適用 | 不適用 |
| 腳本與部署範本 | `scripts/`、`deploy/` | 第一方 | MIT | 不進執行檔 |
| 離線回測黃金集 | `internal/eval/testdata/golden/` 的 30 份 JSON | 第一方，合成與高度脫敏的案例 | MIT | 經 `internal/eval/case.go` 的 `//go:embed` 內嵌於原生 `cmd/sideeye`（供 `sideeye eval` 離線回測），不在 `cmd/sideeye-web` |
| 第三方 Go 依賴 | `go.mod` 6 個直接依賴與 13 個間接依賴 | 各模組上游 | 各自授權，逐項聲明在 `THIRD_PARTY_NOTICES.md` | 出現在哪個執行檔的建置依賴圖見該檔 4.1，是否留存於成品見該檔第 5、6 節 |

## 2. 原創角色圖（6 張差分與 `character.json`）

### 2.1 實際檔案

位置 `assets/characters/default/`，共 6 張 PNG，全部是 512×512、8-bit RGBA、非交錯（Q 版全身坐姿），合計 1,304,892 bytes：

| 檔案 | 位元組 | `character.json` 對應的狀態鍵 |
|---|---|---|
| `idle_open.png` | 218,396 | `calm` |
| `idle_blink.png` | 214,890 | `blink`、`sleep` |
| `talk_open.png` | 219,704 | `talk`、`alert` |
| `side_eye.png` | 216,571 | `side_eye` |
| `curious.png` | 219,093 | `curious` |
| `smug.png` | 216,238 | `smug` |

`character.json`（420 bytes）宣告 `schema: 1`、`id: default`、`name: SideEye`、`canvas: 512`、`skin: png`，並以 `frames` 把 8 個狀態鍵對應到上述 6 個檔案，`hold_ms` 為 `side_eye` 1500 與 `curious` 4000。

### 2.2 嵌入方式

`assets/embed.go` 有三個嵌入點：

- `Characters`：整個 `characters/default` 目錄（差分、`character.json`、`tui.json`、`keshin/` 分件與目錄內說明檔），給 `cmd/sideeye-web` 使用。
- `DefaultCharacter`：只含 `character.json` 與 `characters/default/*.png`（6 張差分），經 `DefaultPack()` 提供，是原生桌寵的開箱預設，也是外部 `--character` 載入失敗時的保底。
- `DefaultTUI`：只含 `tui.json`，給 `sideeye tui-preview`。

原生 `cmd/sideeye` 不含 `keshin/` 分件：2026-12-08 於 HEAD 重建 darwin/arm64 成品，`strings` 在 `cmd/sideeye` 找不到 `keshin/model.json`，在 `cmd/sideeye-web` 找得到。

### 2.3 來源與產製流程（已查證範圍）

可查得的紀錄：

- PR #11（`feat: add original SideEye character assets`）本文記載：「原畫以內建 ImageGen 依文字描述生成，沒有使用參考圖」，6 張差分與 26 張分件「由同一張原畫製作」。提示詞全文附在該 PR 本文，內容是英文的角色描述，並含「Create a new design without referencing existing characters or assets」。
- `assets/characters/default/README.md` 記載：設計為紫黑短髮、琥珀眼、薄荷色括號髮夾與淡紫連帽外套；原畫由影像生成工具依角色描述產出，無參考圖；差分與分件沿用同一張原畫，離線修整透明邊緣與五官，重組後匯出 6 張 PNG。
- 合入的提交 `ac42bfc` 說明為「100% original」、6 張像素對齊的 512×512 RGBA 差分。
- PR #14（`fix(pet): 內嵌預設原創 6 差分角色包並移除手搓向量角色`）把這 6 張差分設為原生預設與保底，並移除手繪向量角色。

查證不到的部分，這份清冊明確不填：

- 具體的產圖模型名稱與版本：PR、提交訊息與 repo 文件只寫「內建 ImageGen」或「影像生成工具」，沒有另行記載模型版本，所以不補。
- 離線修整所用的修圖軟體與逐步操作：只有上面的概述，沒有另行記載。
- 生成服務的使用條款對輸出再散布的限制：repo 內沒有記載查核結果，列為未驗證。

### 2.4 驗證

`bash scripts/verify-character-pack.sh` 會編譯並執行 `internal/pet` 的 `TestDefaultCharacterPack*` 與 `internal/tui` 的 `TestDefaultTUIPack*`。針對差分檢查（另有一組測試重組 26 張分件並驗證各表情與視線位移極值）：每個狀態鍵都有對應檔、尺寸為 512×512、可解碼為 RGBA8、輪廓與非臉部像素在各差分之間一致、頂部與左右留白落在 12% 至 15%、底部錨點不透明、沒有離散的剪影像素。PR #11 本文記載實測結果為 alpha 逐像素一致，左、上、右、下留白為 67、66、67、0 px。

### 2.5 著作權歸屬與授權

著作權歸屬主張：Copyright (c) 2026 TinyYana；授權：MIT，與根目錄 `LICENSE` 一致。需要說明的限制：原畫由影像生成工具產出，AI 生成內容的著作權保護範圍依法域而異，這份清冊只記錄維護者的歸屬主張與授權選擇，不構成法律意見。

## 3. Web 2D 動態分件（`keshin/`）

### 3.1 實際檔案

位置 `assets/characters/default/keshin/`：`model.json`（7,644 bytes，`schema: 1`、畫布 512×512）與 `parts/` 下 26 張 PNG，全部是 8-bit RGBA，寬 17 至 364 px、高 4 至 268 px，合計 252,174 bytes。`model.json` 的 `layers` 逐一登記 26 張的檔名、座標與尺寸，`base` 的繪製順序是 `hair_back`、`body`、`head`、`face_base`、`hair_front`，表情鍵有 `idle`、`blink`、`side_eye`、`curious`、`smug`、`alert`。

| 分類 | 檔名 | 張數 |
|---|---|---|
| 頭髮與身體 | `hair_back`、`hair_front`、`body`、`head`、`face_base` | 5 |
| 左眼（觀看者方向） | `left_iris`、`left_lid_closed`、`left_lid_narrow`、`left_lid_open`、`left_lid_wide`、`left_white_narrow`、`left_white_open`、`left_white_wide` | 8 |
| 右眼（觀看者方向） | `right_iris`、`right_lid_closed`、`right_lid_narrow`、`right_lid_open`、`right_lid_wide`、`right_white_narrow`、`right_white_open`、`right_white_wide` | 8 |
| 嘴型 | `mouth_closed`、`mouth_curious`、`mouth_open`、`mouth_side_eye`、`mouth_smug` | 5 |

### 3.2 來源與使用範圍

- 來源：衍生自第 2 節同一張 SideEye 原創原畫（PR #11 記載「由同一張原畫製作」），著作權與授權同第 2.5 節。
- 範圍：只供 Web 端使用。`cmd/sideeye-web` 內嵌完整目錄並由 `internal/web` 的角色包端點提供；原生 `cmd/sideeye` 沒有內嵌（第 2.2 節）。Web 端的分件合成器是 `web/skins.js`，為第一方手寫。

### 3.3 借鑑的契約與上游

`model.json` 借鑑 Keshin2D 系列的畫布尺寸、圖層順序與裁切座標表示法：

- [Keshin2D](https://github.com/rotejin/Keshin2D)：MIT，copyright (c) 2026 ろてじん
- [Keshin2D Unlimited](https://github.com/sa2kiryo/Keshin2D-Unlimited)：MIT，copyright (c) 2026 ろてじん 與 Kakko

授權與版權行已用 `gh api repos/<owner>/<repo>/license` 對照過，MIT 全文在 `THIRD_PARTY_NOTICES.md` 第 1 節。SideEye 的美術、動態參數與合成器設計是為 SideEye 自行製作。

### 3.4 明確不包含的內容

SideEye 沒有搬運或包含上游的 `usagi`、`akuma`、`PuruPuru` 原圖或任何專有美術，沒有複製上游程式碼，也沒有引入 MediaPipe。可重現的檢查：

- 追蹤檔：`git grep -niE 'usagi|akuma|purupuru|mediapipe' -- . ':!THIRD_PARTY_NOTICES.md' ':!docs/ASSETS_AND_LICENSES.md'` 沒有任何命中。
- 全部歷史的路徑：`git log --all --name-only --format= | sort -u | grep -iE 'usagi|akuma|purupuru|mediapipe|\.wasm|\.tflite|\.onnx'` 沒有任何命中。
- 程式引用：`git grep -niE 'keshin2d' -- '*.go' '*.js'` 沒有命中，即沒有程式碼檔或識別字來自上游。

PR #11 的提交說明也記載「zero third-party copyrighted images or mediapipe bundles」。

## 4. TUI 半塊字符角色包

### 4.1 實際內容

`assets/characters/default/tui.json`（45,670 bytes）：`schema: 1`、`id: default`、寬 28、高 32。28 是欄數，32 是像素列數，每個終端字元格以上半與下半兩個像素組成，所以實際佔 28 欄、16 列終端字元。姿態共 7 個：`idle_open`、`idle_blink`、`talk_open`、`side_eye`、`curious`、`smug`、`alert`，並以 `moods` 把 `calm`、`blink`、`sleep`、`talk`、`alert`、`side_eye`、`curious`、`smug` 對應到姿態。

### 4.2 產製方式

由同一組原創 6 張 PNG，經 `scripts/gen_tui.go`（`//go:build ignore`，執行 `go run scripts/gen_tui.go`）離線轉換：依固定的裁切參數（頂部 44、高 468、中心 256）降採樣為 28×32 格，再做髮夾與髮絲輪廓的修飾。`alert` 不是第 7 張 PNG，而是腳本以 `curious` 的警戒眼神搭配 `side_eye` 的嚴肅一字嘴，再把瞳孔收小並在右上角加一枚小警示徽記組合出來的。重跑腳本後 `tui.json` 逐位元組一致，轉換可重現。

### 4.3 使用方式與渲染技法

- 原生與終端：`internal/tui` 讀取驗證 `tui.json`，以 `▀`、`▄`、`█` 搭配 24-bit ANSI 前景與背景色（`38;2`、`48;2`）把一個字元格畫成上下兩個像素，供 `sideeye tui-preview` 使用。
- Web：`web/sprite.js` 讀取同一份 `tui.json`，在瀏覽器以相同半塊字元與等寬字體渲染，是 Web 的「TUI 字符」模式。
- 技法參考：終端用 Unicode Block Elements 的半塊字元加 truecolor 做雙像素的常見做法。沒有複製任何第三方圖素或角色。
- 著作權與授權：Copyright (c) 2026 TinyYana，MIT。

## 5. 字體、圖示、音效、SVG 與外部資源稽核

每項結果都附重現方式（第 8 節）。

### 5.1 字體

- 內嵌或載入的字體檔（`.ttf`、`.otf`、`.woff`、`.woff2`、`.ttc`）：無。追蹤檔裡沒有任何字體檔。
- Web 的字體堆疊全部是系統字體，沒有 `@font-face`：`--font` 為 `-apple-system, BlinkMacSystemFont, "PingFang TC", "Noto Sans TC", "Microsoft JhengHei UI", "Segoe UI", system-ui, sans-serif`；`--mono` 為 `ui-monospace, "SF Mono", Menlo, Consolas, "Noto Sans Mono CJK TC", monospace`；另有一處等寬堆疊 `"SF Mono", Menlo, Monaco, Consolas, ui-monospace, monospace`。
- 原生 GUI：使用 `mygoui` 的系統字體預設，SideEye 沒有註冊任何字體；`mygoui` 自帶的 Cal Sans 字體套件沒有被匯入，三個平台的成品中都沒有它的符號（`THIRD_PARTY_NOTICES.md` 第 6 節）。
- 結論：無內嵌或外部字體檔。

### 5.2 圖示、圖片與 SVG

- 追蹤的圖片檔共 33 個：32 個 PNG 都在 `assets/characters/default/`（6 張差分與 26 張分件），另有 1 個 `web/favicon.svg`。沒有 JPG、WebP、GIF、ICO 或其他 SVG。
- `web/favicon.svg`：第一方手寫的 32×32 SVG，深色圓角方塊上有兩個白色橢圓眼白、兩個深色瞳孔圓與右上角一個青色圓點，是抽象的「旁觀之眼」標記。它含有眼睛形狀，但沒有人物、頭髮、五官其餘部分或臉部輪廓。它在 PR #7 的提交 `b7b1b39` 加入，沒有第三方來源。
- `web/` 的 HTML 與 JS 沒有 inline `<svg>`，也沒有 `createElementNS`、`data:image` 或圖示字體。介面的控制元件與狀態點用 CSS 邊框、圓角與色塊繪製，是第一方手寫的 UI 標記。
- 原生 GUI：`mygoui` 依賴圖中有 Lucide 圖示套件，但 SideEye 程式沒有呼叫圖示 API，成品中也沒有圖示符號（`THIRD_PARTY_NOTICES.md` 第 5.3 節）。桌寵與 Detail Card 的圖像只有第 2 節的 6 張 PNG；極端無圖邊界下的 `OrbRenderer` 是程式繪製的同心圓，不含五官或人形。
- 色票：色值取自 Radix Colors（MIT），只抄錄色值，沒有引入函式庫（`THIRD_PARTY_NOTICES.md` 第 2 節）。

### 5.3 音效與影片

無。追蹤檔裡沒有 `.mp3`、`.wav`、`.ogg`、`.m4a`、`.mp4`、`.webm`、`.mov`，`web/` 與 `internal/`、`cmd/` 的原始碼也沒有 `Audio`、`AudioContext`、`<audio>`、`<video>` 的使用。

### 5.4 第三方前端套件與外部 CDN

無（零第三方前端套件、零外部 CDN）。`web/` 是純原生 HTML、CSS 與 Vanilla JS：`index.html` 只引用同源的 `/styles.css`、`/favicon.svg` 與 7 支同源腳本，原始碼中沒有 `http(s)://` 外部位址（`favicon.svg` 的 XML 命名空間宣告除外）、`@import`，也沒有 `package.json`、鎖檔或 `node_modules`。伺服器回應的 Content-Security-Policy 為 `default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'`（`internal/web/server.go`），且 `internal/web/server_test.go` 斷言頁面不含 `fonts.googleapis.com`、`cdn.jsdelivr.net`、`unpkg.com`。

### 5.5 執行期可選的外部 API

SideEye 在使用者或營運者自行配置金鑰與端點時，才會呼叫 OpenAI-compatible 的 LLM API；`cmd/sideeye` 與 `internal/web` 共用 `internal/provider` 的預設值 `https://api.openai.com/v1` 與 `gpt-6-luna`，可用 `LLM_BASE_URL`、`LLM_MODEL` 覆寫，`sideeye-web` 在未設定 `LLM_API_KEY` 時只啟用免金鑰劇本回放。這是執行期的服務呼叫，不是內嵌素材，金鑰只存在環境變數或本機設定，不進版控。

## 6. 第三方契約借鑑與依賴速覽

下表只放版本與授權的速覽，數字以 `go.mod` 為準。逐項上游、SPDX、版權行與授權全文位置，以及依平台的連結矩陣，都在 [`THIRD_PARTY_NOTICES.md`](../THIRD_PARTY_NOTICES.md) 第 3、4、5 節。

| 直接依賴 | 版本 | SPDX |
|---|---|---|
| `github.com/BurntSushi/toml` | v1.5.0 | `MIT` |
| `github.com/Cyenoch/mygoui` | v0.3.1 | `MIT` |
| `github.com/ebitengine/purego` | v0.11.3 | `Apache-2.0` |
| `github.com/egoist/mygo` | v0.11.1 | `MIT` |
| `golang.org/x/sys` | v0.50.0 | `BSD-3-Clause` |
| `modernc.org/sqlite` | v1.64.0 | `BSD-3-Clause` |

間接依賴 13 個，授權為 `MIT`（4 個）、`BSD-3-Clause`（8 個）與 `Unlicense OR BSD-3-Clause`（1 個）。依賴的程式碼轉譯與嵌入資料帶有額外授權（SQLite 公有領域、musl 的 MIT、GCC 與 glibc 與 Apple 標頭的生成檔檔頭、Windows 目標的建置依賴圖有 Public Suffix List（MPL-2.0），但實測未留存於成品，另有 `purego` 自 Go 移植檔案的 BSD-3-Clause），完整例證見 `THIRD_PARTY_NOTICES.md` 第 5 節與 [`MYGO_SPIKE_NOTES.md`](MYGO_SPIKE_NOTES.md) 第 9.3 節。

非 Go 的內容：`deploy/` 的 systemd 與 nginx 範本、`internal/setup/omp_extension.ts`、`scripts/` 與黃金集 JSON 都是第一方檔案，MIT。其中只有 `omp_extension.ts`（`go:embed`）與黃金集 JSON（`go:embed`，30 份，2026-12-08 實測三個平台的 `cmd/sideeye` 都含，`cmd/sideeye-web` 不含）會進原生執行檔，`deploy/` 與 `scripts/` 不進；`omp_extension.ts` 只匯入 `node:` 內建模組，沒有 `package.json`；CI 用到 `actions/checkout@v4` 與 `actions/setup-go@v5`（MIT，只在 CI 執行）。本倉庫沒有 `adapters/` 目錄與任何 npm 依賴。

## 7. 未驗證與限制

- 產圖模型的具體名稱與版本、離線修整所用軟體：未另行記載（第 2.3 節）。
- 影像生成服務的使用條款對輸出的限制：未查核。
- AI 生成素材在各法域的著作權地位：不在本清冊判斷範圍。
- 「成品中沒有圖示或字體符號」的結論，範圍限於 HEAD 當下用 `go build`（`CGO_ENABLED=0`）建出的 `cmd/sideeye`（darwin/arm64、windows/amd64、linux/amd64）與 `cmd/sideeye-web`（darwin/arm64）；依賴升版後須重做。
- `mygoicons` 的 Lucide 圖示，上游自述「確切的上游修訂未能獨立確認」（`THIRD_PARTY_NOTICES.md` 第 5.3 節）。
- 依賴轉譯生成檔裡的授權例證不保證涵蓋全部，見 `MYGO_SPIKE_NOTES.md` 第 9.3 節的說明。

## 8. 重現指令

```sh
# 角色圖尺寸與色深
file assets/characters/default/*.png assets/characters/default/keshin/parts/*.png
# 角色包與字符包驗證
bash scripts/verify-character-pack.sh
# 字符包可重現：重跑後 tui.json 應無差異
go run scripts/gen_tui.go && git diff --exit-code assets/characters/default/tui.json
# 字體、音效、影片、圖片、套件檔盤點
git ls-files | grep -iE '\.(ttf|otf|woff2?|ttc|mp3|wav|ogg|m4a|mp4|webm|mov|svg|ico|jpe?g|webp|gif)$'
git ls-files | grep -E 'package(-lock)?\.json|node_modules'
git grep -nE '<svg|createElementNS|data:image|@font-face|@import|https?://' -- web ':!web/favicon.svg'   # 應無輸出
# 依賴版本與實際連結的模組
go list -m -f '{{.Path}} {{.Version}} {{.Indirect}}' all | head -40
CGO_ENABLED=0 go list -deps -f '{{if .Module}}{{.Module.Path}}{{end}}' ./cmd/sideeye | sort -u
# 授權檔（在 $(go env GOMODCACHE) 內逐模組讀取）
go list -m -f '{{.Path}} {{.Dir}}' github.com/egoist/mygo
```
