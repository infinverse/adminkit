# 給 AI agent 的規則（adminkit）

`github.com/infinverse/adminkit` 是供 Infinverse Console 與各應用程式後端共用的零外部依賴公開 Go 套件。

## 相容性與發佈

* 契約 v1 只增不減，維持向後相容；變更欄位類型、區塊或驗證規則時同步更新 `validate.go`、`validate_test.go` 與 `../console`。
* 發佈新版本 tag 後，各應用程式的 Dependabot 會自動開立升級 PR。

## 推送前預檢（Pre-Push）

* 開始工作時確認 `git config core.hooksPath .githooks`。
* 每次 `git push` 自動執行 `.githooks/pre-push`（`gofmt`、`go vet ./...`、`go test -race -count=1 ./...`），嚴禁以 `--no-verify` 繞過。
