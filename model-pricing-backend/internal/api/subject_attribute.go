package api

import (
	"strings"

	"model_bss/internal/domain/customer"
)

// 商务主体属性（v2 任务 01）的读侧口径。
//
// 库里 subject_attribute 是 000084 才加的列，历史档案一律为 NULL，且**不回填**
// （回填会破坏 supplier 的 operation_log 快照比对，见 000083/000084 注释）。
// 因此读取时按「subject_attribute → region 映射 → 空」三级回退：
//
//	subject_attribute 有值      → 原样返回
//	为空、region 是 CN          → DOMESTIC
//	为空、region 是 OVERSEAS    → OVERSEAS
//	两者都空                    → 空串（前端显示灰色「待核对」标签，不阻断其它操作）
//
// 注意：这个回退**只用于展示**。写库、快照比对、权限判定都必须用数据库真值，
// 否则老档案会被判成审计不完整。
func effectiveSubjectAttribute(attribute, region string) string {
	if value := strings.ToUpper(strings.TrimSpace(attribute)); value != "" {
		return value
	}
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "CN":
		return "DOMESTIC"
	case "OVERSEAS":
		return "OVERSEAS"
	default:
		return ""
	}
}

// customerProfileView 把客户档案转成对外形状：
//   - subject_attribute 走 region 回退（历史 NULL 不回填）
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
