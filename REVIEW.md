# apm-go 驗證流程

本檔定義一個改動從開工到合併後的關卡。

**G0 驗收條件（開工前）→ G1 機器檢查 → G2 跨模型檢查（高風險才做，合併前最後一步）→ 人類審查 → 合併後的安全網**。前一關沒過，不進下一關。設定寫在 `VERIFY.yaml` 和 `verification/`。檢查引擎在 [agent-home](https://github.com/gn00678465/agent-home) 的 `superagent` skill，這裡不放副本，用 `sh tools/engine.sh <子命令>` 執行。任務完成時，實作者逐關對照本檔，確認每一關都照做；沒做的關卡和做法不同的地方，直接寫在 PR 描述。

所有功能與修補分支的合併目標分支（`<base>`）皆為 `main`。

本檔只管關卡。產品行為看 `PRODUCT.md`，架構邊界看 `ARCHITECTURE.md`，工程慣例和 Promoted rules 看 `AGENTS.md`，用語看 `GLOSSARY.md`。`spec/conformance/openapm-v0.1.md` 只在 `PRODUCT.md` 或 `ARCHITECTURE.md` 引用它的範圍內算依據（YAML 安全子集）；兩邊衝突時以 `PRODUCT.md` 為準。本檔引用這些文件的章節名稱，不引用行號，也不重述內容。

## 用語

- **Oracle**：依 `AGENTS.md` 開頭的定義，專指上游 `microsoft/apm`。Oracle 是參考，不是合約。apm-go 和 Oracle 不同，本身不算缺陷。和 Oracle 的差異比對用 `tools/parity/` 執行，結果只供判斷參考，不是閘門。
- **性質測試（property test）**：用大量產生的輸入檢查一條必須成立的行為。檔名用 `*_property_test.go`，Go fuzz target 用 `Fuzz*`，放在 `*_fuzz_test.go`。寫法見「性質測試的觸發條件與寫法」。
- **Law**：這個 PR 承諾成立的一條可觀察行為，附上它在權威文件裡的出處。
- **Limit**：這個 PR 刻意不處理的輸入、平台或延後項目。
- **證明檔**：`prove` 每次執行寫出的 JSON，記錄哪個 commit 通過了哪些檢查。

## 風險分流

風險只有 `low` 和 `high`。`classify` 依 `VERIFY.yaml` 和引擎內建的 Go 設定計算，實作者在 G0 也要標一次，兩者取高的。

| 等級 | 什麼情況 | 關卡 |
|---|---|---|
| `low` | 下面都沒有 | G0 → G1 → 人類審查 |
| `high` | 改到處理憑證的檔案（`high_risk_paths`）；移除公開函式、旗標或子命令；既有測試被改弱；改了既有測試的期望值、TLA+ 模型或受保護的檔案，而且 G0 沒有事先列出；G0 標 `high` | G0 → G1 → G2 → 人類審查 |

只改內部邏輯並補測試的修正是 `low`，改在哪個目錄都一樣。

公開函式和旗標只看名稱：刪掉、改名或搬到別的套件才算。`internal/` 裡的函式不算，模組外面用不到。程式看不出來的由實作者在 G0 標 `high`：改了函式的參數、給程式讀的輸出（`--json` 這類格式和結束碼）、`apm.yml` 或 `apm.lock.yaml` 的欄位，或新增旗標、子命令。只改給人看的文字不必標，例如一句警告。會刪除或覆寫使用者內容的改動不必標，由「同類錯誤」的規則和測試把關。

## 原則

- **依證據判斷。** gate 日誌、測試、重播指令與實機輸出才算證據。「看起來沒問題」不算。
- **改動不能改寫判定它的規則。** 本檔、`VERIFY.yaml` 和 `verification/` 一律讀目標分支上的版本，例如 `git show origin/<base>:REVIEW.md`。PR 分支改了它們時，合併後才生效（目標分支還沒有時例外）。引擎的版本用 agent-home 的完整 commit SHA 釘在 `ci.yml` 和 `post-merge.yml`，`tools/engine.sh` 讀 `ci.yml` 的那一個。這兩個檔案用的是 PR 自己的版本，所以改了 SHA 一定要由人看過。
  - PR 疊在未合併的分支上時，仍讀 `origin/main` 的本檔。
  - 子目錄的 `REVIEW.md` 只能加嚴，不能放寬本檔。
  - 改動下列**判定規則檔案**時，必須在 PR 描述顯眼列出並交給人類決定：
    - `REVIEW.md`
    - `VERIFY.yaml`
    - `verification/**`
    - `.github/CODEOWNERS`
    - `staticcheck.conf`
    - `.github/workflows/ci.yml`
    - `.github/workflows/mutation.yml`
    - `.github/workflows/post-merge.yml`
    - `tools/check.sh`
    - `tools/engine.sh`
    - `tools/realexec.sh`
    - `tools/newcomments/**`
    - `spec/conformance/**`
    - `.apm/skills/verify-apm-go/scripts/verify.sh`（來源）及 `.agents/skills/verify-apm-go/scripts/verify.sh`、`.claude/skills/verify-apm-go/scripts/verify.sh`（部署副本）
    - `.apm/skills/verify-globalskill/scripts/mutants.py`（來源）及 `.agents/skills/`、`.claude/skills/` 下同一路徑的部署副本
    - `.apm/skills/verify-deploy-ownership/scripts/check.py`、`.apm/skills/verify-deploy-ownership/model/**`（來源）及 `.agents/skills/`、`.claude/skills/` 下同一路徑的部署副本
- **既有測試不能悄悄改弱。** 刪掉斷言、加上跳過或停用檢查的標記、改掉期望值、改動受保護的測試，`classify` 都會標出來：退回修正，並把這個改動升為 `high`，之後不再降回。開工前在 G0 列出的期望值改動不升級，見「會改變期望值的既有測試」。確實需要改時，在 commit 訊息寫 `Test-Change-Reason: <路徑> -- <理由>` 才通過。
- **G1 與 G2 不重複。** 指令查得到的都歸 G1，G2 只找測試沒蓋到的問題。
- **誰寫功能，誰寫檢查。** 實作者寫這個功能的測試。需要實機驗證 CLI 行為時，用 `verify-apm-go` skill 在沙盒留下證據。

## 角色

| 角色 | 做什麼 |
|---|---|
| 實作者 | 寫 G0、實作功能和測試、反覆跑 G1 到通過、修正 G2 擋下的問題。 |
| 跨模型檢查者 | 獨立 session 的另一個模型。只讀驗收條件、diff 和證明檔，回報一次，不改檔、不提交。 |
| 人類 | 最後一關。決定規則檔的修改、沒有權威依據的取捨、跨模型檢查擋下的問題是否已解決，以及是否合併。 |

## 什麼會擋合併

G2 只有三種問題會擋：

1. **弄丟資料**：刪除、覆寫或寫壞使用者的內容。
2. **安全漏洞**：有具體攻擊路徑、憑證外洩、寫到 `rootfs` 限制的目錄之外、放行 YAML 安全子集禁止的語法。
3. **嚴重破壞契約**：G0 或權威文件寫明的行為不成立，使用者因此不能用，或程式 panic。

每一條都要附在 PR head 上會失敗的測試，缺測試就只算建議。G0 的 Limits 不能排除這三種。

其他發現都是建議，不擋合併，記在 PR 的已知問題。和 Oracle 不同、風格、命名、理論上的極端情況都不算問題。

## G0：開工前的驗收條件

寫程式之前，填好驗收條件：輸入和輸出、檢查指令、風險等級、受保護的測試、會改變期望值的既有測試、反覆發生的錯誤，再加上 [`verification/contract-extra.md`](verification/contract-extra.md) 的依據、Limits 和 Promoted rules。用 `superagent` 開工時，範本會自動帶入。自己填時，複製 `.verify-engine/.apm/skills/superagent/references/PROOF_CONTRACT.template.md`，再把 `contract-extra.md` 接在後面。缺任何一段就不能開工：

```sh
sh tools/engine.sh contract --contract <檔案>
```

開 PR 時，在描述寫出驗收條件的摘要：行為有什麼改變、Laws 和出處、Limits，以及逐條勾選的 Promoted rules。用沒看過原文的人也懂的話寫，不照貼原文，不帶內部代號。

- 落在 Limits 裡的情況，檢查者不算問題。認為某條 Limit 不合理時交給人決定。
- Limits 不得排除「什麼會擋合併」的三種問題，也不得排除權威文件已經寫明的行為。要改那條行為，先改那份文件。

### 會改變期望值的既有測試

新行為會讓既有測試的期望值跟著改時，開工前先搜尋斷言舊行為的測試，逐條寫進驗收條件的 `expected-test-changes`。沒有就留空：

````markdown
```expected-test-changes
cmd/apm-go/install_bundle_test.go: TestBundleInstall_CleansRetiredInstructionFiles -- 保留的檔案改成一行總數，不再逐一列出
.apm/skills/verify-deploy-ownership/model/DeployOwnership.tla -- 加上「內容相同就接管」的規則
```
````

一行一條，寫成 `<路徑>: <測試名稱> -- <改成什麼，為什麼>`。模型和受保護的檔案只寫路徑；skill 有三份副本時，三個路徑都要列。

| 改動 | 列出後 |
|---|---|
| 改掉既有測試的期望值 | 不升為 `high` |
| 改 TLA+ 模型 | 不升為 `high` |
| 在受保護的檔案加內容，原本的每一行都還在 | 不升為 `high`。只多了新測試時不用列 |
| 測試和它測的函式一起刪掉 | 不升為 `high` |
| 函式還在卻刪掉測試、拿掉斷言、加上跳過、改掉受保護檔案原本的內容 | 仍是 `high` |

- 列出的改動照樣會顯示，commit 也要寫 `Test-Change-Reason:`。
- 沒列出的是 `high`。開工後不能補列。
- CI 看不到驗收條件，`triage` 印出的風險可能比較高。要不要做 G2，以帶 `--contract` 的 `prove` 或 `classify` 為準。

`AGENTS.md` 的 Promoted rules 由實作者逐條勾選並附證據，人類合併前看。它們要看實際做法才能判斷，沒有指令能代替。「No code comments」有指令能查，由 G1 的 `comments` 擋。

## G1：機器檢查

### 改完程式就跑

```sh
sh tools/engine.sh prove --contract <檔案>
```

第一次執行時會從 GitHub 取得引擎，放在 `.verify-engine/`（不進版控）。需要 Python 3.10 以上。

它先檢查驗收條件、既有測試有沒有改弱，和這次有沒有碰到反覆發生的錯誤。接著同時跑格式和靜態檢查、驗收條件裡的指令，和 `VERIFY.yaml` 依改到的路徑加上的測試（`contract_e2e`），所以這些指令不能共用暫存檔或連接埠。超過 2 分鐘時印出 `slow:` 和最慢的指令。自動判定為 `high` 時，再加跑性質測試（`robust`）。新登記的問題會重播：測試在修正後要通過，拿掉修正要失敗。失敗時印出原因，改好再跑。每次都在 `.verify-evidence/proof/<分支>/` 留下一份證明檔。**最後一次要在 commit 之後跑**，證明檔才對得上 PR head。

### 每個 PR 都跑

本機與 CI 的 `g1-gate` 共用同一支單一入口 `tools/check.sh`（`verify.sh check` 直接轉呼叫它）。CI 另有 `windows-tests` job，和 `g1-gate` 同時在 Windows 跑全部 `go test ./...`。修補 PR 和調查任務在本機跑什麼，見下面「修補 PR 的本機範圍」和「調查任務」兩節：

```sh
sh tools/check.sh            # 本機快速完整 G1（離線加 --offline）
sh tools/check.sh --race     # 含競態檢查（CI 的 g1-gate 固定執行此模式）
```

日誌集中留存於 `.verify-evidence/<run>/gates/`（含 `summary.txt` 與 `triage.log`）。

| gate | 內容 |
|---|---|
| `gofmt` | `gofmt -l $(git ls-files '*.go')`（須零輸出） |
| `vet` | `go vet ./...`（須零輸出） |
| `staticcheck` | 依 `staticcheck.conf` 執行 `staticcheck ./...`（須零輸出） |
| `build` | `go build ./...`（以 `go.mod` 的 `go` 版本編譯全倉庫） |
| `test` | `go test -count=1 -shuffle=<seed> [-race]`，分兩次跑，用同一個 seed：先跑其他所有套件，用預設逾時；再跑 `cmd/apm-go` 和 `internal/globalskill`，加 `-timeout 30m`。任一次失敗就算失敗（亂序執行單元與性質測試；CI 必帶 `--race`，本機跑不了 `--race` 時以 CI `g1-gate` 為準，並在 PR 描述附上本機失敗命令） |
| `realexec` | `tools/realexec.sh`（鎖定 `apm-go` 實機 stdout、stderr、exit code 與檔案樹） |
| `comments` | `go run ./tools/newcomments <base>`（改動不新增程式碼註解，見 `AGENTS.md`「No code comments」） |
| `govulncheck` | `govulncheck ./...`（只回報不讓檢查失敗；離線時加 `--offline` 跳過） |
| `triage` | 用 `tools/engine.sh` 執行 `classify`：算出風險，既有測試被改弱又沒寫理由就失敗。另外列出改到的判定規則檔案和命中的可靠性項目（`R-01`–`R-03`） |

- G1 有紅燈時 PR 退回實作者。
- `tools/check.sh` 的 `test` 步驟若僅因單一套件超過逾時（`cmd/apm-go`、`internal/globalskill` 30 分鐘，其他套件預設 10 分鐘）而失敗，用同一個 shuffle seed 單獨重跑該套件：
  ```sh
  go test -count=1 -shuffle=<seed> -timeout 60m ./cmd/apm-go
  ```
  其餘步驟全 `ok` 且重跑通過時，G1 算通過，兩次結果一併貼進 PR 描述。
- 接著核對 `triage.log` 列出之 diff 命中的「可靠性項目」（見本檔最後一節），實作者逐項驗證並附結果。

### 修補 PR 的本機範圍（2026-12-20 核准，2026-12-23 修改）

修補 PR 不在本機跑完整 `tools/check.sh`，只跑上面的 `prove`。競態檢查由 CI 執行。

發現契約測試沒有涵蓋的錯誤時，把它加進情境。

完整 G1 以 PR 最終 head 的 CI `g1-gate`（Linux，`tools/check.sh --race`）為準：push 和 pull_request 兩次 run 都要 SUCCESS。上一節的逾時重跑例外不適用於這兩次 run：一次失敗時，重跑那次 run 到 SUCCESS 為止。PR 描述寫明 G1 用這個做法，附兩次 run 的連結。自動開的退回 PR 只有 `pull_request` 那次 run，因為用 `GITHUB_TOKEN` 推送不會觸發 `push` 的 CI；有寫入權限的人要先在 PR 上核准，它才開始跑。

### 調查任務（主人 2026-12-19 同意）

沒有程式 diff 的調查任務不跑完整 G1，以 `main` 最新 commit 的 CI `g1-gate` 結果當 G1 證據；CLI 的實機驗證用 `verify-apm-go` skill。調查找到要修的 bug 時，修補 PR 照本檔走，G1 照上一節。

### 性質測試的觸發條件與寫法

PR 改變下列套件裡解析、序列化、驗證或路徑限制的行為時，要新增或更新性質測試（只改名、搬移或改錯誤訊息且不改變行為時免）：

| 套件 | 要守住的行為 |
|---|---|
| `internal/yamlcore/` | 安全子集之外的 YAML 被拒絕；round-trip 保留註解、順序和格式 |
| `internal/manifest/` | 依賴參照的解析和正規化；`//` 開頭、UNC、不指向具名目錄的本機路徑被拒絕 |
| `internal/lockfile/` | 寫入後讀回，`IsSemanticEqual` 判定相同；不認識的欄位和 `x-*` 鍵保留下來 |
| `internal/resolver/`、`internal/semver/` | 比較偏序與傳遞性；同樣輸入得到同樣解析結果；diamond 被偵測到 |
| `internal/archive/`、`internal/rootfs/` | 不寫到目的目錄之外；大小和檔案數上限生效 |
| `internal/deploy/` | 部署路徑留在 target root 和 primitive 自己的目錄裡；轉寫出的 TOML 和 YAML 符合 `PRODUCT.md` 記載的格式 |
| `internal/credsec/`、`internal/security/`、`internal/gitops/` | 憑證不外洩；掃描策略 fail-closed；URL rewrite 檢查擋下不安全的改寫 |
| `internal/marketplace/`（含 `tagpattern`）、`internal/pluginjson/`、`internal/pack/bundle/` | 來源與 tag pattern 的解析；`plugin.json` 驗證不 panic；`MarshalIndent` 的跳脫與縮排 |

寫法規範：

1. 期望值來自獨立模型，不照 production 程式碼的算法重算（`AGENTS.md`「Testing patterns」）。
2. Law 寫進測試名稱或 `t.Errorf` 訊息，Authority 與 Limits 寫進 PR 描述，不寫成程式碼註解（`AGENTS.md`「No code comments」）。
3. **零外部測試依賴**：只用 Go 標準工具（`testing.F` 與固定種子亂數產生的表格測試）。不用 `testing/quick`，不引入 Go 標準庫以外的測試套件。
4. fuzz 找到失敗輸入時，Go 會將縮小後的輸入寫進 `testdata/fuzz/<FuzzName>/`，必須連同該檔一起 commit 作為回歸測試。

### 變異測試（夜間排程或手動）

驗證「測試真的會抓到錯誤邏輯」，不放進每個 PR 的 G1：

- 工具：`gremlins unleash --diff` 或 `gooze --diff`（安裝在 `go.mod` 之外）。`.github/workflows/mutation.yml` 用 gremlins，夜間或手動執行，套件清單在該檔裡。

## 特種挖蟲機（按需，不進日常 CI）

當高風險改動涉及「併發／多步驟狀態轉移」或「極複雜純演算法／安全邊界」，才按需啟用，不把重型證明綁進日常 PR：

1. **狀態機與原子部署（`pstack`）**：針對 `internal/deploy`、`internal/gitops`、`internal/lockfile` 的多步驟寫入與回滾，按需用 `/create-formal-verification-skill` 建 TLA+ 模型並透過 `sync commit` 追蹤漂移；不為單純無狀態的純輸入函式手寫模型。已有模型的範圍直接跑該 skill：
   - `verify-deploy-ownership`：專案的 `install`、`update`、`uninstall` 寫入部署檔案、`apm.lock.yaml`、`apm.yml` 的順序，以及檔案歸屬規則。改動碰到它「What the model covers」列出的函式時就跑，結果附進 PR 描述。
   - `verify-globalskill`：`apm-go global` 的性質測試。
2. **單點演算法／安全邊界深挖（`code-proof` `breeze`）**：輸出留於 `.code-proof/breeze/<name>/`（已加入 `.git/info/exclude`，不進版控），並以 `repro_original.sh`（範本見 `tools/repro_original.sh.example`，跑 `go test -run <TestRepro>`，命中缺陷回傳 `exit 42`）完成真實程式碼重播，才算確認缺陷。
3. **反例升級鐵律**：特種挖蟲機確認的每一個缺陷，修補時**不能只補一筆單一輸入的單元測試**，必須把被打破的不變量升級進 **G1 的 `*_property_test.go`**，防止日後重構出現變體回歸。

## G2：跨模型檢查（高風險才做）

`classify --contract <檔案>` 印出 `probe: required` 才做，也可以用 `--probe` 手動指定。`low` 一律不做。

- **時機**：G1 全部通過、CI 全綠之後，合併之前。這是最後一步。
- **檢查者**：全新的獨立 session，模型和實作者不同，看不到實作者的對話紀錄。
- **輸入**：`.verify-engine/.apm/skills/superagent/references/BLIND_SPOT_PROBE.template.md`、目標分支上的 [`verification/probe-extra.md`](verification/probe-extra.md)、驗收條件、`git diff origin/<base>...<head>`、證明檔摘要。
- **只做一次。** 檢查者回報一次就結束，不來回討論。要多做時，在 `VERIFY.yaml` 用 `max_probe_rounds` 調高。

| 結果 | 接著做什麼 |
|---|---|
| 沒有擋合併的問題 | 交給人類審查 |
| 有 | 先確認附上的測試在 PR head 上真的失敗，重現不了就改記成建議。確認後退回修正，補上這個測試，登記這個問題（見「讓同樣的錯誤不再發生」），依 Promoted 4 一起修掉同一前提的其他路徑，重跑 G1，再交給人類決定 |

交給人類之前，跑 `sh tools/engine.sh classify --since <檢查時的 commit>`。修正沒有動到測試，或沒有登記問題時，它不通過。

檢查結果存在 repo 之外的 `D:/Projects/documents/apm-go-evidence/pr-reviews/pr-<N>.md`，每個 PR 一個檔。不貼成 PR comment，也不寫進 PR 描述。

### 安全範圍

apm-go 是本機命令列工具。外部 Git 倉庫的內容、registry 和 marketplace 的回應、壓縮檔、`apm.yml` 與來自版控的 `apm.lock.yaml` 都是不可信輸入。命令列參數可信，但由它算出的寫入路徑仍受 `rootfs` 和路徑驗證約束。

重點是路徑穿越、symlink 和 Windows junction 越界、命令與 Git 參數注入、URL rewrite 注入、憑證外洩、繞過 YAML 安全子集、繞過檔案大小和數量上限。

不回報：阻斷服務和資源耗盡（`PRODUCT.md` 明訂的上限除外）、沒有攻擊路徑的強化建議、只影響測試或文件的問題、`govulncheck` 已涵蓋的套件漏洞。

### 互動規則

動到詢問、覆寫、刪除或狀態訊息時，實作者在實機上逐條確認，結果寫進 PR。

| 確認 | 依據 |
|---|---|
| 沒有終端機可以詢問時不等待輸入。需要使用者同意的覆寫或刪除，沒有旗標就以非零 exit code 結束，不改既有檔案。 | `PRODUCT.md` 該命令的條目（例如 `install --mcp`） |
| 覆寫或刪除前的詢問，預設選項是 No。選 No 或中斷時不改既有檔案。 | `init`、`marketplace remove`、`install --mcp` 的現況。沒有權威條文，要改變時交給人決定 |
| 略過使用者的檔案時，印出略過的數量和覆寫的方法。 | `PRODUCT.md`「Files the user put where a primitive deploys」 |
| 印出的完成訊息和磁碟上的結果一致。 | `PRODUCT.md` 該訊息的條目（例如 `Updated apm.yml with <N> new package(s)`） |
| `--yes`、沒有 TTY、CI 三種情況印出同樣的成功內容和符號。 | `PRODUCT.md`「Terminal UI design」 |

## 人類審查

人類是最後一關。實作者交出：

- 風險等級和原因、驗收條件、最後一份證明檔、PR head 的兩次 CI run。
- 改弱測試的標記和理由，改到的判定規則檔案。
- 勾選好的 Promoted rules 和證據，命中的可靠性項目與逐項結果。
- 有做 G2 時，每次的結論和紀錄檔路徑。直接回報給人，不放在 PR 上。
- 沒做的關卡、已知問題、沒有驗證的範圍（依 Promoted 1 附失敗命令）。

Agent 的核准不算人類核准。高風險改動在人類核准後又有新 commit 時，要重新核准。

人類核准後，照 `AGENTS.md`「Merging a PR」合併。

## 合併後的安全網

`.github/workflows/post-merge.yml` 在每次合併後執行，它不會合併任何東西。

- **逐步發布**：新的子命令和新的套件來源先放在 `internal/experimental/` 的功能開關後面。修 bug 和安全檢查不放，用預覽版標籤驗證。
- **實跑**：在 Linux、Windows、macOS 各編譯一次，在暫存的 HOME 裡執行 `tools/realexec.sh`。
- **異常**：`main` 的 CI 或實跑連續失敗兩次才算。實跑的建置也會重試。重跑被取消或逾時不算第二次失敗。單次失敗只留下紀錄，夜間的變異測試不列入。
- **退回**：前一個 `main` commit 是好的，才自動開退回 PR，並開一個 `[Incident]` issue。合併退回 PR 要人類當下同意。它會刪掉原 PR 的測試，所以照一般規則要做 G2。
- **已發布的版本不會因為退回而改變**。需要時發新版。

## 讓同樣的錯誤不再發生

這是整套流程的重點。**合併後才發現的問題**，和 **G2 擋下的問題**，都要登記：類型和規則寫在 `verification/replay.json`，每個新問題各寫一個檔案 `verification/cases/<id>.json`。`replay.json` 裡原有的條目不用搬。合併後發現的先開 `[Incident]` issue，`main` 壞掉時程式會自己開。

| 步驟 | 做什麼 | 沒做會怎樣 |
|---|---|---|
| 1. 登記 | 新增 `verification/cases/<id>.json`，檔名就是 `id`，欄位和 `replay.json` 的 `cases` 相同：哪個 PR 造成（查不到寫 `unknown`）、怎麼發現、什麼類型。還沒修的寫 `"status": "open"` | 帶有 `fix:` commit 的 PR，`classify` 不通過。問題沒進過 `main` 時，在 commit 寫 `Escaped: none -- <原因>` |
| 2. 補測試 | 寫一條會失敗的測試，再修。把測試填進同一個檔案 | `classify` 不通過。`prove` 拿掉修正重跑，測試仍通過也算不通過 |
| 3. 擋下同類 | 同一類有第二條時，在 `classes` 替它寫 `rule`，之後的驗收條件會自動帶入它的問題 | `classify` 不通過。同一個 PR 的不同輪也算第二條 |
| 4. 關閉 issue | 修正合併後才關 | 登記簿沒有對應的條目、測試和類型時，issue 會自動重開 |

`rule` 寫三件事：看哪些路徑（`paths`）、新增了什麼樣的程式碼（`added_lines`，可省略）、要回答的問題（`ask`）。之後的改動碰到它時：

- 開工前，驗收條件要先回答這個問題。
- 改完後，commit 要寫 `Recurrence-Check: <類型> -- <測試名稱>`，`prove` 會跑這條測試，和這一類已登記的測試。真的碰不到時改寫原因，這時一定要做 G2。
- 已登記的條目和 `rule` 不能無聲刪掉，規則和改弱測試相同。

```sh
sh tools/engine.sh register             # 列出類型、次數和還沒修的問題
sh tools/engine.sh replay --jobs 4      # 重播每一條：修正後通過，拿掉修正會失敗
```

更新引擎的 SHA 或改了流程時，跑一次 `replay`，確認每一條仍然抓得到。

## 設定過時時

`classify` 每次都檢查 `VERIFY.yaml` 和登記簿是否還對得到檔案。搬移或改名的 PR 要在同一個 PR 改好設定。

- **擋下**：`VERIFY.yaml` 或類型規則指到不存在的路徑；登記的測試不見了。
- **查不出來**：路徑還在但用途變了；處理憑證的新套件沒有列進 `high_risk_paths`；`-run` 列的測試名稱有一部分不存在。大幅重構後用 `verification-setup` skill 重新核對。

## 可靠性項目

每一項皆來自真實復發過的事故。工具或實作者依「路徑」與「新增行」比對 diff，兩者皆命中才觸發（無「新增行」條件時，路徑命中即觸發）。沒有真實事故或 commit 來源的不加入，過時的項目刪除。

| 編號 | 路徑 | 新增行 | 檢查 | 來源 |
|---|---|---|---|---|
| R-01 | `internal/rootfs/**`、`internal/deploy/**`、`internal/globalskill/**`、`internal/archive/**` | `filepath\.\|os\.Lstat\|EvalSymlinks\|strings\.Split` | 在 Windows 沙盒同時用 symlink 與目錄 junction 實測路徑切分與封限，確認越界皆被拒絕。 | `22e71c6`（PR #90）、`cef28e5`（PR #136 / issue #116） |
| R-02 | `internal/lockfile/**`、`cmd/apm-go/install*.go`、`cmd/apm-go/uninstall*.go`、`cmd/apm-go/update*.go` | | 以舊版釋出與 Oracle 0.33.0 產出的鎖檔實跑 `install`、`update`、`install --frozen` 與 `uninstall`，確認無殘留或誤刪。 | `c935e48`（PR #100 / issue #75）、`0cf2bd2`（PR #121 / issue #114） |
| R-03 | `cmd/apm-go/install*.go`、`internal/deploy/**`、`internal/lockfile/**` | | 對改動留下的每種狀態實跑 `install --frozen`（含離線模式），並與 `main` 比對結果。 | `bf160c3`（PR #147 / issue #144）、`25b8b65`（PR #159 / issue #123） |
