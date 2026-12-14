package repo

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"model_bss/internal/domain/finance"
)

// financeDryRunDB 构造不做真实连接的 DryRun 会话（沿用 customer_portal_test.go 惯例）。
func financeDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open("host=localhost user=test dbname=test sslmode=disable"),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return db
}


// TestFinanceAccountBase_KeywordStatusFilters: 关键词（名称/uscc）+ 状态过滤拼接。
func TestFinanceAccountBase_KeywordStatusFilters(t *testing.T) {
	db := financeDryRunDB(t)
	r := NewFinanceRepo(db)
	var dummy []accountScanRow

	sqlStr := db.ToSQL(func(_ *gorm.DB) *gorm.DB {
		return r.accountBase(context.Background(), finance.OwnerScope{}, "示例", "WARNING").Find(&dummy)
	})
	require.Contains(t, sqlStr, "ls.legal_name ILIKE")
	require.Contains(t, sqlStr, "cp.credit_status = ")
	require.Contains(t, sqlStr, "JOIN legal_subject ls")
}

// TestAccountSelect_NullUsccCoalesced: uscc 为 NULL 时用空串兜底（避免扫描失败）。
func TestAccountSelect_NullUsccCoalesced(t *testing.T) {
	require.Contains(t, accountSelect, "COALESCE(ls.uscc, '')")
}
