// 「看全开、改按责任」的"改"这一半（2026-12-11 产品决定）。
//
// 背景：data_scope 已被证明从未生效，且随角色收敛一起退役。客户与客户报价的
// **可见性**对所有内部角色放开（见 repo 的 CheckCustomerScope / CheckQuoteOwnerScope，
// 它们现在只判存在）；**写入**必须另行判定，不能跟着一起放开——
// 否则任何持 M9:E 的销售都能改别人的报价（批次 2b 修过的越权口子）。
//
// 判定口径（与 infra/supplypg 的 authorizeSubjectOwner 同源）：
//  1. 主体责任人：customer_profile / customer_quote 的 owner_sales_operator_id == 本人
//  2. 当前办理人：该客户进行中的开通流程里，启用节点的办理人 == 本人
//  3. 角色例外：领导（LEADER）与运营（OPS）可改全部——业务兜底，
//     等价于收敛前 data_scope=ALL 的实际效果。商务/财务/技术不参与客户报价的写。
//
// 注意：这里只判"能不能改"，不判"能不能看"。看是另一条路径，别把两者混在一起判。
package customer

import "model_bss/pkg/perm"

// CanWriteAny 领导 / 运营可改全部客户与报价。
func (s OwnerScope) CanWriteAny() bool {
	for _, role := range s.Roles {
		if role == perm.RoleLeader || role == perm.RoleOps {
			return true
		}
	}
	return false
}

// Owns 是否主体责任人（owner_sales_operator_id）。
func (s OwnerScope) Owns(ownerStaffID int64) bool {
	return s.StaffID > 0 && ownerStaffID > 0 && s.StaffID == ownerStaffID
}

// CanWriteOwner 按主体责任人 + 角色例外判定（不含"当前办理人"，那需要查流程表）。
// 0.4.5 需求 3.1：新商机建档时尚未确定责任人（ownerStaffID == 0），内部成员均可维护。
func (s OwnerScope) CanWriteOwner(ownerStaffID int64) bool {
	if ownerStaffID <= 0 {
		return s.StaffID > 0
	}
	return s.Owns(ownerStaffID) || s.CanWriteAny()
}
