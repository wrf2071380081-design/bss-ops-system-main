package api

import (
	"model_bss/internal/domain/customer"
)

// 商务主体属性的读侧口径。
//
// 需求 10 起**分类只由 region 派生**，库里 subject_attribute 降级为历史值：
//
//	region 是 CN       → DOMESTIC
//	region 是 OVERSEAS → OVERSEAS
//	region 也空        → 空串（前端显示灰色「未知」，不推断）
//
// 为什么不再优先读库里的 subject_attribute：需求要求它「不可手填、由地区派生」，
// 若读侧还优先用历史列，就会出现「页面显示国内、注册地区是海外」这种自相矛盾的档案
// —— 而库里那一列没人再维护，它只会越来越旧。
func effectiveSubjectAttribute(attribute, region string) string {
	_ = attribute
	return customer.SubjectAttributeOf(region)
}

// customerProfileView 把客户档案转成对外形状：
//   - subject_attribute 由 region 派生（库里的历史值不再参与）
//   - settle_currency 是 settlement_currency 的同值别名
func customerProfileView(profile *customer.CustomerProfile) *customer.CustomerProfile {
	if profile == nil {
		return nil
	}
	view := *profile
	view.SubjectAttribute = effectiveSubjectAttribute(view.SubjectAttribute, view.Region)
	view.SettleCurrency = view.SettlementCurrency
	return &view
}
