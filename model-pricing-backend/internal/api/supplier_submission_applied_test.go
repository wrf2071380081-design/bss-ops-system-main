package api

import (
	"testing"

	"github.com/stretchr/testify/require"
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
