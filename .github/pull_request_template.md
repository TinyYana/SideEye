## 變更內容

<!-- 做了什麼、為什麼。連結相關 issue。 -->

## 驗證

- [ ] `bash scripts/harness-lint.sh`
- [ ] `go vet ./...`
- [ ] `go test -race ./...`
- [ ] `bash scripts/cross-build.sh`

已實測：

未驗證或只是推測（視窗透明、穿透、焦點等行為在 Spike 前一律標未驗證）：

## 檢查

- [ ] 規格與程式一致；改了行為就改 `docs/SPEC.md`
- [ ] 沒有 `._*`、`.DS_Store`、`*.db`、`.env*`、secrets、個人路徑或私人信箱
- [ ] 提交用自己的身分，且每個提交都有 `Signed-off-by:`（`git commit -s`），表示你有權依本專案的 MIT 授權（根目錄 `LICENSE`）提交，說明見 `CONTRIBUTING.md`
- [ ] 提交與本說明沒有 AI 工具自行加上的署名、行銷連結或 session 連結；有使用 AI 輔助，我已逐行審過並對內容負責
