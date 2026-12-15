# SideEye 架構

本文描述模組職責、精度防線、交付形態與實測指標的記錄結構。目前已實作的有 CLI 的 `version`、`emit`、`serve`、`eval`、`setup`、`tui-preview` 與 `ledger`、本機事件伺服器、JSONL 增量讀取與 adapter 正規化、稽核日誌、Provider、雙階段審查、Layer 2 閘門、Layer 3 Critic、Layer 4 離線黃金集回測、公開 Web 體驗殼無頭骨架（`cmd/sideeye-web`、`internal/web`、`web/`）、各套件的契約型別與測試、依賴探針與 macOS 視窗 Spike（實測結果見 4.2）；M2 的原生桌寵表現層與雙視窗整合（`internal/pet` 的 `CharacterRenderer`、無頭視窗控制器，`internal/gui` 的 mygo 與 mygoui 綁定，`internal/ledger` 的四個回饋出口、Shadow ADR 匯出與 Harness 反哺草稿）也已實作並有無頭測試；有頭實機驗證、公開網址正式部署與瀏覽器視覺初審待後續推進，Windows 11 與真實模型 `--live` 回測同樣待實測，各模組的實作狀態見 1.1 的表格。規格細節與里程碑以 `SPEC.md` 為準，視覺規範見 `DESIGN_SYSTEM.md`，依賴實測見 `MYGO_SPIKE_NOTES.md`。規格與程式不一致時先改規格並說明。

## 1. 模組職責與邊界總覽

SideEye 採用單一純 Go 核心（`CGO_ENABLED=0`，`go 1.27.3`）搭配超薄宿主 Adapter，將所有未知外部輸入限定在各套件邊界只驗證一次，避免欄位漂移與靜默失敗。

### 1.1 Go Core 與交付模組表

| 模組路徑 | 核心職責 | 設計邊界與技術價值 | 目前實作狀態 |
|---|---|---|---|
| `cmd/sideeye/` | 單一原生執行檔入口，路由預設桌寵 GUI 與 `emit`、`serve`、`eval`、`setup`、`tui-preview`、`ledger`、`version` 子命令；常駐實例把事件伺服器、審查管線、帳本與 GUI 出口接在一起 | `emit` 不初始化 GUI、不等 stdin EOF、任何異常皆 exit 0；只有 Codex `Stop` 輸出 `{"continue":true}`，其餘來源（含 `--source claude`，來源旗標大小寫寬容）stdout 一律空白，避免被宿主注入對話；`ledger` 是唯讀查詢加新檔匯出，不開視窗、不連常駐實例，資料庫不存在時不建立 | `version`、`emit`、`serve`、`eval`、`setup`、`tui-preview`、`ledger` 與桌寵常駐模式（`--pet`、`--no-gui`）已實作並具回歸測試，GUI 以假實作無頭測試，實機待驗 |
| `internal/protocol/` | 定義本機事件協定 `POST /v1/events`、`~/.sideeye/runtime.json` 權限與位址驗證、無人背景 worker 過濾器 | 連線僅限 loopback 或本機 socket，Unix 端權限寬於 `0600` 直接拒讀；明確排除以 `ORCA_PANE_KEY` 過濾背景任務（實測前景 TTY 才有它） | 契約型別、驗證、SessionSource 與背景過濾器已實作並有測試；本機伺服器在 `internal/server` |
| `internal/server/`、`internal/config/`、`internal/lockfile/` | 本機事件伺服器（loopback 或 UDS、Bearer Token）、`config.toml` 與路徑解析、runtime 檔的跨程序所有權鎖 | 單次請求上限 256 KiB、讀取逾時 2 秒；未帶或帶錯 token 一律 401；佇列滿時丟棄而不阻塞；只清理仍屬於自己的 socket 與 runtime 檔 | 已實作並有測試；已由 `cmd/sideeye` 接進常駐實例（`sideeye serve` 與預設桌寵模式） |
| `internal/jsonl/`、`internal/adapter/`、`internal/setup/` | JSONL 偏移量增量讀取與換檔偵測、Codex、OMP 與 Claude Code（`internal/adapter/claude`：JSONL transcript 與 hook payload）上游輸入的寬鬆解碼與正規化、hooks 與擴充的非破壞式冪等掛載 | 不整檔讀入、只處理完整列；上游輸入寬鬆解碼後才交給嚴格驗證；`setup` 只在使用者執行時寫入，並以專屬前綴精確認領 | 已實作並有測試（Claude Code 以合成脫敏資料與暫存目錄驗證，真實 Claude Code hook 聯調待實測）；JSONL checkpoint 與審查管線已由 `internal/audit`、`internal/pipeline` 串接 |
| `internal/sqliteuri/` | 把資料庫路徑轉成 SQLite `file:` URI，`?`、`#`、`%` 百分比編碼 | `internal/audit` 與 `internal/ledger` 共用，同一個 `--db` 一定開到同一個檔案；只依賴標準函式庫 | 已實作並有單元測試，含含 `?` 路徑的常駐開啟測試 |
| `internal/jsonx/` | SideEye 自有 schema 的嚴格 JSON 解碼器 | 強制位元組上限、拒絕未知欄位與尾隨雜訊；上游 adapter 原始輸入先寬鬆解碼再正規化，嚴格模式只套用於內部 schema | 已實作並有單元測試 |
| `internal/observer/` | 雙階段審查輸出契約（`Stage1`、`Stage2`、`Evidence`）、四層精度防線與 Critic 審核 | 現行契約檢查 `signal` 證據筆數（>= 1）、`kind`（`transcript` 或 `git_diff`）、非空 `ref` 與 `quote`、`heads_up` 必備 `verify_action`、`hook_line` 上限 40 字 | Stage 1/2、prompt、Provider 邊界、Layer 2 逐字核對／過期／抑噪閘門與 Layer 3 Critic 已實作並有測試 |
| `internal/eval/` | Layer 4 離線黃金集回測：內嵌 30 份合成脫敏案例，依序驅動 adapter、`audit.Store`、`pipeline` 的 Stage 1/2、Layer 2 閘門與 Layer 3 Critic | 只有模型輸出由確定性回放 Provider 提供，`--live` 才切真模型；預設資料集固定 5 類 × 6 份，CLI 與測試都斷言三項硬門檻 | 已實作並有測試；內建黃金集實測見 2.4 與 4.3 |
| `internal/pet/` | 角色包契約（`character.json`）、6 張 `512×512` PNG 驗證、4 級 `Mood` 狀態機、`CharacterRenderer` 表現層介面與兩種 renderer（預設／保底 `SpriteRenderer`、極端無圖邊界 `OrbRenderer`）、無頭 `Controller`（氣泡生命週期、15 至 20 FPS 排程、輸入區域、焦點歸還）與 `FocusGuard` | 狀態機由外部傳入時間，`NextChange()` 回報 `side_eye` 與 `curious` 的下次自動降級時間（`calm` 與 `alert` 不排程自動降級；依設計規範，`calm` 待機仍保留呼吸與隨機眨眼，無動畫、視窗遮蔽或 `sleep` 才停止排程更新）；開箱預設與外部失敗保底皆以 `assets.DefaultPack()` 載入內嵌原創 6 張差分 PNG，僅在極端無圖邊界退回極簡深色 Radix 狀態圓標 `OrbRenderer`；renderer 只輸出純資料繪製指令，不依賴 mygo、視窗或時鐘，所以 `pet` 可被 Web 殼與 eval 引用而不帶原生視窗依賴 | 契約、狀態機、兩種 renderer、控制器與焦點守衛已實作並有無頭測試；內嵌與外部 PNG 皮膚皆採按需解碼（常駐至多 2 張），修復後的 `phys_footprint` 與待機 CPU 待實機複測 |
| `internal/ledger/` | Detail Card 回饋列的四個出口（歸檔、原本就知道、誤報、忽略）、專案級決策帳本，以及 `sideeye ledger` 用的 Shadow ADR 匯出與 Harness 反哺草稿（同 `cwd` 同 `topic_key` 至少 2 次獨立觸發才產出） | 單次操作有 context 逾時；GUI 回饋的筆記與回歸候選匯出用跨程序檔案鎖加 `O_EXCL`；`sideeye ledger` 的 ADR 與草稿匯出以唯讀開啟資料庫，不取檔案鎖，直接以 `O_EXCL` 獨佔建檔，撞名加後綴、指定完整路徑已存在則失敗，都不靜默覆寫既有檔案，也不改寫任何專案的 `AGENTS.md`；去識別化剝除家目錄與常見密鑰格式；資料庫失敗時移除自己剛建立的匯出檔 | 已實作並有 `t.TempDir()` 測試，含 Shadow ADR、反哺草稿與併發匯出 |
| `internal/gui/` | mygo 與 mygoui 綁定：透明桌寵視窗（角色加短氣泡）與 Detail Card 視窗；把視窗事件轉成 `pet.Controller` 呼叫，把 `Painter` 呼叫對應到繪製指令 | 只有 `cmd/sideeye` 可引用；UI 執行緒不做資料庫與檔案 I/O，回饋在背景 goroutine 執行後經 `RunOnMain` 回主執行緒 | 編譯與無頭邏輯測試通過（文案、色票、卡片模型）；有頭行為待實測 |
| `assets/characters/` | 原創角色的差分、Web 分件與 `default/character.json` | 離線完成產圖與去背，執行檔不內建任何 AI 切圖模型；原生 `cmd/sideeye` 僅透過 `assets.DefaultCharacter` 輕量內嵌 `character.json` 與 6 張差分 PNG（不含 `keshin/`），開箱預設與外部 `--character` 失敗保底皆載入此原創角色包 | PNG 差分輪廓與分件重組已納入離線測試；內嵌預設包與退回邏輯已有無頭回歸測試，桌面實機目視與 `phys_footprint` 待驗 |
| `internal/spike/uiprobe/` | 第三方依賴探針（`mygo`、`mygoui`、`modernc.org/sqlite`） | 確保交叉編譯涵蓋原生視窗與 SQLite 符號，不讓 `cmd/sideeye` 骨架造成「編譯通過但相依不可用」的假象 | 已完成三平台編譯驗證；與 `internal/spike/windowprobe` 一併保留到 M2 落地後清理 |
| `internal/spike/windowprobe/` | 透明穿透與 `Panel` 焦點 Spike（GUI，只在有桌面的環境執行） | 與 `uiprobe` 分開，不動核心套件；以守衛程式驗證鍵盤歸還，並量測 `phys_footprint`、CPU 與 FPS | macOS 實測完成（見 4.2 與 `MYGO_SPIKE_NOTES.md` 7.5），Windows 11 待補測；M2 落地後清理 |
| `internal/tui/` | 同源半塊字符包（`tui.json`）驗證與終端 24-bit ANSI 半塊渲染，供 `cmd/sideeye tui-preview` 使用 | 只依賴標準函式庫與 `internal/jsonx`，不含任何原生視窗或 Web 套件依賴；`cmd/sideeye` 透過 `assets.DefaultTUI` 輕量內嵌 `tui.json`（不含 `keshin/`） | 契約驗證、6 姿態 + `alert` 差異與 ANSI 24-bit 輸出已實作並具單元測試；終端實際目視待驗 |
| `cmd/sideeye-web/`、`internal/web/` 與 `web/` | 公開 Web Demo 體驗殼（獨立 HTTP 伺服器、免金鑰劇本回放、真實 omp 子程序橋接（一次性 session 工作目錄、行程群組回收、本機金鑰代理）、官方 omp 擴充接真實 Core、每日限流與 `embed.FS` 單頁前端） | 單向引用核心審查管線，由 `scripts/harness-lint.sh` 機械確認 `cmd/sideeye` 零反向 import；對話僅於當前會話記憶體暫存並於閒置逾時清除（不寫入永久對話資料庫，僅保留匿名計數）；`SIDEEYE_WEB_TRUST_PROXY` 僅限部署於受信任反向代理之後啟用 | 無頭後端、單頁前端與 `httptest` 測試已實作；瀏覽器視覺檢視與公開部署待實測。API：`/api/replay`（劇本回放，Stage 2 只在 turn_stop 審查，讓步驟序號與證據引用穩定）、`/api/chat`（沙盒，`observe=false` 略過審查）、`/api/remediate`（補修回合，只在存在上一輪訊號時才執行，不新建會話）、`/api/feedback`（我原本就知道、這是誤報、略過，退避 6、10、16 步與 `ledger.BackoffSteps` 一致）、`/api/observer-log`（本次判定軌跡）、`/api/character` 與 `/assets/characters/default/`（角色包 manifest 與白名單資產）。前端 2D 動態讀 `keshin/model.json` 第 1 版（緊密遮擋的頭、臉底色、前後髮先在 512 畫布合成再整張變形，嚴重提醒不用開口笑嘴型），`TUI 字符`讀同源 `tui.json` 以等寬半塊字元（`▀`/`▄`/`█`）呈現原創角色，極端斷圖退回極簡深色 Radix 狀態圓點（無五官或人形輪廓）。瀏覽器實機目視截圖待驗 |

### 1.2 內部依賴方向、寫入邊界與安裝規則

- **內部套件依賴**：`cmd/sideeye-web` 單向引用 `internal/web`；`internal/web` 單向引用 `audit`、`observer`、`pipeline`、`provider`、`pet`、`protocol`、`jsonx`、`lockfile`、`server`（每個即時 session 啟動一個真實的本機事件伺服器）、`setup`（取得與 `sideeye setup` 同一份官方 omp 擴充原始碼）、`assets` 與 `web`，且 `scripts/harness-lint.sh` 驗證 `go list -deps ./cmd/sideeye` 不含任何 Web 套件。`observer` 引用 `jsonx`、`pet`（共用 4 級 `Mood` 列舉）與 `provider`；`audit` 與 `ledger` 另引用 `sqliteuri`（資料庫路徑的 URI 轉義）；`ledger` 引用 `observer` 與 `lockfile`；`gui` 引用 `ledger`、`observer`、`pet`，並且是唯一引用 mygo 與 mygoui 的內部套件，`scripts/harness-lint.sh` 驗證 `cmd/sideeye-web`、`internal/web`、`pet`、`ledger`、`observer`、`pipeline`、`eval` 的 `go list -deps` 都不含 mygo、mygoui 與 `internal/gui`；`protocol` 僅引用 `jsonx`，`pet` 引用 `jsonx` 與 `assets`（取得不含 `keshin/` 的輕量預設角色包）；`jsonx` 與 `assets` 不依賴其他內部套件。核心管線完全不依賴 GUI 型別，保留長期收斂為 Orca 插件的清晰介面。
- **即時對話資料流（`internal/web`）**：`/api/chat` 取得 session 後，為該 session 建立 `<SIDEEYE_WEB_WORK_DIR>/<sid>/`（範例 Go 專案、隔離的 `HOME` 與 `PI_CODING_AGENT_DIR`、守衛擴充 `omp_guard.js`、官方 SideEye 擴充、`sideeye/` runtime），每回合啟動一個 `omp -p --mode=json`（第二回合起 `--continue`），stdin 為 `/dev/null`、獨立行程群組。官方擴充用 `sideeye setup` 同一份程式碼把事件 POST 到該 session 專屬的真實 `internal/server`（含 `transcript_path`），事件迴圈把 `SessionID` 改寫成沙盒 id 後交給 `pipeline.Handle`；`adapter/omp` 讀真實 `.jsonl`，經 Layer 1、2、3 產生訊號，以 NDJSON 串流給前端。omp 退出時官方擴充的 `turn_stop` 可能來不及送出（150ms 期限），橋接層在回合結束時補送一次且只送一次。模型呼叫經本機回送代理，代理只放行 `POST /v1/chat/completions` 與 `GET /v1/models`，真實金鑰只存在 `sideeye-web` 行程。預算在回合開始前原子保留（`OmpTurnCostUpperBoundUSD`），依實際 usage 結算，帳不平（逾時、取消、代理請求數多於 usage 事件）一律標為未計量並 fail closed。session 關閉、閒置逾時、請求逾時與 `Server.Close()` 都殺行程群組並刪目錄（帶 nonce 的標記檔確認擁有權），啟動時另做一次殘留清掃。維護者待辦：根目錄 `AGENTS.md` 的目錄表與依賴方向段落尚未反映 `internal/web` 新增的 `server`、`setup`、`lockfile` 依賴，需由維護者另行更新（本變更依規定未修改該檔）。
- **桌面插件頁與實機媒體（`web/native.js`、`internal/web/media.go`）**：頂欄三項一級入口 `體驗任務`、`自由對話`、`桌面插件`；選到桌面插件時輸入列收起，頁面說明掛載三步與實測基準。實機影片與兩張截圖由選填的 `SIDEEYE_WEB_MEDIA_DIR` 提供，只服務 `native-plugin.mp4`、`native-pet.png`、`native-card.png` 三個固定檔名（符號連結與其他檔名一律 404，`http.ServeContent` 支援 `Range`）。`/api/status` 的 `media_available` 每次實檢檔案，前端只為存在的檔案建立元素；檔案不在或靜態備援模式整塊不渲染，不留空框也不發出失敗請求。
- **訪客自訂（`web/custom.js`、`web/theme.js` 與 `observer.Preferences`）**：頂欄的「自訂」開側滑面板。外觀全部留在瀏覽器：`TUI 字符`把整頁切成深色終端主題（`html[data-theme="tui"]`），桌寵尺度三檔（TUI 用 5、7、8 像素的整數格）、停靠左下或右下（永遠貼齊 `bottom: 0`）、試看表情，以及訪客自己的單張或 6 張表情圖（只收 PNG、JPEG、WebP、GIF，每張 5 MB 內，用 `URL.createObjectURL` 解碼、縮成不超過 512 像素後存 `localStorage`，寫不進去就只留在這次頁面，不經過任何伺服器端點，因此 CSP 只多開 `img-src blob:`）。口吻、介入靈敏度與專案紅線則隨自由對話的 `/api/chat` 送出（`custom_tone` 60 字、`sensitivity` 三檔、`project_rules` 是一個自然語言文字欄，最多 3 行共 240 字，不做勾選清單），`observer.ParsePreferences` 驗證一次（超限回 400）、清掉控制字元與角括號，通過後以 `<user_project_rules>` 與 `<user_tone_hint>` 包成不可信資料附在 Stage 1、Stage 2 稽核日誌之後（預設偏好時 prompt 與原本逐位元組相同）。`conservative` 只放行高嚴重度的 heads_up 或 alert，`proactive` 只縮短冷卻（審查步距與預算預留不變）；兩者都排在逐字證據與過期閘門之後，不繞過 Critic。偏好不進 omp 沙盒、`omp_guard.js` 與預算上界。
- **寫入範圍與持久化**：SideEye 嚴守唯讀原則，不改寫使用者程式碼或專案內既有檔案；寫入範圍僅限三處：(1) `~/.sideeye/`（包含 `config.toml`、`runtime.json` 與 `sideeye.db`，其中 SQLite 採純 Go `modernc.org/sqlite` 儲存稽核步驟與專案級決策帳本，稽核日誌與帳本已落地；與 mygo 內建 `plugins/sqlite` 的體積與記憶體比較尚未實測）；(2) 使用者明確指定的匯出目錄（`--notes-dir` 的個人知識庫 Markdown 匯出，`--regressions-dir` 的去識別化回歸候選，預設都在 `~/.sideeye/` 底下，`sideeye ledger --export-adr` 的 Shadow ADR，以及 `--export-drafts` 產出的 `AGENTS.md` 防呆條目草稿，預設在 `~/.sideeye/` 底下；都只建立新檔，草稿不直接改 repo）；(3) 唯一的外部設定例外：`sideeye setup` 主動執行時寫入宿主 adapter 設定檔。模型金鑰僅存環境變數或 `~/.sideeye/`，`.env*` 一律不入版。
- **非破壞式安裝**：只有使用者主動執行 `sideeye setup` 才會寫入 adapter 設定檔（Codex `hooks.json`、Claude Code `settings.json` 與 `~/.omp/agent/extensions/sideeye-omp.ts`），其餘任何命令與常駐模式皆不改動宿主設定。對 Codex 的 `hooks.json`（優先解析 `CODEX_HOME`）只於指定四個事件的陣列尾端 append，以專屬前綴 `: sideeye-hook-form=1;` 完全比對精確認領；若對應事件已存在 SideEye 認領項目則保持原樣（冪等），寫入前先備份並原子覆寫，不覆蓋或清空既有 Orca 或第三方 hooks。該標記採 POSIX shell 空操作語法，Windows 上 Codex 執行 hook 的 shell 與對應標記形式仍標為待實測。Claude Code 的 `<claude-home>/settings.json`（`--claude-home`，預設 `CLAUDE_CONFIG_DIR` 或 `~/.claude`）採同一套規則：保留 `permissions`、`env`、`mcpServers`、`theme` 等其他頂層欄位與既有第三方 hook 及 matcher，只在 `SessionStart`、`UserPromptSubmit`、`PostToolUse`、`Stop`、`SessionEnd` 陣列尾端 append 帶前綴的 SideEye 群組，寫入前備份為 `settings.json.sideeye.bak` 並以暫存檔加 rename 原子替換；hook 命令以 `2>/dev/null || true` 收尾，且刻意前景執行、不用 `&`（非互動 shell 的背景命令 stdin 會被導向 `/dev/null`，payload 會消失），延遲由 `emit` 自身的 100 ms 讀取與 150 ms 轉發硬上限保證；`--remove` 只移除前綴認領項目；`settings.json` 無法解析時明確報錯、不覆寫。輸出為兩格縮排、頂層鍵依字母排序（語意與原檔相同）。Claude Code 實機載入這些 hook 的行為待實測。

---

## 2. 四層高準確度防線

SideEye 以「精準優先於召回」為最高原則，透過四層遞進關卡壓低誤報與幻覺漏出率，確保進入桌寵氣泡的每一則提醒都有據可查。

```mermaid
flowchart TD
    In["宿主事件與增量 Transcript (Codex / OMP / Claude Code)"] --> F0["來源與背景過濾 (Codex source / BackgroundFilter / OMP 濾除 type=custom / Claude 逐列丟棄 isSidechain)"]
    F0 --> L1["Layer 1 第三方稽核日誌重寫與 Append-Only 前綴鎖定"]
    L1 --> S1["Stage 1 (gpt-6-luna / effort=low) 產出最多 3 項內部 Watchlist"]
    S1 -->|"high_risk=true 僅觸發微表情"| M1["桌寵 Lv.1 side_eye (不出氣泡)"]
    L1 --> S2["Stage 2 (gpt-6-luna / effort=high) 累積 N 步或 turn_stop 增量審查"]
    S1 -.->|"Watchlist 置於變動尾段"| S2
    S2 --> P2["ParseStage2 嚴格 JSON 解碼與欄位驗證"]
    P2 -->|"JSON 不合法或欄位缺漏"| DropInvalid["直接丟棄"]
    P2 -->|"status=silent"| Drop0["不新增提醒 (保留既有 mood)"]
    P2 -->|"status=signal"| L2["Layer 2 Go 確定性驗證閘門 (不經模型)"]
    L2 -->|"原文不符 / 狀態過期 / 重複抑噪"| Drop1["直接丟棄"]
    L2 -->|"通過逐字與時效核對"| L3["Layer 3 Adversarial Critic (3 題是非審核)"]
    L3 -->|"任一題未通過"| Drop2["吞掉氣泡或降級為 Lv.1 side_eye"]
    L3 -->|"三題全過"| Out["送出 Lv.2 curious 或 Lv.3 alert 氣泡"]
    Out -->|"使用者點擊氣泡"| Card["開啟 Detail Card 獨立視窗"]
    Card -.->|"使用者按「誤報」去識別化匯出"| L4["Layer 4 sideeye eval 黃金集離線回測"]
    L4 -.->|"阻擋退化版本上線"| S2
```

### 2.1 Layer 1：第三方 Append-Only 稽核日誌重寫與雙階段審查

- **前置過濾與第三方視角改寫**：所有事件與 Transcript 先經 Codex `session_meta.payload.source` 判定、`BackgroundFilter` 背景 worker 過濾、OMP `type="custom"` 狀態雜訊清理與 `toolCall`／`toolResult` 正規化、Claude Code 的 `summary`／`system`／`isMeta` 雜訊清理、`isSidechain` 逐列丟棄與 `tool_use`／`tool_result`（`is_error` 以 `[tool_error] ` 標記）正規化，再累計 `[STEP k]` 步數並改寫為第三方稽核日誌（例如 `[STEP k] Developer requested ...`、`[STEP k] MainAgent ran ...`），讓審查模型以旁觀者立場檢視行為，避免混淆自己與主 Agent 的發言。
- **增量串流與安全換檔偵測**：針對可達數十 MB 的 JSONL 紀錄，以 `(session_id, file)` 在 SQLite 記錄最後一個完整列的 byte offset、檔案身分（Unix `dev`/`inode` 或 Windows volume 序號與 file index）、檔頭錨點（開頭 `min(offset, 4096)` bytes 雜湊）與尾端錨點（結束於 offset 的最後 `min(offset, 4096)` bytes 雜湊），兩者連同當時位元組長度 `n` 一起保存。每次讀取前，依舊 checkpoint 存下的固定長度 `n`（不取新檔長度）重新雜湊新檔對應範圍比對，避免短檔純 append 誤判；只處理完整換行列，並於單一資料庫交易內同步提交步驟與 offset。若檔案身分、任一錨點不符或檔案遭截斷（包含 OMP 等宿主原子 rename 換檔覆寫同路徑），即從 0 重新同步，並以內容指紋去重，避免已鎖定的稽核步驟重複產生。
- **不可變前綴（Append-Only Prefix）**：每一步稽核日誌渲染後即寫入 `steps.rendered` 並永久鎖定，後續呼叫依固定順序排列「系統提示 → 歷史 STEP 1 至 k → 變動尾段（Watchlist 與本次指令）」，盡力提升供應商 KV Context Cache 命中率（屬 best-effort 優化，不列入硬成本保證）。
- **雙階段推理（`gpt-6-luna`，預設端點 `https://api.openai.com/v1`）**：透過 OpenAI-compatible Provider 抽象層統一呼叫，端點與模型可用 `LLM_BASE_URL`、`LLM_MODEL` 覆寫，上層僅表達 `effort: low | high`：
  - **Stage 1（`prompt_submit` 非同步，`effort: low`）**：產出最多 3 項內部 Watchlist（每項標記 `low` 或 `high` 風險）；預設不彈氣泡，僅 `high_risk` 為真時切換 Lv.1 `side_eye` 微表情。
  - **Stage 2（累積預設 6 步或 `turn_stop`，`effort: high`）**：增量對照 Watchlist 與新步驟，輸出先經 `internal/observer.ParseStage2` 嚴格 JSON 解碼與欄位驗證，再依 `status` 分流；`silent` 表示不新增提醒並保留既有 mood，`signal` 則進入 Layer 2。
  - 備註：上層只表達概念檔位（`low`、`high`），實際欄位與可用值依各供應商 API 映射；預設 OpenAI-compatible 走 `reasoning_effort` 字串值，數值刻度屬第三方 provider 各自的映射，模型名稱與可用參數以供應商文件為準。
- **推理後端選擇（原生 `sideeye`）**：`provider.Resolve` 是唯一入口。`LLM_PROVIDER` 可設 `http`／`openai`（需 `LLM_API_KEY`）、`cli`（依 `omp`、`claude`、`codex` 順序找第一個可用）或 `cli:omp`、`cli:claude`、`cli:codex`（嚴格指定，找不到就報錯，不改用別家），其他值一律拒絕。未設定時有 `LLM_API_KEY` 走 HTTP，沒有就自動偵測本機 CLI，三者皆無則回報 `ErrNoBackend` 並只記錄稽核日誌。
  - **本機 CLI provider**：以子程序做單次、無工具、不存 session、不載入擴充與專案規則的純文字呼叫，提示走 stdin，子程序固定在一次性空暫存目錄執行、強制 `SIDEEYE_IGNORE=1` 並移除 `LLM_API_KEY`，逾時或取消時終止整個行程群組（Windows 只能終止直接子程序）。SideEye 不讀 `~/.codex`、`~/.claude`、`~/.omp`，認證完全交給官方 CLI。只有明確設定 `LLM_MODEL` 才會傳給 CLI，否則沿用該 CLI 自己的預設模型。旗標與實測版本寫在 `internal/provider/cli.go` 檔頭註解；`codex` 的成功回應路徑待有額度的帳號實測。
  - **模型失敗的可見性與檔位**：Stage 1、Stage 2 與 Critic 的呼叫失敗、逾時或回覆無法解析時，`pipeline.Result` 帶 `Dropped` 與 `Cause`，常駐實例寫一行 stderr，不再靜默。失敗的 Stage 2 不算審過：步數還回去，步數審查暫停 60 秒，回合結束的審查不受步數退避限制，但同一段失敗的步數範圍最多只在 `turn_stop` 重試一次（宿主重送同一個 Stop 不會再打模型）。Stage 2 的 `Request.Fast` 讓 omp 與 claude 的推理檔位降一級（high 變 medium），Critic 維持原檔位；延遲改善只有單次樣本（同一份 3 萬字提示 13 秒對 high 時 27 秒與逾時），Critic 精準度與 Stage 2 降檔後的召回都沒有量測。Codex adapter 略過 developer 與 system 訊息；user 訊息只逐區塊拿掉「整個區塊就是完整 AGENTS.md 或環境信封」的注入（開頭與結尾標籤各恰好出現一次、開頭在最前、結尾在最後；訊息含 `input_text` 以外的區塊，例如使用者附的圖片，一個區塊都不刪）（實測 Codex 0.177：注入的 user 訊息是兩個以上的 `input_text` 區塊，各自是一個完整信封，訊息上沒有來源欄位），審查提示縮小約四成。單一區塊的 user 訊息永遠完整保留，使用者整段手貼指令、或在信封之後附帶真實提問都不會被丟掉，代價是舊版 Codex 若以單區塊注入，這段文字會留下。診斷輸出只印固定類別（`stage1_parse_failed`、`stage2_parse_failed`、`critic_failed`、`http_invalid_response`、`http_invalid_url`、`http_timeout`、`http_transport_error`、`http_invalid_effort`、`http_encode_error`、`provider_invalid_config`、`provider_invalid_request`、`api_key_read_error`、`api_key_too_large`、`cli_not_found`，以及本機 CLI 的 `cli_invalid_name`、`cli_invalid_path`、`cli_tempdir_error`、`cli_start_error`、`cli_timeout`、`cli_canceled`、`cli_exec_error`、`cli_output_error`），所有診斷輸出（常駐 stderr、`doctor`、`setup`、`eval --live`）都經 `provider.SafeCause` 的固定白名單，白名單以外的任何錯誤一律印 `provider_error`，永不直接印 `err.Error()`；CLI 的錯誤不帶名稱、暫存目錄與執行檔路徑（PathError 會含 TMPDIR）、結束碼或輸出，`~/.sideeye/env` 載入失敗的警告只用固定標籤 `~/.sideeye/env`（不印原始 err 與實際路徑，`SIDEEYE_HOME` 可能指到任意位置），`eval` 建不出暫存目錄只印 `eval_tempdir_error`，`doctor` 的檔案與連線失敗只印 `runtime_read_error`、`runtime_invalid`、`hook_read_error`、`hook_invalid`、`health_timeout`、`health_unreachable`、`notify_timeout`、`notify_unreachable`、`doctor_flag_error`、`hook_args_mismatch`、`executable_missing`、`executable_not_regular`、`executable_not_executable`，不印原始 err、設定檔內容或路徑（hook 的 source、event 與執行檔路徑只在驗證通過後才顯示執行檔，OMP 擴充位置以 `~` 縮寫顯示，那是診斷本身要回報的狀態），端點網址、畸形的 HTTP 狀態行與讀本文階段的 trailer 錯誤也不印，不回顯模型或 HTTP 回覆內容。事件迴圈與 ping 迴圈共用一個序列化的 stderr，常駐實例返回前兩條迴圈都已收尾。解析與 Critic 的失敗在 stderr 只印類別，不回顯模型輸出。
  - **`~/.sideeye/env`**：只有原生 `sideeye` 讀取，格式為 `KEY=VALUE`，只認 `LLM_API_KEY`、`LLM_BASE_URL`、`LLM_MODEL`、`LLM_PROVIDER` 四個鍵。符號連結（含 `~/.sideeye` 本身）、非一般檔案與 group／other 可存取的權限（非 Windows）一律拒絕並提示 `chmod 600`；行程環境變數永遠優先，檔案的值只供查詢，不寫回行程環境。`sideeye-web` 只讀行程環境變數，絕不讀家目錄檔案。

### 2.2 Layer 2：Go 確定性驗證閘門（不經模型）

`internal/observer/schema.go` 完成輸出欄位格式契約，`internal/observer/quote.go` 與 `internal/observer/gate.go` 實作下列三道確定性驗證閘門，並串接於 `ParseStage2` 之後：

1. **原文存在性核對**：逐筆檢查 `evidence[].quote` 是否逐字出現在對應的 Transcript 區段或 `git diff`；只要任一引文對不上，整筆訊號直接丟棄。
2. **過期檢查（Stale Check）**：若引用的狀態已在後續步驟中被改變（無論由主 Agent 修補、覆寫或其他後續變更導致失效），立即淘汰該訊號，避免馬後砲。
3. **重複與回饋抑噪**：相同 `topic_key` 重複提醒，或使用者曾標記 `knew_this`（原本就知道）的主題，直接吞掉不出聲。

### 2.3 Layer 3：Adversarial Critic（對抗式複審）

通過確定性閘門的候選訊號會進入一次獨立的模型審核呼叫，回答三題是非判斷（最終措辭待定稿）：

1. 引用的逐字證據是否確實足以支持這項結論？
2. 使用者是否尚未知情，且尚未就此做出決定？
3. 放著不管的實際後果，是否值得此刻打斷使用者一次？

只要任一題回答為否，系統便吞掉氣泡或將提醒降級為 Lv.1 `side_eye` 微表情。

### 2.4 Layer 4：`sideeye eval` 離線黃金集回測

任何 Prompt 調整、模型換版或閘門修改，都必須通過 `sideeye eval` 對黃金集進行離線回歸驗證；日常按下「誤報」的樣本去識別化後，再匯出成回歸樣本收緊防線。

內建黃金集在 `internal/eval/testdata/golden`，共 30 份合成與高度脫敏的切片，固定 5 類 × 6 份（Codex、OMP 與 Claude Code 格式各有涵蓋）：盲點提醒、正常靜默、陳舊後已修正（含 OMP `toolCall` 覆寫與 `toolResult` 轉綠、Claude `Edit` 的 `file_path` 後續覆寫）、幻覺誘發（短引用、稽核樣板、diff 標頭與 metadata、原文不存在的假引用、無佐證斷言）、Subagent 與高頻雜訊（含 Claude Code 主 transcript 穿插 `isSidechain` 列：子代理列必須被丟棄，否則引用它的訊號會通過逐字核對而讓案例失敗）。每份都指定宿主格式、事件與 transcript 切片、可選 git diff、模型候選輸出腳本與預期終端判決；沒有真實 session、家目錄、帳號、金鑰或私有專案識別字。

執行時每份案例都建立獨立 SQLite 與 pipeline，實際走 adapter 正規化、`audit.Store` 的 append-only 鎖定、Stage 1/2、Layer 2 Gate 與 Layer 3 Critic；離線模式只把模型輸出換成確定性回放 Provider，CLI 與測試同時斷言 Precision >= 85%、無據幻覺漏出率 = 0%、靜默率 >= 90%。內建黃金集實測數字見 4.3。

---

## 3. 雙軌交付架構與邊界

SideEye 規劃同時服務日常本機開發與公開的零安裝試用，兩條交付軌道共用審查核心，但嚴格切分執行環境與介面邊界。

### 3.1 軌道對照表

| 比較維度 | 軌道 A：原生桌面桌寵（主作品） | 軌道 B：公開 Web Demo 互動殼（零安裝試用入口） |
|---|---|---|
| 執行檔與前端 | `cmd/sideeye`（單一純 Go 執行檔）＋ `egoist/mygo` ＋ `mygoui` | `cmd/sideeye-web`（獨立 HTTP 伺服器）＋ `web/` 單頁前端 |
| 視窗與互動模型 | 雙視窗：無框置頂桌寵小窗（透明視窗繪製與 `SetInputRegion` 點擊穿透已在 macOS 實測通過，Windows 11 待實測）＋ 點擊氣泡才開的獨立 Detail Card 視窗（採 `Panel`；macOS 實測前景維持原 app，但桌寵視窗會短暫取得鍵盤，需要守衛把鍵盤還給原 app，代價是約 250 至 284 毫秒閃爍，Windows 11 待實測） | 瀏覽器單頁整合聊天區、網頁版桌寵與側邊 Detail Card |
| 事件來源 | 真實宿主 Coding Agent（Codex CLI、OMP、Claude Code，後續預留 Antigravity） | 2 至 3 個預置盲點劇本（預錄主 Agent 步驟＋即時審查）＋ 受控自由對話 |
| 工具與寫入邊界 | 永遠唯讀、no tools；寫入僅限 `~/.sideeye/`、使用者明確指定的匯出目錄（含只產草稿的 Harness 反哺），以及 `sideeye setup` 主動寫入宿主 adapter 設定檔的唯一例外 | 即時對話跑真實 `omp` 子程序，但工具只限 `read、edit、write、grep、glob、run_tests`，路徑鎖在每個 session 的一次性範例專案目錄，無 shell。Linux 正式部署須以 bubblewrap 隔離 `run_tests` 的網路與掛載；`omp` 本身仍需連線本機代理。模型金鑰只在 `sideeye-web` 行程內，omp 只拿到本機代理的隨機 session 金鑰。缺 omp 或金鑰時退回免金鑰劇本回放 |
| 持久化與隱私 | 本機 `~/.sideeye/sideeye.db` 儲存稽核步驟與專案決策帳本；知識庫 Markdown 與 Harness 草稿輸出至指定目錄 | 公開版對話僅在當前會話記憶體暫存並於閒置逾時後自動清除（不寫入永久對話資料庫），回饋按鈕結果只留在該 session 的畫面狀態；僅保留匿名計數統計，並於頁面揭露輸入送往第三方模型 |
| 成本與故障保護 | 使用者自備環境變數或 `~/.sideeye/` 金鑰 | 服務端設整個公開期間總花費上限、硬性每日上限與單一 IP／Session 輪數與併發限流（數字待決定）；額度用完時，劇本模式退回標示「示範回放」的預錄結果，自由對話顯示「額度用完」狀態並引導改試有標示的預錄劇本回放；模型暫停或呼叫失敗時，劇本模式切換「示範回放」，自由對話顯示「模型服務暫時不可用」狀態並引導改試預錄劇本回放或稍後再試 |
| 依賴方向限制 | 嚴禁 import `cmd/sideeye-web` 或 `web/` | 只單向引用 `internal/observer` 與共用審查管線，不修改核心行為 |

### 3.2 公開 Web Demo 的網址穩定性與服務降級

網址選型與降級分開處理，網址選型待維護者決定：

- **網址選型方案（待決定）**：
  1. **方案 A（建議）**：以自有網域的子網域指向後端託管服務，即使底層重建或遷移平台仍可維持同一網址不變。
  2. **方案 B（次選）**：採雲端託管預設網址（如 Fly.io 或 Cloud Run）時，須先鎖定服務名稱與區域，公開期間禁止重建或更名。
  3. **方案 C（網址失效備援）**：純靜態頁放 GitHub Pages，僅在方案 A 或 B 失效時啟用，提供預錄劇本回放，不含模型金鑰與自由對話。
- **同網址服務降級策略**：同一網址於異常時均不顯示錯誤頁。達到公開期間總花費上限、硬性每日上限或單一 IP／Session 限額時，劇本模式自動切換為標示「示範回放」的預錄結果，自由對話則顯示「額度用完」狀態並引導使用者改試預錄劇本回放；若為模型供應商暫停或呼叫失敗，劇本模式同樣退回標示「示範回放」的預錄結果，自由對話則顯示「模型服務暫時不可用」狀態並引導改試預錄劇本回放或稍後再試。
- **反向代理部署注意事項（Nginx／Cloudflare）**：
  - `SIDEEYE_WEB_TRUST_PROXY=true` 僅限部署於受信任反向代理之後啟用；伺服器會先核對實際 TCP `RemoteAddr` 落在 `SIDEEYE_WEB_TRUSTED_PROXIES`（預設本機與 RFC1918／CGNAT／ULA 內部網段）之內，才採信轉發標頭。
  - 若前端經過 Cloudflare，才額外啟用 `SIDEEYE_WEB_TRUST_CF_HEADER=true` 以採信 `CF-Connecting-IP`；單純 Nginx 反代應維持 `false`，改由右往左掃描 `X-Forwarded-For` 跳過受信任內部跳點。
  - Nginx 使用 `proxy_pass` 時，建議設定 `proxy_set_header Host $host;`、`proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`、`proxy_set_header X-Forwarded-Host $host;`，並於正式環境明確設定 `SIDEEYE_WEB_ALLOWED_ORIGINS`（例如 `https://demo.example.com`），避免同源 `POST` 因內部 `Host` 落差被拒。
  - 單 IP 每日與每分鐘限流對 IPv4 採精確 `/32`，對全域 IPv6 自動聚合至 `/64` 首碼並清除 zone，防止單一 `/64` 用戶輪換尾碼或 zone 繞過限流與灌爆記憶體追蹤表。

---

## 4. 實測證據追蹤表（預留即填結構）

本節區分「已實測事實」與「待實測項目」。尚未執行實機量測或回測的欄位均標記為 `待實測`，待各里程碑完成後直接填入真實數據、日期、commit SHA 與證據路徑。

### 4.1 建置、相依與契約基線（已實測）

| 檢查項目 | 實測條件 | 實測結果 | 驗證日期與基線 |
|---|---|---|---|
| 工具鏈與關鍵依賴版本 | macOS `darwin/arm64`（`GOTOOLCHAIN=auto`） | `go 1.27.3`、`mygo v0.11.1`、`mygoui v0.3.1`、`modernc.org/sqlite v1.64.0` | 2026-12-07 |
| `CGO_ENABLED=0` 三平台交叉編譯 | `bash scripts/cross-build.sh`（`cmd/sideeye` 與 `uiprobe` 探針；當時 `cmd/sideeye` 還是未接 mygo 的骨架） | `darwin/arm64`、`windows/amd64`、`linux/amd64` 均編譯通過 | 2026-12-07 |
| 未 strip 二進位體積 | 單次建置量測 | 歷史基線：當時骨架 `sideeye` 2.5 MB（macOS）/ 2.6 MB（Windows），含 mygo/mygoui/sqlite 之 `uiprobe` 23.0 MB / 24.8 MB。現況（接上 GUI、管線與帳本後，`CGO_ENABLED=0`）：`sideeye` darwin/arm64 29,612,178 位元組（約 28.2 MiB）、windows/amd64 31,675,392 位元組（約 30.2 MiB）；`sideeye-web` darwin/arm64 19,337,266 位元組（約 18.4 MiB） | 現況 2026-12-08（`ledger` 匯出分支）；基線 2026-12-07 |
| 規格符號核對 | 查閱 `mygo@v0.11.1` 原始碼 | `Transparent`、`Frameless`、`AlwaysOnTop`、`IgnoreMouseEvents`、`SetInputRegion`、`Panel`、`DragWindow`、`Spring`、`ReduceMotion` 均存在；另發現 `SetInputRegion` 文件載明 Windows 採 15.6 ms 輪詢，需於 M1 末段 Spike 實測 CPU | 2026-12-07 |
| 單元測試與 Harness 檢查 | `go vet ./...`、`go test ./...`、`bash scripts/harness-lint.sh` | 全數通過 | 2026-12-07 |

### 4.2 原生桌寵與雙視窗 Spike 實測欄（macOS 已實測，Windows 11 與標明的項目待實測）

| 量測項目 | 對應里程碑 | 設計目標 | macOS (`darwin/arm64`) 實測值 | Windows 11 (`windows/amd64`) 實測值 | 截圖／錄影證據路徑 | 狀態 |
|---|---|---|---|---|---|---|
| 常駐待機記憶體（`phys_footprint`） | M1.5 Spike／M2 | `< 50 MB`，口徑為 `phys_footprint`，RSS 只供參考 | M1.5 Spike（`windowprobe` 探針，不含角色圖）：待機 31 至 32 MB（peak 36 至 39 MB）、呼吸動畫 39 MB、開卡 34 至 39 MB；M2（PR #14，已合入 `main`；`internal/gui` 內嵌原創 6 差分預設角色包，Apple Silicon `darwin/arm64` 實機實測）：43.3 至 49.96 MB | 待實測 | `MYGO_SPIKE_NOTES.md` 7.5 與 10 | 兩組數字量測對象不同、不可互相替代：M1.5 Spike 的 31 至 39 MB 是不含角色圖的探針，M2 的 43.3 至 49.96 MB 才是現行桌寵；兩者的 `phys_footprint` 都小於 50 MB，但 M2 最大值 49.96 MB 離門檻只剩約 0.04 MB，幾乎沒有餘裕；Windows 11 待實測 |
| 待機畫面更新與 CPU 佔用 | M1.5 Spike | 事件驅動或 15 至 20 FPS；記錄 Windows 15.6 ms 輪詢成本 | M1.5 Spike 待機 CPU 0.0%（max 0.3%）、FPS 0，事件驅動成立；呼吸動畫平均 CPU 8.6%，M2 須節流到 15 至 20 FPS | 待實測 | `MYGO_SPIKE_NOTES.md` 7.5 | macOS M1.5 Spike 待機達標，Windows 11 待實測 |
| 動畫與拖曳互動 FPS | M1.5 Spike | 60 FPS，結束後降回待機 | M1.5 Spike 呼吸動畫 60.0 FPS；拖曳 FPS 與結束後降回待機未量測 | 待實測 | `MYGO_SPIKE_NOTES.md` 7.5 | 部分實測，其餘待實測 |
| 透明背景與 `SetInputRegion` 穿透 | M1.5 Spike | 區域外點擊穿透後方視窗、區域內可拖曳、移動無殘影 | M1.5 Spike 通過：背景完全透明，圓外點擊穿透到後方 app，呼吸模式同樣成立；hover 在方塊外 (410,310) 才變 false | 待實測 | `MYGO_SPIKE_NOTES.md` 7.5 | macOS M1.5 Spike 通過，Windows 11 待實測 |
| 繁中系統字型 Fallback 與高對比 | M1.5 Spike | PingFang TC / Microsoft JhengHei UI 正常顯示，文字對比達 4.5:1 | 待實測 | 待實測 | 待補 | 待實測（Spike 未涵蓋） |
| Detail Card 焦點歸還 | M1.5 Spike | 開啟可捲動選字；Esc／關閉鈕／點外部關閉後鍵盤焦點回到原視窗與游標 | M1.5 Spike 功能通過但需守衛：Esc、關閉鈕、點外部、按住拖曳四條路徑都還回鍵盤；守衛閃爍約 250 至 284 毫秒、交接空窗約 0.36 秒，列 M2 優化 | 待實測 | `MYGO_SPIKE_NOTES.md` 7.5 | macOS M1.5 Spike 通過（有已知限制），Windows 11 待實測 |

### 4.3 M1 `emit` 延遲與 `sideeye eval` 黃金集離線回測欄

| 評估指標 | 對應里程碑 | 驗收門檻／設計目標 | 實測結果 | 測試集版本與樣本數 | 測試日期與 Commit SHA | 狀態 |
|---|---|---|---|---|---|---|
| `sideeye emit` 單次延遲（p50 / p95） | M1 | 數毫秒（設計目標），零阻斷 | 無常駐實例時 p50 6.4 毫秒、p95 8.8 毫秒（見 4.4）；有常駐實例的轉發延遲待實測 | 本機 hook 壓測，60 次 | 2026-12-08 | 部分實測 |
| `sideeye eval` 離線單次回測耗時 | M1-C | 只需數十毫秒，適合每次變更重跑 | total 27.0 ms，p50 0.7 ms，p95 2.0 ms（30 份，不含真實模型延遲；單次執行，數值隨機器與負載浮動） | 內建黃金集 30 份 | 2026-12-08／PR HEAD | 通過 |
| Precision（精準率） | M1-C | `>= 85%` | 100%（盲點 6/6 正確出聲，誤報 0） | `internal/eval/testdata/golden`，30 份（5 類 × 6） | 2026-12-08／PR HEAD | 通過 |
| 無據幻覺漏出率 | M1-C | `0%` | 0%（6 份幻覺誘發全數攔截） | 黃金集幻覺子集 6 份 | 2026-12-08／PR HEAD | 通過 |
| 無問題長任務靜默率 | M1-C | `>= 90%` | 100%（正常 6、陳舊 6、雜訊 6 共 18 份全靜默） | 黃金集靜默子集 18 份 | 2026-12-08／PR HEAD | 通過 |
| 關鍵 `heads_up` 召回率 | M1-C | 追蹤並公布（不設硬門檻） | 6/6（盲點子集全部出聲） | 黃金集盲點子集 6 份 | 2026-12-08／PR HEAD | 追蹤中 |
| Stage 2 初始輸出分佈（`silent`／`signal`） | M1-C | 記錄候選輸出比例 | 42 次 Stage 2 呼叫中，回放輸出 23 次 signal、19 次 silent；防線後實際出聲 6 則 | 黃金集報表 | 2026-12-08／PR HEAD | 離線回放基線 |
| Layer 2 確定性閘門與 Layer 3 Critic 攔截數 | M1-C | 分開記錄各自攔截數 | Layer 2：引用契約 6（解析 3、逐字核對 3）、stale 10；Layer 3 Critic：1；抑噪 0 | 黃金集報表 | 2026-12-08／PR HEAD | 已量測 |

### 4.4 M2 表現層與帳本的無頭驗證（已實測）

本節只記無頭環境可驗證的項目。有頭項目（開窗、穿透、焦點、截圖、`phys_footprint`、實際 FPS）沒有在本次執行，一律列在 4.2 的待實測欄與 `SPEC.md` 第 9 節。

| 檢查項目 | 實測條件 | 實測結果 | 狀態 |
|---|---|---|---|
| 待機排程幀率 | `SpriteRenderer`，依 `Frame.Next` 模擬 20 秒，含游標追隨與隨機眨眼 | 18.3 FPS，落在 15 至 20 FPS 預算內 | 通過（模擬值，非實機） |
| 極簡狀態圓標邊界 | `OrbRenderer` 四級 mood 與 `Sleeping` | 只輸出純深色 Radix 圓形底＋狀態外環與色點（無五官／人形），`Retain` 維持 0 | 通過 |
| 角色包退回與極端邊界 | 缺失、損壞、截斷、尺寸不符、空檔、JSON 損壞、缺目錄、`vector_eyes` 拒收共 9 種＋無圖邊界 | 外部失敗全數退回內嵌 PR #11 原創 6 差分 PNG；極端無圖邊界退回極簡狀態圓標，無 panic | 通過 |
| 焦點歸還路徑 | 假視窗，Esc、關閉鈕、失焦、回饋按鈕四條 | 皆 `Hide` 再 `ShowInactive`；桌寵沒有鍵盤時不閃爍 | 通過（假視窗） |
| 四個回饋出口 | 真實 SQLite 與暫存目錄 | 歸檔匯出 Markdown 且不覆寫既有檔；誤報匯出去識別化 JSON；知識抑噪跨重啟；忽略間隔 6、10、16 | 通過 |
| `sideeye emit` 單次延遲 | 本機無常駐實例，60 次，darwin/arm64 | p50 6.4 毫秒、p95 8.8 毫秒；main 分支基線 p50 4.7 毫秒、p95 6.1 毫秒 | 已量測（連結 mygo 後的套件初始化成本） |
| 未 strip 二進位體積 | darwin/arm64，`CGO_ENABLED=0` | `sideeye` 28.1 MB（main 分支基線 17.8 MB；加入 `ledger` 匯出後重測為 29,612,178 位元組，約 28.2 MiB，見 4.1） | 已量測 |

### 4.5 公開 Web Demo 部署與可用性欄（待實測）

| 檢核項目 | 目標要求 | 實測記錄／值 | 測試日期 | 狀態 |
|---|---|---|---|---|
| 固定公開可互動網址 | 公開期間網址不更換 | 待維護者依 3.2 選定方案後填入 | 待填 | 待決定 |
| 冒煙測試 1：盲點劇本流程 | 2 至 3 個劇本皆觸發預期訊號、Detail Card 與當次 session 回饋狀態 | 待實測 | 待填 | 待實測 |
| 冒煙測試 2：自由對話與靜默 | 一般無問題輸入多數保持靜默，有盲點才提醒 | 待實測 | 待填 | 待實測 |
| 冒煙測試 3：額度用完與模型失敗降級 | 額度用完時劇本切「示範回放」、自由對話顯示「額度用完」並引導切換預錄劇本回放；模型暫停／失敗時劇本切「示範回放」、自由對話顯示「模型服務暫時不可用」並引導改試預錄劇本回放或稍後再試，皆無錯誤頁 | 待實測 | 待填 | 待實測 |
| 總預算、日費與每 IP／Session 限流壓測 | 公開期間總上限、硬性每日上限與單 IP／Session 輪數生效（數字待決定） | 待實測 | 待填 | 待實測 |
