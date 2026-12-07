# 貢獻指南

歡迎任何人以自己的身分開 issue 與 PR。專案有多位維護者，沒有單一決策者。

## 開始之前

先讀 [`AGENTS.md`](AGENTS.md)：核心紅線、目錄職責與驗證指令都在那裡。紅線的核心是 SideEye 永遠唯讀、不阻斷宿主 agent、精準優先於召回。

較大的改動先開 issue 討論。規格標「待實測」或「待維護者決定」的項目，實測或決定之前不當成事實使用。

## 流程

1. 從 `main` 開分支，改動盡量小而單一。
2. 本機跑完驗證：

   ```sh
   bash scripts/harness-lint.sh
   go vet ./...
   go test -race ./...
   bash scripts/cross-build.sh
   ```

   harness-lint 只掃已追蹤的檔案，新增檔案先 `git add`。CI 在 Linux 與 macOS 跑同一組。
3. 開 PR 指向 `main`，填寫 PR 範本。至少一位非作者的維護者核准後以 squash 合併。
4. 行為改動要同步更新 `docs/SPEC.md`。依賴升版（mygo、mygoui 仍為 0.x）要重跑 `cross-build.sh` 並更新 `docs/MYGO_SPIKE_NOTES.md`。

## 身分與署名

- 用自己的 git 身分提交。公開專案建議使用 GitHub 提供的 noreply 信箱，或自選的公開信箱；不要用不想公開的私人信箱。
- 我們採用 DCO：每個提交都要有 `Signed-off-by:`（`git commit -s`），表示你有權依本專案的 MIT 授權（見根目錄 `LICENSE`）提交這份內容，你提交的內容也以 MIT 授權釋出。DCO 是人的聲明，AI 工具不能替人簽。自動檢查尚未啟用，由審查者人工確認。
- 人類共同作者照常用 `Co-authored-by:`，lint 不會攔。
- 不得由 AI 工具自行在提交或 PR 加上 AI 的 `Co-authored-by:`、`Generated with ...` 行銷署名或 session 連結。你可以使用 AI 輔助，但提交者要逐行審過、對內容負責，並在 PR 說明誠實寫出哪些地方靠 AI 完成。`harness-lint.sh` 只檢查待審的提交範圍，違規時依訊息用 `git commit --amend` 或 rebase 移除。

## 實測誠實性

PR 說明要分清楚：

- 已實測：寫出命令、環境與結果。
- 只是推測或只讀過原始碼：明講。
- 視窗透明、點擊穿透、焦點行為在 Spike 完成前一律標「未驗證」。

不要為了讓檢查通過而放寬檢查或加白名單。`scripts/public-hygiene.allow` 只放檢查定義本身。

## 公開衛生

提交內容不得含個人絕對路徑、私人信箱、個人機器名稱、內部代號、課程或單人化文案、secrets 與 `.env*`。`harness-lint.sh` 會檢查，命中時只印檔名與行號，請改成中性寫法。
