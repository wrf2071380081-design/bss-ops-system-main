// Package subjectpg 是「主体查重」的唯一数据库实现（v2 任务 02）。
//
// 三条创建路径都必须调用这里的 CheckUnique：
//   - 内部新增供应商      → infra/supplypg.SupplierStore.CreateSupplier
//   - 供应商改名/维护     → infra/supplypg.SupplierStore.UpdateSupplier
//   - 供应商自助注册      → repo.AuthRepo.CreateSupplierWithAccount
//   - 客户手动建档（含首次报价导出建档，服务端同一入口）
//     → infra/supplypg.CustomerRegistryStore.CreateCustomer
//
// 为什么没有硬唯一索引：
//
//	库里已有历史重复主体（产品口径：原样保留、不合并），
//	服务器实测 contract 也有同主体多条 version=1，直接建索引会让迁移失败。
//	所以正确性靠「事务内校验 + 主体行锁 + 同键 advisory 锁」保证：
//	  1) 先按宽条件捞候选（SQL 只做粗筛，最终判定在 domain/subject.Classify）；
//	  2) 对命中的候选行加 FOR UPDATE（改名/已有重复场景）；
//	  3) 对 (池, 归一化名称) 与 (池, 归一化编号) 取 xact advisory 锁，
//	     把「两个请求同时查不到、各自插入」的窗口关掉（这是行锁做不到的部分：
//	     新建时还没有行可锁）；
//	  4) 持锁后重新查一次，仍有冲突才报 400。
package subjectpg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"model_bss/internal/domain/subject"
)

// ErrUnavailable 表示查重依赖不可用（缺连接/缺表名），上层按系统错误处理。
var ErrUnavailable = errors.New("主体查重依赖不可用")

// Querier 同时被 *sql.Tx、*sql.DB 与 gorm.ConnPool 满足。
//
// 用最小接口而不是具体类型，是为了让 supplypg（database/sql）与 repo（gorm）
// 共用同一份查询，不必为两套 ORM 各写一遍。
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Tables 是查重涉及的三张表的**已限定表名**（可带 schema）。
//
// 由调用方按自己的 schema 规则拼好传进来，避免本包猜 schema。
type Tables struct {
	Supplier        string // 供应商主体表（supplier）
	CustomerProfile string // 客户档案表（customer_profile）
	LegalSubject    string // 主体表（legal_subject），客户名称/编号在这里
}

// Checker 主体查重器。
type Checker struct{ tables Tables }

// NewChecker 构造。表名任一为空时，对应池的查重直接返回 ErrUnavailable（不静默放行）。
func NewChecker(tables Tables) *Checker { return &Checker{tables: tables} }

// supplierFindSQL 按归一化企业注册编号在全部供应商中查重（0.4.5 需求 2.1：不按注册地分开，同名不同码放行）。
//
// $1 = 归一化编号（大写，空串表示不查编号）
// $2 = 全角字符映射串，$3 = 半角字符映射串（domain/subject 提供，保证规则只有一份）
const supplierFindSQL = `SELECT id::text, name, COALESCE(registration_no,''), status
  FROM %s
 WHERE $1 <> '' AND upper(btrim(translate(COALESCE(registration_no,''), $2, $3))) = $1
 ORDER BY id
 LIMIT 50`

// customerFindSQL 客户池沿用「名称 + 企业注册编号」查重。
//
// $1 = 归一化编号，$2 = 全角映射串，$3 = 半角映射串，$4 = 归一化名称（小写）
const customerFindSQL = `SELECT cp.id::text, ls.legal_name, COALESCE(ls.uscc,''), cp.status
  FROM %s cp
  JOIN %s ls ON ls.id = cp.subject_id
 WHERE ($1 <> '' AND upper(btrim(translate(COALESCE(ls.uscc,''), $2, $3))) = $1)
    OR lower(btrim(translate(ls.legal_name, $2, $3))) = $4
 ORDER BY cp.id
 LIMIT 50`

// CheckUnique 在调用方的事务里做一次完整查重。
//
// 命中返回 *subject.DedupError（含 By 与 Candidates），未命中返回 nil。
// excludeID 用于「改名/维护自己」时排除自身行。
func (c *Checker) CheckUnique(ctx context.Context, q Querier, pool subject.Pool, name, registrationNo, excludeID string) error {
	if c == nil || q == nil || !pool.Valid() {
		return ErrUnavailable
	}
	wantName := subject.NormalizeName(name)
	wantReg := subject.NormalizeRegistrationNo(registrationNo)
	if pool == subject.PoolSupplier {
		if wantReg == "" {
			return nil
		}
	} else if wantName == "" && wantReg == "" {
		return nil
	}

	// 1) 同键 advisory 锁：把「并发新建」的窗口关掉。
	//    供应商池仅按编号查重，只锁编号键；客户池按固定顺序（先名称后编号）取锁防死锁。
	if pool != subject.PoolSupplier {
		if err := lockSubjectKey(ctx, q, pool, "name", wantName); err != nil {
			return err
		}
	}
	if err := lockSubjectKey(ctx, q, pool, "reg", wantReg); err != nil {
		return err
	}

	// 2) 粗筛候选。
	rows, err := c.find(ctx, q, pool, wantName, wantReg, excludeID)
	if err != nil {
		return err
	}

	// 3) 命中就给候选行加行锁（改名/已有重复场景），锁后重新查一次再定论。
	by, hits := subject.Classify(pool, name, registrationNo, rows)
	if by == subject.ByNone {
		return nil
	}
	if err := c.lockCandidates(ctx, q, pool, hits); err != nil {
		return err
	}
	rows, err = c.find(ctx, q, pool, wantName, wantReg, excludeID)
	if err != nil {
		return err
	}
	by, hits = subject.Classify(pool, name, registrationNo, rows)
	if by == subject.ByNone {
		return nil
	}
	if len(hits) > subject.CandidateLimit {
		hits = hits[:subject.CandidateLimit]
	}
	return &subject.DedupError{Pool: pool, By: by, Candidates: hits}
}

func (c *Checker) find(ctx context.Context, q Querier, pool subject.Pool, wantName, wantReg, excludeID string) ([]subject.Conflict, error) {
	var (
		query string
		args  []any
	)
	switch pool {
	case subject.PoolSupplier:
		if c.tables.Supplier == "" {
			return nil, ErrUnavailable
		}
		query = fmt.Sprintf(supplierFindSQL, c.tables.Supplier)
		args = []any{wantReg, subject.FullWidthRunes, subject.ASCIIRunes}
	case subject.PoolCustomer:
		if c.tables.CustomerProfile == "" || c.tables.LegalSubject == "" {
			return nil, ErrUnavailable
		}
		query = fmt.Sprintf(customerFindSQL, c.tables.CustomerProfile, c.tables.LegalSubject)
		args = []any{wantReg, subject.FullWidthRunes, subject.ASCIIRunes, wantName}
	default:
		return nil, ErrUnavailable
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]subject.Conflict, 0, 8)
	for rows.Next() {
		var row subject.Conflict
		if err := rows.Scan(&row.ID, &row.Name, &row.RegistrationNo, &row.Status); err != nil {
			return nil, err
		}
		if excludeID != "" && row.ID == excludeID {
			continue
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (c *Checker) lockCandidates(ctx context.Context, q Querier, pool subject.Pool, hits []subject.Conflict) error {
	if len(hits) == 0 {
		return nil
	}
	table := c.tables.Supplier
	if pool == subject.PoolCustomer {
		table = c.tables.CustomerProfile
	}
	if table == "" {
		return ErrUnavailable
	}
	ids := make([]string, 0, len(hits))
	for _, hit := range hits {
		if hit.ID != "" {
			ids = append(ids, hit.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	// 已确认是数字 id（SQL 里 id::text 产出），直接内联为 IN 列表，避免数组类型转换的兼容问题。
	for _, id := range ids {
		if !isDigits(id) {
			return ErrUnavailable
		}
	}
	query := `SELECT id FROM ` + table + ` WHERE id IN (` + strings.Join(ids, ",") + `) FOR UPDATE`
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
	}
	return rows.Err()
}

// LockSubjectRow 锁住主体行，供「合同/授信新建」串行化使用。
//
// 新建合同/授信时主体一定已存在，锁它就能让同主体的并发新建排队，
// 再配合应用层「是否已有有效记录」判断，避免两个请求同时通过。
func (c *Checker) LockSubjectRow(ctx context.Context, q Querier, pool subject.Pool, subjectID string) error {
	if c == nil || q == nil || !isDigits(subjectID) {
		return ErrUnavailable
	}
	table := c.tables.Supplier
	if pool == subject.PoolCustomer {
		table = c.tables.CustomerProfile
	}
	if table == "" {
		return ErrUnavailable
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM `+table+` WHERE id = `+subjectID+` FOR UPDATE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		found = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return ErrUnavailable
	}
	return nil
}

func lockSubjectKey(ctx context.Context, q Querier, pool subject.Pool, kind, value string) error {
	if value == "" {
		return nil
	}
	// hashtextextended 返回 bigint，直接作为 advisory lock 的键；
	// 用两个 int4 版本的 pg_advisory_xact_lock(bigint) 重载即可。
	rows, err := q.QueryContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, string(pool)+"|"+kind+"|"+value)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
