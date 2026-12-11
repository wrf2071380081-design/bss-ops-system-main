package repo

import (
	"context"
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"model_bss/internal/domain/customer"
	"model_bss/pkg/perm"
)

// 真库回归：客户/报价的「看全开、改按责任」（2026-12-11）。
//
// 这组用例锁的是 345b78f 引入的越权：apply*OwnerScope 被改成空操作后，
// CheckQuoteOwnerScope / CheckCustomerScope 恒为 true，写路径（刷新 / 特价 / 导出 /
// 提交审批）就此失去归属校验。修复后写侧改走 CheckQuoteWritable / CheckCustomerWritable。
//
// 跑法：
//
//	MODEL_BSS_TEST_DSN="host=127.0.0.1 port=5433 user=app dbname=model_bss sslmode=disable" \
//	  go test -count=1 -vet=off -run TestWriteScope ./internal/repo/
//
// 不设 DSN 时 SKIP——SKIP 不算通过。
func TestWriteScopeAgainstRealDB(t *testing.T) {
	dsn := os.Getenv("MODEL_BSS_TEST_DSN")
	if dsn == "" {
		t.Skip("set MODEL_BSS_TEST_DSN to run this test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	ctx := context.Background()

	var quote struct {
		ID       int64
		OwnerID  int64
		Customer int64
	}
	if err := db.Raw(`SELECT id, owner_sales_operator_id AS owner_id, customer_id AS customer
	                    FROM customer_quote ORDER BY id LIMIT 1`).Scan(&quote).Error; err != nil {
		t.Fatalf("load quote: %v", err)
	}
	if quote.ID == 0 {
		t.Skip("库里没有报价，跳过")
	}
	var otherStaff int64
	if err := db.Raw(`SELECT id FROM internal_staff WHERE id <> ? ORDER BY id LIMIT 1`, quote.OwnerID).
		Scan(&otherStaff).Error; err != nil || otherStaff == 0 {
		t.Skipf("库里没有第二个员工，跳过：%v", err)
	}

	special := NewCustomerSpecialRepo(db)
	customers := NewCustomerRepo(db)

	cases := []struct {
		name  string
		roles []string
		want  bool
	}{
		{"责任人本人", nil, true},
		{"其他销售", []string{perm.RoleSales}, false},
		{"商务", []string{perm.RoleBusiness}, false},
		{"财务", []string{perm.RoleFinance}, false},
		{"技术", []string{perm.RoleTech}, false},
		{"领导", []string{perm.RoleLeader}, true},
		{"运营", []string{perm.RoleOps}, true},
	}
	for _, tc := range cases {
		staffID := otherStaff
		if tc.roles == nil {
			staffID = quote.OwnerID
		}
		scope := customer.OwnerScope{StaffID: staffID, Roles: tc.roles}

		t.Run("quote/"+tc.name, func(t *testing.T) {
			found, allowed, err := special.CheckQuoteWritable(ctx, quote.ID, scope)
			if err != nil {
				t.Fatalf("CheckQuoteWritable: %v", err)
			}
			if !found {
				t.Fatal("报价应存在")
			}
			if allowed != tc.want {
				t.Fatalf("allowed=%v want %v（staff=%d owner=%d）", allowed, tc.want, staffID, quote.OwnerID)
			}
		})

		t.Run("customer/"+tc.name, func(t *testing.T) {
			found, allowed, err := customers.CheckCustomerWritable(ctx, quote.Customer, scope)
			if err != nil {
				t.Fatalf("CheckCustomerWritable: %v", err)
			}
			if !found {
				t.Fatal("客户应存在")
			}
			if allowed != tc.want {
				t.Fatalf("allowed=%v want %v（staff=%d owner=%d）", allowed, tc.want, staffID, quote.OwnerID)
			}
		})
	}

	// 读侧：任何角色都能看见（看全开），这是产品口径，不能被写校验带紧。
	t.Run("读侧对所有人可见", func(t *testing.T) {
		scope := customer.OwnerScope{StaffID: otherStaff, Roles: []string{perm.RoleSales}}
		found, visible, err := special.CheckQuoteOwnerScope(ctx, quote.ID, scope)
		if err != nil {
			t.Fatalf("CheckQuoteOwnerScope: %v", err)
		}
		if !found || !visible {
			t.Fatalf("报价应可见：found=%v visible=%v", found, visible)
		}
		found, visible, err = customers.CheckCustomerScope(ctx, quote.Customer, scope)
		if err != nil || !found || !visible {
			t.Fatalf("客户应可见：found=%v visible=%v err=%v", found, visible, err)
		}
	})
}
