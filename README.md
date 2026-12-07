# SideEye

SideEye 的目標是旁聽 coding agent 的對話，只在有據時用桌寵提醒你「該知道」或「留意」。設計上永遠唯讀、不阻斷宿主 agent，也不往對話注入任何文字。

狀態：早期開發，尚無可安裝的發行版，模型審查與桌寵都還沒有實作。規格以 [`docs/SPEC.md`](docs/SPEC.md) 為準。

## 目前已有

- `sideeye version`、`emit`、`serve` 與 `setup`：`emit` 任何情況都 exit 0、不等 stdin EOF；`setup` 非破壞式冪等地掛載 Codex hooks 與 OMP 擴充；`serve` 是 M1 過渡的無 GUI 本機事件伺服器。
- JSONL 增量讀取與 Codex、OMP 輸入的正規化。
- 事件協定、嚴格 JSON 解碼、審查輸出契約與角色包契約的型別與測試。
- 依賴探針、`CGO_ENABLED=0` 的三平台交叉編譯檢查，以及 macOS 上透明穿透、`Panel` 焦點與資源用量的視窗 Spike（結果見 `docs/MYGO_SPIKE_NOTES.md`）。

## 規劃中

- 旁聽 Codex CLI 與 OMP 的事件與 transcript（Claude Code、Antigravity 之後再接）。
- 把 transcript 改寫成第三方稽核日誌，由模型審查，再經逐字證據核對與對抗式複審才會出聲。精準優先於召回，沒有逐字證據的訊號一律丟棄。
- 兩種訊號：`you_should_know` 補齊缺少的概念，`heads_up` 揭露主 agent 沒明說的決策、代價或跳過的驗證。
- 桌寵 GUI 與公開 Web Demo。里程碑見 `docs/SPEC.md` 第 8 節。
- 單一純 Go 執行檔，`CGO_ENABLED=0`，可在 macOS、Windows、Linux 編譯。

## 文件

| 文件 | 內容 |
|---|---|
| [`docs/SPEC.md`](docs/SPEC.md) | 規格書與里程碑 |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | 模組職責、四層精度防線、實測指標 |
| [`docs/DESIGN_SYSTEM.md`](docs/DESIGN_SYSTEM.md) | 視覺與互動規範 |
| [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) | 依賴的實測版本與未驗證項目 |

## 開發

需要 Go 1.27.3（`go.mod` 固定版本，`GOTOOLCHAIN=auto` 會自動下載）。

```sh
bash scripts/harness-lint.sh
go vet ./...
go test -race ./...
bash scripts/cross-build.sh
```

貢獻流程見 [`CONTRIBUTING.md`](CONTRIBUTING.md)，安全通報見 [`SECURITY.md`](SECURITY.md)。

## 授權

SideEye 以 [MIT 授權](LICENSE) 釋出。第三方依賴各有自己的授權，盤點與分發時要附的聲明見 [`docs/MYGO_SPIKE_NOTES.md`](docs/MYGO_SPIKE_NOTES.md) 第 9 節。
