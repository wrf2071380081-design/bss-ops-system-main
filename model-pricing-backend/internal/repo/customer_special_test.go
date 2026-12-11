package repo

import (
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/customer"
)

// ============================================================
// 行级数据域（红线 7 / 批次 2b）
// ============================================================

// scopeSQLOf 用 DryRun 生成「对 customer_quote 单行做数据域过滤」的 SQL。
//
// 与 customer_portal_test.go 同手法：不连真库，只断言生成的 WHERE/JOIN，
// 覆盖 SELF / DEPT / DEPT_SUB / ALL 四种分支（本地库没有 DEPT_SUB 账号，
// 无法用 HTTP 实测，只能在这里兜住）。
func scopeSQLOf(t *testing.T, scope customer.OwnerScope) string {
	t.Helper()
	db, err := gorm.Open(postgres.Open("host=localhost user=test dbname=test sslmode=disable"),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var cnt int64
	return db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return applyQuoteOwnerScope(tx.Table("customer_quote cq").Where("cq.id = ?", 2), scope).Count(&cnt)
	})
}

// 2026-12-11：客户报价不再按数据域过滤（「看全开、改按责任」）。
// 这组用例改成锁住新口径：任何 scope 都不生成归属过滤条件。
func TestApplyQuoteOwnerScope_NoFilteringForAnyScope(t *testing.T) {
	for _, scope := range []customer.OwnerScope{
		{DataScope: auth.ScopeSELF, StaffID: 7},
		{DataScope: auth.ScopeDEPT, StaffID: 7, MyOrgID: 3},
		{DataScope: auth.ScopeDEPTSUB, StaffID: 7, MyOrgID: 3, ScopePaths: []string{"/1/3/"}},
		{DataScope: auth.ScopeALL, StaffID: 7},
	} {
		sql := scopeSQLOf(t, scope)
		if strings.Contains(sql, "owner_sales_operator_id") || strings.Contains(sql, "org_unit") {
			t.Fatalf("客户报价不应再按数据域过滤（scope=%s）：%s", scope.DataScope, sql)
		}
	}
}


func TestApplyQuoteOwnerScope_ALL(t *testing.T) {
	// ALL 不加任何归属条件。
	sql := scopeSQLOf(t, customer.OwnerScope{DataScope: auth.ScopeALL, StaffID: 7})
	if strings.Contains(sql, "owner_sales_operator_id =") {
		t.Fatalf("ALL 不应加归属过滤：%s", sql)
	}
	if !strings.Contains(sql, "cq.id = 2") {
		t.Fatalf("ALL 丢了主键条件：%s", sql)
	}
}
