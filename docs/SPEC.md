# SideEye 規格書 v0.2.1

狀態：草案，待維護者核准。本文把 v0.2 定案內容與 4 項工程補丁整合成單一來源。
標記「待實測」的內容來自推測或尚未向上游核對，尚未實測；依賴的實測結果見 `MYGO_SPIKE_NOTES.md`。

## 1. 定位與邊界

SideEye 是跨 Agent、零阻斷、極低資源消耗的認知旁觀者（Cognitive Observer）。對標 Claude Code 官方外掛 `cc-plugin-you-should-know`，並加上原生桌寵（Neuro-sama 式微表情與吐槽節奏）作為周邊視覺通道。同一份程式另規劃公開 Web Demo 體驗殼，架構見 `ARCHITECTURE.md`。

目前進度：`sideeye version`、`emit`（含有上限的 stdin 與 HTTP 轉發）、`serve`（預設無 GUI 的常駐實例）、`setup`（Codex hooks、Claude Code `settings.json` hooks 與 OMP 擴充的非破壞式冪等掛載）、`tui-preview`（終端半塊字符預覽）與 `ledger`（專案決策帳本查詢與匯出）、本機事件協定與伺服器、JSONL 增量讀取、Codex、OMP 與 Claude Code 上游輸入的正規化、`internal/jsonx`、`internal/audit`、`internal/pipeline`、`internal/provider`、`internal/observer`（Stage 1/2、Layer 2 Gate、Layer 3 Critic）、`internal/eval` 與 `sideeye eval`（Layer 4 離線黃金集回測）、`internal/pet` 的契約型別、`CharacterRenderer` 表現層（`SpriteRenderer` 與極端無圖邊界 `OrbRenderer`）、無頭視窗控制器與焦點守衛、`internal/gui`（mygo 與 mygoui 綁定的桌寵視窗與 Detail Card）、`internal/ledger`（四個回饋出口、Shadow ADR 匯出與 Harness 反哺草稿的決策帳本）、`internal/tui`、公開 Web 體驗殼（`cmd/sideeye-web`、`internal/web`、`web/`，含 Keshin 2D 前端接線）、依賴探針 `internal/spike/uiprobe` 與 macOS 視窗 Spike `internal/spike/windowprobe`（實測結果見 `MYGO_SPIKE_NOTES.md` 7.5）已實作。桌寵與 Detail Card 的邏輯都有無頭單元測試，有頭的實機驗證（雙視窗、焦點歸還、截圖、記憶體與 FPS）尚未執行，一律標為待實測。公開 Web 體驗殼目前只有無頭測試：後端的 `httptest` 測試，以及 `internal/web/static_test.go` 的 `TestWebHeadlessDOMBehavior`（用 node 與假 DOM 載入 `web/sprite.js`、`skins.js`、`pet.js`、`drawer.js` 檢查前端邏輯，沒裝 node 時跳過），瀏覽器目視與公開部署待實測；Windows 11、真實模型（`eval --live`）與 Claude Code 實機 hook 聯調（見 5.3.1）同樣待實測。

公開 Web 即時測試的限制如下。

- Linux 正式環境設定 `SIDEEYE_WEB_REQUIRE_BWRAP=true`，以 `--check-env` 檢查執行檔。預設依序找 `/usr/bin/bwrap` 與 PATH，也可指定 `SIDEEYE_WEB_BWRAP_BIN`。預設未強制時仍會使用偵測到的 bwrap。未安裝時只適合本機開發。版本檢查無法證明 namespace 權限，部署時仍須實測。只隔離 `go test`，執行器 `omp` 仍在宿主上執行。
- `run_tests` 先以 JS 和 `--check-go-sandbox` 檢查原始碼。模組首段限 `sandbox` 或含點的網域，避免冒用標準庫名稱。工作區含目錄最多 300 項，單檔 256 KiB，合計 2 MiB。每個 session 獨用可寫的 Go 快取，首次使用時複製範例預熱結果。即時執行器每五分鐘清理過期會話與失去擁有者的舊工作目錄。工作區配額不涵蓋編譯快取，部署時仍須限制磁碟用量。
- 模型金鑰優先取自 `LLM_API_KEY`，未提供時讀取 `$CREDENTIALS_DIRECTORY/llm_api_key`。主程序啟動時清除金鑰環境變數。模型代理保留上游 HTTP 錯誤狀態與 `Retry-After`，以固定 JSON 取代錯誤內容。


### 1.1 雙訊號

| tag | 作用 |
|---|---|
| `you_should_know` | 補齊使用者缺的底層概念與心智模型 |
| `heads_up` | 揭露主 Agent 未明說的隱性決策、代價或跳過的驗證 |

每則訊號帶決策歸屬 `attribution`：`user`、`main_agent`、`shared`。歸屬決定 Detail Card 怎麼措辭（誰該回頭看這件事），也決定 Harness 反哺時要改誰的規則。

### 1.2 Non-Goals

- 不做權限審批與同步阻斷。SideEye 永遠唯讀、no tools，任何 hook 路徑都不得延遲或改變宿主 agent 的行為。
- 不污染主對話上下文。SideEye 不向主 Agent 注入任何文字。
- 桌面版不引入 Electron、常駐 WebView 或內建 AI 切圖依賴。
- 不改寫使用者或主 Agent 的檔案。寫入範圍只有 `~/.sideeye/`、使用者明確指定的匯出目錄，以及唯一的例外：使用者主動執行 `sideeye setup` 時，非破壞式地寫入各 adapter 的設定檔（見 5.2、5.3）。其他任何命令與常駐模式都不寫 adapter 設定。

### 1.3 資源預算

| 項目 | 目標 | 狀態 |
|---|---|---|
| 待機記憶體 | 小於 50 MB，口徑為 Activity Monitor 的 `phys_footprint`（`ps` 的 RSS 含 Metal、AppKit 的共享映射頁，只供參考） | macOS 已實測：M1 Spike 待機 31 至 32 MB（peak 36 至 39 MB）、呼吸動畫 39 MB、開卡 34 至 39 MB，達標；Windows 11 待實測。M2 實機：Sprite 模式起始 49 MB、切過 `curious` 與 `alert` 後 55 MB，超標；Sprite 已改為按需解碼且常駐至多 2 張，並將原創 6 差分內嵌為預設與保底（PR #14，已合入 `main`），複測 `phys_footprint` 為 43.3 至 49.96 MB，達標但餘裕極小（細節與兩組數字的口徑差異見 `ARCHITECTURE.md` 4.2） |
| 待機畫面更新 | 事件驅動，或 15 至 20 FPS | macOS 待機已實測為事件驅動（CPU 0.0%、FPS 0）；呼吸動畫實測 60 FPS、平均 CPU 8.6%，M2 須把 `AnimationFrame()` 節流到 15 至 20 FPS；Windows 11 待實測 |
| 動畫與互動 | 60 FPS，結束後降回待機 | macOS 呼吸動畫已實測 60 FPS；拖曳 FPS 與結束後降回待機待實測 |
| `sideeye emit` 單次耗時 | 數毫秒，無 GUI 初始化 | 本機無常駐實例時 p50 6.4 毫秒、p95 8.8 毫秒（60 次，main 分支基線 4.7 與 6.1 毫秒；差異來自連結 mygo 後的套件初始化，GUI 未啟動）；Windows 與有常駐實例的情況待實測 |

## 2. 單一純 Go 執行檔與超薄 Adapters

### 2.1 子命令

| 命令 | 作用 |
|---|---|
| `sideeye` | GUI 常駐模式：本機事件伺服器、審查管線、桌寵與 Detail Card。`--no-gui` 退回純伺服器 |
| `sideeye emit --source <name> --event <type>` | 無 GUI，數毫秒內結束。事件由旗標識別，不等待 `stdin` EOF；M1 起再有上限地讀 `stdin` 轉發給本機常駐實例 |
| `sideeye serve` | 預設無 GUI 的常駐實例（CI、遠端與測試用）。加 `--pet` 等同裸 `sideeye` |
| `sideeye eval` | 離線黃金集回測，`--live` 才切真實模型（待實測） |
| `sideeye tui-preview` | 以終端 24-bit 半塊字符預覽內嵌預設或 `--character` 指定的角色（`--pose`、`--mood`、`--all`），不開視窗 |
| `sideeye ledger` | 查詢與匯出專案決策帳本：列出、Shadow ADR、AGENTS.md 草稿，見第 6 節；不啟動 GUI 與常駐實例 |
| `sideeye doctor` | 一秒自檢，只讀：常駐桌寵（`runtime.json` 加 `GET /v1/health`）、Codex 與 Claude Code 的 hooks 必要事件逐一核對（Codex 的 SessionStart、UserPromptSubmit、PostToolUse、Stop，Claude Code 另加 SessionEnd），並嚴格驗證每筆命令：整條命令完整切成 argv，任何位置的引號沒有閉合都算語法錯誤，未引用的換行、`;`、`|`、`&`、`<`、`>`、反引號與 `$`（PowerShell 只放行最開頭的 `& ` 呼叫運算子）也算，結構必須恰為「執行檔 emit --source <來源> --event <事件>」加安裝時附的固定尾段，`--` 之後的旗標、多餘參數與放錯位置的旗標都算異常，且 `--source` 與 `--event` 必須是該事件對應的值（例如 Stop 必須送 `stop`），缺哪個或寫錯哪個就點名、OMP 擴充是否安裝，且 hook 指向的 `sideeye` 存在可執行、模型後端解析結果（診斷輸出只含欄位名稱與固定診斷碼，不印金鑰，也不回顯任何設定值、路徑或 CLI 輸出；錯誤只認固定白名單，其餘一律印 `provider_error`）；常駐存活時預設再 `POST /v1/notify-test` 請桌寵側目並冒出確認便箋（`--ping=false` 跳過）。`--llm` 實際呼叫一次模型量秒數。全部正常 exit 0，有項目要處理 exit 1 |
| `sideeye setup` | 安裝掛載。使用者主動執行才寫 adapter 設定（1.2 的唯一寫入例外），冪等且非破壞式 |
| `sideeye version` | 版本 |

常駐旗標（`sideeye` 與 `sideeye serve` 共用）：

| 旗標 | 作用 |
|---|---|
| `--pet` | 啟動桌寵 GUI。裸 `sideeye` 預設已開 |
| `--no-gui` | 只跑事件伺服器與審查管線。`serve` 預設如此 |
| `--character <dir>` | 角色包目錄。缺省直接使用內嵌原創預設角色包（6 張 512×512 PNG）；外部角色包載入失敗會退回內嵌預設角色包並在 stderr 說明原因 |
| `--notes-dir <dir>` | 「歸檔」匯出 Markdown 的目錄，預設 `SIDEEYE_HOME/notes` |
| `--regressions-dir <dir>` | 「誤報」匯出回歸候選的目錄，預設 `SIDEEYE_HOME/regressions` |
| `--runtime`、`--socket`、`--db`、`--review-every`、`--sensitivity` | 同 M1：runtime.json 路徑、UDS 路徑、資料庫路徑、Stage 2 預設步數，以及介入靈敏度（`conservative` 關閉日常回合點評、`balanced` 預設、`proactive`） |

`--pet` 與 `--no-gui` 並用是用法錯誤，exit 2。GUI 模式的 `app.Run` 佔用 main goroutine，事件伺服器與審查管線在背景 goroutine；結束訊號由 mygo 處理，收尾順序為停止事件迴圈、關閉伺服器、關閉資料庫與帳本。

`emit` 的硬性契約：

- 任何情況（常駐實例沒開、token 失效、逾時、旗標錯誤、輸入亂碼）都 exit 0。
- 只有 `--source codex --event stop` 輸出 `{"continue":true}`；其他來源與事件 stdout 一律空白，避免宿主把 stdout 注入對話。
- 不依賴 `stdin` 關閉。宿主送完 JSON 後不一定關閉寫端，等 EOF 會讓 hook 卡住。M1 加入 `stdin` 轉發時，必須有大小上限與讀取逾時，且逾時後照樣 exit 0。骨架已實作以上行為並有回歸測試（寫端保持開啟時仍立即退出）。M1-A 的轉發上限為 256 KiB、總期限 100 ms，HTTP 轉發上限 150 ms；收到完整 JSON 就繼續，超過上限或逾時視為無 payload，照樣 exit 0。

### 2.2 UI 框架

純 Go、無 cgo，原生 GPU 繪製：`github.com/egoist/mygo`（視窗、事件、動畫）加 `github.com/Cyenoch/mygoui`（元件）。實測版本與符號見 `MYGO_SPIKE_NOTES.md`。

重要實測結論：mygo 與 mygoui 要求 `go 1.27.3`，`go.mod` 因此固定在 1.27.3。mygoui 只提供元件，視窗一律由 `mygo.NewWindow` 建立。

### 2.3 【補丁 #3】雙視窗架構

- 桌寵視窗：透明、無框、置頂的小窗，只含桌寵本體與短氣泡。
- Detail Card 視窗：點擊才開啟的獨立 mygo 視窗，無框（`Frameless`、`CornerRadius`）的懸浮 popover，內容用 mygoui 元件，採用 `WindowOptions.Panel`（macOS 實測，見下）。預設只露出狀態列、標題與說明，查證與證據收在折疊列，展開時卡片底緣不動、向上延展。需要分開兩件事：

  - app 啟用：mygo v0.11.1 文件指出，在 macOS 上顯示或聚焦 Panel 不會啟用 app，使用者原本的 app 仍是啟用中的 app。
  - 鍵盤焦點：同一段文件說明 Panel 會取得鍵盤（`showing or focusing it gives it the keyboard`），隱藏時才把鍵盤還給原本的 app。所以點開 Detail Card 後，使用者的打字會進到卡片，不會留在原本的終端機。

  這對零阻斷是真實成本，設計上只有使用者主動點開卡片時才會發生。macOS 實測（`MYGO_SPIKE_NOTES.md` 7.5）結果：

  - 預設 `Panel` 開卡期間前景維持原 app；關掉 `Panel` 對照會搶走前景，所以桌寵與卡片必須用 `Panel`。
  - 桌寵視窗仍會短暫取得鍵盤：`ShowInactive()` 之後約 12 毫秒、Esc 與關閉鈕關卡之後都會出現 `pet.focus`。以前景 app 判斷鍵盤歸屬不可靠，現有 mygo 行為下必須有守衛（`-pet-guard`）把鍵盤還給原 app；Esc、關閉鈕、點外部、按住拖曳四條路徑都已驗證能還回。其中「按住拖曳」是早期 `windowprobe` spike 的驗證項；目前原生桌寵採右下角貼底固定配置，不開放拖曳懸空，M2 實機驗證的四條路徑是 `×`、`Esc`、點外部失焦與回饋鈕。
  - 代價：守衛的 `Hide()` 加 `ShowInactive()` 造成肉眼可見的閃爍，約 250 至 284 毫秒，加上約 0.36 秒的焦點交接空窗。目前接受，列為 M2 優化項，或改走上游 PR（讓視窗可設不取 key window）。
  - Windows 11 的鍵盤目標與焦點歸還待實測。

分離的理由，依實測程度排列：

1. 兩者的鍵盤需求相反。桌寵設計上不持有鍵盤（以 `ShowInactive` 顯示，實測仍會短暫取得，由守衛歸還）；Detail Card 要接 `Esc`、內容區可捲動、標題與說明可選取文字，所以點開時 `Panel` 會取得鍵盤。`Panel` 的啟用與鍵盤行為已由 mygo 文件確認，實測結果見上。
2. 桌寵視窗保持小尺寸，輸入區域只需覆蓋角色與氣泡，Detail Card 的大面積內容不會參與穿透計算。
3. 最初的設計假設是「單視窗動態改 `SetInputRegion` 在 Windows 11 與 macOS 會有 DWM 殘影與焦點問題」。此假設與 mygo 文件相左：macOS 實測未見殘影（背景完全透明、圓外點擊穿透、呼吸模式同樣成立，見 `MYGO_SPIKE_NOTES.md` 7.5），Windows 11 的 DWM 殘影仍待實測。`SetInputRegion` 文件明確以桌寵為使用情境，並說明 macOS 與 Windows 不裁切輸入形狀，而是在指標進出區域時整窗切換接收或穿透滑鼠（Windows 以 15.6 ms 時脈輪詢）。因此雙視窗的主因改為上面第 1、2 點，Windows 11 的 DWM 殘影是否存在待補測確認。

M2 的接線（無頭邏輯已有單元測試，有頭行為待實測）：

- 氣泡畫在桌寵視窗內，不另開第三個視窗：視窗是 `320×256` DIP，角色在右下 `160×160`，氣泡在上方。輸入區域是角色輪廓（頭部橢圓以 4 DIP 橫條近似，加身體矩形）聯集氣泡矩形（只在氣泡可見時），氣泡出現、消失或矩形變動（隨文字寬度與進場位移）時重設 `SetInputRegion`；退場淡出中的氣泡只是殘影，不計入輸入區域，點擊穿透。
- 游標微追隨取 `mygo.Screen.CursorScreenPoint()`，因為穿透區外收不到指標事件。取樣頻率跟隨待機幀率；Windows 11 的游標座標與 DPI 換算待實測。
- 點擊角色或氣泡開卡，並視為「看過」：桌寵本地與審查管線的 mood 一起回到 Lv.0（`Pipeline.Ack`）。
- 焦點歸還統一走 `Controller.CardClosed`，Esc、關閉鈕、點外部失焦、回饋按鈕四條路徑相同：卡片隱藏後若桌寵持有鍵盤，立即 `Hide` 再 `ShowInactive`。桌寵自己取得鍵盤時由 `FocusGuard` 處理，邏輯由 `windowprobe` 的 `guard` 原樣移植並保留測試（延遲 300 毫秒登記、60 毫秒後判斷、按住中重排）。Spike 本身保留到實機驗證後再清理。
- 鍵盤歸還與守衛閃爍（2.3 前述的 250 至 284 毫秒）在新架構下是否改善，待另一台機器實測。

透明、無框、置頂視窗加 `SetInputRegion` 的最小 Spike 已在 macOS 完成（`internal/spike/windowprobe`）：背景完全透明、區域外點擊穿透到後方視窗、無殘影、待機 CPU 0.0%。Windows 11 的同一組項目與 15.6 ms 輪詢造成的閒置 CPU 待補測，結果要列進 1.3 的預算表。`internal/spike/uiprobe` 與 `windowprobe` 保留到 M2 正式落地後統一清理。

### 2.4 表現層 `CharacterRenderer` 與兩段式渲染路線

表現層與視窗生命週期、檔案系統、時鐘完全解耦，定義在 `internal/pet`：

```go
type CharacterRenderer interface {
    Name() string
    Render(in RenderInput) Frame
}
```

輸入 `RenderInput`：`Mood`、`Talking`（氣泡顯示中，嘴型照節奏開合）、游標座標 `Pointer`／`HasPointer`（512 畫布座標）、`Delta`（距離上一次繪製的幀間隔）、`ReduceMotion`、`Sleeping`、`Accent`（`OrbRenderer` 在極端無圖邊界下 `alert` 狀態的語意色）。輸出 `Frame` 含純資料的繪製指令 `Ops`（整張差分圖，或極簡狀態圓標所需的圓形填色與外框 `OpRect`）、下一次排程間隔 `Next`、靜止幀的延後上限 `Defer` 與供 GUI 同步丟棄 CPU 位圖快取的差分名稱 `Retain`。`Next` 為 0 時視窗停止排程，繪製色票由 GUI 解析。

規則：

- renderer 不碰 mygo、不讀時鐘。時間只由 `Delta` 推進，單次最多 250 毫秒，視窗被遮蔽很久後不會一次跳過整段動畫；測試不需 `sleep`。
- 動畫量由共用核心提供：呼吸（垂直縮放 1.0 至 1.015，週期 3.6 秒）、眨眼（隨機 3 至 7 秒，閉 90 毫秒開 120 毫秒）、mood 淡入 120 毫秒、升到 Lv.2 以上時彈跳 350 毫秒、說話時嘴型週期 320 毫秒、瞳孔朝游標指數平滑（時間常數 120 毫秒）。`ReduceMotion` 停止呼吸與彈跳、mood 直接切換、瞳孔直接到位，眨眼保留。
- `Next`：彈跳、mood 淡入與說話期間 16 毫秒（約 60 FPS），眨眼 33 毫秒（約 30 FPS），待機呼吸與游標追隨 56 毫秒（約 18 FPS，落在 15 至 20 FPS 預算內），減少動態時睡到下一次眨眼，`Sleeping` 為 0。`Controller` 另把 `side_eye`、`curious` 的自動降級時間點併入 `Next`，事件驅動也不會漏掉降級。
- 實際 FPS、CPU 與 `phys_footprint` 待實機量測，目前只有排程決策的單元測試（20 秒模擬的待機幀率落在 15 至 20 FPS）。

兩段式渲染路線：

1. 現行預設與保底：`SpriteRenderer`。開箱預設（不帶 `--character`）與外部角色包載入失敗保底，皆由 `assets.DefaultPack()` 載入內嵌的原創 6 張 `512×512` 差分 PNG（含 `character.json` 的 `talk` 與 `smug` 鍵，見 `DESIGN_SYSTEM.md` 第 6 節；不含 `keshin/` 分件），mood 之間 crossfade 120 毫秒，呼吸、彈跳與游標微追隨用整張圖的位移與縮放完成。使用 `--character <dir>` 可覆寫為外部角色包。`pet.LoadRenderer` 永遠回傳可用的 renderer：外部目錄缺失、`character.json` 不合法、任一張 PNG 缺失、損壞、截斷或尺寸不符，都整套退回內嵌預設角色包並回傳原因，不 panic，也不在待機時重試。啟動驗證逐張解碼且不保留像素。繪製時按需解碼、最多同時常駐 2 張（以原創 8-bit RGBA8 格式計，2 畫格 CPU 解碼像素合計估算上限約 2 MiB；若外部提供更高位元深度如 RGBA16 PNG 則相應放大），GUI 依 `Frame.Retain` 同步丟棄其餘 CPU 側 `Bitmap` 快取（畫過兩次後呼叫 `ReleasePixels` 釋放 CPU 像素拷貝），底層 GPU 紋理則由 renderer 透過 `sweep`（每 120 幀掃描、超過 240 幀未繪製）或視窗閒置 `trim` 延後回收（見 `MYGO_SPIKE_NOTES.md` 第 10 節）。僅在執行中 PNG 解碼失敗或內嵌預設角色包亦不可用的極端無圖邊界，才永久退回極簡深色 Radix 狀態圓標 `OrbRenderer`（以等比縮放呼吸維持正圓比例，只繪製圓形底＋mood 狀態外環與色點，不繪製任何五官或人形輪廓，見 `DESIGN_SYSTEM.md` 第 8 節）。修復後的整體記憶體與待機 CPU 待實機複測。
2. 分件路線：預設角色包內的 `keshin/model.json` 與 `parts/*.png` 定義共同畫布、分件座標與狀態覆寫。Web `KeshinRenderer` 可依 [角色包說明](../assets/characters/default/README.md) 接線，載入失敗可用相同表情的整圖差分。角色包契約參考 Keshin2D 的公開格式，授權見 [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md)。原生 GPU 分件路徑仍規劃中。常駐端不得引入 WebView、攝影機追蹤或本機 AI 切圖模型。

## 3. 雙階段審查管線

模型：`gpt-6-luna`，經 OpenAI-compatible 抽象呼叫，預設端點 `https://api.openai.com/v1`。端點、模型與金鑰分別用中性的 `LLM_BASE_URL`、`LLM_MODEL`、`LLM_API_KEY` 設定，可指向任一 OpenAI-compatible 服務；實際可用模型名稱與推理參數以供應商當期文件為準（見 3.2）。

### 3.1 階段

| 階段 | 觸發 | 推理強度 | 輸出 |
|---|---|---|---|
| Stage 1 | `prompt_submit`，非同步 | 低 | 最多 3 項內部 Watchlist。預設不彈氣泡，高風險時桌寵切 `side_eye` 微表情 |
| Stage 2 | 累積 N 步（預設 6）或 `turn_stop` | 高 | 依 5.2 的串流規則增量讀 Transcript，核對 Watchlist，掃描隱性決策與盲點，輸出下列 JSON |

Stage 2 輸出欄位：`status`、`murmur`（可選，僅 `silent` 時使用）、`tag`、`attribution`、`severity`、`mood`、`topic_key`、`hook_line`、`title`、`explain_md`、`verify_action`、`evidence[]`、`resolved_watchlist_ids[]`。型別與驗證見 `internal/observer/schema.go`：

- 雙層漸進存在感（零額外 LLM 呼叫）：
  - 第 1 層（日常回合點評 `Companion Murmur`）：`status` 為 `silent` 時完全向後相容純 `{"status":"silent"}`，另可於同一輪 `turn_stop` 回應中附帶可選 `murmur`（繁體中文最多 24 字、不帶句尾句號、過濾萬用罐頭空話）與非告警 `mood`（`calm`）。`murmur` 只在 `turn_stop`、本輪無真風險且無未讀提醒／開啟中的 Detail Card、且靈敏度非 `conservative` 時彈出約 4.5 秒輕量自動淡出氣泡，無警告點、不可點開卡片、不進風險帳本、不計入 `sideeye eval` 告警陽性；回合中（`prompt_submit`、`tool_step`）只維持安靜微表情，絕不在工具步驟中途洗版。
  - 第 2 層（真風險抓包 `Alert`）：`status` 為 `signal` 必須通過逐字證據閘門、靈敏度與 Critic 才出聲；氣泡 `hook_line` 承載角色語氣，Detail Card 的 `title` 與 `explain_md` 保持 3 秒決策白話事實。
- `signal` 必須有至少一筆 `evidence`（含逐字 `quote`），`heads_up` 另需 `verify_action`，`hook_line` 上限 40 字。
- `mood` 與桌寵 4 級 mood（`calm`、`side_eye`、`curious`、`alert`）同一組列舉，由 `internal/pet` 擁有。

### 3.2 【補丁 #2】Append-Only 不可變前綴

目標是靠不可變前綴盡力最大化 KV Context Cache 命中率（best-effort）。命中與否由供應商決定，不能當成保證，成本與延遲預算不得依賴它。

- 稽核日誌每一步渲染成文字後寫入 SQLite（`steps.rendered`）並永久鎖死，之後只讀取，不重新格式化。改渲染邏輯只影響新步驟。
- 呼叫順序固定：系統提示、稽核日誌 STEP 1 至 k（只往後 append）、變動段。Watchlist 與本次指令一律放最尾端。
- Stage 1 與 Stage 2 的系統提示不同，各自維護前綴，不共用快取。
- Provider 層獨立處理推理強度映射，上層只表達 `effort: low | high`（Stage 1 為 `low`，Stage 2 為 `high`）：
  - 上層只用概念檔位（`low`、`high`，另可擴充 `max`），不寫死任何供應商的數值。
  - 實際欄位與可用值依各供應商 API 映射：預設走 OpenAI-compatible 的 `reasoning_effort` 字串值（`low`、`high`）；`LLM_BASE_URL` 換到其他 OpenAI-compatible 供應商時仍送同一組概念檔位，由該供應商決定接受的取值。
  - 支援數值刻度（例如 1 至 100）的第三方 provider，數值由該 provider 自己的說明與映射表決定，不沿用官方字串。
  - 以上映射尚未對最新官方與供應商文件逐項核對，Provider 實作前先核對。

## 4. 四層高準確度防線（精準優先於召回）

1. **稽核日誌重寫**：把 Transcript 改寫成第三方視角，例如 `[STEP k] Developer requested ...`、`[STEP k] MainAgent ran ...`。模型看到的是「別人做了什麼」，看不到自己說過的話。
2. **Go 確定性驗證閘門**（不經模型）：
   - 原文存在性：每筆 `evidence.quote` 必須逐字出現在 Transcript 或 `git diff`，否則整筆丟棄。
   - 過期檢查（Stale Check）：引用的狀態已被後續步驟改變就丟棄。
   - 抑噪：同 `topic_key` 重複發言、使用者已按過 `knew_this` 的主題，直接吞掉。
3. **Adversarial Critic**：另一次模型呼叫，對候選訊號做 3 題是非審核，任一題不通過就吞掉氣泡或降級為微表情。3 題草案（待維護者確認）：引文是否真的支持這個結論；使用者是否尚未明確知情或決定過；不處理的後果是否值得打斷一次。
4. **`sideeye eval` 黃金集回測**，硬門檻：

| 指標 | 門檻 |
|---|---|
| Precision | 至少 85% |
| 無據幻覺漏出率 | 0% |
| 無問題長任務靜默率 | 至少 90% |
| 追蹤關鍵 `heads_up` 召回率 | 只追蹤並公布，不設門檻 |

`internal/eval` 已實作，內嵌 `testdata/golden` 的 30 份合成脫敏案例（5 類各 6 份，涵蓋 Codex、OMP 與 Claude Code 格式：盲點、正常靜默、陳舊修正（含 OMP `toolCall`／`toolResult`、Claude `Edit`）、幻覺誘發（含原文不存在的假引用）、Subagent 與雜訊隔離，含 Claude 主 transcript 穿插 `isSidechain` 列）。每份都經過 adapter 正規化、`audit.Store` append-only 鎖定、`pipeline` 的 Stage 1/2、Layer 2 Gate 與 Layer 3 Critic，只有模型輸出由確定性回放 Provider 提供；`--live` 才切換真實 Provider。CLI 與測試都直接斷言三項硬門檻，實測數字記在 `ARCHITECTURE.md` 4.3。

日常按下「誤報」的樣本自動去識別化後匯出成回歸候選（見第 6 節）。

## 5. 統一本地事件協定與 Adapters

### 5.1 協定

- 常駐實例綁定 `127.0.0.1` 隨機埠（或平台 UDS 與 Named Pipe），產生隨機 Bearer Token。
- 連線資訊寫入權限 `0600` 的 `~/.sideeye/runtime.json`；讀取端在 Unix 上權限更寬就拒絕。路徑可用 `SIDEEYE_HOME`（資料目錄）與 `SIDEEYE_RUNTIME`（完整檔案路徑）覆寫，僅供隔離與測試；預設仍是 `~/.sideeye`。
- 伺服器限制單次請求 256 KiB、讀取逾時 2 秒；未帶或帶錯 Bearer Token 一律 401，事件佇列滿時丟棄而不是阻塞。啟動、發布與清理 socket／runtime.json 由跨程序所有權鎖保護；既有路徑不是 socket 時拒絕刪除，清理也只刪除仍屬於自己的檔案。殘留 UDS 只有在 runtime.json 指向它且原 PID 已不存在時才回收；任意 socket 連線失敗不足以證明所有權。
- 端點 `GET /v1/health`（回 `{"ok":true,"pid":…}`）與 `POST /v1/notify-test`（請桌寵顯示確認便箋，204；多次合併成一個；由獨立於審查迴圈的 goroutine 直接交給桌寵，模型審查卡住時也立刻出現）也要 Bearer Token，不經審查管線、不呼叫模型、不耗 token。
- 端點 `POST /v1/events`，本文為 `internal/protocol.Event`：`source`、`session_id`、`type`、`cwd`、`ts`，加上依事件類型的 `prompt`、`tool`、`summary`、`transcript_path`。未知欄位一律拒絕。
- `type` 列舉：`session_start`、`prompt_submit`、`tool_step`、`turn_stop`、`session_end`。

### 5.2 Adapter 1：Codex CLI

**設定檔位置**：優先解析 `CODEX_HOME`，未設定才退回 `~/.codex`，檔案為其下的 `hooks.json`。程式碼與文件都不寫死 `~/.codex/hooks.json`。

**Hook 命令**：每個事件一條，事件由旗標識別（見 2.1）：

| Codex 事件 | 命令 | 對應 `type` |
|---|---|---|
| `SessionStart` | `: sideeye-hook-form=1; sideeye emit --source codex --event session_start` | `session_start` |
| `UserPromptSubmit` | `: sideeye-hook-form=1; sideeye emit --source codex --event prompt_submit` | `prompt_submit` |
| `PostToolUse` | `: sideeye-hook-form=1; sideeye emit --source codex --event tool_step` | `tool_step` |
| `Stop` | `: sideeye-hook-form=1; sideeye emit --source codex --event stop` | `turn_stop` |

命令裡的 `sideeye` 在 `sideeye setup` 時換成目前執行檔的絕對路徑（`os.Executable` 加 `EvalSymlinks`；含空白或特殊字元用 POSIX 單引號；解析不到才退回裸 `sideeye`）。Windows 上 Codex 與 Claude Code 一律不假設有 Git Bash，兩邊都寫成 PowerShell 語法：`$null='sideeye-hook-form=1'; & 'C:\dev\sideeye.exe' emit ...`（單引號字串保留反斜線、路徑含空白也一樣、沒有 POSIX 語法；Claude 的版本結尾是 `2>$null` 而不是 `2>/dev/null || true`）。Claude 的 hook 項目另外寫入 `"shell": "powershell"` 明講執行方式。同一份 settings.json 在 POSIX 與 Windows 形式之間升級時原地改寫命令與 shell 欄位，不重複、不殘留。這些寫法只在單元測試以字串驗證；Codex 與 Claude Code 在 Windows 實際用哪個 shell、是否認得 hook 項目的 `shell` 欄位，都待 Windows 實機實測。桌面 App 啟動的 agent 與非互動 shell 的 `PATH` 常不含 `~/.local/bin`，裸命令會靜默失效，實測抓到的就是這個。

`Stop` 必須回 `{"continue":true}` 且 exit 0，其他事件 stdout 空白。命令開頭的 `: sideeye-hook-form=1;` 是 SideEye 專屬的穩定識別標記（沿用 Orca 在同一檔案內採用的 `: <name>-hook-form=N;` 慣例，shell 空操作，不影響執行）。標記是 POSIX shell 語法；Windows 上 Codex 以什麼 shell 執行 hook 尚未驗證，驗證前 Windows 的標記形式標為待實測。

實測觀察到的結構（2026-12-07）：`{"hooks": {"<EventName>": [{"hooks": [{"type": "command", "command": "...", "timeout": 10}]}]}}`，另有 `PreToolUse`、`PermissionRequest`、`SubagentStart`、`SubagentStop`、`Interrupt` 等事件。Codex 官方 schema 尚未核對。

**【補丁 #1】非破壞式冪等合併**：hooks.json 可能已有 Orca 的 hooks（實測環境即是如此），命令開頭為 `: orca-agent-hook-form=1;`（Orca 各版標記，例如 `form=1` 與 `form=2`，都不得硬編碼或改寫）。`sideeye setup` 規則：

1. 只對上表四個事件，在該事件陣列尾端 append 一個群組，不移動、不改寫、不刪除既有項目。
2. **精確認領**：只有 `command` 字串以 `: sideeye-hook-form=1;`（POSIX）或 `$null='sideeye-hook-form=1';`（Windows 的 PowerShell 版）開頭（前綴完全比對，不用子字串）才算 SideEye 的項目。`other-sideeye emit --source codex`、手寫的 `sideeye emit ...`、各版 Orca 命令一律視為第三方，不認領。已存在對應事件的 SideEye 項目時：命令與目前版本相同就不動（冪等）；不同（例如舊版的裸命令）就原地改寫成絕對路徑，同一事件裡重複的 SideEye 項目一併移除，永遠只留一筆。命令一變，Codex 的信任雜湊就對不上，要在 Codex 內再輸入 `/hooks` 信任一次，`sideeye setup` 會明說。`--remove` 以前綴同時移除舊裸命令與新絕對路徑版本。
3. 寫入前備份成 `hooks.json.sideeye.bak`，寫入用暫存檔加原子 rename；既有檔案解析失敗就中止並說明，絕不覆寫。
4. `sideeye setup --remove` 只刪除上述精確認領的項目；群組內還有其他項目時只拿掉自己的項目，群組變空才移除群組。
5. `sideeye setup` 結束時印出明確引導：請在 Codex 內執行 `/hooks` 檢視並授權信任新增的 hook，未授權前 hook 不會生效（此行為尚未實測 Codex 的信任流程）。

**測試要求**（`setup` 實作時一併交付，只用 fixture 檔，不碰真實 `$CODEX_HOME`）：

- 對含各版 Orca hooks（`form=1`、`form=2`）與第三方 `other-sideeye emit --source codex` 的 fixture 連續執行兩次安裝，第二次輸出位元組與第一次完全相同。
- 安裝後再 `--remove`，結果與原 fixture 在 JSON 語意上完全相同：Orca 各版與第三方 hooks 一個不少、順序不變。
- fixture 解析失敗時中止，且檔案與備份都不被改動。
- `CODEX_HOME` 設定與未設定兩種情況的路徑解析。

**Transcript 串流**（Stage 2 的資料來源，Codex 的 JSONL 單檔可超過 30 MB）：

- 絕不整檔讀入。以 `(session_id, file)` 為鍵，在 SQLite 記錄「最後一個完整列結尾」的 byte offset；每次從該 offset 讀到 EOF。
- 只處理以換行結尾的完整列。檔案尾端未寫完的列保留不處理，offset 停在它之前，下次補讀。
- 單列有大小上限；超過上限的列略過並記錄，但 offset 仍前進，避免卡死。不得使用預設 64 KB 上限的掃描器。
- offset 與由這批列產生的稽核步驟在同一個資料庫交易內提交，中途失敗不會重複或遺漏步驟。重讀中的 checkpoint 帶 `Replaying`，callback 失敗或尾端半列尚未補齊時仍會用 `Locked` 去重；callback 錯誤路徑也要做來源改寫驗證。掃描期間若同 inode 改寫，錨點與實際交付位元組不符時丟棄 checkpoint 並要求重掃。
- Codex JSONL 的 `response_item.function_call` 與 `function_call_output` 與 `custom_tool_call` 一樣正規化成工具呼叫與結果步驟。
- 記錄檔案身分，不只看大小。每個 `(session_id, file)` 同時存：檔案身分（Unix 為 dev 與 inode，Windows 為 volume 序號與 file index）、檔頭錨點（檔案開頭 `min(offset, 4096)` bytes 的雜湊）、尾端錨點（結束於 offset 的最後 `min(offset, 4096)` bytes 的雜湊），兩者連同當時的位元組長度 `n` 一起存。每次讀取前，用存下來的 `n`（固定取自舊 checkpoint，不取新檔長度）去雜湊新檔對應範圍，再比對。短檔純 append 時舊範圍內容不變，不會誤判；任一項不符就視為檔案被換掉，從 0 重新同步，並以內容指紋避免重複產生已鎖定的步驟。
- 需要處理「原子換檔」：OMP 等宿主會寫暫存檔再 rename 覆蓋同一路徑，新檔長度可能大於或等於舊 offset，只看大小會漏掉。身分變更或前綴雜湊不一致就是換檔訊號。
- 測試要求：(a) 同路徑重寫後長度不變或變長且前段內容不同，必須偵測並重新同步；(b) 純 append 不得觸發重新同步，包含總長度不足 4096 bytes 的短檔；(c) 截斷到小於 offset 觸發重新同步；(d) 重新同步後已鎖定的稽核步驟不重複。
- `session_meta.payload.source`（上游 `SessionSource`）型別不固定，必須以 `json.RawMessage` 解析：可能是字串，也可能是物件。先看第一個非空白位元組分流，物件取唯一的鍵作為 variant。依 variant 分類，不依字串或物件的外形：
  - 互動前景來源：字串 `cli`、`vscode`，以及物件 `custom`（例如 `{"custom":"atlas"}`、`{"custom":"chatgpt"}`，Codex v0.174 視為互動來源）。
  - 無人背景來源：物件 `subagent` 與 `internal`。
  - 未知 variant：視為互動並記錄一筆警告，寧可多追蹤也不要把前景對話誤丟（見 5.4）。
  - 上游 variant 清單尚未核對，實作前對照上游原始碼。
- 上游 adapter 的原始輸入（Codex hook payload、OMP JSONL 列、Claude Code hook payload 與 JSONL 列）帶有 SideEye 用不到的欄位，必須寬鬆解碼，先正規化成 `protocol.Event` 與稽核步驟，再交給 `internal/jsonx` 嚴格驗證。嚴格拒絕未知欄位只適用於 SideEye 自有 schema。
- fixture 必須取自上游 Codex v0.174 實際輸出的形狀：字串 `cli`、`vscode`，物件 `custom`、`subagent`、`internal` 各一份，另含超長列與尾端半列的樣本，不得手寫臆測。取得上游樣本前，這條測試標為待補。

### 5.3 Adapter 2：OhMyPi（`omp`）

- 擴充檔 `~/.omp/agent/extensions/sideeye-omp.ts`（該目錄可能已有 Orca 的 extension，檔名不衝突）；寫入同樣只在使用者執行 `sideeye setup` 時發生，且只新增或更新自己的檔案。路徑以 `OMP_HOME` 優先，未設定才退回 `~/.omp`；既有同檔名但不是 SideEye 標記開頭的檔案一律拒絕覆寫。
- fire-and-forget `node:http` request，連線＋回應總期限 150 ms，任何失敗靜默吞掉。從 `runtime.json` 讀位址與 token。事件帶 `transcript_path`（取自 omp 的 `getSessionFile()`，取不到就省略該欄位），讓 Core 讀到真實 `.jsonl`。公開 Web 體驗殼用 `-e` 直接掛載同一份擴充原始碼（`setup.OMPExtensionSource()`），不安裝到 `~/.omp`。omp 行程結束時最後的 `turn_stop` 與 `session_end` 可能因 150 ms 期限送不出去；要求每回合必有 `turn_stop` 的宿主（例如 Web 橋接層）需自行補送。
- OMP 的 JSONL 在正規化成稽核日誌之前，先濾掉 `type="custom"` 的狀態列；`tool_execution_start` 等列不推進步數，因為同一呼叫已由 `type="message"` 的 `toolCall` 記錄。`[STEP k]` 的編號與 Stage 2 的步數計數都在過濾之後計算。`type="message"` 的 assistant `content[].toolCall`（`name`、`arguments`）正規化為工具呼叫步驟，`role="toolResult"`（舊版 `role="tool"`）正規化為工具結果步驟，其餘文字訊息保留為訊息步驟；同一列若有多個 `toolCall` 合併成一個步驟，維持一列一個指紋。同樣用第 5.2 的 offset 規則增量讀取。
- 擴充的路徑解析與 Go 側一致：`SIDEEYE_HOME` 優先於 `~/.sideeye`，runtime 支援 TCP 與 `unix:` UDS；`node:http` 不跟隨重新導向，並以 `setTimeout` + `req.destroy` 加上涵蓋連線與回應的 150 ms 絕對總期限。

### 5.3.1 Adapter 3：Claude Code（`claude`）

狀態：無頭實作與合成資料測試已完成；真實 Claude Code 的 hook 聯調、`settings.json` 載入與子代理實機行為**待實測**。

- **Hook 入口**：`sideeye emit --source claude --event <e>`，`--source` 大小寫寬容並正規化為 `claude`。stdin 的 hook payload（`session_id`、`transcript_path`、`cwd`、`hook_event_name`、`tool_name`、`tool_input`、`tool_response`、`prompt`）寬鬆解碼，未知欄位忽略。未帶 `--event` 時由 `hook_event_name` 決定：`SessionStart`→`session_start`、`UserPromptSubmit`→`prompt_submit`、`PostToolUse`→`tool_step`、`Stop` 與 `SubagentStop`→`stop`（對應 `turn_stop`）、`SessionEnd`→`session_end`。
- **stdout 一律空白**：Claude Code 的 `SessionStart`、`UserPromptSubmit` 在 exit 0 時 stdout 會被注入對話，所以 `--source claude` 不輸出任何東西，也不輸出 Codex 專用的 `{"continue":true}`。任何失敗照舊靜默 exit 0。
- **背景過濾**：`SubagentStop` 視為背景（子代理收尾不等於主回合結束），預設不轉發；`SIDEEYE_IGNORE=0` 顯式納入。payload 內其他標記（例如 `agent_id`）未經實測，不作過濾依據。
- **掛載**：`sideeye setup --claude-home <dir>`（預設 `CLAUDE_CONFIG_DIR`，否則 `~/.claude`）寫入 `<dir>/settings.json` 的 `SessionStart`、`UserPromptSubmit`、`PostToolUse`、`Stop`、`SessionEnd`，命令為 `: sideeye-hook-form=1; sideeye emit --source claude --event <e> 2>/dev/null || true`。不安裝 `SubagentStop`。合併規則同 5.2 的【補丁 #1】：保留其他頂層欄位、第三方 hook 與 matcher，append 到陣列尾端，備份 `settings.json.sideeye.bak`，原子替換，重複執行冪等，`--remove` 只移除前綴認領項目，壞 JSON 明確報錯且不覆寫。命令刻意前景執行、不用 `&`：非互動 shell 的背景命令 stdin 會被導向 `/dev/null`。
- **Transcript 正規化**（`internal/adapter/claude`）：只處理 `type` 為 `user` 與 `assistant` 的列，一列一步驟。`message.content` 為字串或區塊陣列：`tool_result` 區塊（`content` 可為字串或文字區塊陣列，`is_error` 時前綴 `[tool_error] `）→ 工具結果；`tool_use` 區塊（`name`、`input`）→ 工具呼叫，單一呼叫保留 `input` 的緊湊 JSON，供 Layer 2 取 `file_path`；其餘文字 → 訊息。同列有文字與 `tool_use` 時以工具呼叫為準；`thinking` 與圖片不進稽核日誌。`summary`、`system`、`file-history-snapshot`、`isMeta` 與其他列為雜訊，不推進步數。
- **`isSidechain: true`**：逐列丟棄，**不**把整個 session 標成背景。主 transcript 可能穿插子代理列，整體忽略會讓只用過一次 Task 的前景對話失明。`SIDEEYE_IGNORE=0` 時保留這些列，語意與 `BackgroundFilter` 一致。
- 黃金集有 5 份 Claude Code 案例（每類 1 份），其中雜訊案例在主 transcript 穿插 `isSidechain` 列；`--live` 與 Windows 11 仍待實測。

### 5.4 【補丁 #4】過濾無人背景 Worker 與多 Session 路由

- 預設排除 subagent 與無人背景任務。判定在 `internal/protocol.BackgroundFilter` 與 Codex 的 `session_meta.payload.source`（5.2）：
  1. `SIDEEYE_IGNORE=1` 一律排除，`SIDEEYE_IGNORE=0` 一律納入。優先於其他所有規則。
  2. 使用者在 `config.toml` 的 `[filter] ignore_env` 設定的環境變數名單（**預設為空**）：名單中任一變數有值就排除。互動來源（`cli`、`vscode`、`custom`）不會繞過這一條。
  3. Codex 的 `source` variant 為 `subagent` 或 `internal` 時排除。
  4. 其餘納入（含 `cli`、`vscode`、`custom` 與未知 variant，見 5.2）。
- Codex hook 入口以 payload 的 `source` 或 transcript 開頭的 `session_meta.payload.source` 判定 variant；`SessionStart` 的 `source` 是 `startup`／`resume` 等啟動原因，解析成未知 variant 時必須回查 transcript。transcript 查詢有 25 ms 總期限與 8 MiB 掃描上限，且 `SIDEEYE_IGNORE=0` 不執行查詢。OMP extension 以 `SIDEEYE_HOME/config.toml` 的 `[filter].ignore_env` 與 `ctx.agentKind="sub"` 判定，並沿用相同優先序；OMP JS/TS 輕量 TOML 剖析器支援標準 `[filter]` 表頭下的單行與多行陣列，不支援 `filter.ignore_env = [...]` dotted key、`filter = { ... }` inline table 與多行三引號字串。
- **`ORCA_PANE_KEY` 不得作為忽略依據。** 經實測（2026-12-07）：Orca 可見的前景互動 TTY 帶有 `ORCA_PANE_KEY`，結構化背景 worker 反而沒有，與最初假設相反。若拿它過濾，會排除使用者正在看的前景對話，同時漏掉背景 worker。回歸測試涵蓋這個情況。
- 可靠的 Orca 派工標記尚未確認。候選是只出現在派工環境的變數（例如 `ORCA_AGENT_SESSION_SPAWN_TOKEN`），M1 要在前景面板、派工 worker、一般終端機三種情境各量一次實際環境變數，確認後才加進預設名單。實測前，Orca 背景 worker 要靠使用者設定 `SIDEEYE_IGNORE=1` 或自訂名單排除。
- Core 以 `session_id` 獨立追蹤狀態。桌寵預設盯最新活躍的前景主對話，使用者可切換。

### 5.5 後續預留

Claude Code（已於 5.3.1 實作）、Antigravity、Custom Bot API 都走同一個 `POST /v1/events`，新增 adapter 不改 Core。長期收斂為 Orca 插件時，Core 與桌寵之間的界線是 `internal/protocol`：事件進、訊號出，Core 不依賴任何 GUI 型別。

## 6. 三出口知識閉環

資料放 `~/.sideeye/sideeye.db`（SQLite，預設 `modernc.org/sqlite`，純 Go），設定放 `~/.sideeye/config.toml`。

1. **專案級決策帳本（Shadow ADR）**：依 `cwd` 彙整同專案的訊號與其處置，`sideeye ledger --export-adr` 匯出。
2. **個人知識庫匯出**：標準 Markdown，含 YAML frontmatter（`tag`、`topic_key`、`cwd`、`date`、`attribution`），可直接寫入 Obsidian 的 `Knowledge/`。
3. **Harness 規則反哺**：同 repo 同一 `topic_key` 至少 2 次獨立觸發（可跨 session），草擬一則 `AGENTS.md` 防呆條目，`sideeye ledger --export-drafts` 只產生草稿檔，不直接改 repo。

回饋列：

| 按鈕 | 內部值 | 效果 |
|---|---|---|
| 歸檔 | `archive` | 寫入帳本與知識庫 |
| 原本就知道 | `knew_this` | 該 `topic_key` 之後抑噪 |
| 誤報 | `false_positive` | 匯出去識別化回歸候選 |
| 忽略 | `dismiss` | 該 session 的 Stage 2 間隔依 6、10、16 步動態退避 |

落地行為（`internal/ledger`，由 `cmd/sideeye` 接到審查管線）：

- 每個動作都在 `sideeye.db` 的 `ledger_entries` 留一列（時間、session、cwd、`topic_key`、標籤、歸屬、嚴重度、標題、動作、卡片 JSON、匯出路徑），即專案級決策帳本。帳本與稽核日誌各用一條連線，靠 WAL 與 `busy_timeout` 共存。單次 `Apply` 受 context 與 5 秒預設逾時限制。
- `archive`：匯出獨立的 Markdown 條目到 `--notes-dir`，檔名 `YYYY-MM-DD-<topic_key 清洗後>.md`，內容為 YAML frontmatter（`tag`、`topic_key`、`cwd`、`date`、`attribution`）加標題、歸屬、說明、怎麼查證與逐字證據（`ref` 與 `quote`）。檔案以 `O_EXCL` 建立：撞名就加 `-2`、`-3` 後綴，不覆寫、不追加、不跟隨既有符號連結。`topic_key` 來自模型，檔名只留小寫英數與連字號，frontmatter 值以 JSON 字串引用並壓成單行，Markdown 內文先剝除密鑰格式。匯出以 `ledger.lock` 的跨程序檔案鎖串行，鎖被持有時輪詢到逾時為止；資料庫寫入失敗時只移除自己剛建立的檔案。
- `knew_this`：正規化後的 `topic_key` 寫入 `suppressed_topics`，同時加入 Layer 2 閘門的抑噪名單（丟棄原因 `suppressed`，發生在 Critic 之前，不浪費模型呼叫）。名單在啟動時從帳本載回，跨重啟有效。
- `false_positive`：匯出到 `--regressions-dir` 的 `fp-YYYYMMDD-<topic_key>.json`（權限 `0600`），固定 `expect: silent`。去識別化規則：cwd 前綴換成 `.`，家目錄與其他使用者目錄換成 `~`，剝除私鑰區塊、`ghp_`、`sk-`、`AKIA`、`xox`、JWT、`Bearer` 權杖、URL 內嵌密碼、`key=value` 形式的密鑰與信箱。候選只帶卡片欄位，要變成 `internal/eval` 的黃金案例時，由維護者補上 transcript 切片。
- `dismiss`：`session_backoff` 記錄該 session 的退避等級，間隔依序為 6、10、16 步並停在 16，以 session 為單位。管線以 `SetReviewEvery` 套用；session 重啟後第一次出現時從帳本載回。
`sideeye ledger` 與匯出（`internal/ledger` 的 `Records`、`ExportADR`、`RuleCandidates`、`ExportDrafts`）：

| 旗標 | 作用 |
|---|---|
| `--db` | 資料庫路徑，預設 `SIDEEYE_HOME/sideeye.db`。以 SQLite `mode=ro` 開啟（一律如此，不依 `-wal` 是否存在改用 `immutable`，否則會漏讀寫者之後提交的資料），不建表、不改資料庫本體位元組；WAL 資料庫讀取時 SQLite 可能留下 `-wal`、`-shm` sidecar，只有 WAL 而目錄不可寫時查詢會明確失敗（exit 1）；0 位元組檔不產生 sidecar；檔案不存在時只說明尚無帳本並 exit 0（`--format json` 時 stdout 為 `[]`、說明放 stderr），0 位元組或尚無資料表視為空帳本。路徑中的 `?`、`#`、`%` 由 `internal/sqliteuri` 以 URI 規則編碼，常駐實例的稽核日誌與帳本共用同一規則 |
| `--cwd` | 專案目錄，預設目前工作目錄；顯式傳入空白為用法錯誤（exit 2）。尾端路徑分隔符視為同一專案，不同 `cwd` 完全互不混入；POSIX 只把 `/` 當分隔符號，`/a` 與以反斜線結尾的 `/a\` 是不同專案，Windows 才把 `\` 與 `/` 視為相同 |
| `--limit`、`--format text\|json\|markdown` | 列出時間最新的幾筆（依 `created_at`、同秒再依 `id`，所以較晚寫入但時間戳較舊的紀錄不算最新；0 為全部，輸出由舊到新）與輸出格式；markdown 就是 Shadow ADR。三種格式與匯出檔的標題、查證、證據與 session 都先去識別化：cwd 前綴換成 `.`、家目錄與其他使用者目錄換成 `~`、剝除密鑰與信箱 |
| `--export-adr <dir\|file.md>` | 匯出 Shadow ADR。目錄：`adr-YYYY-MM-DD-<專案名>.md`，撞名加 `-2`、`-3`。`.md` 結尾視為完整路徑，已存在就失敗（exit 1）；不接受 `AGENTS.md`、`CLAUDE.md` 檔名 |
| `--export-drafts`、`--drafts-dir`、`--threshold` | 匯出草稿到 `--db` 所在目錄下的 `drafts/`（預設 `--db` 時即 `SIDEEYE_HOME/drafts`，指定其他 `--db` 就跟著那個目錄），或 `--drafts-dir` 指定的目錄，檔名 `agents-draft-YYYY-MM-DD-<專案名>.md`；門檻預設 2 |

- Shadow ADR 是 Markdown：YAML frontmatter（`kind: shadow_adr`、`cwd`、`generated`、`entries`）加每筆一節。每節含時間（UTC）、處置、分類、歸屬、嚴重度、`topic_key`、session、`verify_action` 與逐字證據節錄（超過 300 字截斷，內文先剝除密鑰格式）。
- 草稿的「獨立觸發」：同 `cwd`、正規化後同一 `topic_key` 的帳本列，不含「誤報」；卡片無法還原或沒有通過 `observer.ValidateEvidence`（合法 `kind`、非空 `ref`、扣除稽核樣板後至少 6 個非空白字元的 `quote`）的證據的列不算觸發；同 session 內證據的 `(kind, ref, quote)` 集合相同的重複列（例如連按忽略，與證據順序無關）只算一次。次數達門檻才入選，次數多的在前。每個主題輸出觸發次數、涉及 session 數、歸屬與一則單行可複貼條目（最近的標題，加最近一次的 `verify_action`），條目已去識別化。
- 兩種匯出用 `O_EXCL` 只建立新檔（`sideeye ledger` 因唯讀開啟不取 `ledger.lock`，由 `O_EXCL` 保證不覆寫），不覆寫、不追加。保護的是「目的檔」：目的檔已存在就不覆寫，目的檔本身是符號連結也拒絕（不跟隨）；`--export-adr` 完整路徑拒絕 `AGENTS.md`、`CLAUDE.md` 檔名。`--export-adr`、`--drafts-dir` 的父目錄若本身經過符號連結，會照作業系統解析後寫進去（目錄路徑視為使用者指定的信任邊界，不逐層檢查）。沒有紀錄或沒有達標主題時不建立任何檔案或目錄，exit 0 並說明。絕不改寫目標專案的 `AGENTS.md`。
- exit code：0 成功（含沒有資料）、1 執行失敗（資料庫損毀、匯出失敗或目標已存在）、2 用法錯誤。

- 四個動作成功後都會 `Pipeline.Ack`（mood 回 Lv.0）。帳本失敗時管線狀態不動，卡片顯示失敗並保持開啟，使用者可重試。回饋在背景 goroutine 執行，不卡 UI 執行緒。

## 7. 目錄與模組邊界

```
cmd/sideeye/            子命令路由（emit、serve、eval、setup、tui-preview、ledger、桌寵常駐）
cmd/sideeye-web/        公開 Web 體驗殼獨立入口，只單向引用 internal/web
internal/web/           公開 Web 體驗殼 HTTP 伺服器：劇本回放、真實 omp 子程序橋接（一次性工作目錄、本機金鑰代理）、回饋 API、限流
web/                    零打包依賴單頁前端與 embed.FS
internal/protocol/      事件與 runtime.json 型別、SessionSource 與背景過濾
internal/server/        本機事件伺服器：loopback／UDS、Bearer Token、請求上限
internal/config/        config.toml 與資料目錄路徑
internal/jsonl/         JSONL 偏移量增量讀取與換檔偵測
internal/lockfile/      runtime 與設定檔的跨程序所有權鎖
internal/sqliteuri/     資料庫路徑轉 SQLite file: URI，稽核日誌與帳本共用
internal/adapter/       Codex／OMP／Claude Code（claude/）上游輸入正規化
internal/setup/         Codex hooks、Claude Code settings.json 與 OMP 擴充的冪等掛載
internal/jsonx/          自有 schema 的嚴格 JSON 解碼：大小上限、拒絕未知欄位與尾隨內容
internal/audit/         Layer 1 稽核日誌渲染、append-only SQLite 步驟與 JSONL checkpoint
internal/provider/      LLM Provider 介面與 OpenAI-compatible client
internal/pipeline/      依 session_id 串接稽核、雙階段審查、防線與 mood 狀態機
internal/observer/      Stage 1/2 輸出契約、prompt、Layer 2 確定性閘門與 Layer 3 Critic
internal/eval/          Layer 4 離線黃金集回測與內嵌 30 份合成案例
internal/pet/           角色包契約、mood 狀態機、CharacterRenderer（Sprite 與極簡狀態圓標 Orb）、無頭視窗控制器與焦點守衛
internal/ledger/        決策帳本：四個出口、去識別化匯出、Shadow ADR 與 AGENTS.md 草稿
internal/tui/           同源半塊字符包（tui.json）驗證與終端 ANSI 渲染
internal/gui/           mygo 與 mygoui 綁定：桌寵視窗與 Detail Card（只有 cmd/sideeye 可引用）
internal/spike/uiprobe/ 依賴探針，M2 落地後清理
internal/spike/windowprobe/ 透明穿透與 Panel 焦點 Spike，M2 落地後清理
assets/characters/      角色包
```

依賴方向：`cmd/sideeye-web` 引用 `internal/web`，`internal/web` 單向引用 `audit`、`observer`、`pipeline`、`provider`、`pet`、`protocol`、`jsonx`、`lockfile`、`server`、`setup`、`assets` 與 `web`，`cmd/sideeye` 不得反向引用 `cmd/sideeye-web`、`internal/web`、`web` 這三個路徑；`gui` 引用 `ledger`、`observer`、`pet`，並且是唯一引用 mygo 與 mygoui 的內部套件（`scripts/harness-lint.sh` 強制 Web 殼、`pet`、`ledger`、`observer`、`pipeline`、`eval` 的依賴樹不含它們）；`ledger` 引用 `observer`、`lockfile`、`sqliteuri`；`pipeline` 引用 `audit`、`observer`、`provider`、`pet`、`protocol`、`adapter`、`jsonl`；`eval` 引用 `audit`、`observer`、`pipeline`、`pet`、`protocol`、`provider`；`observer` 引用 `jsonx`、`pet`（mood 列舉）與 `provider`；`protocol` 只引用 `jsonx`，`pet` 引用 `jsonx` 與 `assets`；`server`、`adapter` 引用 `protocol`；`jsonx` 與 `assets` 不引用其他內部套件。

## 8. 里程碑

日期為提案，需由維護者確認。

| 里程碑 | 內容 | 完成條件 |
|---|---|---|
| M1 | 事件伺服器與 `runtime.json`、`emit` 轉發、Codex adapter 與 `setup` 合併、Stage 1/2 與閘門第 1、2 層、桌寵骨架與氣泡；透明穿透 Spike（macOS 已完成，Windows 11 待補測） | Codex 對話能在桌寵上看到一則有據的氣泡；Windows 11 的 Spike 結論寫回 `MYGO_SPIKE_NOTES.md` |
| M1.5 | Detail Card 雙視窗、回饋列、SQLite 帳本、Critic 層、OMP adapter；焦點歸還 Spike（2.3，macOS 已完成，Windows 11 待補測） | 4 個回饋按鈕都落到資料庫；Detail Card 的鍵盤焦點歸還行為在 Windows 11 實測並寫回 `MYGO_SPIKE_NOTES.md` |
| M1-C | Layer 4 `sideeye eval`、30 份離線黃金集（原 25 份加 5 份 Claude Code 案例）與 CLI 回歸；Stage 1/2、Layer 2 Gate 與 Layer 3 Critic 的防線實測 | 三項硬門檻在 30 份黃金集上通過（已完成，數字見 `ARCHITECTURE.md` 4.3） |
| M2 | 原生桌寵表現層與雙視窗整合（`CharacterRenderer`、`SpriteRenderer`、內嵌原創 6 差分預設＋保底、極端無圖 `OrbRenderer`、`internal/gui`）、三出口帳本匯出（含 `sideeye ledger` 的 Shadow ADR 與 Harness 反哺草稿）；公開 Web Demo 體驗殼（見 `ARCHITECTURE.md`） | 無頭邏輯、CLI 與接線已落地；實機有頭驗證通過，公開 Demo 網址可用（兩者待實測） |
| M3 | PNG 差分皮膚、Antigravity adapter、Claude Code 實機聯調、Orca 插件邊界整理（Claude Code adapter 的無頭實作已完成，見 5.3.1） | 依 `DESIGN_SYSTEM.md` 的 6 張差分載入通過 |

## 9. 未決事項

- 5.4 的 Orca 派工標記與預設名單。
- Critic 3 題的最終措辭。
- 實機有頭驗證（另一台機器）：雙視窗點擊與穿透、四條關卡路徑的焦點歸還、守衛閃爍是否改善、待機 `phys_footprint` 是否仍小於 50 MB、待機 FPS 是否落在 15 至 20、游標微追隨、PNG 皮膚在 `phys_footprint` 的增量。
- Windows 11 的待機記憶體、CPU 與 FPS 實測值。
- `KeshinRenderer` 的瀏覽器動態與桌面目視驗收。Web 端已接線（`web/skins.js` 讀 `keshin/model.json` 第 1 版），分件契約與來源授權已核對；原生 GPU 分件路徑仍規劃中。
- Panel 守衛閃爍與焦點交接空窗的優化，或上游 PR。
- Provider 參數對照（推理強度、快取）向官方文件核對。
- `emit` 的 `stdin` 轉發（上限、逾時）與各宿主對 hook stdout 的處理，M1 實測。
- Windows 上 Codex 與 Claude Code 執行 hook 的 shell 與 `: sideeye-hook-form=1;` 標記的對應形式。
- Claude Code 實機聯調：`settings.json` hook 是否載入、`SubagentStop` 與 `isSidechain` 在真實 transcript 的形狀、子代理 transcript 的實際位置，以及 hook stdout／stderr 的處理。
- Codex v0.174 上游 JSONL fixture 取得。
- SQLite：目前稽核日誌與帳本都用 `modernc.org/sqlite`（已落地）。與 mygo 內建 `plugins/sqlite`（Zig 原生模組，預建二進位）的體積與記憶體比較尚未實測，見 `MYGO_SPIKE_NOTES.md`。
- Windows 11 的 `sideeye ledger` 路徑處理（反斜線 `cwd`）與真實模型 `--live` 回測尚未實測。
