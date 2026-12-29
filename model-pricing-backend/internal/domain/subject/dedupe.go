// Package subject 是「主体身份」的跨域规则：
//   - 供应商池（0.4.5 需求 2.1）：全域仅按「企业注册编号」查重，同码异名拒绝、同名不同码放行；
//   - 客户池：沿用「名称 + 企业注册编号」全域查重。
//
// 这里只放纯逻辑（归一化、冲突判定、错误形状），不碰数据库；
// 具体查询在 internal/infra/subjectpg（所有创建/改名路径共用同一个 CheckUnique）。
//
// 为什么不做硬唯一索引：库里已有历史重复主体（产品口径：历史重复原样保留、不合并），
// 直接上唯一索引会让迁移失败。查重的正确性靠「应用层校验 + 事务内主体行锁」保证，
// 见 internal/infra/subjectpg/dedupe.go 的注释。
package subject

import (
	"strings"
	"unicode"
)

// Pool 是主体池。两个池互相独立，不跨池查重。
type Pool string

const (
	PoolSupplier Pool = "SUPPLIER"
	PoolCustomer Pool = "CUSTOMER"
)

// Valid 判断池标识是否合法（防止把外部输入拼进表名/分支）。
func (p Pool) Valid() bool { return p == PoolSupplier || p == PoolCustomer }

// 冲突类型。
const (
	ByNone           = ""
	ByName           = "NAME"
	ByRegistrationNo = "REGISTRATION_NO"
	ByBoth           = "BOTH"
)

// Conflict 是一条命中的已有主体（给前端「选择已有档案」用）。
//
// 只暴露最小识别信息：id / 名称 / 注册编号 / 状态。
// 不返回归属人、金额等商务字段——冲突提示不该泄露额外数据。
type Conflict struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	RegistrationNo string `json:"registration_no"`
	Status         string `json:"status"`
}

// CandidateLimit 是候选返回上限（产品口径：最多 5 条）。
const CandidateLimit = 5

// DedupError 是查重命中错误。
//
// By 说明冲突来自名称、注册编号还是两者同时命中；Candidates 给前端展示。
type DedupError struct {
	Pool       Pool
	By         string
	Candidates []Conflict
}

func (e *DedupError) Error() string {
	if e == nil {
		return ""
	}
	pool := "供应商"
	if e.Pool == PoolCustomer {
		pool = "客户"
	}
	switch e.By {
	case ByBoth:
		return "该" + pool + "的名称与企业注册编号都已存在，请选择已有档案或核对后重试"
	case ByRegistrationNo:
		return "该企业注册编号已被其他" + pool + "占用，请核对后重试"
	default:
		return "该" + pool + "名称已存在，请选择已有档案或改名后重试"
	}
}

// foldWidth 把全角 ASCII（U+FF01–U+FF5E）折成半角，全角空格（U+3000）折成半角空格。
//
// 产品口径只要求「忽略全半角差异」，这里不做更激进的 Unicode 归一
// （NFKC 会把 ①、㈱ 之类也改掉，超出需求且难以解释）。
func foldWidth(r rune) rune {
	if r == '\u3000' {
		return ' '
	}
	if r >= '\uFF01' && r <= '\uFF5E' {
		return r - 0xFEE0
	}
	return r
}

// NormalizeName 归一化主体名称：全角转半角 + 去首尾空白 + 转小写。
//
// 名称比较用「去空白 + 忽略全半角 + 忽略大小写」，与客户建库时
// lower(btrim(legal_name)) 的既有校验口径保持一致，并补上全半角。
func NormalizeName(value string) string {
	return strings.ToLower(strings.TrimSpace(strings.Map(foldWidth, value)))
}

// NormalizeRegistrationNo 归一化企业注册编号：全角转半角 + 去首尾空白 + 转大写。
// 空值不参与查重（历史数据允许没有编号）。
func NormalizeRegistrationNo(value string) string {
	return strings.ToUpper(strings.TrimSpace(strings.Map(foldWidth, value)))
}

// FullWidthRunes / ASCIIRunes 是给 SQL translate() 用的映射串（等长，一一对应）：
// 全角 ASCII 94 个字符 → 对应半角，外加全角空格 → 半角空格。
//
// 之所以把映射串当**参数**传给 SQL（而不是写死在 SQL 里），是为了让
// 「归一化规则」只有 Go 这一份实现：SQL 只负责把候选行捞出来，最终判定在 Go 里做，
// 两边不会漂移。
var FullWidthRunes, ASCIIRunes = buildWidthMap()

func buildWidthMap() (from, to string) {
	var f, t strings.Builder
	for r := rune('\uFF01'); r <= '\uFF5E'; r++ {
		f.WriteRune(r)
		t.WriteRune(r - 0xFEE0)
	}
	f.WriteRune('\u3000')
	t.WriteRune(' ')
	return f.String(), t.String()
}

// FoldForSQL 把值折成半角并去首尾空白，供 SQL 侧 btrim/lower 之后比对。
// 仅用于构造 LIKE/等值参数，不用于落库。
func FoldForSQL(value string) string {
	return strings.TrimSpace(strings.Map(foldWidth, value))
}

// Classify 判断一组候选里命中哪些字段，返回冲突类型与命中的候选。
//
// 用归一化后的值做最终判定：SQL 只是宽筛（可能多捞），不直接决定结论。
// 0.4.5 需求 2.1：供应商池仅按企业注册编号全域查重，同名不同码放行；客户池沿用名称+编号查重。
func Classify(pool Pool, name, registrationNo string, rows []Conflict) (string, []Conflict) {
	wantName := NormalizeName(name)
	wantReg := NormalizeRegistrationNo(registrationNo)
	checkName := pool != PoolSupplier
	hitName, hitReg := false, false
	hits := make([]Conflict, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		byName := checkName && wantName != "" && NormalizeName(row.Name) == wantName
		byReg := wantReg != "" && NormalizeRegistrationNo(row.RegistrationNo) == wantReg
		if !byName && !byReg {
			continue
		}
		hitName = hitName || byName
		hitReg = hitReg || byReg
		if _, ok := seen[row.ID]; ok {
			continue
		}
		seen[row.ID] = struct{}{}
		hits = append(hits, row)
	}
	switch {
	case hitName && hitReg:
		return ByBoth, hits
	case hitReg:
		return ByRegistrationNo, hits
	case hitName:
		return ByName, hits
	default:
		return ByNone, nil
	}
}

// IsSpaceRune 仅供测试断言使用（确认 U+3000 被视为空白）。
func IsSpaceRune(r rune) bool { return unicode.IsSpace(r) }
