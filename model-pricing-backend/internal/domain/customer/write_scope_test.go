package customer

import (
	"testing"

	"model_bss/pkg/perm"
)

// 「看全开、改按责任」的写权限判定（2026-12-11）。
//
// 这组用例锁的是"改"这一半：主体责任人 / 角色例外。
// "当前办理人"那条在 repo 层用 SQL 查流程表，这里不覆盖（需要真库）。
//
// 变异验证方法：把 CanWriteAny 里的 perm.RoleOps 删掉 → OPS 那两行会红；
// 把 Owns 改成恒 false → 责任人那行会红。
func TestOwnerScopeCanWriteOwner(t *testing.T) {
	cases := []struct {
		name    string
		scope   OwnerScope
		ownerID int64
		want    bool
	}{
		{"责任人本人", OwnerScope{StaffID: 7}, 7, true},
		{"同角色非责任人（销售改别人的）", OwnerScope{StaffID: 7, Roles: []string{perm.RoleSales}}, 8, false},
		{"领导可改他人（兜底）", OwnerScope{StaffID: 7, Roles: []string{perm.RoleLeader}}, 8, true},
		{"运营可改他人（代建报价）", OwnerScope{StaffID: 7, Roles: []string{perm.RoleOps}}, 8, true},
		{"商务不可改他人", OwnerScope{StaffID: 7, Roles: []string{perm.RoleBusiness}}, 8, false},
		{"财务不可改他人", OwnerScope{StaffID: 7, Roles: []string{perm.RoleFinance}}, 8, false},
		{"技术不可改他人", OwnerScope{StaffID: 7, Roles: []string{perm.RoleTech}}, 8, false},
		{"多角色里有领导也算", OwnerScope{StaffID: 7, Roles: []string{perm.RoleSales, perm.RoleLeader}}, 8, true},
		{"门户角色不算内部例外", OwnerScope{StaffID: 7, Roles: []string{perm.RoleSupplier}}, 8, false},
		{"未归属商机（owner=0）可由已认证内部成员维护", OwnerScope{StaffID: 7, Roles: []string{perm.RoleSales}}, 0, true},
		{"未认证上下文（staff=0）不可维护未归属商机", OwnerScope{StaffID: 0}, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scope.CanWriteOwner(tc.ownerID); got != tc.want {
				t.Fatalf("CanWriteOwner=%v want %v", got, tc.want)
			}
		})
	}
}

// Owns 不能把"双方都是 0"当成归属命中（客户没有归属销售时，任何 StaffID=0 的
// 上下文都不该被放行）。
func TestOwnerScopeOwnsRejectsZero(t *testing.T) {
	if (OwnerScope{StaffID: 0}).Owns(0) {
		t.Fatal("staff_id=0 且 owner=0 不应视为责任人")
	}
}
