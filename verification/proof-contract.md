# 開工前的驗收條件

把「Proof Contract」以下複製到工作說明，填完再寫程式。缺一段，`python3 verification/verify.py contract --contract <檔案>` 就不通過，不能開工。開 PR 時整份貼在描述開頭。

- **檢查指令**一行一個，每個都能單獨執行，而且只有過或不過。修 bug 時，第一個指令要先在修正前失敗。
- **風險**只能往上調。檢查程式另外看改動有沒有改掉對外契約，兩者取高的。程式看不出來的在這裡標 `high`：新增旗標或子命令，或 `apm.yml`、`apm.lock.yaml` 多接受一種寫法。
- **受保護的測試**從 `verification/config.json` 的 `protected_tests` 逐行抄來，可以加、不能減。

- **反覆發生的錯誤**每一類寫一行答案。類別和問題來自 `verification/replay.json` 的 `classes`，都是 apm-go 犯過兩次以上的錯。這次碰不到就寫碰不到的原因。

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
internal/rootfs/rel_property_test.go
internal/rootfs/rootwriter_test.go
internal/archive/*_test.go
**/testdata/fuzz/**
```

```recurring-mistakes
deletes-what-it-did-not-write: <填寫：這次會刪除、搬移或覆寫什麼？怎麼確定是 apm-go 寫的？中斷或同時被別人改過時會怎樣？>
compares-a-lossy-copy: <填寫：這次比較哪些值？轉換後會不會少掉精度、大小寫或順序？>
takes-a-failed-read-for-absence: <填寫：這次讀取或查詢失敗時，和「不存在」有沒有分開處理？>
lock-differs-from-what-is-installed: <填寫：磁碟上的內容和 apm.lock.yaml 怎麼保持一致？同一個倉庫被寫成兩種方式時呢？>
```

## Promoted rules

`AGENTS.md` 的 4 條強制規則。開 PR 前逐條勾選並附證據，負責人合併前看。

- [ ] Promoted 1：本機能跑的檢查都跑過。<證據：執行過的指令；列在「沒有驗證」的項目附失敗的指令>
- [ ] Promoted 2：既有使用者升級後看得到的改變，已寫進下一版的 release-notes issue。<證據：issue 連結，或「看不到改變」>
- [ ] Promoted 3：寫到 Oracle 的行為都實跑過或引用 file:line；寫到 `PRODUCT.md` 都引用原文。<證據：引用的位置，或「沒有寫到」>
- [ ] Promoted 4：已列出共用同一前提的所有路徑並一起修完。<證據：路徑清單；新功能寫「不適用」>
