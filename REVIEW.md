# apm-go 審查流程

本檔定義一個 PR 從開出到合併的驗證關卡與停損規則。

改動合併前依風險等級（T0／T1／T2）通過對應關卡：**G0 契約 → G1 機器檢查 → G2 跨模型審查 → 人類審查**。前一關沒過，不進下一關。任務完成時，實作者逐關對照本檔，確認每一關都照做；沒做的關卡和做法不同的地方，直接寫在 PR 描述。

所有功能與修補分支的合併目標分支（`<base>`）皆為 `main`。

本檔只管閘門和停損。產品行為看 `PRODUCT.md`，架構邊界看 `ARCHITECTURE.md`，工程慣例和 Promoted rules 看 `AGENTS.md`，用語看 `GLOSSARY.md`。`spec/conformance/openapm-v0.1.md` 只在 `PRODUCT.md` 或 `ARCHITECTURE.md` 引用它的範圍內算依據（YAML 安全子集）；兩邊衝突時以 `PRODUCT.md` 為準。本檔引用這些文件的章節名稱，不引用行號，也不重述內容。

## 用語

- **Oracle**：依 `AGENTS.md` 開頭的定義，專指上游 `microsoft/apm`。Oracle 是參考，不是合約。apm-go 和 Oracle 不同，本身不算缺陷。和 Oracle 的差異比對用 `tools/parity/` 執行，結果只供判斷參考，不是閘門。
- **性質測試（property test）**：用大量產生的輸入檢查一條必須成立的行為。檔名用 `*_property_test.go`，Go fuzz target 用 `Fuzz*`，放在 `*_fuzz_test.go`。寫法見「性質測試的觸發條件與寫法」。
- **Law**：這個 PR 承諾成立的一條可觀察行為，附上它在權威文件裡的出處。
- **Limit**：這個 PR 刻意不處理的輸入、平台或延後項目。
- **見證（witness）**：能在 PR head 上證明缺陷的最小證據（定義見「嚴重度與阻擋要件」）。

## 風險分流（依影響半徑，不依行數）

開工前先標定本次改動的風險等級；影響半徑跨多模組或涉及高危邊界時，從高認定。

| 等級 | 適用範圍 | 必經關卡 |
|---|---|---|
| **T0** | 一般文案、非權威文件、設定微調或單純膠水碼。 | G1 → 人類確認（免 G2 對抗審查；PR 描述仍須勾選 Promoted rules 與 `LESSONS.md`）。 |
| **T1** | 一般新功能、純邏輯變更、一般錯誤修正、權威文件（`PRODUCT.md`、`ARCHITECTURE.md`、`AGENTS.md`、`GLOSSARY.md`、`REVIEW.md`）、`install.sh`、`tools/*`、`.github/workflows/*`，以及「原則」列出的判定規則檔案。這些檔案的改動不得列為 T0、不能跳過 G2。 | G0 → G1 → G2（最多 2 輪）→ 人類審查。 |
| **T2** | 安全邊界、憑證／機密、狀態機、併發／去重／鎖定、解析器、檔案系統封限、依賴解析與鎖檔、遠端 Git 操作。 | G0 → G1 ＋ 變異閘門（按需／夜間）＋ 特種挖蟲機（按需）→ G2（必附呼叫端上下文，最多 2 輪）→ 人類審查。 |

**本專案 T2 高危路徑清單**（diff 命中任一路徑即認定為 T2）：

- `internal/resolver/**`
- `internal/lockfile/**`
- `internal/semver/**`
- `internal/security/**`
- `internal/credsec/**`
- `internal/rootfs/**`
- `internal/deploy/**`
- `internal/gitops/**`
- `internal/yamlcore/**`

## 原則

- **依證據判斷。** gate 日誌、測試、重播指令與實機輸出才算證據。「看起來沒問題」不算。
- **改動不能改寫判定它的規則。** 審查者一律讀目標分支上的本檔：`git show origin/<base>:REVIEW.md`。PR 分支改了本檔時，改動要等合併後才生效（目標分支尚無本檔時例外）。
  - PR 疊在未合併的分支上時，仍讀 `origin/main` 的本檔。
  - 子目錄的 `REVIEW.md` 只能加嚴，不能放寬本檔。
  - 改動下列**判定規則檔案**時，必須在 PR 描述顯眼列出並交給人類決定：
    - `REVIEW.md`
    - `staticcheck.conf`
    - `.github/workflows/ci.yml`
    - `.github/workflows/mutation.yml`
    - `tools/check.sh`
    - `tools/realexec.sh`
    - `spec/conformance/**`
    - `.apm/skills/verify-apm-go/scripts/verify.sh`（來源）及 `.agents/skills/verify-apm-go/scripts/verify.sh`、`.claude/skills/verify-apm-go/scripts/verify.sh`（部署副本）
    - `.apm/skills/verify-globalskill/scripts/mutants.py`（來源）及 `.agents/skills/`、`.claude/skills/` 下同一路徑的部署副本
    - `.apm/skills/verify-deploy-ownership/scripts/check.py`、`.apm/skills/verify-deploy-ownership/model/**`（來源）及 `.agents/skills/`、`.claude/skills/` 下同一路徑的部署副本
  - 刪除、跳過或放寬既有測試／不變量檢查時，也必須列給人類決定。
- **G1 與 G2 嚴格互斥。** 編譯、格式、vet、staticcheck、單元／性質測試、競態檢查、實機輸出與漏洞掃描全歸 G1；G2 審查 prompt 不塞入 G1 警告，也不重複挑 G1 已覆蓋的純語法或風格問題。
- **誰寫功能，誰寫檢查。** 實作者寫這個功能的測試（需要實機驗證 CLI 行為時，搭配 `verify-apm-go` skill 在獨立沙盒中留下證據；此為代理操作手冊，不取代 G1 的 CI 測試）。
- **每一輪都是獨立審查。** 審查者只讀 diff、相連的程式（呼叫端與被呼叫端）與本檔，不讀實作者的對話過程。唯一例外是第 1 輪的審查表原文與作者的評估帳本。
- **安全審查不過度防護。** 只擋有實際攻擊路徑或明確違反安全不變量的問題。極少見的理論邊界記成 P3，不擋合併，也不為它寫大量防護碼。

## 角色

| 角色 | 做什麼 |
|---|---|
| 實作者 | 標定風險等級、寫 G0 契約、實作功能與對應檢查、跑 G1（與 T2 閘門）、填寫評估帳本並修正 G2 確認的問題。 |
| 審查者 | 獨立 session 的另一個模型／agent。持有 PR head 唯讀 checkout，可跑測試與 `apm-go` 命令建立見證，不改檔、不提交。 |
| 人類 | 最後一關。裁決判定規則修改、`design-decision`、T2 風險取捨與無法收斂的爭議。 |

## 嚴重度與阻擋要件

每一條 **P0、P1、P2** 都必須同時具備兩項要件，**缺一者一律降級為 P3（不擋合併）**；缺 Authority 而需要人決定的標為 `design-decision`：

1. **權威依據（Authority）**：違反哪一份權威文件的哪一條（`PRODUCT.md`、`ARCHITECTURE.md`、`AGENTS.md`、`GLOSSARY.md`、G0 契約，或被引用範圍內的 `spec/conformance/openapm-v0.1.md`），或違反 Go 記憶體安全／造成資料損毀／panic／安全破口。下列理由**不算** Authority：「可以寫得更好看」、「理論上某個極端情況可能出錯」、「和 Oracle 不一樣」。
2. **見證（Witness）**（三擇一，且不落在 G0 Limits 內；只靠推測內部 helper 行為的不算）：
   - 一條 `apm-go` 命令與輸入，在 PR head 上重現錯誤結果與實際輸出；
   - 一個呼叫套件函式的 `go test`，在 PR head 上失敗；
   - 靜態契約或流程違規路徑（精確標出 `file:line` 與呼叫端／不變量衝突，或能重現違規的檢查命令如 `go list`、`gh issue view`）。

| 等級 | 意義 | 處理 |
|---|---|---|
| **P0** | 安全漏洞、資料遺失／靜默寫壞、機密外洩、權限繞過、寫到 `rootfs` 限制目錄之外、放行 YAML 安全子集禁止的語法、panic、主要功能完全無法使用、偽造驗收證據（例如沿用舊 commit 的輸出，寫成目前 head 的結果）、讓測試失去判定力（從 production 程式碼複製期望值、吞掉錯誤、濾掉會失敗的輸入）。 | **必擋**；任何輪次立即修正，G0 Limits 不得豁免。 |
| **P1** | 違反權威文件或 G0 契約、功能錯誤、跨檔呼叫端破壞、違反 `AGENTS.md` 強制規則（Promoted rules、No code comments、Git、YAML、UX 規則）、安全審查 HIGH。 | **必擋**；立即修正。 |
| **P2** | 有具體觸發路徑的邊界缺陷、高風險程式缺測試、沒有告訴使用者的失敗或略過、安全審查 MEDIUM。 | **僅在第 1 輪擋**；第 2 輪不對未改動程式新開 P2。 |
| **P3** | 命名、可讀性、風格偏好、缺見證或無具體路徑的防禦建議。 | **不擋合併**；記下即可，絕不為 P3 開新一輪。命名、可讀性和風格類每輪最多列 2 條；改動前就存在的問題標 `Pre-existing`。 |

每個 P0–P2 的修正都要有回歸測試（暫時拿掉修正時，測試必須失敗）；無對應程式碼行為的修正（只改文件、靜態規則或流程規則），改附修改位置和檢查命令。

## G0：契約（T1／T2 必寫，寫在 PR 描述開頭）

開寫產品碼前先定下簡短契約，避免實作後靠對抗審查反覆改規格。T1／T2 PR 缺少此區塊時，不派 G2：

```markdown
### G0 Contract
- **Risk Tier**: `<T0 | T1 | T2>`（T2 需註明命中的高危路徑）
- **Laws**:
  1. `<一條可觀察的行為>` — Authority: `<PRODUCT.md / ARCHITECTURE.md / AGENTS.md 的章節或條目>`
- **Limits**:
  - `<刻意不處理的輸入、平台或延後項目>`
- **T2 Context Files**（僅 T2 必填）:
  - `<受本次介面或資料結構變更影響的呼叫端檔案清單>`
- **Promoted rules & lessons**:
  - [ ] Promoted 1：本機能跑的檢查都跑過；列在 Not verified 的項目附上失敗的命令
  - [ ] Promoted 2：既有使用者升級後看得到的改變，已寫進下一版 release-notes issue
  - [ ] Promoted 3：寫到 Oracle 的行為都實跑過 Oracle 0.33.0 或引用 file:line；寫到 PRODUCT.md 都引用原文
  - [ ] Promoted 4：修補缺陷或回應審查時，已列出共用同一前提的所有路徑並一起修完（新功能第一次開 PR 標 N/A）
  - [ ] LESSONS.md：每條適用的 lesson 都寫明怎麼處理
```

只改文件的 PR 不填 Laws、Limits 與 T2 Context Files，但仍須勾選 Promoted rules & lessons。

落在 Limits 裡的邊界，審查者不開 P0、P1、P2。審查者認為某條 Limit 不合理時，標成 `design-decision` 交給人決定，不擋這一輪。Limits 有兩個例外：

- 不得排除 P0 類缺陷（安全漏洞、資料損毀、panic、寫到 `rootfs` 限制目錄之外、放行 YAML 安全子集禁止的語法）。
- 不得排除權威文件已經寫明的行為。要改那條行為，先改那份文件。

## G1：機器檢查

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
| `govulncheck` | `govulncheck ./...`（只回報不讓檢查失敗；離線時加 `--offline` 跳過） |
| `triage` | 比對 diff 自動標定風險等級（T0／T1／T2）、判定規則檔案異動與命中的可靠性項目（`R-01`–`R-03`） |

- G1 有紅燈時 PR 退回實作者。
- `tools/check.sh` 的 `test` 步驟若僅因單一套件超過逾時（`cmd/apm-go`、`internal/globalskill` 30 分鐘，其他套件預設 10 分鐘）而失敗，用同一個 shuffle seed 單獨重跑該套件：
  ```sh
  go test -count=1 -shuffle=<seed> -timeout 60m ./cmd/apm-go
  ```
  其餘步驟全 `ok` 且重跑通過時，G1 算通過，兩次結果一併貼進 PR 描述。
- 接著核對 `triage.log` 列出之 diff 命中的「可靠性項目」（見本檔最後一節），實作者逐項驗證並附結果。

### 修補 PR 的本機範圍（主人 2026-12-20 決定）

修補 PR 不在本機跑完整 `tools/check.sh`。本機只跑：

- 改到的套件：`go test -count=1 -race <改到的套件>`。
- Windows 專屬測試（`*_windows_test.go`）：CI 的 `g1-gate` 只在 Linux 跑，跑不到它們。
- 247 情境比較：筆記庫證據目錄（`D:\Projects\documents\apm-go-evidence\`）的 `root-cause/_tools/run_all.sh`，PR head 和 `main` 各跑一次再比對，差異寫進 PR 描述。

完整 G1 以 PR 最終 head 的 CI `g1-gate`（Linux，`tools/check.sh --race`）為準：push 和 pull_request 兩次 run 都要 SUCCESS。上一節的逾時重跑例外不適用於這兩次 run：一次失敗時，重跑那次 run 到 SUCCESS 為止。PR 描述寫明 G1 用這個做法，附兩次 run 的連結。

### 調查任務（主人 2026-12-19 同意）

沒有程式 diff 的調查任務不跑完整 G1，以 `main` 最新 commit 的 CI `g1-gate` 結果當 G1 證據；CLI 的實機驗證用 `verify-apm-go` skill。調查找到要修的 bug 時，修補 PR 照本檔走完整的 G0 → G1 → G2，G1 照上一節。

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

### 變異閘門（僅 T2 或夜間排程，不塞入秒級 PR）

針對 T2 高危套件驗證「測試真的會抓到錯誤邏輯」，不放進日常快速 G1，改於 T2 合併前按需或夜間排程執行：

- 工具：`gremlins unleash --diff` 或 `gooze --diff`（安裝在 `go.mod` 之外）。`.github/workflows/mutation.yml` 用 gremlins，夜間或手動執行，只對 T2 高危路徑套用變異分數門檻。

## 特種挖蟲機（僅 T2 按需觸發，不進日常 CI）

當 T2 改動涉及「併發／多步驟狀態轉移」或「極複雜純演算法／安全邊界」，才按需啟用，不把重型證明綁進日常 PR：

1. **狀態機與原子部署（`pstack`）**：針對 `internal/deploy`、`internal/gitops`、`internal/lockfile` 的多步驟寫入與回滾，按需用 `/create-formal-verification-skill` 建 TLA+ 模型並透過 `sync commit` 追蹤漂移；不為單純無狀態的純輸入函式手寫模型。已有模型的範圍直接跑該 skill：
   - `verify-deploy-ownership`：專案的 `install`、`update`、`uninstall` 寫入部署檔案、`apm.lock.yaml`、`apm.yml` 的順序，以及檔案歸屬規則。改動碰到它「What the model covers」列出的函式時就跑，結果附進 PR 描述。
   - `verify-globalskill`：`apm-go global` 的性質測試。
2. **單點演算法／安全邊界深挖（`code-proof` `breeze`）**：輸出留於 `.code-proof/breeze/<name>/`（已加入 `.git/info/exclude`，不進版控），並以 `repro_original.sh`（範本見 `tools/repro_original.sh.example`，跑 `go test -run <TestRepro>`，命中缺陷回傳 `exit 42`）完成真實程式碼重播，才算確認缺陷。
3. **反例升級鐵律**：特種挖蟲機確認的每一個缺陷，修補時**不能只補一筆單一輸入的單元測試**，必須把被打破的不變量升級進 **G1 的 `*_property_test.go`**，防止日後重構出現變體回歸。

## G2：跨模型審查

審查在全新的獨立 session 執行，模型與實作者不同，審查者看不到實作者的對話紀錄。審查者拿到：

1. 目標分支上的 `REVIEW.md`（`git show origin/<base>:REVIEW.md`）
2. PR 描述（含 G0 區塊）與 `git diff origin/<base>...HEAD`
3. G1 每一步的實際結果與命中之可靠性項目驗證結果
4. PR head 的唯讀 checkout（T2 另附 `context_files` 清單）

審查結果與作者評估帳本都貼成 PR comment，讓人在 GitHub 上讀得到。

### 程式審查

1. 邏輯正確性、錯誤處理、跨檔呼叫端契約與 `ARCHITECTURE.md` 依賴規則是否一致。
2. 測試與獨立模型是否誠實（未偷弱化斷言、未縮窄輸入範圍、未讓 model 偷匯入或重算 production 邏輯）。
3. 命中的可靠性項目，實作者的驗證結果是否成立。
4. 回歸測試是否有效（暫時拿掉修正會失敗）。
5. `AGENTS.md` 的強制規則（No code comments、Promoted rules 1–4、Git、YAML、UX 規則）與 `LESSONS.md`。

**性質測試：不能被打破的約束**

- 改到有不變條件的邏輯（編解碼、狀態機、權限、去重、排序、路徑正規化）時，撰寫 `*_property_test.go` 或 `*_fuzz_test.go`，測試名稱直接寫出約束本身。

**E2E 測試**

- 使用者看得到的 CLI 改動，透過 `tools/realexec.sh` 或 `verify-apm-go` 沙盒走過真實路徑，對照實際 stdout、stderr、exit code 與檔案樹。

**互動規則**

動到詢問、覆寫、刪除或狀態訊息時，在實機上逐條確認。違反時依「嚴重度與阻擋要件」定級，Authority 引用右欄。

| 確認 | 依據 |
|---|---|
| 沒有終端機可以詢問時不等待輸入。需要使用者同意的覆寫或刪除，沒有旗標就以非零 exit code 結束，不改既有檔案。 | `PRODUCT.md` 該命令的條目（例如 `install --mcp`） |
| 覆寫或刪除前的詢問，預設選項是 No。選 No 或中斷時不改既有檔案。 | `init`、`marketplace remove`、`install --mcp` 的現況。沒有權威條文，要改變時標 `design-decision` |
| 略過使用者的檔案時，印出略過的數量和覆寫的方法。 | `PRODUCT.md`「Files the user put where a primitive deploys」 |
| 印出的完成訊息和磁碟上的結果一致。 | `PRODUCT.md` 該訊息的條目（例如 `Updated apm.yml with <N> new package(s)`） |
| `--yes`、沒有 TTY、CI 三種情況印出同樣的成功內容和符號。 | `PRODUCT.md`「Terminal UI design」 |

**差異測試與契約對照**

- 契約測試以 `spec/conformance/` 為準（在 `PRODUCT.md` 與 `ARCHITECTURE.md` 引用範圍內）。和 Oracle 的差異見「用語」。

### 安全審查

只審這次改動新引入的問題；改動前就存在的問題記成 P3、標 `Pre-existing`，交給人類。

**本專案信任邊界與範圍**

本專案為本機 CLI 工具；外部 Git 倉庫內容、遠端 registry／marketplace 回應、壓縮檔（tar／zip）、`apm.yml` 與來自版控的 `apm.lock.yaml` 皆視為不可信輸入。重點檢查：路徑穿越與 symlink／Windows junction 越界、命令與 Git 參數／URL rewrite 注入、憑證與機密外洩、YAML 安全子集繞過、檔案大小／數量上限繞過。

**不回報**

- 阻斷服務、資源耗盡、頻率限制（除非 G0 或 `PRODUCT.md` 明確要求，例如 `internal/archive/` 的既有上限）。
- 缺少強化措施但無具體攻擊路徑的假設性建議。
- 僅測試用檔案、文件，以及已由 G1 `govulncheck` 涵蓋的第三方套件漏洞。
- T0／T1 改動中的純理論競態或時序猜測（**T2 併發／鎖定／檔案系統模組不適用此豁免**）。
- 本機命令列參數本身（視為可信使用者輸入，但衍生出的目標寫入路徑仍受 `rootfs` 與路徑驗證規則約束）。

**做法**

1. 先讀專案既有安全實作（`internal/rootfs/`、`internal/security/`、`internal/credsec/`、`internal/gitops/`、`internal/yamlcore/`、`internal/archive/`）。
2. 追蹤不可信輸入到敏感操作的完整路徑。
3. 每個疑似問題二次確認是否誤報，給 1–10 信心分數；**只回報信心 8 以上**（HIGH 記 P1、MEDIUM 記 P2，符合 P0 定義者記 P0）。
4. 每項寫出：位置、類別、權威依據、攻擊情境／見證、最小修正建議。

## 審查迴圈（硬性 2 輪封頂，無第 3 輪）

1. **第 1 輪（完整審查）**：實作者通過 G0、G1 後，依下方「範本 A」交辦審查者。
2. **作者評估帳本與修正**：實作者對第 1 輪每一條意見依「範本 B」標記處置並附證據，修正全部確認的 P0–P2，每項補回歸測試並重跑 G1：

| 處置 | 意思和動作 |
|---|---|
| `fixed-now` | 確認是缺陷。照「嚴重度與阻擋要件」先補回歸測試；依 Promoted 4 列出共用同一前提的所有路徑並同一輪全部修完。 |
| `refuted` | 審查者讀錯程式碼，或見證在 PR head 上重現不出來。附上實跑命令或 `file:line`，不改程式碼。 |
| `accepted-design` | 落在 G0 Limits，或權威文件已寫明的刻意取捨。引用原文結案，不改程式碼。 |
| `design-decision` | 沒有現成 Authority，是產品或架構選擇。交給人決定，不進修正迴圈。 |
| `duplicate` | 和帳本另一條同一個根因，合併追蹤。 |
| `P3` | 不擋合併的建議，記下後結案。 |

3. **第 2 輪（補丁限定複審）**：審查者依「範本 C」**僅審查 `<round1_head>..HEAD` 的修正 diff**，確認每一條 `fixed-now` 已解決且有回歸測試，且修正 diff 未引入新 P0／P1。
   - **禁止**對未改動程式碼開新的 P2。
   - **禁止**重啟已附具體證據的 `refuted`、`accepted-design` 或 `design-decision`。
   - 實機驗證不受這個範圍限制：修正有新 commit 時，重新建置 binary，重跑這個 PR 附為證據的每一個實機步驟。
4. **收斂或升級**：
   - 無未決 P0／P1 → 結論為 `APPROVED`，重跑完整 G1（修補 PR 看最終 head 的 CI `g1-gate`）後交給人類。
   - 仍有未決 P0／P1、修正 diff 引入新 P0／P1、或仍有爭議／`design-decision` → **立即停止，結論為 `ESCALATE_TO_HUMAN`，絕不開第 3 輪**。

## 人類審查

人類是最後一關。實作者交出：

- 風險等級（T0／T1／T2）、G0 契約與 G1 證據路徑（`.verify-evidence/<run>/gates/`，含 T2 變異閘門或特種挖蟲結果；修補 PR 附最終 head 的兩次 CI run）。
- 逐關對照本檔的結果：沒做的關卡、和本檔不同的做法。
- 命中的可靠性項目與逐項結果。
- G2 各輪摘要（各嚴重度數量、評估帳本、是否觸發 `ESCALATE_TO_HUMAN`）。
- 未解決的 P3、動到判定規則檔案或放寬測試的改動、本次未驗證的範圍（依 Promoted 1 附失敗命令）。

Agent 的核准不算人類核准。T2 在人類核准後又有新 commit 時，要重新核准。

人類核准後，照 `AGENTS.md`「Merging a PR」合併（`--match-head-commit` 用第 2 輪審過的 head）。

## 交辦範本

### 範本 A：第 1 輪審查 prompt

```text
你是 apm-go 的獨立程式碼審查者。審查 origin/<base>...<分支> 的改動（風險等級：<T1|T2>，第 1 輪）。
先讀目標分支上的 REVIEW.md（`git show origin/<base>:REVIEW.md`），嚴格照它的規則審查。你有 PR head 的唯讀 checkout，可以跑測試和 apm-go 命令，不能改檔、不能提交。

- G0 契約在 PR 描述；G1 已通過，結果與命中之可靠性項目驗證結果附於 PR 描述。
  （T2 呼叫端上下文檔案：<檔案清單>。）
- 嚴格遵守 G1/G2 互斥：不重複評論 gofmt、go vet、staticcheck 或 govulncheck 已涵蓋項目。
- Oracle（microsoft/apm）是參考，不是合約；和它不同不算缺陷。
- 落在 G0 Limits 裡的邊界不開 P0、P1、P2（P0 類缺陷不受 Limits 排除）。
- 每條 P0–P2 必同時具備「Authority」（檔名與章節或條目）與「見證」（重播指令、失敗測試、或 file:line 契約違反路徑）；缺 Authority 而需人決定的標 design-decision，其餘缺要件者一律記 P3。
- 安全審查只報信心 8 以上且有具體攻擊路徑的問題；罕見理論邊界記 P3。
- 命名、可讀性和風格類的 P3 最多列 2 條；改動前就存在的問題標 `Pre-existing`。
- 檢查 AGENTS.md 的 No code comments、Promoted rules 1 到 4、Git 與 YAML 規則，以及 LESSONS.md。
- 只輸出一張表（編號 | 嚴重度 | 類別 | 位置 | Authority | 見證 | 最小修正 | 信心分數）和結論（APPROVED / CHANGES_REQUESTED）。
```

### 範本 B：作者評估帳本

```markdown
### Round 1 Evaluate-Review Ledger
| 編號 | 原等級 | 處置 | 證據 / 共用同一前提的路徑（Promoted 4） |
|---|---|---|---|
| R1-1 | P1 | `fixed-now` | 修正前失敗的測試：`<test name>`；同類路徑：`<file:func>`、`<file:func>`；G1 全綠 |
| R1-2 | P2 | `refuted` | 實跑 `<command>`，在 PR head 上得到正確結果，見證重現不出來 |
| R1-3 | P2 | `accepted-design` | 落在 G0 Limits 第 1 條；或 PRODUCT.md「<條目>」已記載 |
| R1-4 | P2 | `design-decision` | 權威文件沒有規定，交給人決定 |
```

### 範本 C：第 2 輪審查 prompt

```text
你是 apm-go 的第 2 輪審查者。你有 PR head 的唯讀 checkout，不能改檔、不能提交。
輸入：
(1) 第 1 輪的審查表原文
(2) 第 1 輪的 Evaluate-Review Ledger
(3) 第 1 輪之後的修正 diff（`<round1_head>..HEAD`）與最新 G1 結果

規則：
- 僅審查 `<round1_head>..HEAD` 的修正 diff：確認每一條 `fixed-now` 都修完並有回歸測試（無對應程式碼行為者看修改位置與檢查命令），且修正 diff 未引入新的 P0 或 P1。
- 禁止對未改動程式碼開新的 P2；禁止推翻已附證據的 `refuted`、`accepted-design`、`design-decision`。
- 不同意帳本、仍有未決 P0／P1、或修正 diff 引入新 P0／P1 時，立即停止並標 `ESCALATE_TO_HUMAN`，不開第 3 輪。
只輸出結論：`APPROVED`，或 `ESCALATE_TO_HUMAN` 加上剩下的阻擋項。
```

## 可靠性項目

每一項皆來自 `LESSONS.md` 中真實復發過的事故。工具或實作者依「路徑」與「新增行」比對 diff，兩者皆命中才觸發（無「新增行」條件時，路徑命中即觸發）。沒有真實事故或 commit 來源的不加入，過時的項目刪除。

| 編號 | 路徑 | 新增行 | 檢查 | 來源 |
|---|---|---|---|---|
| R-01 | `internal/rootfs/**`、`internal/deploy/**`、`internal/globalskill/**`、`internal/archive/**` | `filepath\.\|os\.Lstat\|EvalSymlinks\|strings\.Split` | 在 Windows 沙盒同時用 symlink 與目錄 junction 實測路徑切分與封限，確認越界皆被拒絕。 | `22e71c6`（PR #90）、`cef28e5`（PR #136 / issue #116） |
| R-02 | `internal/lockfile/**`、`cmd/apm-go/install*.go`、`cmd/apm-go/uninstall*.go`、`cmd/apm-go/update*.go` | | 以舊版釋出與 Oracle 0.33.0 產出的鎖檔實跑 `install`、`update`、`install --frozen` 與 `uninstall`，確認無殘留或誤刪。 | `c935e48`（PR #100 / issue #75）、`0cf2bd2`（PR #121 / issue #114） |
| R-03 | `cmd/apm-go/install*.go`、`internal/deploy/**`、`internal/lockfile/**` | | 對改動留下的每種狀態實跑 `install --frozen`（含離線模式），並與 `main` 比對結果。 | `bf160c3`（PR #147 / issue #144）、`25b8b65`（PR #159 / issue #123） |
