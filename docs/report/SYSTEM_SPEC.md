# SideEye 系統規格書（報告版）

課程：《智慧人機互動》（HAII）期末專題
對齊基線：`origin/main`（`d2336eacb198fe2c53cd93da915b27f487530c88`，2026-12-09）
核心建置：`CGO_ENABLED=0`（`go 1.27.3`）

---

## 1. 模組職責與架構邊界

SideEye 採用純 Go 無 cgo 單一核心，將所有未知外部輸入限定於邊界套件做一次寬鬆解碼與正規化，內部型別再以 `internal/jsonx` 嚴格驗證，避免欄位漂移與靜默失敗。

### 1.1 目錄與模組職責表（對應 `d2336ea` 真實目錄）

| 模組路徑 | 核心職責 | 設計邊界與工程約束 | 實作狀態（截至 `d2336ea`） |
|---|---|---|---|
| `cmd/sideeye/` | 原生單執行檔入口：預設桌寵 GUI（`--no-gui` 退回純伺服器）、`serve`（`--pet` 開桌寵）、`emit`、`eval`、`setup`、`tui-preview`、`ledger`、`version` | `emit` 不初始化 GUI、不等 stdin EOF（stdin 上限 256 KiB／100 ms、HTTP 轉發 150 ms）、異常皆 exit 0；僅 Codex `Stop` 輸出 `{"continue":true}`，`--source claude` stdout 一律空白；嚴禁 import Web 套件 | **已實作並具回歸測試** |
| `cmd/sideeye-web/` | 公開 Web 體驗殼獨立入口 | 只單向引用 `internal/web`，與原生桌寵執行檔徹底解耦 | **已實作**（Arm A1-1 部署待執行） |
| `internal/protocol/` | `POST /v1/events`、`runtime.json` 權限檢查（Unix `0600`）、`SessionSource` 與 `BackgroundFilter` | 僅限 loopback 或 UDS；優先權為 `SIDEEYE_IGNORE` ＞ `[filter].ignore_env` ＞ `subagent`/`internal`；明確不以 `ORCA_PANE_KEY` 過濾背景（實測前景 TTY 才有它） | **已實作並具測試** |
| `internal/server/` | 本機事件伺服器（loopback／UDS、Bearer Token） | 單次請求上限 256 KiB、讀取逾時 2 秒、非阻塞佇列滿即丟棄，未帶或錯 Token 回 401 | **已實作並具測試** |
| `internal/config/` | `~/.sideeye/config.toml` 與 `SIDEEYE_HOME` 路徑解析 | 金鑰僅存環境變數或 `~/.sideeye/`，不入版控 | **已實作並具測試** |
| `internal/lockfile/` | 跨程序檔案鎖（`runtime.json`、設定檔與匯出鎖） | 僅清理仍屬於自己 PID 的殘留檔案，非 socket 路徑拒絕刪除 | **已實作並具測試** |
| `internal/sqliteuri/` | 資料庫路徑轉 SQLite `file:` URI（編碼 `?`、`#`、`%`） | 由 `audit` 與 `ledger` 共用，確保含特殊字元路徑開到同一檔案 | **已實作並具單元測試** |
| `internal/jsonl/` | JSONL 偏移量增量讀取與安全換檔偵測 | 不整檔讀入、只處理完整換行列，記錄 `(session_id, file)` 之 `offset`、檔案身分與固定舊長度 `n` 計算之前後各至多 4096 bytes 錨點雜湊 | **已實作並具回歸測試** |
| `internal/adapter/` | Codex（`codex/`）、OMP（`omp/`）與 Claude Code（`claude/`）上游寬鬆解碼與正規化 | OMP 先濾 `type="custom"` 與不重複推進步數之 `tool_execution_start`；Claude 只收 `user`/`assistant` 並逐列丟棄 `isSidechain: true` | **三大宿主無頭實作完成**（Claude 實機 hook 聯調待實測） |
| `internal/setup/` | Codex `hooks.json`、Claude Code `settings.json`（`--claude-home`）與 `omp_extension.ts` 非破壞式冪等掛載 | 僅在使用者主動執行 `sideeye setup` 時寫入；以專屬前綴 `: sideeye-hook-form=1;` 精確認領、原子寫入並備份 `.sideeye.bak`；Claude hook 前景執行不用 `&` | **已實作並具 fixture 測試**（Claude 實機載入待實測） |
| `internal/jsonx/` | 自有 schema 嚴格 JSON 解碼器 | 強制位元組上限、拒絕未知欄位與尾隨內容 | **已實作並具測試** |
| `internal/audit/` | Layer 1 第三方視角稽核渲染（`[STEP k]`）、append-only SQLite 步驟（`steps.rendered`）與 JSONL checkpoint | 在單一交易內提交步驟與 offset，鎖定已渲染文字以盡力穩定 KV Cache 前綴 | **已實作並具測試** |
| `internal/provider/` | OpenAI-compatible LLM Provider 抽象層與概念推理檔位映射 | 上層只傳 `effort: low \| high`，與供應商欄位分離 | **已實作**（供應商參數官方核對與 `--live` 待實測） |
| `internal/observer/` | Stage 1/2 契約、Prompt、Layer 2 確定性閘門與 Layer 3 Adversarial Critic | 強制 `evidence` 至少 1 筆、`heads_up` 必備 `verify_action`、`hook_line` 上限 40 字 | **已實作並具測試** |
| `internal/pipeline/` | 依 `session_id` 串接稽核日誌、雙階段審查、防線與 mood 狀態機 | 維持 90 秒同會話氣泡冷卻與 `Pipeline.Ack` 狀態歸零 | **已實作並具測試** |
| `internal/eval/` | Layer 4 `sideeye eval` 離線黃金集回測 | 內嵌 `testdata/golden/` 30 份脫敏案例（5 類 × 6 份），驅動真實管線並斷言 Precision、幻覺率與靜默率門檻 | **已實作且 30/30 通過**（`--live` 待實測） |
| `internal/pet/` | 角色包契約、4 級 `Mood` 狀態機、`CharacterRenderer`（`SpriteRenderer` 與極簡狀態圓標 `OrbRenderer`）、無頭 `Controller`、`CardBounds` 與 `FocusGuard` | 表現層不依賴 GUI 或時鐘，單幀 `Delta` 上限 250 ms；Sprite 按需解碼且最多常駐 2 張 | **已實作並具無頭測試** |
| `internal/gui/` | `mygo` v0.11.1 與 `mygoui` v0.3.1 雙視窗綁定（唯一引用原生 GUI 套件之內部套件） | PR #22 強化：氣泡寬高（`112–288 × 40`）自適應並與 `SetInputRegion` 逐幀同步、退場殘影 `Interactive=false`、`CardBounds` 工作區邊界與底緣固定、`cardGen` 世代防護與忙碌態鎖定、`ui.Scroll` 世代重置 | **已實作並具無頭測試**（PR #22 有頭實機復驗待執行） |
| `internal/ledger/` | SQLite 專案決策帳本、四回饋出口、`Records`/`ExportADR`、`RuleCandidates`/`ExportDrafts` | `sideeye ledger` 以 SQLite `mode=ro` 唯讀開啟，匯出採 `O_EXCL` 只建新檔，拒絕覆寫 `AGENTS.md`／`CLAUDE.md`，匯出前剝除路徑與密鑰格式 | **已實作並具測試**（Windows 反斜線 `cwd` 待實測） |
| `internal/tui/` | 同源半塊字符包（`tui.json`，`28×32` 像素對應 `28×16` 字元格）驗證與 24-bit ANSI 渲染 | 不含 GUI 或 Web 依賴；PR #21 平塗量化去噪涵蓋 6 姿態與 `alert` | **已實作並通過資料一致性測試**（真彩終端 App 實機觀感未驗） |
| `internal/web/`、`web/`、`deploy/` | 公開 Web 體驗殼 HTTP 伺服器、零依賴單頁前端、`--export-static` 靜態匯出與 Arm A1-1 部署範本 | 強制 CSP `default-src 'self'`、無外部 CDN／字體／音效、匿名 JSON 日誌（不記 IP／原文）、跨重啟原子預算鎖 | **已合入 `main`**（目標直連真實 `omp` × Core 橋接於獨立分支推進中；Arm A1-1 部署待執行） |
| `assets/` | 內嵌角色包資源（`DefaultCharacter`、`DefaultTUI`、`Characters`） | `cmd/sideeye` 僅內嵌 6 張差分 PNG 與 `tui.json`，不含 `keshin/` 分件 | **已實作並具契約測試** |
| `internal/spike/{uiprobe,windowprobe}/` | 依賴符號探針與 macOS 透明穿透／`Panel` 焦點 Spike | macOS 實測結果已寫回 `docs/MYGO_SPIKE_NOTES.md`，保留至 M2 有頭實機完全驗證後統一清理 | **macOS Spike 完成**（Windows 11 待測） |

---

## 2. 資料流與依賴邊界圖

下圖呈現編譯期依賴隔離（由 `scripts/harness-lint.sh` 執行 `go list -deps` 自動檢核）以及 Web 端朝真實 `omp` × SideEye Core 演進的單向邊界：

```mermaid
flowchart TD
    NativeBin["cmd/sideeye (原生執行檔)"] --> GuiPkg["internal/gui (唯一允許引用 mygo / mygoui)"]
    NativeBin --> CoreGroup
    GuiPkg --> PetPkg["internal/pet (無頭狀態機 / CharacterRenderer / FocusGuard)"]
    GuiPkg --> LedgerPkg["internal/ledger (SQLite 帳本 / Shadow ADR / 草稿)"]
    GuiPkg --> ObsPkg["internal/observer (契約 / Gate / Critic)"]

    WebBin["cmd/sideeye-web (公開 Web 體驗殼)"] --> WebPkg["internal/web + web/ (embed.FS)"]
    WebPkg --> CoreGroup
    WebPkg --> PetPkg

    subgraph CoreGroup["無 GUI 依賴核心套件"]
        PipePkg["internal/pipeline"] --> AuditPkg["internal/audit (Layer 1 鎖定)"]
        PipePkg --> ObsPkg
        PipePkg --> ProvPkg["internal/provider"]
        PipePkg --> AdapterPkg["internal/adapter/{codex,omp,claude}"]
        PipePkg --> JsonlPkg["internal/jsonl"]
        EvalPkg["internal/eval (30 份黃金集)"] --> PipePkg
    end

    TargetOmp["推進中目標: 隔離工作區 omp 子程序"] -.->|"寫入真實 .jsonl"| JsonlPkg
    Lint["scripts/harness-lint.sh 機械檢查"] -.->|"禁止 cmd/sideeye 引用 Web 套件"| NativeBin
    Lint -.->|"禁止 Web 與核心引用 internal/gui"| WebPkg
```

---

## 3. 四層精度防線與公開環境安全規格

### 3.1 四層精度防線

1. **Layer 1：第三方稽核日誌重寫與 Append-Only 前綴鎖定**
   - 所有原始 transcript 先經過濾雜訊（OMP `type="custom"`、Claude `isSidechain: true` 與 `summary`/`system`/`isMeta`），以 `[STEP k] Developer requested ...`、`[STEP k] MainAgent ran ...` 第三人稱格式渲染並寫入 SQLite `steps.rendered` 鎖定，避免審查模型與主 Agent 混淆，同時保持「系統提示 → 歷史 STEP 1 至 k → 變動尾段（Watchlist 與本次指令）」順序不變，盡力提升供應商 KV Context Cache 命中率。
2. **Layer 2：Go 確定性驗證閘門（不經模型）**
   - **原文存在性**：檢查 `evidence[].quote` 是否逐字出現於對應 `transcript` 或 `git diff`，任一筆不符即整筆丟棄。
   - **過期檢查（Stale Check）**：引用的狀態若已被後續步驟覆寫或修正（例如後續重跑測試轉綠），立刻淘汰。
   - **抑噪、冷卻與退避**：重複 `topic_key` 與使用者標記過 `knew_this` 的主題直接吞掉（發生在 Critic 之前，不消耗模型呼叫）；同會話 90 秒冷卻；`dismiss` 後依 `6 -> 10 -> 16` 步動態退避。
3. **Layer 3：Adversarial Critic（對抗式複審）**
   - 獨立模型呼叫進行三題是非審核（引文是否足以支持結論、使用者是否尚未知情或未決定、放著不管的後果是否值得此刻打斷），任一題不通過即吞掉氣泡或降級為 Lv.1 `side_eye`。
4. **Layer 4：`sideeye eval` 離線黃金集回歸**
   - 內建 `internal/eval/testdata/golden/` 30 份脫敏案例（`blind_spot`、`normal`、`stale`、`hallucination`、`noise` 各 6 份，涵蓋 Codex、OMP、Claude Code 格式），CLI 與測試同時斷言 `Precision >= 85%`、`無據幻覺漏出率 = 0%`、`靜默率 >= 90%`。使用者按「誤報」產出之去識別化 `fp-YYYYMMDD-<topic_key>.json`（權限 `0600`）可補充回歸樣本。

### 3.2 公開環境安全與資源隔離規格（Arm A1-1 與 `cmd/sideeye-web`）

- **`systemd` 行程隔離（`deploy/systemd/sideeye-web.service`）**：以低權限 `User=sideeye`、`Group=sideeye` 執行，開啟 `NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=strict`、`ProtectHome=true`、`ProtectKernelTunables=true`、`ProtectKernelModules=true`、`ProtectControlGroups=true`、`RestrictSUIDSGID=true`、`LockPersonality=true`，僅允許寫入 `ReadWritePaths=/var/lib/sideeye-web`，啟動前以 `ExecStartPre=/usr/local/bin/sideeye-web --check-env` 校驗設定。
- **反向代理與隱私邊界（`deploy/nginx/sideeye.tinyyana.com.conf`）**：`sideeye-web` 僅監聽本機 `127.0.0.1:8080`，由 Nginx 反向代理對外提供 HTTPS 服務；Nginx 關閉訪客紀錄（`access_log off;`）；伺服器設定嚴格 `Content-Security-Policy`；僅於驗證來自受信任本地反向代理 CIDR 時才解析轉發標頭，`SIDEEYE_WEB_TRUST_CF_HEADER` 預設維持 `false`（須確定源站防火牆或 Authenticated Origin Pulls 僅允許 Cloudflare 連線後才可啟用）；單 IP 限流對 IPv4 取 `/32`、對 IPv6 聚合至 `/64` 首碼並清除 zone。
- **沙盒執行安全與方案 A 目標隔離**：
  - 截至 `d2336ea`，公開 `/api/chat` 採零工具純文字沙盒（無檔案讀寫、無網路、無命令執行），對話僅存會話記憶體並於閒置逾時清除，頁面明確揭露輸入送往第三方模型。
  - 推進中之真實 `omp` × SideEye Go Core 線上橋接採用**方案 A 受限工具隔離**：禁止任意 `bash` 執行，為單次試用建立隔離一次性工作區並在結束後自動清理，確保真實 `.jsonl` 旁觀流程不外洩宿主環境或持久化殘留。
- **跨重啟原子預算護欄與方案 C 靜態備援**：
  - `SIDEEYE_WEB_USAGE_STATE_PATH`（`/var/lib/sideeye-web/usage.json`）搭配 `internal/lockfile` 進行跨重啟原子額度預留與累積記帳（範本預設活動總上限 `SIDEEYE_WEB_CAMPAIGN_BUDGET_USD=8.0`、累積上限 `SIDEEYE_WEB_CAMPAIGN_MAX_CALLS=1200`、單 IP 每日 HMAC 分桶 `20` 次、全站每日 `150` 次、單會話 `6` 輪、`15s` 超時）；狀態檔損毀或達限一律 fail-closed 退回預錄劇本示範回放，不產生 500 錯誤頁。
  - 若須離線備援或無後端託管，`sideeye-web --export-static <dir>` 可預先透過真實審查管線計算 3 套劇本、寫入 `./data/static-bundle.json` 並產出純靜態站（支援根路徑與 `/SideEye/` 子路徑）。

---

## 4. 實測基準與驗證追蹤表

### 4.1 `sideeye eval` 黃金集離線回測（`d2336ea` 本機實測）

執行指令：`go run ./cmd/sideeye eval`（對齊 `origin/main` `d2336eacb198fe2c53cd93da915b27f487530c88`）

| 評估指標 | 門檻／目標 | 實測數值 | 測試條件與明細 | 狀態 |
|---|---|---|---|---|
| 總通過數 | 30 案例 | **`30/30`** | `blind_spot` 6、`normal` 6、`stale` 6、`hallucination` 6、`noise` 6 | **通過** |
| Precision（精準率） | `>= 85%` | **`100.0%`** | `blind_spot 6/6`（`signal 6`），誤報 0 | **通過** |
| 無據幻覺漏出率 | `0%` | **`0.0%`** | 6 份幻覺誘發案例全數遭 Layer 2／Layer 3 攔截 | **通過** |
| 無問題／陳舊／雜訊靜默率 | `>= 90%` | **`100.0%`** | `normal 6/6`、`stale 6/6`、`noise 6/6` 共 18 份均維持 `signal 0` | **通過** |
| 離線執行耗時 | 數十毫秒級 | **`total 45.0 ms`、`p50 1.1 ms`、`p95 3.9 ms`** | 確定性回放 Provider（不含真實 API 網路延遲） | **已實測** |

### 4.2 建置、測試、原生雙視窗與 Web 實測基準

| 驗證項目 | 對應基線／PR | 量測方式與條件 | 實測結果 | 狀態 |
|---|---|---|---|---|
| 靜態檢查、兩時區競態測試與三平台交叉編譯 | `d2336ea` | `go vet ./...`、預設時區與 `TZ=UTC` 之 `go test -race -count=1 ./...`、`harness-lint.sh`、`verify-character-pack.sh`、`node --check web/*.js`、`cross-build.sh` | 全數通過（`darwin/arm64`、`windows/amd64`、`linux/amd64` 均以 `CGO_ENABLED=0` 編譯成功） | **已實測通過** |
| 原生桌寵記憶體（`phys_footprint`） | M1.5 Spike / PR #14 (`edbb040`) | macOS Apple Silicon 實機以 Activity Monitor 口徑 `phys_footprint` 量測（排除共享映射頁） | M1.5 無圖探針待機 `31–32 MB`（peak `36–39 MB`）、呼吸 `39 MB`、開卡 `34–39 MB`；M2 PR #14 內嵌原創 6 差分待機 `43.3 MB`、四情緒切換峰值 **`49.96 MB`**（低於 `50 MB` 門檻） | **macOS 已實測**（PR #22 複測與 Windows 11 待實測） |
| 原生畫面更新與焦點守衛 | M1.5 Spike / PR #8/#12/#22 | macOS Apple Silicon 實機探針＋`internal/pet` 20 秒排程模擬 | M1.5 待機 CPU `0.0%`、呼吸 60 FPS（平均 CPU 8.6%），M2 排程模擬待機降至 `18.3 FPS`；`Panel` 焦點守衛四條路徑歸還成功（閃爍 `250–284 ms`、空窗約 `0.36 s`）；`SIGTERM` 退出約 `0.04–0.13 s` | **macOS Spike 已實測**（PR #22 有頭復驗待執行） |
| `sideeye emit` 單次延遲 | M1／M2 | macOS Apple Silicon 無常駐實例壓測 60 次 | `p50 6.4 ms`、`p95 8.8 ms`（連結 `mygo` 後） | **部分實測**（有常駐實例與 Windows 待測） |
| Web 體驗殼視覺與 TUI 半塊去噪 | PR #13/#15/#18/#21 (`80941ba`) | 桌面 `1440×900` 與手機 `390×844` 無頭瀏覽器檢驗、`tui_test.go`、`export_static_test.go` | TUI 平塗量化去噪（常態 8–10 色、臉中央 0 雜點、0 異常孤點；6 姿態與 `alert` 各 `448` 格一致）；Web 整數格 Canvas（`196×224` 桌機、`112×128` 手機）、嚴格貼底、`0` console/pageerror；`--export-static` 47 檔無頭伺服全 200 | **本機與無頭實測通過** |

### 4.3 尚未完成實機驗證之清單（誠實揭露）

1. **`sideeye eval --live`**：使用真實模型 API 金鑰與端點執行端到端黃金集回測與延遲評估（含 DeepSeek 參數與快取對照）。
2. **Windows 11 實機驗證**：透明視窗、15.6 ms `SetInputRegion` 輪詢之閒置 CPU 與 DWM 殘影、焦點歸還、`: sideeye-hook-form=1;` shell 語法相容性，以及 `sideeye ledger` 反斜線 `cwd` 路徑。
3. **Claude Code 實機 hook 聯調**：真實 Claude Code 環境載入 `settings.json`、`isSidechain` 與 `SubagentStop` 之實機 payload 驗證。
4. **PR #22 原生雙視窗有頭實機復驗**：氣泡自適應輸入區域、`CardBounds` 固定底緣與 `phys_footprint` 複測。
5. **真實 `omp` × SideEye Core Web 橋接合併與 Arm A1-1 線上冒煙**：包含 TLS、Nginx、跨重啟預算累積、`--live` 沙盒對話、降級路徑與 3 至 5 位同學小型試用紀錄。
6. **真實 24-bit 真彩終端 App 目視觀感**：`sideeye tui-preview` 於支援 24-bit TrueColor 之終端機實際顯色驗證。

---

## 5. 素材、來源與開源授權摘要

完整盤點與逐模組版權文字以 [`docs/ASSETS_AND_LICENSES.md`](../ASSETS_AND_LICENSES.md) 與 [`THIRD_PARTY_NOTICES.md`](../../THIRD_PARTY_NOTICES.md) 為準（以下僅摘要對應審查範圍）：

- **第一方程式與原創素材（MIT，`Copyright (c) 2026 TinyYana`）**：原創 6 張 `512×512` RGBA8 PNG 差分與 `character.json`、衍生 26 張 Keshin 分件 PNG（僅內嵌於 `cmd/sideeye-web`）、同源 `tui.json`（`28×32`）、手寫單頁前端 `web/`（含 `web/favicon.svg` 與取自 MIT 授權 Radix Colors 調整後之色值）、`deploy/` 與 `scripts/`。
- **第三方契約借鑑**：`keshin/model.json` 借鑑 [Keshin2D](https://github.com/rotejin/Keshin2D) 與 [Keshin2D Unlimited](https://github.com/sa2kiryo/Keshin2D-Unlimited)（MIT），經查證零搬運上游圖素、程式碼或 MediaPipe。
- **零外部 UI 依賴稽核**：無內嵌字體、無音效／影片、無第三方前端套件、無外部 CDN。
- **Go 依賴（`go.mod` 5 直接＋14 間接）**：直接依賴為 `BurntSushi/toml`（MIT）、`Cyenoch/mygoui`（MIT）、`egoist/mygo`（MIT）、`golang.org/x/sys`（BSD-3-Clause）、`modernc.org/sqlite`（BSD-3-Clause）；間接依賴含 `purego`（Apache-2.0 及其內移植 Go 檔之 BSD-3-Clause）、`go-text/typesetting`（Unlicense OR BSD-3-Clause）與純 Go 轉譯 SQLite／libc 標頭繼承聲明，分發二進位時依 `THIRD_PARTY_NOTICES.md` 第 5 節保留聲明。

---

## 6. 實拍截圖對應路徑索引

規劃於 12/13–12/15 完成有頭實機與線上實拍後，依下列路徑補齊圖片檔案並嵌入期末簡報與報告：

| 索引路徑 | 對應介面與驗證場景 |
|---|---|
| `docs/report/assets/native-pet-idle-bubble.png` | 原生桌寵貼底、透明穿透與氣泡自適應（`cmd/sideeye`） |
| `docs/report/assets/native-detail-card-expanded.png` | Detail Card 展開查證動作、逐字證據與主次回饋列（`cmd/sideeye`） |
| `docs/report/assets/cli-ledger-adr-draft.png` | `sideeye ledger` 唯讀查詢、Shadow ADR 與 `AGENTS.md` 草稿輸出 |
| `docs/report/assets/web-desktop-1440-2d.png` | 公開版 `1440×900` 2D 分件貼底與真實 `omp` × Core 工作區（`cmd/sideeye-web`） |
| `docs/report/assets/web-desktop-1440-tui.png` | 公開版 `1440×900` TUI 像素化半塊 Canvas 與觀察者抽屜軌跡 |
| `docs/report/assets/web-mobile-390.png` | 公開版 `390×844` 手機排版、單行輸入框與折疊抽屜 |
