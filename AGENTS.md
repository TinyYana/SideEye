# SideEye

跨 Agent、零阻斷、極低資源消耗的認知旁觀者：旁聽 coding agent 的對話，只在有據時用桌寵提醒「你該知道」或「留意」。

本檔適用所有維護者、外部貢獻者與任何 AI 輔助工具。人類貢獻流程見 `CONTRIBUTING.md`。

## 核心紅線

- 永遠唯讀、no tools。不阻斷、不延遲、不改變宿主 agent；`sideeye emit` 任何情況都 exit 0、不等 stdin EOF；只有 Codex `Stop` 輸出 `{"continue":true}`，`--source claude` stdout 一律空白。
- 純 Go，`CGO_ENABLED=0` 可在 darwin、windows、linux 編譯。桌面版不引入 Electron、常駐 WebView、內建 AI 切圖依賴。
- 精準優先於召回。沒有逐字證據的訊號一律丟棄。
- 不讀出、不提交 secrets；`.env*` 不入版。模型金鑰只存在環境變數或 `~/.sideeye/`。
- 設定檔合併必須非破壞式且冪等，且只在使用者執行 `sideeye setup` 時寫入。
- 邊界上的未知輸入（事件、LLM 輸出、`character.json`）只在擁有它的套件驗證一次。
- `jsonx` 的嚴格模式（拒絕未知欄位）只用於 SideEye 自有 schema；上游 adapter 原始輸入寬鬆解碼，正規化成自有型別後再嚴格驗證。
- 完整交付導向：交付完整可驗證的端到端系統，不以一次性展示殼替代正式產品；未合入或未實測項目誠實標註。
- 避免造輪子：Web 端已合入隔離一次性工作區直連真實 `omp` 子程序與真實 SideEye Go Core（旁觀真實 `.jsonl`）之橋接（`049e081`），網頁只作薄渲染層，不手寫假聊天模擬。

## 宿主相容規格

這些是 SideEye 對宿主工具的行為，細節與實測紀錄在 `docs/SPEC.md`。

- Codex 的 `hooks.json`（`CODEX_HOME` 優先）可能已有其他工具（包含 Orca）的 hooks。SideEye 只能在事件陣列尾端 append，以 SideEye 專屬標記前綴精確認領，不覆蓋、不清空、不改寫第三方項目。
- Claude Code 的 `<claude-home>/settings.json`（`CLAUDE_CONFIG_DIR` 優先）同理：保留其他頂層欄位與第三方 hook，只認領 SideEye 前綴項目；hook 前景執行、不用 `&`。實機聯調待實測。
- 不以 `ORCA_PANE_KEY` 判斷背景任務：實測前景互動 TTY 才有它。

## 目錄

| 路徑 | 職責 |
|---|---|
| `cmd/sideeye/` | 子命令路由：預設桌寵 GUI（`--no-gui` 退回純伺服器）、`emit`、`serve`（預設無 GUI，`--pet` 開桌寵）、`tui`（獨立互動終端桌寵與證據卡）、`eval`、`setup`、`doctor`（一秒只讀自檢，可請桌寵冒出確認氣泡）、`tui-preview`、`ledger`（查詢與匯出決策帳本，不啟動 GUI）、`version` |
| `cmd/sideeye-web/` | 公開 Web 體驗殼獨立入口，只單向引用 `internal/web` |
| `internal/web/` | 公開 Web 體驗殼 HTTP 伺服器：`/install.sh`／`/install.ps1` 與 `/releases/` 六檔白名單下載（`SIDEEYE_WEB_RELEASES_DIR`）、免金鑰劇本回放（走真實稽核與防線）、隔離 `omp` 子程序橋接（含本機金鑰代理與 `replay_fallback` 降級）、補修／回饋／觀察者紀錄 API、角色包 manifest 與每日限流 |
| `web/` | 零打包依賴單頁前端（HTML/CSS/Vanilla JS，分檔載入）、`install/` 一鍵安裝腳本與 Go `embed.FS` |
| `assets/` | 以 `go:embed` 內嵌預設角色包（`Characters` 含 `keshin/` 供 `internal/web`；`DefaultCharacter` 與 `DefaultTUI` 僅含原生桌寵／TUI 所需資產，不含 `keshin/`） |
| `internal/protocol/` | `POST /v1/events` 與 `runtime.json` 型別、SessionSource 與背景 worker 過濾 |
| `internal/server/` | 本機事件伺服器：loopback／UDS、Bearer Token、請求大小與讀取逾時 |
| `internal/config/` | `~/.sideeye/config.toml`、路徑解析與 `~/.sideeye/env` 白名單載入（只供原生 `sideeye`，Web 殼不得引用） |
| `internal/jsonl/` | JSONL 偏移量增量讀取、檔案身分與錨點換檔偵測 |
| `internal/lockfile/` | runtime 與設定檔的跨程序所有權鎖 |
| `internal/sqliteuri/` | 資料庫路徑轉 SQLite `file:` URI（`?`、`#`、`%` 編碼），`audit` 與 `ledger` 共用 |
| `internal/adapter/` | Codex／OMP／Claude Code（`claude/`）上游輸入寬鬆解碼與正規化；Claude 的 `isSidechain` 列逐列丟棄 |
| `internal/audit/` | Layer 1 第三方稽核日誌渲染、append-only SQLite 步驟與 JSONL checkpoint |
| `internal/setup/` | Codex hooks、Claude Code `settings.json`（`--claude-home`）與 OMP 擴充的非破壞式冪等掛載 |
| `internal/jsonx/` | 自有 schema 的嚴格 JSON 解碼：大小上限、拒絕未知欄位與尾隨內容 |
| `internal/provider/` | LLM Provider 介面、OpenAI-compatible client、沿用本機 `omp`／`claude`／`codex` 的 CLI provider、後端選擇、概念推理檔位映射、金鑰載入 |
| `internal/observer/` | Stage 1/2 輸出契約、prompt、Layer 2 確定性閘門與 Layer 3 Critic |
| `internal/eval/` | Layer 4 離線黃金集回測：內建 30 份脫敏案例驅動完整真實管線，輸出 Precision、幻覺漏出率、靜默率與耗時 |
| `internal/pipeline/` | 依 session_id 串接稽核日誌、雙階段審查、防線與 mood 狀態機 |
| `internal/pet/` | 角色包契約、4 級 mood 狀態機、`CharacterRenderer`（Sprite 差分與極簡狀態圓標 `OrbRenderer`）、無頭視窗控制器與焦點守衛 |
| `internal/ledger/` | 決策帳本：歸檔、原本就知道、誤報、忽略四個出口、去識別化匯出、Shadow ADR 與 `AGENTS.md` 草稿（只建新檔，絕不改寫專案的 `AGENTS.md`） |
| `internal/tui/` | 同源半塊字符包（`tui.json`）驗證與終端 ANSI 24-bit truecolor 渲染 |
| `internal/gui/` | mygo 與 mygoui 綁定的桌寵視窗與 Detail Card，只有 `cmd/sideeye` 可引用 |
| `internal/spike/uiprobe/` | 依賴探針，M2 落地後清理 |
| `internal/spike/windowprobe/` | M1.5 透明穿透與 Panel 焦點 Spike（GUI，只在有桌面的環境跑），實測已寫回文件；`FocusGuard` 已移植到 `internal/pet`，保留到實機驗證後清理 |
| `assets/characters/` | 角色包，開箱預設與保底皆為內嵌原創 6 張差分 PNG |
| `scripts/` | `harness-lint.sh`、`public-hygiene.allow`、`cross-build.sh`、`package-release.sh`（本機四平台打包，不耗 CI 額度） |
| `.github/` | CI 與 PR 範本 |

依賴方向：`cmd/sideeye-web` 引用 `internal/web`；`internal/web` 單向引用 `audit`、`observer`、`pipeline`、`provider`、`pet`、`protocol`、`jsonx`、`lockfile`、`server`、`setup`、`assets` 與 `web`（`cmd/sideeye` 嚴禁反向引用 `cmd/sideeye-web`、`internal/web` 或 `web`，由 `harness-lint.sh` 強制）；`cmd/sideeye` 引用 `gui`、`ledger`、`pipeline` 等；`gui` 引用 `ledger`、`observer`、`pet`，是唯一引用 mygo 與 mygoui 的內部套件（Web 殼、`pet`、`tui`、`ledger`、`observer`、`pipeline`、`eval` 的依賴樹不得含它們，由 `harness-lint.sh` 強制）；`ledger` 引用 `observer`、`lockfile`、`sqliteuri`；`pipeline` 引用 `audit`、`observer`、`provider`、`pet`、`protocol`、`adapter`、`jsonl`；`eval` 引用 `audit`、`jsonx`、`observer`、`pipeline`、`pet`、`protocol`、`provider`；`observer` 引用 `jsonx`、`pet`、`provider`；`audit` 引用 `adapter`、`jsonl`、`sqliteuri`；`protocol`、`tui` 引用 `jsonx`，`pet` 引用 `jsonx` 與 `assets`；`server`、`setup` 引用 `lockfile`（`server` 另引用 `protocol`）；`adapter` 引用 `protocol`；`config`、`jsonl`、`jsonx`、`lockfile`、`provider`、`sqliteuri` 不引用其他內部套件。

## 文件索引

| 文件 | 內容 |
|---|---|
| `docs/SPEC.md` | v0.2.1 規格書、4 項工程補丁、里程碑 |
| `docs/ARCHITECTURE.md` | 模組職責、四層精度防線、雙視窗與 Web Demo 架構、實測指標結構 |
| `docs/DESIGN_SYSTEM.md` | 審美、色彩排版、4 級打斷梯、雙語氣、差分圖與動效規格 |
| `docs/MYGO_SPIKE_NOTES.md` | mygo、mygoui、sqlite 的實測版本與符號、未驗證項目 |
| `docs/ASSETS_AND_LICENSES.md` | 素材、來源與授權總清冊；第三方聲明在根目錄 `THIRD_PARTY_NOTICES.md` |

規格與程式不一致時先改規格並說明，不要讓兩者悄悄分叉。規格標「待實測」的項目，實測前不當成事實使用。

## 驗證

任何人都能跑，CI 跑同一組：

```sh
bash scripts/harness-lint.sh     # 行數、CLAUDE.md symlink、._* 與 .env、文件索引、AI 自加署名、公開衛生、角色包契約
go vet ./...
go test -race ./...
bash scripts/cross-build.sh      # CGO_ENABLED=0，darwin/arm64、windows/amd64、linux/amd64
```

裸 `sideeye` 與 `--pet` 會開窗，只在有桌面的機器執行；測試一律以假 GUI（`newGUI`）與假視窗取代，不開真實視窗。

harness-lint 只掃已追蹤的檔案，新增檔案先 `git add` 再跑。規則能寫成檢查就寫進 `scripts/harness-lint.sh` 或測試，不加進本檔。本檔上限 120 行，由 lint 強制。

## 提交與審查

- 分支開 PR 指向 `main`，至少一位非作者的維護者核准後合併。歡迎外部貢獻者以自己的身分開 PR。
- 提交用自己的 git 身分與 GitHub noreply 信箱（或自選的公開信箱）。人類之間的 `Co-authored-by:` 與 DCO `Signed-off-by:` 照常使用。
- AI 工具不得自行在提交或 PR 加上 AI 的 `Co-authored-by:`、`Generated with ...` 行銷署名或 session 連結。AI 輔助的內容由提交者負責審過、署名與說明。
- 提交前確認 `git status` 沒有 `._*`、`.DS_Store`、`*.db`、`.env*`，內容沒有個人絕對路徑、私人信箱與內部代號；`scripts/harness-lint.sh` 會檢查。
- 回報寫清楚哪些已實測、哪些只是推測；視窗透明與穿透行為在 Spike 前一律標未驗證。
- 依賴升版（mygo、mygoui 仍為 0.x）要重跑 `cross-build.sh` 並更新 `docs/MYGO_SPIKE_NOTES.md`。
