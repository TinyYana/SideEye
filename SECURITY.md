# 安全政策

## 通報漏洞

優先使用 GitHub 的 private vulnerability reporting：到本 repo 的 Security 分頁，選 Report a vulnerability。這個入口只有在 repo 公開且維護者啟用該功能後才會出現。

如果看不到該按鈕，先開一則公開 issue，只寫「需要私下通報安全問題」，不寫漏洞細節；或透過維護者 GitHub 個人頁公開的聯絡方式私下聯絡。維護者會改走私下管道收細節。

任何情況都不要在公開 issue 或 PR 貼出漏洞細節與可利用的範例。

通報時請附上：影響的版本或提交、重現步驟、預期與實際行為、你認為的影響範圍。

## 範圍

SideEye 在本機執行，讀取宿主 coding agent 的事件與 transcript。以下屬於安全問題：

- 事件協定被本機其他程式或遠端位址濫用（`runtime.json` 權限、token、loopback 綁定）。
- `sideeye setup` 覆蓋或破壞使用者既有的設定。
- `sideeye emit` 阻斷、延遲或改變宿主 agent 的行為。
- secrets 被寫入 repo、日誌、輸出或送往非預期的服務。

## Secrets

模型金鑰只存在環境變數或 `~/.sideeye/`，不入版。如果你發現 repo 中有疑似金鑰的字串，請照上面的方式通報，不要公開貼出。
