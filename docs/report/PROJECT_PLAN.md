# SideEye 專題計畫書

課程：《智慧人機互動》（HAII）期末專題
對齊基線：`origin/main`（`dbfd8fbfc13aa9d58591a8d647b6307a794baac5`，功能基線 PR #24 `049e081`，2026-12-09）
繳交期限：2026-12-16 23:59（NTUCOOL）
公開網址維持期限：2026-12-25

---

## 1. 研究問題與產品定位

### 1.1 自動化偏誤下的兩個認知缺口

把多步驟實作交給 Codex CLI、Oh My Pi（OMP）或 Claude Code 這類自主式 Coding Agent 跑完後，開發者常遇到兩個實際問題：

1. **認知負債（Cognitive Debt）**：Agent 跨多個檔案改寫程式，最後通常只回傳一段精簡結語。若只看結語就合併變更，專案裡會逐步累積未經理解的快取策略、同步條件或邊界假設；等到日後出錯要除錯，開發者往往沒有對應的心智模型可追查。
2. **隱性決策（Hidden Decisions）**：Agent 中途常自行做工程妥協，例如跳過 migration 測試、忽略錯誤回傳或改動預設行為。這些操作分散在數十 MB 的工具輸出與 JSONL 紀錄中，最後的摘要多半略過不提。

### 1.2 現有輔助機制的取捨

| 輔助做法 | 運作方式 | 在長任務中的代價 |
|---|---|---|
| 對話內（Inline）補充教學 | 把背景解說或審查意見直接插入主對話串 | 稀釋主 Agent 上下文、增加 token 成本，並打斷閱讀節奏 |
| 同步權限審批與模態彈窗 | 每次執行工具前跳窗要求人工確認 | 彈窗過密容易誘發審批疲勞；在自動化偏誤下，使用者往往機械式連按同意，反而略過真正高風險的改動 |
| 事後人工翻閱完整 Log | 任務結束後逐行比對原始 JSONL 與 `git diff` | 訊噪比過低，從大量工具輸出裡定位單一隱性決策的成本太高 |
| **SideEye 周邊視覺認知旁觀** | 把執行任務與認知監督拆為兩條獨立通道，只呈現有逐字證據的訊號 | 待機維持低存在感；抓到高風險時先給無字微表情，確認有據才浮出短鉤子，點擊才開詳情卡 |

### 1.3 雙軌架構與基線進度

SideEye 是跨 Agent、全程唯讀的旁觀系統，由同一套純 Go 核心（`CGO_ENABLED=0`）支撐本地桌面與公開網頁兩種形態：

- **原生桌面雙視窗 GPU 桌寵（`cmd/sideeye`）**：單一執行檔整合本機事件伺服器、增量 JSONL 讀取、四層精度防線、三出口帳本，以及 `mygo` 與 `mygoui` 雙視窗桌寵。Codex CLI 與 OMP 的 hook／擴充掛載已實作並有測試；Claude Code adapter（`internal/adapter/claude`）與 `setup --claude-home` 無頭實作已合併（`e0ab5e4`），真實 Claude Code 實機 hook 聯調列為待實測。
- **公開線上互動版（`https://sideeye.tinyyana.com`）**：獨立入口 `cmd/sideeye-web` 單向呼叫核心審查管線，編譯期禁止反向引用原生執行檔。網頁只做薄渲染層，不寫假聊天模擬；每個會話建立一次性隔離範例 Go 工作區，直接啟動真實 `omp`（Oh My Pi）子程序，並由 SideEye Go Core 旁觀真實 `.jsonl` 紀錄。
  - **截至 `049e081`／`dbfd8fb` 的進度**：`main` 已合併公開 Web 體驗殼底座（3 套預置盲點劇本走真實審查管線、2D 分件與 TUI 半塊字符桌寵、觀察者抽屜、`systemd` 跨重啟預算護欄、`--export-static` 靜態備援），以及直連真實 `omp` 的橋接層（PR #24，`049e081`）。每個會話跑在獨立的 `0700` Go 工作區與行程群組裡，透過 `ompProxy` 代理金鑰、限制白名單工具並以 `omp_guard.js` 的 `run_tests` 取代任意 `bash`，同時在啟動前等待 `prewarmDone` 預熱共享 `GOCACHE`。當主機缺少 `omp` 或金鑰時會自動降級為 `replay_fallback`；前端也已修好手機版 `pointer-events: none` 遮擋，並備妥 Arm A1-1 的 `systemd`、`--check-env` 與關閉緩衝的 Nginx 串流設定。Arm A1-1 實機部署、線上四情境冒煙與真實 DeepSeek `--live` 驗證仍待執行。

---

## 2. 人機互動設計：周邊視覺與漸進揭露

### 2.1 四級注意力打斷梯（Attention Ladder）

所有提醒都對應 `internal/pet` 的 `Mood` 狀態機，全程不搶鍵盤焦點、不彈模態框、不播音效：

| 級別 | 狀態（`mood`） | 桌寵視覺表現 | 氣泡表現 | 結束與降級方式 | 互動設計用意 |
|---|---|---|---|---|---|
| Lv.0 | `calm` | 緩慢呼吸（3.6 秒週期）與隨機眨眼 | 無 | 常態維持 | 待機時不干擾主工作區 |
| Lv.1 | `side_eye` | 瞥向一側（預設 `1500 ms`） | 無 | 自動降回 Lv.0 | Stage 1 預判高風險時先給無字周邊提示 |
| Lv.2 | `curious` | 切換關切神情並彈跳（`350 ms`） | 顯示 `hook_line`（上限 40 字），預設 `4000 ms` | 逾時先降回 Lv.1 再回 Lv.0 | 提醒值得補齊的背景概念（`you_should_know`）或中度留意 |
| Lv.3 | `alert` | 警覺神情（`talk_open.png`，禁用開口笑嘴型）配語意色標記 | 顯示 `hook_line`，持續停留 | 使用者開卡查看、忽略或回饋後才回 Lv.0 | 遇到有明確代價的隱性決策時保持可見，直到開發者確認 |

同一會話的氣泡觸發受 90 秒冷卻節流；使用者按下「忽略」（`dismiss`）後，該會話 Stage 2 審查步距依 `6 -> 10 -> 16` 步動態退避（`ledger.BackoffSteps`），避免反覆打斷。

### 2.2 雙語氣分層、觀察者抽屜與三出口帳本

- **雙語氣分層**：
  - **桌寵氣泡**：1 句短鉤子（上限 40 字），支援 `gremlin`、`dry_wit`、`mentor` 三種口吻，貼齊透明視窗右下底緣，氣泡寬度依文字自適應（`112–288` DIP），不擋住後方視窗輸入。
  - **Detail Card（ELI5 漸進揭露）**：點擊氣泡才開啟獨立 `Panel` 懸浮卡片。預設只顯示狀態列（「該知道」／「留意」與決策歸屬 `user`／`main_agent`／`shared`）、結論標題、白話說明與底部回饋列；「查看查證與證據」預設收合，點開才從固定底緣向上展開 1 個具體查證動作（`verify_action`）與逐字證據（`file:line` 或 `STEP k`）。
- **觀察者抽屜（Web 端）**：直接讀取當輪審查管線已經產出的判定軌跡（步驟範圍、防線通過與攔截原因），不額外呼叫 LLM；預設顯示給人閱讀的摘要紀錄，底層除錯欄位收進折疊區塊。
- **三出口知識帳本（`internal/ledger`）**：
  1. **個人知識筆記（`archive`）**：以 `O_EXCL` 獨佔建檔匯出含 YAML frontmatter 的去識別化 Markdown 條目，可直接收入筆記庫。
  2. **專案決策帳本（Shadow ADR）**：`sideeye ledger --export-adr` 依專案目錄 `cwd` 彙整紀錄與逐字證據。
  3. **Harness 規則草稿**：同專案同一 `topic_key` 累計至少 2 次獨立觸發（不含誤報）時，`sideeye ledger --export-drafts` 產出可複製貼上的 `AGENTS.md` 防呆草稿；系統只建新檔，絕不改寫專案既有的 `AGENTS.md` 或 `CLAUDE.md`。

---

## 3. 系統架構與漸進式打斷流程

### 3.1 整體系統架構圖

原生執行檔 `cmd/sideeye` 與公開 Web 體驗殼 `cmd/sideeye-web` 共用核心管線，由 `scripts/harness-lint.sh` 在編譯依賴圖強制檢查單向依賴與 GUI 隔離。下圖標示 `049e081` 已合入的原生與 Web 雙軌邊界：

```mermaid
flowchart LR
    subgraph Hosts["宿主 Coding Agent"]
        H1["Codex CLI"]
        H2["Oh My Pi (OMP)"]
        H3["Claude Code"]
    end

    subgraph Adapters["零阻斷 Adapter 與增量串流"]
        A1["sideeye emit (exit 0 / 150ms 上限)"]
        A2["sideeye-omp.ts (150ms fire-and-forget)"]
        A3["JSONL 增量讀取 (offset + inode + 4KB 錨點)"]
    end

    subgraph Core["純 Go 核心 (CGO_ENABLED=0)"]
        C1["本機事件伺服器 /v1/events 與過濾器"]
        C2["Layer 1 第三方稽核改寫與 SQLite append-only"]
        C3["Stage 1 (low) / Stage 2 (high) 雙階段審查"]
        C4["Layer 2 確定性閘門 (逐字引文 / 過時 / 抑噪)"]
        C5["Layer 3 Adversarial Critic 三題審核"]
        C6["Layer 4 sideeye eval 30 案例黃金集"]
        C7["三出口帳本 (筆記 / Shadow ADR / 草稿)"]
    end

    subgraph NativeUI["原生雙視窗 (mygo + mygoui)"]
        U1["透明穿透桌寵 (內嵌 6 差分 PNG)"]
        U2["Detail Card 獨立視窗 (4 回饋)"]
    end

    subgraph WebTrack["公開 Web 體驗殼 (sideeye.tinyyana.com)"]
        W1["cmd/sideeye-web (3 劇本 + 預算鎖 + --check-env + 靜態匯出)"]
        W2["薄渲染網頁 (2D 分件 / TUI 半塊 / 抽屜)"]
        W3["隔離範例工作區 omp 子程序 + 本機代理 (PR #24 已合入)"]
    end

    H1 --> A1 --> C1
    H2 --> A2 --> C1
    H3 --> A1
    H1 & H2 & H3 --> A3 --> C2
    C1 --> C2 --> C3 --> C4 --> C5 --> C7
    C5 --> U1 --> U2
    C6 -.-> C3
    W1 -->|"單向呼叫"| C2
    W1 --> W3
    W3 -->|"寫入真實 .jsonl"| A3
    C5 --> W1 -->|"NDJSON 串流"| W2
```

### 3.2 漸進式打斷互動流程圖

從主 Agent 執行工具到使用者檢視證據並沉澱紀錄，核心全程唯讀且不阻斷主對話：

```mermaid
sequenceDiagram
    participant Dev as 開發者
    participant Agent as 主 Coding Agent
    participant Hook as Adapter 與 JSONL 串流
    participant Core as SideEye Core (Layer 1-3)
    participant Pet as 桌寵氣泡與 Detail Card
    participant Ledger as SQLite 帳本與三出口

    Dev->>Agent: 下達實作任務
    Agent->>Agent: 執行工具並寫入 .jsonl
    Agent--)Hook: 非同步送出事件 (不等待回應)
    Hook->>Core: 增量讀取完整列並鎖定 Layer 1 步驟
    alt Stage 1 判為高風險
        Core-->>Pet: 切換 Lv.1 side_eye (1.5s 無字微表情)
    end
    Core->>Core: 累積 N 步或 turn_stop 觸發 Stage 2
    Core->>Core: Layer 2 逐字引文 / 過時 / 抑噪核對
    Core->>Core: Layer 3 Critic 三題是非複審
    alt 防線任一關未通過
        Core-->>Pet: 吞掉氣泡或維持低存在感
    else 三層防線全過
        Core-->>Pet: 顯示 Lv.2 curious 或 Lv.3 alert 短鉤子氣泡
        Dev->>Pet: 點擊桌寵或氣泡
        Pet->>Core: 標記看過並歸零 mood (Pipeline.Ack)
        Pet->>Dev: 開啟預設收合的 Detail Card (ELI5 說明)
        Dev->>Pet: 展開「查看查證與證據」確認指令與引文
        Dev->>Ledger: 點擊「歸檔 / 原本就知道 / 誤報 / 忽略」
    end
```

---

## 4. 里程碑與交付排程（12/7 至 12/25）

| 日期／階段 | 核心交付內容 | 目前狀態與對應基線 |
|---|---|---|
| 12/7 地基立案 | `SPEC.md`、`DESIGN_SYSTEM.md`、跨平台 `cross-build.sh` 與 `harness-lint.sh` | **已完成**（`f5c1fda`、`2f31907`） |
| 12/7–12/8 M1 核心管線與防線 | `emit`、Codex／OMP adapter、`audit` append-only、Layer 1–3、`sideeye eval` 黃金集 | **已完成**（`8270014`、`f04fb21`、`abfbefa`、`04146cd`） |
| 12/8 M2 原生桌寵與授權總清冊 | 原創 6 差分＋26 分件角色包（PR #11）、`CharacterRenderer` 與雙視窗（PR #8/#10/#12）、移除手繪向量改內嵌 6 差分（PR #14）、全倉素材來源與授權清冊（PR #20） | **已完成並合併**（`b0bc8c2`、`6941843`、`ac42bfc`、`441d6dc`、`edbb040`、`d9bf614`） |
| 12/8 跨宿主、三出口與公開底座 | Shadow ADR 與 `AGENTS.md` 草稿匯出（PR #16）、Claude Code adapter 與 30 案例黃金集（PR #19）、公開 Web 體驗殼與預算護欄／靜態匯出／TUI 去噪與貼底抽屜（PR #6/#7/#13/#15/#17/#18/#21） | **已完成並合併**（`088b611`、`b7b1b39`、`c5161ce`、`2423630`、`05c0dd3`、`40e361b`、`e0ab5e4`、`11b7fc7`、`80941ba`） |
| 12/9 PR #22 原生桌寵優雅化 | 氣泡依文字自適應寬度並同步輸入區矩形、CardBounds 底緣固定與極小工作區防越界、`cardGen` 世代防護與忙碌態鎖定 | **已完成並合併**（`d2336ea`） |
| 12/9 PR #23–#25 報告入倉、真實 `omp` Web 橋接與基線對齊 | 專題計畫書與系統規格書入倉（PR #23）；隔離範例 Go 工作區直連真實 `omp` × Go Core 橋接、本機金鑰代理、方案 A 受限工具與 `omp_guard.js` `run_tests`、行程群組回收、`prewarmDone` 冷快取同步、`replay_fallback` 降級、手機 `pointer-events: none` 與 Arm A1-1 `systemd`／`--check-env`（PR #24）；`AGENTS.md` 與專題報告狀態對齊 PR #24（PR #25） | **已完成並合併**（`530019c`、`049e081`、`dbfd8fb`） |
| 12/9–12/12 Arm A1-1 上線部署與真實模型驗證 | Arm A1-1 主機部署 `https://sideeye.tinyyana.com`，執行真實 DeepSeek `--live` eval、真實對話與線上四情境冒煙 | **待執行** |
| 12/13–12/15 試用、實拍與簡報定稿 | 邀請 3 至 5 位同學實際試用並彙整修正；補齊原生桌寵與 Web 實機截圖與展示影片；簡報定稿與固定網址複測 | **待執行** |
| 12/16 23:59 正式繳交 | NTUCOOL 完成網址、展示影片與簡報繳交 | **待執行** |
| 12/17–12/25 維運期 | 維持固定公開網址與每日預算監看，補齊跨平台實測紀錄 | **預定** |

---

## 5. 量化指標與驗證現況

下表依實際測試紀錄區分「已通過實測」與「尚待驗證」項目；PR #24 與 PR #25 未改動核心審查管線與原生 GUI，相關基準沿用對應基線的量測結果：

| 評估維度 | 指標項目 | 目標／門檻 | 實測結果與量測條件（截至 `dbfd8fb`／`049e081`） | 狀態 |
|---|---|---|---|---|
| 審查精準度 | Precision（`sideeye eval` 離線） | `>= 85%` | **`100.0%`**（`go run ./cmd/sideeye eval`，30 份脫敏案例涵蓋 Codex／OMP／Claude Code，`blind_spot` 6/6 出聲） | **已實測通過**（`--live` 待實測） |
| 防幻覺能力 | 無據幻覺漏出率 | `0%` | **`0.0%`**（6 份幻覺誘發案例全數攔截） | **已實測通過** |
| 靜默率（無問題案例） | 無問題／陳舊／雜訊靜默率 | `>= 90%` | **`100.0%`**（18/18：`normal` 6、`stale` 6、`noise` 6 全數靜默） | **已實測通過** |
| 離線執行速度 | `sideeye eval` 30 案例總耗時 | 數十毫秒級 | **`total 45.0 ms`、`p50 1.1 ms`、`p95 3.9 ms`**（`d2336ea` 本機實測，不含真實模型網路延遲） | **已實測** |
| 原生桌寵記憶體 | `phys_footprint`（macOS Apple Silicon 實機） | `< 50 MB` | M1.5 Spike 無圖探針待機 `31–32 MB`／開卡 `34–39 MB`；M2（PR #14 內嵌原創 6 差分）待機 `43.3 MB`、四情緒切換峰值 **`49.96 MB`**（餘裕約 `0.04 MB`） | **macOS 已實測通過**（PR #22 複測與 Windows 11 待實測） |
| 原生 Hook 延遲 | `sideeye emit` 單次執行耗時 | 數毫秒、零阻斷 | macOS Apple Silicon 無常駐實例 `p50 6.4 ms`、`p95 8.8 ms`（60 次） | **部分實測**（有常駐實例與 Windows 待測） |
| 建置與無頭測試 | `go vet`、兩時區 `go test -race`、三平台建置 | 全數通過 | 預設時區與 `TZ=UTC` 的競態測試、`harness-lint.sh`、`verify-character-pack.sh`、`node --check` 與 `CGO_ENABLED=0`（darwin/arm64、windows/amd64、linux/amd64）皆通過 | **已實測通過** |
| 公開 Web 前端與 `omp` 橋接 | `1440×900` 與 `390×844` 渲染、真實 `omp` 橋接與靜態備援 | 零水平溢出、零 Console 錯誤、端到端串流與降級正確 | PR #13/#15/#21 實機視覺複檢通過（TUI 常態 8–10 色、臉中央 0 雜點）；PR #24（`049e081`）macOS Apple Silicon 4 張瀏覽器實拍通過（含手機 `pointer-events: none`）；冷快取 `TestRealOmpEndToEndThroughRealCore` 4 子測試通過（本機假上游腳本驗明真實工具、守衛、`run_tests` 與真實 `.jsonl` 觸發 Core 訊號）；`--export-static` 47 檔無頭伺服全 200 | **本機實測通過**（Arm A1-1 部署、線上四情境冒煙與真實 DeepSeek `--live` 待測） |
| 尚待實測項目 | 真實模型、跨平台與試用驗證 | 尚待補測項目 | Arm A1-1 實機部署與線上四情境冒煙、真實 DeepSeek `--live` eval 與對話、Windows 11 實機、Claude Code 實機 hook 聯調、真實 24-bit 終端 App 觀感、同學小型試用紀錄與待補截圖檔 | **待實測** |

---

## 6. 素材、來源與開源授權總表

專案程式碼與第一方原創素材以根目錄 [`LICENSE`](../../LICENSE) 的 **MIT 授權**釋出（`Copyright (c) 2026 TinyYana`）。完整盤點方法、未另行記載項目與全部 19 個模組逐項授權，以 [`docs/ASSETS_AND_LICENSES.md`](../ASSETS_AND_LICENSES.md) 與 [`THIRD_PARTY_NOTICES.md`](../../THIRD_PARTY_NOTICES.md) 為準；以下是與本次專題審查相關的項目摘要：

| 類別 | 項目內容 | 來源與產製說明 | 授權／聲明 | 進入成品範圍 |
|---|---|---|---|---|
| 原創角色差分圖 | `assets/characters/default/` 6 張 `512×512` RGBA8 PNG ＋ `character.json` | 第一方依文字描述離線生成原畫並修整，無參考圖（生圖模型版本與修圖軟體未另行記載；AI 生成內容保護範圍依法域而異） | MIT（`Copyright (c) 2026 TinyYana`） | `cmd/sideeye` 與 `cmd/sideeye-web` 皆內嵌 |
| Web 2D 動態分件 | `keshin/model.json` ＋ 26 張裁切 PNG | 第一方衍生自同一張原畫；契約格式借鑑 [Keshin2D](https://github.com/rotejin/Keshin2D) 與 [Keshin2D Unlimited](https://github.com/sa2kiryo/Keshin2D-Unlimited)，未搬運上游圖素、程式碼或 MediaPipe | MIT（第一方圖素＋借鑑契約 MIT 聲明） | 僅 `cmd/sideeye-web`（`cmd/sideeye` 不打包） |
| TUI 半塊字符包 | `tui.json`（`28×32` 像素、7 姿態，實際佔 `28×16` 終端字元格） | 第一方由 6 張原創 PNG 經 `scripts/gen_tui.go` 離線可重現轉換 | MIT | `cmd/sideeye` 與 `cmd/sideeye-web` |
| UI 字體、音效與 CDN | 系統字體堆疊、CSS 繪製、`web/favicon.svg` | 零內嵌字體、零音效／影片、零第三方前端套件、零外部 CDN（嚴格 CSP `default-src 'self'`）；色票取自 Radix Colors（MIT） | MIT（第一方手寫前端與色票聲明） | `cmd/sideeye-web`（`embed.FS`） |
| `go.mod` 直接依賴（5 個） | `BurntSushi/toml`、`Cyenoch/mygoui`、`egoist/mygo`、`golang.org/x/sys`、`modernc.org/sqlite` | 各上游模組 | `MIT`（3 個）、`BSD-3-Clause`（2 個） | GUI 依賴僅進 `cmd/sideeye` |
| `go.mod` 間接依賴（14 個） | `purego`、`go-text/typesetting`、`modernc.org/libc` 等 | 各上游模組（含純 Go 轉譯 C 標頭的繼承聲明，詳見 `THIRD_PARTY_NOTICES.md` 第 5 節） | `MIT`、`BSD-3-Clause`、`Apache-2.0`、`Unlicense OR BSD-3-Clause` | 依平台目標編入，詳見清冊第 4.1 節 |

---

## 7. 截圖占位與實拍對應路徑表

預計在 12/13–12/15 完成真實 `omp` 上線部署與錄影後，依下表路徑補齊檔案並嵌入期末報告與簡報；目前均尚未拍入：

| 截圖檔位（規劃路徑） | 展示場景與檢核重點 | 對應版本／基線 | 目前狀態 |
|---|---|---|---|
| `docs/report/assets/native-pet-idle-bubble.png` | 原生桌寵貼齊工作區右下角底緣、透明背景穿透與自適應深色氣泡 | `cmd/sideeye`（PR #14 / PR #22） | 待實機補拍 |
| `docs/report/assets/native-detail-card-expanded.png` | Detail Card 展開「查證與證據」後固定底緣上延、ELI5 說明與主次回饋列 | `cmd/sideeye`（PR #22 `d2336ea`） | 待實機補拍 |
| `docs/report/assets/cli-ledger-adr-draft.png` | `sideeye ledger` 列出決策紀錄、`--export-adr` 與 `--export-drafts` 輸出示例 | `cmd/sideeye`（PR #16 `40e361b`） | 待實機截取 |
| `docs/report/assets/web-desktop-1440-2d.png` | `https://sideeye.tinyyana.com` 桌機 `1440×900` 2D 分件貼底桌寵與實時工作區 | `cmd/sideeye-web`（PR #21＋PR #24 `049e081` 真實 `omp` 橋接） | 待上線後實拍 |
| `docs/report/assets/web-desktop-1440-tui.png` | Web「TUI 字符」整數格 Canvas（`196×224` 像素化對齊）與觀察者抽屜精簡軌跡 | `cmd/sideeye-web`（PR #21 `80941ba`） | 待上線後實拍 |
| `docs/report/assets/web-mobile-390.png` | 手機 `390×844` 無水平溢出、單行輸入框零裁切與折疊抽屜版面 | `cmd/sideeye-web`（PR #21 `80941ba`） | 待上線後實拍 |
