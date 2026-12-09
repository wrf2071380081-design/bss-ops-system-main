package auth

import "strings"

// 企业注册编号校验（2026-12-09）。
//
// 口径来自原型截图与用户确认：
//   · 国内主体：字段是「企业注册编号（统一社会信用代码）」，18 位，字符集数字 + 大写字母，
//     且不含 I / O / S / V / Z（国标 GB 32100-2015 用的 31 位字符集 0-9 与 A-Z 去掉这五个易混字母）。
//   · 海外主体：字段是「企业注册编号（当地企业注册编号）」，**不校验长度**，非空即可。
//   · 两者都是**选填**（原型没有星号），填了才校验。
//
// 只做"长度 + 字符集"：校验位算法（GB 32100 的加权模 31）会让测试时随便填的 18 位全部失败，
// 而用户明确要求"测试时要随便填 18 位"——这里刻意不实现校验位。
//
// 唯一性：**不做**（不加唯一索引）。同一串代码可以注册多个主体，这是测试期明确要求。

// unifiedCreditCodeCharset 是合法字符集（31 个）。
const unifiedCreditCodeCharset = "0123456789ABCDEFGHJKLMNPQRTUWXY"

// normalizeCreditCode 归一化：去空白、转大写、去掉常见的分隔符（空格）。
func normalizeCreditCode(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.ReplaceAll(raw, " ", "")
	raw = strings.ReplaceAll(raw, "\u3000", "")
	return strings.ToUpper(raw)
}

// validUnifiedCreditCode 校验国内统一社会信用代码：18 位 + 合法字符集。
func validUnifiedCreditCode(code string) bool {
	if len(code) != 18 {
		return false
	}
	for _, r := range code {
		if !strings.ContainsRune(unifiedCreditCodeCharset, r) {
			return false
		}
	}
	return true
}
