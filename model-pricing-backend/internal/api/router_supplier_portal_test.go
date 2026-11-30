package api

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ---- 供应商门户路由块的钉子（任务 09 之后重写） ----
//
// 为什么钉：CLAUDE.md 坑位表写得很明确——
// "供应商门户路由挂 RequirePerm → 禁止。SUPPLIER/CUSTOMER 角色在 000007_seed 里
// 零内部权限点，挂了必然 403；只会走 AuthN，隔离靠服务层按 supplier_id 硬过滤"。
// 这个坑没有任何类型系统能拦，只能靠源码断言钉住。
//
// 历史：这条测试原本钉的是「主体档案 GET 路由必须注册在 portal == "supplier" 块内」。
// v0.2.3 原型里没有主体档案页，该接口已按任务 09 §2.3 下线、路由不再注册，
// 于是断言改成只守**仍然成立的那条纪律**：供应商门户整段不得出现 RequirePerm。
func TestSupplierPortalRoutesNotGuardedByRequirePerm(t *testing.T) {
	src, err := os.ReadFile("router.go")
	require.NoError(t, err, "读 router.go 失败（测试必须在 internal/api 目录下运行）")
	text := string(src)

	start := strings.Index(text, "// 业务接口：供应商门户")
	require.GreaterOrEqual(t, start, 0, "router.go 里找不到供应商门户路由块注释")
	rest := text[start:]
	for _, marker := range []string{"// 业务接口：客户门户", "\n\tif portal == \"internal\""} {
		if cut := strings.Index(rest, marker); cut > 0 {
			rest = rest[:cut]
		}
	}
	// 去掉注释行再断言：本块的注释里本身就写着「不挂 RequirePerm」，
	// 直接对原文做 NotContains 会被注释命中（踩过一次）。
	codeOnly := strings.Join(nonCommentLines(rest), "\n")

	require.NotContainsf(t, codeOnly, "RequirePerm",
		"供应商门户整段路由都不应挂 RequirePerm（隔离靠登录态解析 supplier_id，不靠权限点）")
}

// nonCommentLines 返回去掉整行注释（// 开头）后的行。
// 用于源码断言：注释里经常出现被禁止的关键字（如"不挂 RequirePerm"），
// 不剥离会产生假阳性。
func nonCommentLines(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out = append(out, line)
	}
	return out
}
