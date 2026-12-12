# SideEye

SideEye 的目標是旁聽 coding agent 的對話，只在有據時用桌寵提醒你「該知道」或「留意」。設計上永遠唯讀、不阻斷宿主 agent，也不往對話注入任何文字。

## 安裝

macOS 與 Linux：

```sh
curl -fsSL https://sideeye.tinyyana.com/install.sh | sh
```

Windows PowerShell：

```powershell
irm https://sideeye.tinyyana.com/install.ps1 | iex
```

腳本下載對應平台的壓縮包與 `SHA256SUMS`，雜湊相符才解壓安裝，不符就中止並保留原有的 `sideeye`，最後執行 `sideeye setup` 掛載 Codex、Claude Code 與 OMP。預設裝到 `~/.local/bin`（Windows 是 `%LOCALAPPDATA%\SideEye\bin`），用 `SIDEEYE_INSTALL_DIR` 改目錄、`SIDEEYE_SKIP_SETUP=1` 只安裝不掛載。支援 macOS（arm64、x86_64）、Windows x64 與 Linux x64；壓縮包也能從網站的「桌面插件」頁直接下載。

模型連線：本機已有 `omp`、`claude` 或 `codex` CLI 時會直接沿用，免另外申請 API Key。想改走直連 API，把 `LLM_API_KEY`（可加 `LLM_BASE_URL`、`LLM_MODEL`）寫進 `~/.sideeye/env` 並收緊權限：

```sh
chmod 600 ~/.sideeye/env
```

裝完後三步：

1. 執行 `sideeye`，桌寵會停在螢幕右下角
2. 進 Codex 輸入 `/hooks`，信任 SideEye 的 hook
3. 執行 `sideeye doctor`，一秒確認連線

`sideeye doctor` 會檢查桌寵有沒有在跑、三家 agent 的 hooks 指向的執行檔還在不在、實際用哪個模型後端，並請桌寵在右下角冒出一句確認。哪一項不對，它會直接說下一步。

狀態：早期開發。審查管線、決策帳本、桌寵與公開 Web 體驗殼都已實作並有無頭測試；有頭實機驗證還沒完成（見下方「驗證範圍」）。規格以 [`docs/SPEC.md`](docs/SPEC.md) 為準。

## 目前已有

單一純 Go 執行檔 `sideeye`（`CGO_ENABLED=0`）：

| 命令 | 作用 |
|---|---|
| `sideeye` | 桌寵常駐模式：本機事件伺服器、審查管線、桌寵與 Detail Card。`--no-gui` 退回純伺服器 |
| `sideeye serve` | 預設無 GUI 的常駐實例；加 `--pet` 等同裸 `sideeye`。提供本機 `/v1/tui-state` 與 `/v1/feedback` 供終端桌寵共用 |
| `sideeye tui` | 獨立互動終端桌寵模式（適合 Codex、Claude Code 分割窗、tmux 與 SSH）：自動附掛既有實例或內建啟動無頭旁聽，支援半塊字符小人、氣泡、展開證據卡與 1–4 快捷回饋 |
| `sideeye emit` | 給 adapter 的 hook 入口：任何情況都 exit 0、不等 stdin EOF，只有 Codex `Stop` 輸出 `{"continue":true}`，`--source claude` 的 stdout 一律空白 |
| `sideeye setup` | 非破壞式冪等地掛載 Codex hooks、Claude Code `settings.json` hooks 與 OMP 擴充（含原生內嵌 TUI 桌寵 Widget 與 `/sideeye` 指令，互動式啟動 OMP 時自動背景拉起無頭 `sideeye serve`；`--codex-home`、`--claude-home`、`--omp-home` 可指定目錄，`--remove` 只移除 SideEye 自己的項目），只在你主動執行時寫入 |
| `sideeye doctor` | 一秒自檢：桌寵有沒有在跑、Codex、Claude Code 與 OMP 的 hooks 是否掛好且指向的 `sideeye` 還在、模型後端用哪個，再請桌寵冒出確認氣泡（`--ping=false` 跳過；`--llm` 實際呼叫一次模型量秒數）。不印任何金鑰 |
| `sideeye eval` | 離線黃金集回測：30 份內建案例（Codex、OMP、Claude Code 格式）跑完整真實管線，輸出 Precision、幻覺漏出率與靜默率；`--live` 改用真實模型 |
| `sideeye ledger` | 查詢與匯出某個專案的決策帳本：`--export-adr` 產生 Shadow ADR，`--export-drafts` 把同一主題重複觸發 2 次以上的紀錄寫成 `AGENTS.md` 草稿。只建立新檔，不改寫你的 `AGENTS.md` |
| `sideeye tui-preview` | 在終端用半塊字符預覽角色 |

核心：Codex、OMP、Claude Code 輸入的正規化與 JSONL 增量讀取、第三方稽核日誌、Stage 1/2 雙階段審查，加上逐字證據、過期與抑噪閘門和對抗式 Critic 的防線；回饋列的四個出口（歸檔、原本就知道、誤報、忽略）寫進本機 SQLite 決策帳本。

另有公開 Web 體驗殼 `sideeye-web`（`cmd/sideeye-web`、`internal/web`、`web/`），與原生執行檔單向分離：免金鑰劇本回放；即時對話在隔離的一次性工作區裡啟動真實 `omp` 子程序，旁觀它產生的真實 `.jsonl`，金鑰只留在本機代理，不給 `omp`。沒有 `omp` 或金鑰時自動退回劇本回放。即時對話讀 `LLM_API_KEY`，端點與模型預設 `https://api.openai.com/v1` 與 `gpt-6-luna`，可用 `LLM_BASE_URL`、`LLM_MODEL` 覆寫成任一 OpenAI-compatible 服務。網站另外提供 `/install.sh`、`/install.ps1` 與 `/releases/` 下載，部署做法見 [`deploy/DEPLOY.md`](deploy/DEPLOY.md)。

## 驗證範圍

- 已實測：macOS `darwin/arm64` 上的單元與整合測試、三平台（darwin/arm64、windows/amd64、linux/amd64）`CGO_ENABLED=0` 交叉編譯、內建 30 份黃金集離線回測，macOS 上透明穿透、`Panel` 焦點與資源用量的視窗 Spike（見 `docs/MYGO_SPIKE_NOTES.md`），以及 macOS 上本機四平台打包與 `install.sh` 端對端安裝（含竄改壓縮包被拒）。
- 待實測：`install.ps1` 在真實 Windows 上的安裝與 PATH 寫入、`install.sh` 在真實 Linux 上的安裝、Windows 11 的視窗行為與 `sideeye ledger` 路徑處理、真實模型（`eval --live`）的回測、桌寵有頭實機驗證（雙視窗、焦點歸還、記憶體與 FPS）、Claude Code 實機 hook 聯調（`settings.json` 載入、`isSidechain` 與 `SubagentStop` 的真實行為）。
- 規劃中：Antigravity adapter。Claude Code adapter（`internal/adapter/claude`、`--source claude`、`setup --claude-home`）已有無頭實作與測試，但尚未在真實 Claude Code 上聯調，一律待實測。

設計上精準優先於召回：沒有逐字證據的訊號一律丟棄。兩種訊號：`you_should_know` 補齊缺少的概念，`heads_up` 揭露主 agent 沒明說的決策、代價或跳過的驗證。里程碑見 `docs/SPEC.md` 第 8 節。

## 文件

| 文件 | 內容 |
|---|---|
| [`docs/SPEC.md`](docs/SPEC.md) | 規格書與里程碑 |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | 模組職責、四層精度防線、實測指標 |
| [`docs/DESIGN_SYSTEM.md`](docs/DESIGN_SYSTEM.md) | 視覺與互動規範 |
| [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) | 依賴的實測版本與未驗證項目 |
| [`docs/ASSETS_AND_LICENSES.md`](docs/ASSETS_AND_LICENSES.md) | 素材、來源與授權總清冊 |
| [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md) | 第三方聲明：契約借鑑、全部依賴的版本與授權 |

## 開發

需要 Go 1.27.3（`go.mod` 固定版本，`GOTOOLCHAIN=auto` 會自動下載）。

```sh
bash scripts/harness-lint.sh
go vet ./...
go test -race ./...
bash scripts/cross-build.sh
```

本機打包四個平台的壓縮包、`SHA256SUMS` 與 `manifest.json`（不使用 CI 額度，需要 `go` 與 `zip`）：

```sh
bash scripts/package-release.sh --version v0.1.0 --out ./dist
```

貢獻流程見 [`CONTRIBUTING.md`](CONTRIBUTING.md)，安全通報見 [`SECURITY.md`](SECURITY.md)。

## 素材、來源與授權

SideEye 的程式與第一方素材以 [MIT 授權](LICENSE) 釋出（Copyright (c) 2026 TinyYana）。

- [`docs/ASSETS_AND_LICENSES.md`](docs/ASSETS_AND_LICENSES.md)：原創角色圖、Web 分件、TUI 字符包的來源與產製流程，以及字體、圖示、音效與外部 CDN 的稽核結果（皆無內嵌字體、音效與外部 CDN）。
- [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)：Keshin2D 契約借鑑、Radix Colors 色票來源，以及 `go.mod` 全部直接與間接依賴的版本、上游、授權與版權行。
- 依賴轉譯生成檔裡的授權例證見 [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) 第 9.3 節。
