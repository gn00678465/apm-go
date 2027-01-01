# 開工前的驗收條件

把「Proof Contract」以下複製到工作說明，填完再寫程式。四段缺一段，`python3 verification/verify.py contract --contract <檔案>` 就不通過，不能開工。開 PR 時整份貼在描述開頭。

- **檢查指令**一行一個，每個都能單獨執行，而且只有過或不過。修 bug 時，第一個指令要先在修正前失敗。
- **風險**只能往上調。檢查程式另外依改動的路徑計算，兩者取高的。路徑看不出來的風險在這裡標 `high`，例如改動會刪除或覆寫使用者的內容。
- **受保護的測試**從 `verification/config.json` 的 `protected_tests` 逐行抄來，可以加、不能減。

開工後這一節就固定。要改時先問負責人。

## Proof Contract

- **輸入和輸出**：<填寫：指令和輸入，以及 stdout、exit code、留下的檔案。各附一組具體的值>
- **依據**：<填寫：PRODUCT.md、ARCHITECTURE.md 或 AGENTS.md 的條目，引用原文>
- **錯誤**：<填寫：什麼情況會失敗，使用者看到什麼，哪些檔案不能被改動>
- **Limits**：<填寫：刻意不處理的輸入、平台或延後項目；沒有就寫「無」>

```proof-commands
<填寫：驗證指令，例如 go test -count=1 -run '^TestX$' ./cmd/apm-go>
```

```risk
<填寫：low 或 high>
```

```protected-tests
cmd/apm-go/testdata/contract/**
cmd/apm-go/contract_*_test.go
cmd/apm-go/*_e2e_test.go
tools/realexec.sh
spec/conformance/**
**/testdata/fuzz/**
```

## Promoted rules

`AGENTS.md` 的 4 條強制規則。開 PR 前逐條勾選並附證據，負責人合併前看。

- [ ] Promoted 1：本機能跑的檢查都跑過。<證據：執行過的指令；列在「沒有驗證」的項目附失敗的指令>
- [ ] Promoted 2：既有使用者升級後看得到的改變，已寫進下一版的 release-notes issue。<證據：issue 連結，或「看不到改變」>
- [ ] Promoted 3：寫到 Oracle 的行為都實跑過或引用 file:line；寫到 `PRODUCT.md` 都引用原文。<證據：引用的位置，或「沒有寫到」>
- [ ] Promoted 4：已列出共用同一前提的所有路徑並一起修完。<證據：路徑清單；新功能寫「不適用」>
