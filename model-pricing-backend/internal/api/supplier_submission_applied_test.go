package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"model_bss/internal/infra/supplypg"
)

// 供应商侧「申请改价 / 申请下架 / 申请上架」的入参口径。
//
// 这里钉的是纯函数：系数规范化与 kind 分类。归属/状态/在途互斥这些要查库的判定，
// 放在 internal/infra/supplypg/submission_applied_kinds_integration_test.go 用真库验。

func TestParsePurchaseCoefficient(t *testing.T) {
	cases := []struct {
		name, raw, want string
		wantErr         bool
	}{
		{name: "整数 1 合法", raw: "1", want: "1.0000"},
		{name: "四位小数原样保留", raw: "0.6800", want: "0.6800"},
		{name: "两位小数补齐四位", raw: "0.68", want: "0.6800"},
		{name: "去空白", raw: "  0.5  ", want: "0.5000"},
		{name: "空串拒绝", raw: "", wantErr: true},
		{name: "只有空白拒绝", raw: "   ", wantErr: true},
		{name: "零拒绝", raw: "0", wantErr: true},
		{name: "负数拒绝", raw: "-0.1", wantErr: true},
		{name: "大于 1 拒绝", raw: "1.0001", wantErr: true},
		{name: "超过四位小数拒绝", raw: "0.12345", wantErr: true},
		{name: "非数字拒绝", raw: "abc", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parsePurchaseCoefficient(c.raw)
			if c.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

// TestAppliedSubmissionKinds 只有这三种类型走「针对已接入资源」的校验分支；
// 模型新增走配置组 + 连通性测试那条老路，不能混进去。
func TestAppliedSubmissionKinds(t *testing.T) {
	require.True(t, appliedSubmissionKinds(submissionKindPriceChange))
	require.True(t, appliedSubmissionKinds(submissionKindOffline))
	require.True(t, appliedSubmissionKinds(submissionKindOnline))
	require.False(t, appliedSubmissionKinds(submissionKindModelNew))
	require.False(t, appliedSubmissionKinds(""))
}

// TestAppliedResourceRejection 原型 b4PortalPriceAvailable 的四段条件逐条对照：
// 未归档 / 状态 / 有采购价 / 已准入。（第四段「无未结同类申请」要查库，见 supplypg 集成测试）
func TestAppliedResourceRejection(t *testing.T) {
	base := func() *supplypg.SubmissionResourceFact {
		return &supplypg.SubmissionResourceFact{
			ID: 11, SupplierID: 1, StandardModelID: 2, Region: "CN",
			Coefficient: "0.5000", State: "ADMITTED", EverAdmitted: true, OpenLinks: 1,
		}
	}
	cases := []struct {
		name   string
		mutate func(f *supplypg.SubmissionResourceFact)
		kind   string
		status int
	}{
		{"正常资源可改价", func(*supplypg.SubmissionResourceFact) {}, submissionKindPriceChange, 0},
		{"正常资源可申请下架", func(*supplypg.SubmissionResourceFact) {}, submissionKindOffline, 0},
		{"已下架资源可改价", func(f *supplypg.SubmissionResourceFact) { f.State = "OFFLINE" }, submissionKindPriceChange, 0},
		{"已下架资源可申请上架", func(f *supplypg.SubmissionResourceFact) { f.State = "OFFLINE" }, submissionKindOnline, 0},

		{"未接入不能申请", func(f *supplypg.SubmissionResourceFact) { f.EverAdmitted = false }, submissionKindPriceChange, 400},
		{"已下架不能再申请下架", func(f *supplypg.SubmissionResourceFact) { f.State = "OFFLINE" }, submissionKindOffline, 409},
		{"未下架不能申请上架", func(*supplypg.SubmissionResourceFact) {}, submissionKindOnline, 409},
		{"待接入状态不能改价", func(f *supplypg.SubmissionResourceFact) { f.State = "PENDING_TEST" }, submissionKindPriceChange, 409},

		// 「未归档」：客户绑定全部归档 = 来源已退役；从未绑定（两个计数都为 0）仍然放行。
		{"客户绑定全归档拒绝", func(f *supplypg.SubmissionResourceFact) { f.OpenLinks = 0; f.ArchivedLinks = 2 }, submissionKindPriceChange, 409},
		{"从未绑定客户的资源放行", func(f *supplypg.SubmissionResourceFact) { f.OpenLinks = 0; f.ArchivedLinks = 0 }, submissionKindPriceChange, 0},
		{"仍有在用绑定放行", func(f *supplypg.SubmissionResourceFact) { f.OpenLinks = 1; f.ArchivedLinks = 3 }, submissionKindOffline, 0},

		// 「有采购价」
		{"系数为空拒绝", func(f *supplypg.SubmissionResourceFact) { f.Coefficient = "" }, submissionKindPriceChange, 409},
		{"系数为 0 拒绝", func(f *supplypg.SubmissionResourceFact) { f.Coefficient = "0.0000" }, submissionKindPriceChange, 409},
		{"系数非数字拒绝", func(f *supplypg.SubmissionResourceFact) { f.Coefficient = "abc" }, submissionKindOffline, 409},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fact := base()
			c.mutate(fact)
			status, msg := appliedResourceRejection(c.kind, fact)
			require.Equal(t, c.status, status, "状态不符，msg=%s", msg)
			if c.status == 0 {
				require.Empty(t, msg)
			} else {
				require.NotEmpty(t, msg)
			}
		})
	}
}
