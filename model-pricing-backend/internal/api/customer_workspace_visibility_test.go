package api

import (
	"context"
	"testing"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/customer"
	"model_bss/internal/infra/supplypg"
)

// 客户工作台可见性真库回归（2026-12-11「看全开」）。
//
// 背景：345b78f 把「客户看全开」改在了 /api/internal/customers 上，但前端客户页
// 走的是 /api/internal/customer-workspace/customers；后者仍按 data_scope=SELF
// 过滤，销售只能看到自己名下的客户（实测 3 个里只看到 1 个）。
// 修复后这两条路径都不再按归属过滤。
//
// 跑法：TEST_DSN="..." go test -count=1 -vet=off -run TestCustomerWorkspaceVisibleToAllRoles ./internal/api/
func TestCustomerWorkspaceVisibleToAllRoles(t *testing.T) {
	db := openB3ATestDB(t)
	rt := NewCustomerWorkspaceRuntime(db)
	ctx := context.Background()

	var want int
	if err := db.QueryRow(`SELECT count(*) FROM customer_profile`).Scan(&want); err != nil {
		t.Fatalf("count customers: %v", err)
	}
	if want == 0 {
		t.Skip("库里没有客户，跳过")
	}

	// 模拟「销售本人但非归属」：DataScope=SELF + 一个不存在的 staff_id。
	// 修复前这种情况会因为 owner 过滤而返回 0。
	sales := &middleware.Operator{DataScope: auth.ScopeSELF, StaffID: -1, Roles: []string{"SALES"}}
	_, gotCustomers, err := rt.ListCustomers(ctx, sales, "", 1, 200)
	if err != nil {
		t.Fatalf("list customers: %v", err)
	}
	if gotCustomers != want {
		t.Fatalf("客户列表应全开：want %d got %d", want, gotCustomers)
	}

	var wantQuotes int
	if err := db.QueryRow(`SELECT count(*) FROM customer_quote`).Scan(&wantQuotes); err != nil {
		t.Fatalf("count quotes: %v", err)
	}
	if wantQuotes > 0 {
		_, gotQuotes, err := rt.ListQuotes(ctx, sales, 0, "", "", 1, 200)
		if err != nil {
			t.Fatalf("list quotes: %v", err)
		}
		if gotQuotes != wantQuotes {
			t.Fatalf("报价列表应全开：want %d got %d", wantQuotes, gotQuotes)
		}
	}

	// 客户详情的读侧也必须是全开的（registry.GetCustomerProfile 原来用 AllowsOwner 判域）。
	var someCustomer int64
	if err := db.QueryRow(`SELECT id FROM customer_profile ORDER BY id LIMIT 1`).Scan(&someCustomer); err != nil {
		t.Fatalf("pick customer: %v", err)
	}
	registry, err := supplypg.NewCustomerRegistryStore(db, "public")
	if err != nil {
		t.Fatalf("registry store: %v", err)
	}
	_, found, visible, err := registry.GetCustomerProfile(ctx, someCustomer, customer.OwnerScope{
		DataScope: auth.ScopeSELF, StaffID: -1, Roles: []string{"SALES"},
	})
	if err != nil {
		t.Fatalf("get profile: %v", err)
	}
	if !found || !visible {
		t.Fatalf("客户详情应可见：found=%v visible=%v", found, visible)
	}
}
