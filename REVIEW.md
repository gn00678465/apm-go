# apm-go 審查流程

本檔定義一個 PR 從開出到合併要過的三道閘門，以及審查的停損規則。

審查一律照目標分支上的版本。開始審查前先執行 `git show origin/<目標分支>:REVIEW.md`。PR 分支改了本檔時，改動要等合併後才生效。目標分支上還沒有本檔時（第一次加入本檔的 PR），照 PR 分支上的版本。

本檔只管閘門和停損。產品行為看 `PRODUCT.md`，架構邊界看 `ARCHITECTURE.md`，工程慣例和 Promoted rules 看 `AGENTS.md`，用語看 `GLOSSARY.md`。`spec/conformance/openapm-v0.1.md` 只在 `PRODUCT.md` 或 `ARCHITECTURE.md` 引用它的範圍內算依據（YAML 安全子集）；兩邊衝突時以 `PRODUCT.md` 為準。本檔引用這些文件的章節名稱，不引用行號，也不重述內容。

## 1. 用語

- **Oracle**：依 `AGENTS.md` 開頭的定義，專指上游 `microsoft/apm`。Oracle 是參考，不是合約。apm-go 和 Oracle 不同，本身不算缺陷。`tools/parity` 的結果只供判斷參考，不是閘門。
- **性質測試（property test）**：用大量產生的輸入檢查一條必須成立的行為。期望值來自一個獨立的模型，不照 production 程式碼重算。檔名用 `*_property_test.go`，Go fuzz target 用 `Fuzz*`，放在 `*_fuzz_test.go`。倉庫裡寫在本檔之前的這類測試有程式碼註解，部分用了 `testing/quick`；新測試不照它們的寫法。
- **Law**：這個 PR 承諾成立的一條可觀察行為，附上它在權威文件裡的出處。
- **Limit**：這個 PR 刻意不處理的輸入、平台或延後項目。
- **見證（witness）**：能在 PR head 上證明缺陷的最小證據。形式有三種：
  1. 一條 apm-go 命令加上它的輸入，在 PR head 上得到錯的結果。
  2. 一個呼叫套件函式的 `go test`，在 PR head 上失敗。
  3. 違反靜態規則或流程規則時，精確的 `檔案:行號`，或一條能重現違規的檢查命令。靜態規則例如 No code comments、Git 子行程的環境、`ARCHITECTURE.md` 的 import 規則；檢查命令例如 `go list`、`gh issue view`。

## 2. 三道閘門

前一道沒過，不進下一道。

| 閘門 | 擋下的缺陷 | 何時執行 | 怎麼執行 |
|---|---|---|---|
| **G0 契約** | 範圍不清、審查無止境 | 每個 PR，開 PR 時 | PR 描述開頭的 G0 區塊（§3） |
| **G1 機器檢查** | 編譯、測試、競態、格式、靜態分析、實機輸出、已知漏洞、邊界輸入 | 每個 PR | `verify.sh check`、`go test -race`，觸發時加性質測試（§4） |
| **G2 跨模型審查** | 設計漏洞、規格遺漏、架構違規、同類缺陷漏改 | G1 全綠之後 | 獨立 session 的另一個模型，最多 2 輪（§5） |

只改文件的 PR 一樣過三道閘門，差別在 G0 只填 Promoted rules 與 lessons 檢核清單。改到 `PRODUCT.md`、`ARCHITECTURE.md`、`AGENTS.md`、`GLOSSARY.md` 或本檔的 PR，不能跳過 G2，因為下一個 PR 會拿這些文件當 Authority。

## 3. G0 契約

PR 描述開頭要有下面這個區塊。缺這個區塊時，不派 G2。

```markdown
### G0 Contract
- **Laws**:
  1. <一條可觀察的行為> — Authority: <PRODUCT.md / ARCHITECTURE.md / AGENTS.md 的章節或條目>
- **Limits**:
  - <刻意不處理的輸入、平台或延後項目>
- **Promoted rules & lessons**:
  - [ ] Promoted 1：本機能跑的檢查都跑過；列在 Not verified 的項目附上失敗的命令
  - [ ] Promoted 2：既有使用者升級後看得到的改變，已寫進下一版 release-notes issue
  - [ ] Promoted 3：寫到 Oracle 的行為都實跑過 Oracle 0.33.0 或引用 file:line；寫到 PRODUCT.md 都引用原文
  - [ ] Promoted 4：修補缺陷或回應審查時，已列出共用同一前提的所有路徑並一起修完（新功能第一次開 PR 標 N/A）
  - [ ] LESSONS.md：每條適用的 lesson 都寫明怎麼處理
```

只改文件的 PR 不填 Laws 和 Limits。

落在 Limits 裡的邊界，審查者不開 P0、P1、P2。審查者認為某條 Limit 不合理時，標成 `design-decision` 交給人決定，不擋這一輪。

Limits 有兩個例外：

- Limit 不能排除 P0 那一類缺陷：安全漏洞、資料損毀、panic、寫到 `rootfs` 限制的目錄之外、放行 YAML 安全子集禁止的語法。
- Limit 不能排除權威文件已經寫明的行為。要改那條行為，先改那份文件。

## 4. G1 機器檢查

### 4.1 每個 PR 都跑

```sh
sh .claude/skills/verify-apm-go/scripts/verify.sh check
go test -race ./...
```

`verify.sh check` 用 `go.mod` 的 `go` 指令所指的版本跑每一步：build、亂序 `go test`、`go vet`、`gofmt`、`staticcheck`、`tools/realexec.sh`、`govulncheck`。每一步的 log 寫在 `.scratch/verify/check/`。`govulncheck` 只回報，不讓檢查失敗。離線時加 `--offline`，它會跳過 `govulncheck`。

`verify.sh check` 不跑 `-race`，CI 的 `go-test` job 會跑。本機跑不了 `-race` 時，以 CI 的結果為準，並在 PR 描述寫出本機失敗的命令。

`verify.sh check` 的 test 步驟只因某個套件超過 `go test` 預設的 10 分鐘而失敗時，用它印出的同一個 shuffle seed 單獨重跑那個套件：

```sh
go test -count=1 -shuffle=<seed> -timeout 60m ./cmd/apm-go
```

其他步驟都是 `ok`，而且重跑通過時，G1 算通過。把兩次的結果都貼進 PR 描述。

G1 有紅燈時，PR 退回實作者，不派 G2。

### 4.2 性質測試的觸發條件

PR 改變下列套件裡解析、序列化、驗證或路徑限制的行為時，要新增或更新性質測試：

| 套件 | 要守住的行為 |
|---|---|
| `internal/yamlcore/` | 安全子集之外的 YAML 被拒絕；round-trip 保留註解、順序和格式 |
| `internal/manifest/` | 依賴參照的解析和正規化；`//` 開頭、UNC、不指向具名目錄的本機路徑被拒絕 |
| `internal/lockfile/` | 寫入後讀回，`IsSemanticEqual` 判定相同；不認識的欄位和 `x-*` 鍵保留下來 |
| `internal/resolver/`、`internal/semver/` | 同樣的輸入得到同樣的解析結果；diamond 被偵測到 |
| `internal/archive/`、`internal/rootfs/` | 不寫到目的目錄之外；大小和檔案數上限生效 |
| `internal/deploy/` | 部署路徑留在 target root 和 primitive 自己的目錄裡；轉寫出的 TOML 和 YAML 符合 PRODUCT.md 記載的格式 |
| `internal/credsec/`、`internal/security/`、`internal/gitops/` | 憑證不外洩；URL rewrite 檢查擋下不安全的改寫 |
| `internal/marketplace/`（含 `tagpattern`）、`internal/pluginjson/`、`internal/pack/bundle/` | 來源與 tag pattern 的解析；plugin.json 驗證不 panic；`MarshalIndent` 的跳脫與縮排 |

只改名、搬移或改錯誤訊息，沒有改變行為時，不需要性質測試。

### 4.3 性質測試的寫法

1. 期望值來自獨立的模型，遵守 `AGENTS.md`「Testing patterns」：不照 production 程式碼的算法重算。
2. 遵守 `AGENTS.md`「No code comments」。Law 寫進測試名稱或 `t.Errorf` 的訊息，Authority 和 Limits 寫進 PR 描述。
3. 只用 Go 的標準工具：`testing.F` 和亂數產生的表格測試。不用 `testing/quick`，不引入 Go 以外的依賴。
4. fuzz 找到失敗輸入時，Go 會把縮小後的輸入寫進 `testdata/fuzz/<FuzzName>/`。把那個檔案一起 commit，它就是回歸測試。

## 5. G2 跨模型審查

### 5.1 獨立 session

審查在一個全新的 session 裡做，模型和實作者的不同。審查者看不到實作者的對話紀錄。審查者拿到：

1. 目標分支上的 `REVIEW.md`（見本檔開頭）
2. PR 描述（含 G0 區塊）和 `git diff origin/<目標分支>...HEAD`
3. G1 每一步的實際結果
4. PR head 的唯讀 checkout：可以讀整個倉庫，可以跑測試和 apm-go 命令來建立見證，不能改檔案

第 2 輪另外拿到第 1 輪的審查表原文。

審查結果和作者的評估帳本都貼成 PR comment，讓人在 GitHub 上讀得到。

### 5.2 嚴重度和兩項要件

審查者開的每一條 P0、P1、P2 都要同時有兩項要件：

1. **Authority**：違反哪一份文件的哪一條，或違反 Go 的記憶體安全、造成資料損毀。下列理由都不算 Authority：「可以寫得更好看」、「理論上某個極端情況可能出錯」、「和 Oracle 不一樣」。
2. **見證**：§1 定義的見證，而且不落在 G0 的 Limits 裡。只靠推測內部 helper 行為的不算。

缺任一項要件時，審查者不開 P0、P1、P2。沒有 Authority、需要人決定的，審查者標 `design-decision`；其餘只能開 P3。

| 等級 | 定義 | 擋合併 |
|---|---|---|
| **P0** | 安全漏洞、資料損毀或靜默寫壞、panic、寫到 `rootfs` 限制的目錄之外、放行 YAML 安全子集禁止的語法 | 擋 |
| **P1** | 違反權威文件、功能錯誤、違反 `AGENTS.md` 的強制規則（Promoted rules、No code comments、Git、YAML、UX 的規則） | 擋 |
| **P2** | 有具體觸發路徑的邊界缺陷或測試缺口 | 只在第 1 輪擋 |
| **P3** | 風格、小重構、可讀性，沒有違反哪一條規則 | 不擋；記下即可，不為 P3 開新一輪 |

### 5.3 作者的評估帳本

作者收到第 1 輪結果後，不直接照單全改。作者先為每一條建帳本，每一條都用能執行的測試、命令或 `檔案:行號` 確認或反駁。

| 處置 | 意思和動作 |
|---|---|
| `fixed-now` | 確認是缺陷。先寫一個在修正前會失敗的測試；修正沒有對應的程式碼行為時（只改文件，或修靜態規則、流程規則），改附修改位置和檢查命令。再依 Promoted 4 列出共用同一前提的所有路徑，同一輪全部修完。 |
| `refuted` | 審查者讀錯程式碼，或見證在 PR head 上重現不出來。附上實跑的命令或 `檔案:行號`，不改程式碼。 |
| `accepted-design` | 落在 G0 的 Limits，或是權威文件已寫明的刻意取捨。引用原文結案，不改程式碼。 |
| `design-decision` | 沒有現成的 Authority，是產品或架構的選擇。交給人決定，不進修正迴圈。 |
| `duplicate` | 和帳本另一條同一個根因，合併追蹤。 |
| `P3` | 不擋合併的建議，記下後結案。 |

### 5.4 兩輪上限

1. **第 1 輪**：審查者看整個 PR，產出每條都附 Authority 和見證的清單。
2. **作者評估與修正**：作者填帳本，修完所有 `fixed-now`，再重跑 G1。
3. **第 2 輪**：審查者只查兩件事：
   - 帳本裡每一條 `fixed-now` 都修完了，而且有回歸測試；沒有對應程式碼行為的修正，有修改位置和檢查命令。
   - 第 1 輪之後的修正 diff 沒有帶進新的 P0 或 P1。

第 2 輪不對沒改動的程式碼開新的 P2。第 2 輪也不重新爭論已附證據的 `refuted`、`accepted-design`、`design-decision`。

第 2 輪結束時，P0 和 P1 都結案，結論就是 `APPROVED`。下列任一情況，結論是 `ESCALATE_TO_HUMAN`，交給人決定接手修補或退回：

- 還有爭議或 `design-decision`。
- 第 2 輪在修正 diff 裡找到新的 P0 或 P1。

沒有第 3 輪。

`APPROVED` 之後，照 `AGENTS.md`「Merging a PR」合併，`--match-head-commit` 用第 2 輪審過的 head。

## 6. 範本

### 範本 A：第 1 輪審查 prompt

```text
你是 apm-go 的獨立程式碼審查者。先讀目標分支上的 REVIEW.md（`git show origin/<目標分支>:REVIEW.md`），照它的規則審查這個 PR。你有 PR head 的唯讀 checkout，可以跑測試和 apm-go 命令，不能改檔案。
1. Oracle（microsoft/apm）是參考，不是合約。和它不同不算缺陷。
2. 落在 PR 描述 G0 Limits 裡的邊界，不開 P0、P1、P2。P0 那一類缺陷不受 Limits 排除。
3. 每一條 P0、P1、P2 都要附上：
   - Authority：檔名和章節或條目
   - 見證：REVIEW.md §1 的三種形式之一
   缺 Authority 而需要人決定的，標 design-decision；其餘缺要件的，只能開 P3。
4. 檢查 AGENTS.md 的 No code comments、Promoted rules 1 到 4、Git 和 YAML 的規則，以及 LESSONS.md。
只輸出一張表（ID | 等級 | 檔案:行號 | Authority | 見證 | 問題）和結論（APPROVED / CHANGES_REQUESTED）。
```

### 範本 B：作者的評估帳本

```markdown
### Round 1 Evaluate-Review Ledger
| ID | 原等級 | 處置 | 證據 / 共用同一前提的路徑（Promoted 4） |
|---|---|---|---|
| R1-1 | P1 | `fixed-now` | 修正前失敗的測試：`<test name>`；同類路徑：`<file:func>`、`<file:func>`；`verify.sh check` 全綠 |
| R1-2 | P2 | `refuted` | 實跑 `<command>`，在 PR head 上得到正確結果，見證重現不出來 |
| R1-3 | P2 | `accepted-design` | 落在 G0 Limits 第 1 條；或 PRODUCT.md「<條目>」已記載的 Deviation |
| R1-4 | P2 | `design-decision` | 權威文件沒有規定，交給人決定 |
```

### 範本 C：第 2 輪審查 prompt

```text
你是 apm-go 的第 2 輪審查者。你有 PR head 的唯讀 checkout。你的輸入是：
(1) 第 1 輪的審查表原文
(2) 第 1 輪的 Evaluate-Review Ledger
(3) 第 1 輪之後的修正 diff（`<round1_head>..HEAD`）和最新的 G1 結果
規則：
- 只確認每一條 fixed-now 都修完並有回歸測試（沒有對應程式碼行為的修正，改看修改位置和檢查命令），以及修正 diff 沒有帶進新的 P0 或 P1。
- 不對沒改動的程式碼開新的 P2。不推翻已附證據的 refuted、accepted-design、design-decision。
- 不同意帳本，或在修正 diff 裡找到新的 P0 或 P1 時，標 ESCALATE_TO_HUMAN，不要求第 3 輪。
只輸出結論：APPROVED，或 ESCALATE_TO_HUMAN 加上剩下的阻擋項。
```
