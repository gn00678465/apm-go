- **依據**：<填寫：PRODUCT.md、ARCHITECTURE.md 或 AGENTS.md 的條目，引用原文>
- **Limits**：<填寫：刻意不處理的輸入、平台或延後項目；沒有就寫「無」>

## Promoted rules

`AGENTS.md` 的 4 條強制規則。開 PR 前逐條勾選並附證據，負責人合併前看。

- [ ] Promoted 1：本機能跑的檢查都跑過。<證據：執行過的指令；列在「沒有驗證」的項目附失敗的指令>
- [ ] Promoted 2：既有使用者升級後看得到的改變，已寫進下一版的 release-notes issue。<證據：issue 連結，或「看不到改變」>
- [ ] Promoted 3：寫到 Oracle 的行為都實跑過或引用 file:line；寫到 `PRODUCT.md` 都引用原文。<證據：引用的位置，或「沒有寫到」>
- [ ] Promoted 4：已列出共用同一前提的所有路徑並一起修完。<證據：路徑清單；新功能寫「不適用」>
