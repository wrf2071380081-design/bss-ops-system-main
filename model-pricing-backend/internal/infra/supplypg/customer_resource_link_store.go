package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"model_bss/internal/domain/customer"
)

// 客户「接入模型」绑定的仓储（迁移 000049）。
//
// 这一层只做三件事：
//  1. 把 SQL 写对（含两个部分唯一索引的触发与识别）；
//  2. 把 PG 错误翻译成领域错误（23505 按**约束名**区分「同资源重复」与「同模型已有生效来源」，
//     否则前端只能看到一句「数据已存在」，无法指导用户该归档哪条）；
//  3. 「重新配置来源」用同一个事务完成「归档旧的 + 插入新的」，
//     否则中途失败会留下「旧已归档、新的没建」的空窗。
//
// 所有查询都带 schema 前缀，与仓库既有 supplypg 写法保持一致。

// CustomerResourceLinkStore 绑定仓储。
type CustomerResourceLinkStore struct {
	db     *sql.DB
	schema string
}

// 编译期断言：仓储必须实现领域端口。
var _ customer.ResourceLinkStore = (*CustomerResourceLinkStore)(nil)

// NewCustomerResourceLinkStore 构造。schema 只允许合法的标识符（与 modelSchemaName 同口径）。
func NewCustomerResourceLinkStore(db *sql.DB, schema string) (*CustomerResourceLinkStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("customer resource link store")
	}
	return &CustomerResourceLinkStore{db: db, schema: schema}, nil
}

func (s *CustomerResourceLinkStore) table(name string) string { return s.schema + "." + name }

// linkColumns 是 RETURNING / SELECT 的统一列顺序，供 scanLink 消费。
const linkColumns = `id, customer_profile_id, standard_model_id, resource_id, quote_id, state,
       COALESCE(state_before_offline, ''), COALESCE(activation_note, ''), activated_at, archived,
       created_by, created_at, updated_at, revision, COALESCE(request_id, '')`

func scanLink(row interface{ Scan(dest ...any) error }) (*customer.ResourceLink, error) {
	var (
		link      customer.ResourceLink
		quoteID   sql.NullInt64
		activated sql.NullTime
	)
	if err := row.Scan(
		&link.ID, &link.CustomerProfileID, &link.StandardModelID, &link.ResourceID, &quoteID, &link.State,
		&link.StateBeforeOffline, &link.ActivationNote, &activated, &link.Archived,
		&link.CreatedBy, &link.CreatedAt, &link.UpdatedAt, &link.Revision, &link.RequestID,
	); err != nil {
		return nil, err
	}
	if quoteID.Valid {
		value := quoteID.Int64
		link.QuoteID = &value
	}
	if activated.Valid {
		value := activated.Time
		link.ActivatedAt = &value
	}
	return &link, nil
}

// mapLinkStorageError 把 PG 错误翻译成领域错误。
func mapLinkStorageError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return customer.ErrLinkNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			// 两个部分唯一索引的语义完全不同，必须按约束名区分：
			// 同资源重复 → 提示「已绑定此资源」；同模型第二条生效 → 提示「先归档旧绑定」。
			switch pgErr.ConstraintName {
			case "uk_crl_customer_model":
				return customer.ErrLinkModelAlreadyActive
			case "uk_crl_customer_resource":
				return customer.ErrLinkDuplicateResource
			default:
				return customer.ErrLinkDuplicateResource
			}
		case "40001":
			return customer.ErrLinkRevisionConflict
		case "23503":
			// 外键失败：按**约束名**区分到底是谁不存在。
			// 统一报「客户不存在」会把人往错的方向带（资源或模型被并发删掉时尤其误导）。
			switch pgErr.ConstraintName {
			case "customer_resource_link_customer_profile_id_fkey":
				return customer.ErrLinkCustomerNotFound
			case "customer_resource_link_standard_model_id_fkey":
				return customer.ErrLinkStandardModelNotFound
			case "customer_resource_link_resource_id_fkey":
				return customer.ErrLinkResourceNotFound
			default:
				// 约束名识别不出来（比如以后加了新外键）：回落到通用文案，不再猜具体对象。
				return customer.ErrLinkReferenceMissing
			}
		case "23514":
			// CHECK 约束（状态枚举 / revision / 报价 ID）失败：说明上层绕过状态机直写了非法值。
			return customer.ErrLinkTransitionInvalid
		case "42703", "42P01", "42804", "42846", "42883":
			return customer.ErrLinkStoreUnavailable
		}
	}
	return err
}

// linkQueryer 让插入语句既能在 *sql.DB 上跑，也能在 *sql.Tx 上跑。
// 客户开通流程（内部 infra/supplypg/customer_onboarding_store.go）要在**同一个事务**里
// 一次性写多条绑定，所以插入逻辑必须能接受 tx，而不是只能走 *sql.DB。
type linkQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// CreateLink 插入一条绑定。
//
// **本条不写 operation_log**（不是漏了）：建绑定永远发生在某个流程动作里
// （B2 的 CONFIG 完成写一批、或客户发起开通），由那个流程动作的审计覆盖
// （如 `COMPLETE_CONFIG` 里已含模型与来源明细）。逐条再写会把真正的动作淹掉，
// 追溯"这条绑定哪来的"用 `created_by + request_id + quote_id` 足够。
func (s *CustomerResourceLinkStore) CreateLink(ctx context.Context, in customer.CreateLinkRecord) (*customer.ResourceLink, error) {
	return s.createLinkWith(ctx, s.db, in)
}

// createLinkWith 是插入绑定的唯一实现（*sql.DB / *sql.Tx 共用）。
func (s *CustomerResourceLinkStore) createLinkWith(ctx context.Context, q linkQueryer, in customer.CreateLinkRecord) (*customer.ResourceLink, error) {
	query := fmt.Sprintf(`
INSERT INTO %s (customer_profile_id, standard_model_id, resource_id, quote_id, state,
                activation_note, activated_at, created_by, request_id, manual_entry)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, NULLIF($9, ''), $10)
RETURNING %s`, s.table("customer_resource_link"), linkColumns)
	row := q.QueryRowContext(ctx, query,
		in.CustomerProfileID, in.StandardModelID, in.ResourceID, nullableLinkInt64(in.QuoteID),
		in.State, in.ActivationNote, nullableLinkTime(in.ActivatedAt), in.CreatedBy, in.RequestID,
		in.ManualEntry,
	)
	link, err := scanLink(row)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	return link, nil
}

// GetLink 按主键取一条（含已归档行）。
func (s *CustomerResourceLinkStore) GetLink(ctx context.Context, id int64) (*customer.ResourceLink, error) {
	query := fmt.Sprintf(`SELECT %s FROM %s WHERE id = $1`, linkColumns, s.table("customer_resource_link"))
	link, err := scanLink(s.db.QueryRowContext(ctx, query, id))
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	return link, nil
}

// ApplyTransition 带 revision 乐观锁的状态迁移。
//
// $3 在两个位置被使用（赋值 + CASE 判断），必须显式定型：
// 否则 PostgreSQL 会报 42P08「inconsistent types deduced for parameter $3」
// （一处按 state 列推成 varchar，一处按 CASE 里的字面量推成 text）。
//
// WHERE archived = FALSE 让「已归档的绑定不能再被系统事件改动」由 SQL 兜住；
// 更新 0 行时再查一次以便区分「不存在 / 已归档 / 版本冲突」。
// ApplyTransition 带 revision 乐观锁的状态迁移，**并在同一事务里写审计**。
//
// 为什么审计放在仓储而不是领域服务：状态迁移与审计必须同生共死——
// 服务层没有事务，先 UPDATE 再 INSERT 审计中间失败，会留下"状态变了但没有留痕"，
// 而下架/确认停用这类动作正是要追责的场景。放这里还有一个好处：
// Act（人工动作）与 MarkSupplyOffline/MarkSupplyRestored（事件驱动）**三条路径自动全覆盖**，
// 不会出现"HTTP 有审计、事件触发没有"的两套逻辑。
func (s *CustomerResourceLinkStore) ApplyTransition(ctx context.Context, in customer.TransitionRecord) (*customer.ResourceLink, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = tx.Rollback() }()

	query := fmt.Sprintf(`
UPDATE %s
   SET state = $3::varchar(24),
       state_before_offline = NULLIF($4::varchar(24), ''),
       archived = $5,
       activation_note = COALESCE(NULLIF($6, ''), activation_note),
       activated_at = CASE WHEN $3::varchar(24) = 'ACTIVE' THEN now() ELSE activated_at END,
       revision = revision + 1,
       updated_at = now(),
       request_id = COALESCE(NULLIF($7, ''), request_id)
 WHERE id = $1 AND revision = $2 AND archived = FALSE
RETURNING %s`, s.table("customer_resource_link"), linkColumns)
	link, err := scanLink(tx.QueryRowContext(ctx, query,
		in.ID, in.ExpectedRevision, in.To, in.StateBeforeOffline, in.Archived, in.Note, in.RequestID,
	))
	if err != nil {
		if errors.Is(mapLinkStorageError(err), customer.ErrLinkNotFound) {
			return nil, s.diagnoseTransition(ctx, in.ID, in.ExpectedRevision)
		}
		return nil, mapLinkStorageError(err)
	}
	if err := s.appendTransitionAudit(ctx, tx, link, in); err != nil {
		return nil, mapLinkStorageError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapLinkStorageError(err)
	}
	return link, nil
}

// appendTransitionAudit 写一条绑定迁移审计（与状态变更同事务）。
//
// operator_id 允许 NULL：事件驱动的迁移没有内部员工操作者（in.ActorID == nil），
// 而 operation_log.operator_id 有指向 internal_staff 的外键，写 0 会直接违反约束。
// 事件来源靠 request_id 前缀 "event:<id>" 反查，人工动作则是对应请求的 request_id。
func (s *CustomerResourceLinkStore) appendTransitionAudit(ctx context.Context, tx *sql.Tx, link *customer.ResourceLink, in customer.TransitionRecord) error {
	before, err := json.Marshal(map[string]any{"state": in.FromState})
	if err != nil {
		return err
	}
	after, err := json.Marshal(map[string]any{
		"state":                link.State,
		"archived":             link.Archived,
		"state_before_offline": link.StateBeforeOffline,
		"revision":             link.Revision,
	})
	if err != nil {
		return err
	}
	query := fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot,
                "before", "after", reason, request_id, created_at)
VALUES ('customer_resource_link', $1, $2, $3,
        (SELECT name FROM %s WHERE id = $3), $4::jsonb, $5::jsonb, NULLIF($6, ''), NULLIF($7, ''), now())`,
		s.table("operation_log"), s.table("internal_staff"))
	_, err = tx.ExecContext(ctx, query, link.ID, in.Action, in.ActorID, string(before), string(after), in.Note, in.RequestID)
	return err
}

// ListLinksByResource 列出某条资源上未归档的客户绑定（供应域下架/上架事件联动用）。
// 只取未归档的：已归档意味着客户已经不用这个来源了，下架事件与它无关。
func (s *CustomerResourceLinkStore) ListLinksByResource(ctx context.Context, resourceID int64) ([]customer.ResourceLink, error) {
	query := fmt.Sprintf(`SELECT %s FROM %s WHERE resource_id = $1 AND archived = FALSE ORDER BY id`,
		linkColumns, s.table("customer_resource_link"))
	rows, err := s.db.QueryContext(ctx, query, resourceID)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]customer.ResourceLink, 0, 4)
	for rows.Next() {
		link, err := scanLink(rows)
		if err != nil {
			return nil, mapLinkStorageError(err)
		}
		out = append(out, *link)
	}
	return out, rows.Err()
}

// diagnoseTransition 在 UPDATE 影响 0 行后判断真实原因。
func (s *CustomerResourceLinkStore) diagnoseTransition(ctx context.Context, id int64, expectedRevision int) error {
	var (
		archived bool
		revision int
	)
	query := fmt.Sprintf(`SELECT archived, revision FROM %s WHERE id = $1`, s.table("customer_resource_link"))
	if err := s.db.QueryRowContext(ctx, query, id).Scan(&archived, &revision); err != nil {
		return mapLinkStorageError(err)
	}
	if archived {
		return customer.ErrLinkArchived
	}
	if revision != expectedRevision {
		return customer.ErrLinkRevisionConflict
	}
	return customer.ErrLinkRevisionConflict
}

// RebindLink 同一事务内「归档旧绑定 + 插入新绑定」。
func (s *CustomerResourceLinkStore) RebindLink(ctx context.Context, in customer.RebindRecord) (*customer.ResourceLink, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = tx.Rollback() }()

	archiveQuery := fmt.Sprintf(`
UPDATE %s
   SET archived = TRUE,
       activation_note = COALESCE(NULLIF($3, ''), activation_note),
       revision = revision + 1,
       updated_at = now(),
       request_id = COALESCE(NULLIF($4, ''), request_id)
 WHERE id = $1 AND revision = $2 AND archived = FALSE
RETURNING id, resource_id, state`, s.table("customer_resource_link"))
	var archivedID, oldResourceID int64
	var oldState string
	if err := tx.QueryRowContext(ctx, archiveQuery, in.ArchiveID, in.ExpectedRevision, in.Note, in.RequestID).
		Scan(&archivedID, &oldResourceID, &oldState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, s.diagnoseTransition(ctx, in.ArchiveID, in.ExpectedRevision)
		}
		return nil, mapLinkStorageError(err)
	}

	insertQuery := fmt.Sprintf(`
INSERT INTO %s (customer_profile_id, standard_model_id, resource_id, quote_id, state,
                activation_note, activated_at, created_by, request_id, manual_entry)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, NULLIF($9, ''), $10)
RETURNING %s`, s.table("customer_resource_link"), linkColumns)
	link, err := scanLink(tx.QueryRowContext(ctx, insertQuery,
		in.Next.CustomerProfileID, in.Next.StandardModelID, in.Next.ResourceID, nullableLinkInt64(in.Next.QuoteID),
		in.Next.State, in.Next.ActivationNote, nullableLinkTime(in.Next.ActivatedAt), in.Next.CreatedBy, in.Next.RequestID,
		in.Next.ManualEntry,
	))
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	// 「重新配置来源」换的是"这个客户的这个模型由哪个货源供给"——比禁用/恢复更实质
	// （后者只是开关，前者换了供应商），所以必须留审计，且与两条写入同事务。
	// entity_id 记**新** link：审计要能顺着新绑定反查到这次换源的来源。
	if err := s.appendRebindAudit(ctx, tx, archivedID, oldResourceID, oldState, link, in); err != nil {
		return nil, mapLinkStorageError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapLinkStorageError(err)
	}
	return link, nil
}

// appendRebindAudit 写一条「重新配置来源」审计（与归档旧的 + 插入新的同事务）。
//
// before/after 同时带两个 link id，才能看出"从哪条换到哪条"；
// 只记新 id 的话，事后无法证明旧绑定是被这次操作归档的。
func (s *CustomerResourceLinkStore) appendRebindAudit(
	ctx context.Context, tx *sql.Tx,
	oldLinkID, oldResourceID int64, oldState string,
	link *customer.ResourceLink, in customer.RebindRecord,
) error {
	before, err := json.Marshal(map[string]any{
		"old_link_id":     oldLinkID,
		"old_resource_id": oldResourceID,
		"old_state":       oldState,
	})
	if err != nil {
		return err
	}
	after, err := json.Marshal(map[string]any{
		"new_link_id":       link.ID,
		"new_resource_id":   link.ResourceID,
		"standard_model_id": link.StandardModelID,
		"archived_old":      true,
	})
	if err != nil {
		return err
	}
	actor := in.Next.CreatedBy
	query := fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot,
                "before", "after", reason, request_id, created_at)
VALUES ('customer_resource_link', $1, 'REBIND', $2,
        (SELECT name FROM %s WHERE id = $2), $3::jsonb, $4::jsonb, NULLIF($5, ''), NULLIF($6, ''), now())`,
		s.table("operation_log"), s.table("internal_staff"))
	_, err = tx.ExecContext(ctx, query, link.ID, actor, string(before), string(after), in.Note, in.RequestID)
	return err
}

// LoadResourceFacts 取资源事实（模型、部署节点、准入状态）。
func (s *CustomerResourceLinkStore) LoadResourceFacts(ctx context.Context, resourceID int64) (*customer.ResourceFacts, error) {
	query := fmt.Sprintf(`SELECT id, standard_model_id, region, state FROM %s WHERE id = $1`, s.table("resource"))
	var facts customer.ResourceFacts
	if err := s.db.QueryRowContext(ctx, query, resourceID).Scan(&facts.ID, &facts.StandardModelID, &facts.Region, &facts.State); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrLinkResourceNotFound
		}
		return nil, mapLinkStorageError(err)
	}
	return &facts, nil
}

// ListCustomerModelServices 按客户聚合「接入模型」投影。
//
// region 的取法：(array_agg(... ORDER BY (state='ACTIVE') DESC, id))[1]
// —— ACTIVE 的绑定优先，没有 ACTIVE 时取最早那条绑定。
// 因为 uk_crl_customer_model 保证同一客户同一模型最多一条 ACTIVE，
// 所以有 ACTIVE 时 region 是唯一的、不会含糊。
func (s *CustomerResourceLinkStore) ListCustomerModelServices(ctx context.Context, customerProfileID int64) ([]customer.CustomerModelServiceRow, error) {
	// 投影由两部分合成：
	//   1. bound —— 已经落库的未归档绑定（现状，服务中/已禁用/来源待处理都从这里来）；
	//   2. pending —— **还没配来源**的模型，两个来源取并集：
	//      a) 进行中的开通申请里已纳入、但还没绑定的模型；
	//      b) **报价审批已批准、但还没有任何未归档绑定的模型**。
	//
	// 为什么 b 必须有：审批通过只是「这批模型可以对外卖」，配源是后面技术的事。
	// 只按开通申请投影时，审批完到发起开通之间这段时间，接入模型是空表——
	// 工作台派出去的「客户模型开通」待办点进来没东西可配，等于死链。
	// 补上 b 之后，批准即出现在待配置列表（与原型一致：有效可用资源 0 / 已绑定 0）。
	//
	// 口径仍然收得很紧：同客户、未归档绑定不存在的模型才补一行，不碰历史归档
	// （那会把客户所有用过的模型翻出来）；被驳回的模型不会出现（只取 result='APPROVED'）。
	query := fmt.Sprintf(`
WITH bound AS (
    SELECT l.standard_model_id,
           count(*)                                                     AS bound_count,
           count(*) FILTER (WHERE l.state = 'ACTIVE')                    AS active_count,
           count(*) FILTER (WHERE l.state = 'DISABLED')                  AS disabled_count,
           count(*) FILTER (WHERE l.state = 'SUPPLY_OFFLINE_PENDING')    AS offline_pending_count,
           (array_agg(l.state  ORDER BY (l.state = 'ACTIVE') DESC, l.id ASC))[1] AS primary_state,
           (array_agg(r.region ORDER BY (l.state = 'ACTIVE') DESC, l.id ASC))[1] AS region,
           (array_agg(r.coefficient::text ORDER BY (l.state = 'ACTIVE') DESC, l.id ASC))[1] AS coefficient
      FROM %s l
      JOIN %s r ON r.id = l.resource_id
     WHERE l.customer_profile_id = $1 AND l.archived = FALSE
     GROUP BY l.standard_model_id
),
pending_raw AS (
    -- a) 进行中的开通申请：已选模型、资源还没落绑定
    SELECT m.standard_model_id,
           COALESCE(r2.region, '')            AS region,
           COALESCE(r2.coefficient::text, '') AS coefficient,
           NULL::text                         AS quote_price_min,
           NULL::text                         AS quote_price_max,
           m.id                               AS onboarding_model_id,
           m.flow_id                          AS flow_id,
           m.resource_id                      AS detail_resource_id
      FROM %s m
      JOIN %s f ON f.id = m.flow_id
      LEFT JOIN %s r2 ON r2.id = m.resource_id
     WHERE f.kind = 'CUSTOMER' AND f.owner_id = $1 AND f.status = 'PROCESSING'
       -- 需求 08（审核指出）：必须过滤明细状态。
       -- 不加这一条，已 CANCELED 的明细只要没建 link 就仍会出现在"待配置"里，
       -- 用户明明取消过、列表还显示待开通。
       AND m.status = 'PENDING'
       -- 判据落到「资源」而不是「模型」：多通道下同模型可有第二条来源，
       -- 按模型判会把它当成"已经配过"，第二个通道就永远不出现在待配置列表里。
       AND NOT EXISTS (SELECT 1 FROM %s l2
                        WHERE l2.customer_profile_id = $1
                          AND l2.resource_id = m.resource_id
                          AND l2.archived = FALSE)
    UNION ALL
    -- b1) 已定稿报价（导出过）的明细行：这是 2026-12-07 之后的主路径。
    --     原型「导出即定稿」：不再有报价审批，所以候选来自"外发过的那一版"。
    SELECT lq.standard_model_id,
           COALESCE((SELECT cp.region FROM %s cp WHERE cp.id = $1), '') AS region,
           ''::text                          AS coefficient,
           min(qi.unit_price)::text          AS quote_price_min,
           max(qi.unit_price)::text          AS quote_price_max,
           NULL::bigint                      AS onboarding_model_id,
           NULL::bigint                      AS flow_id,
           NULL::bigint                      AS detail_resource_id
      FROM (SELECT DISTINCT ON (res.standard_model_id)
                   res.standard_model_id,
                   q.id AS quote_id
              FROM %s q
              JOIN %s qi0 ON qi0.customer_quote_id = q.id
              JOIN %s res ON res.id = qi0.resource_id
             WHERE q.customer_id = $1
               AND q.exported_at IS NOT NULL
               AND qi0.resource_id IS NOT NULL
               AND res.standard_model_id > 0
             -- 同一模型多次报价，取**最近导出**的那一单。
             -- 需求 07 起报价单不再有版本概念（version_no 恒为 1），按它排序等于没排；
             -- 语义本来也是「最近导出的报价」，exported_at 直接表达这个意思。
             ORDER BY res.standard_model_id, q.exported_at DESC, q.id DESC) lq
      JOIN %s qi ON qi.customer_quote_id = lq.quote_id AND qi.resource_id IS NOT NULL
      JOIN %s res2 ON res2.id = qi.resource_id
     WHERE res2.standard_model_id = lq.standard_model_id
       AND NOT EXISTS (SELECT 1 FROM %s l3
                        WHERE l3.customer_profile_id = $1
                          AND l3.standard_model_id = lq.standard_model_id
                          AND l3.archived = FALSE)
     GROUP BY lq.standard_model_id
),
pending AS (
    SELECT standard_model_id,
           max(region)              AS region,
           max(coefficient)         AS coefficient,
           min(quote_price_min)     AS quote_price_min,
           max(quote_price_max)     AS quote_price_max,
           -- 同一模型可能有多条待开通明细（不同来源）；这里取最早那条作为
           -- 「确认/取消」的定位点（前端一次只处理一行，勾选行也带自己的 id）。
           min(onboarding_model_id) AS onboarding_model_id,
           min(flow_id)             AS flow_id,
           min(detail_resource_id)  AS detail_resource_id
      FROM pending_raw
     GROUP BY standard_model_id
),
merged AS (
    SELECT standard_model_id, region, coefficient, primary_state,
           bound_count, active_count, disabled_count, offline_pending_count, FALSE AS pending_config,
           NULL::text AS quote_price_min, NULL::text AS quote_price_max,
           NULL::bigint AS onboarding_model_id, NULL::bigint AS flow_id, NULL::bigint AS detail_resource_id
      FROM bound
    UNION ALL
    SELECT standard_model_id, region, coefficient, NULL::text,
           0, 0, 0, 0, TRUE,
           quote_price_min, quote_price_max,
           onboarding_model_id, flow_id, detail_resource_id
      FROM pending
)
SELECT b.standard_model_id,
       COALESCE(sm.name, '')        AS model_name,
       COALESCE(sm.official_id, '') AS official_id,
       COALESCE(sm.company, '')     AS company,
       COALESCE(sm.model_type, '')  AS model_type,
       COALESCE(b.region, '')       AS region,
       COALESCE(b.coefficient, '')  AS coefficient,
       b.primary_state,
       b.bound_count, b.active_count, b.disabled_count, b.offline_pending_count,
       b.pending_config,
       (SELECT count(*)
          FROM %s r3
         WHERE r3.standard_model_id = b.standard_model_id
           AND r3.region = b.region
           AND r3.state = 'ADMITTED') AS available_count,
       COALESCE(b.quote_price_min, '') AS quote_price_min,
       COALESCE(b.quote_price_max, '') AS quote_price_max,
       -- 开通状态：取该客户最近一条开通流程里这个模型的状态（PENDING/OPENED/CANCELED）。
       -- 原型「模型状态」要表达的是"这个模型开通到哪一步"，不是服务开关（service_state），
       -- 两者混用会让「已取消」的模型仍显示「服务中」。
       COALESCE((
         SELECT m2.status
           FROM %s m2
           JOIN %s f2 ON f2.id = m2.flow_id
          WHERE f2.kind = 'CUSTOMER' AND f2.owner_id = $1
            AND m2.standard_model_id = b.standard_model_id
          ORDER BY m2.id DESC
          LIMIT 1), '') AS onboarding_status,
       -- 客户报价系数（原型「客户报价系数」列）：对外倍率 saleCoefficient，
       -- 实际对外价＝官方价×系数（12-page §188）。取该客户最近一条把该模型报出去的价目行。
       COALESCE((
         SELECT qi.quotation_coefficient::text
           FROM %s qi
           JOIN %s q2 ON q2.id = qi.customer_quote_id
           JOIN %s r4 ON r4.id = qi.resource_id
          WHERE q2.customer_id = $1
            AND r4.standard_model_id = b.standard_model_id
            AND qi.quotation_coefficient IS NOT NULL
          ORDER BY qi.id DESC
          LIMIT 1), '') AS quote_coefficient,
       b.onboarding_model_id,
       b.flow_id,
       b.detail_resource_id,
       -- 生产配置是否已登记：待开通行看它自己那条明细的资源；
       -- 已绑定行看主绑定的资源（用来解释「为什么这行不能再次确认」）。
       --
       -- 口径（需求 08 修订）：**按模型行配置**判断，不看申报快照。
       --   submission_row 的 test_base_url 只是那一次申报的快照，
       --   供应商后来换组/换 key、或运营在配置组里停用某一行，快照不会跟着变；
       --   submission_row_with_config 才是"这个模型行当前用的地址+key+是否启用"。
       -- 三个条件缺一不可：有地址、有 key、该行启用（enabled=false 等于没配置）。
       COALESCE((
         SELECT (r5.state = 'ADMITTED'
                 AND EXISTS (SELECT 1 FROM %s sr5
                              WHERE sr5.resource_id = r5.id
                                AND COALESCE(sr5.test_base_url, '') <> ''
                                AND COALESCE(sr5.test_api_key_enc, '') <> ''
                                AND sr5.enabled))
           FROM %s r5
          WHERE r5.id = COALESCE(b.detail_resource_id,
                                 (SELECT min(l5.resource_id) FROM %s l5
                                   WHERE l5.customer_profile_id = $1
                                     AND l5.standard_model_id = b.standard_model_id
                                     AND l5.archived = FALSE))
          LIMIT 1), FALSE) AS config_ready,
       -- 手工补录标记：任一未归档绑定是人工补的，这行就标出来（运营要知道它没走流程）。
       EXISTS (SELECT 1 FROM %s l6
                WHERE l6.customer_profile_id = $1
                  AND l6.standard_model_id = b.standard_model_id
                  AND l6.archived = FALSE
                  AND l6.manual_entry) AS manual_entry,
       -- CONFIG 节点办理人：can_* 只对它为真（服务端判定，前端只读）。
       COALESCE((
         SELECT n6.assignee_id
           FROM %s n6
          WHERE n6.flow_id = b.flow_id AND n6.node_key = 'CONFIG' AND n6.enabled
          LIMIT 1), 0) AS config_assignee_id
  FROM merged b
  -- 用 INNER JOIN：标准模型已删除的行（历史审批残留的"幽灵模型"）不再出现在接入模型页。
  -- 这些行只有 standard_model_id、没有名称/官方 ID，展示出来就是一片空白，
  -- 而它们也不承担任何业务职责（不能开通、不能报价），
  -- 历史证据留在 customer_quote_approval(_row) 里，不需要在这个投影里露脸。
  JOIN %s sm ON sm.id = b.standard_model_id
 ORDER BY COALESCE(sm.name, '') ASC, b.standard_model_id ASC`,
		s.table("customer_resource_link"), s.table("resource"),
		s.table("customer_onboarding_model"), s.table("onboarding_flow"), s.table("resource"), s.table("customer_resource_link"),
		// pending 的唯一来源（2026-12-07 删掉 b2 之后的顺序，务必与上面 %s 出现顺序一致）：
		// customer_profile / customer_quote / customer_quote_item(取最新版) / resource(定位标准模型) /
		// customer_quote_item / resource(过滤同模型明细) / customer_resource_link
		s.table("customer_profile"), s.table("customer_quote"), s.table("customer_quote_item"), s.table("resource"),
		s.table("customer_quote_item"), s.table("resource"), s.table("customer_resource_link"),
		// 顺序必须与 SQL 里 %s 的出现顺序一致：
		// available_count 的 resource → onboarding_status 的 m2/f2 →
		// quote_coefficient 的 qi/q2/r4 → 最后才是 LEFT JOIN 的 standard_model。
		s.table("resource"),
		s.table("customer_onboarding_model"), s.table("onboarding_flow"),
		s.table("customer_quote_item"), s.table("customer_quote"), s.table("resource"),
		// 需求 08 新增的 %s：config_ready 的 submission_row_with_config / resource / link，
		// 然后 manual_entry 的 link、config_assignee 的 onboarding_node。
		//
		// ⚠️ 这里**故意没有 submission**：config_ready 改为按模型行配置判断后，
		// 不再需要 join submission 去过滤 kind='MODEL_NEW'——判定只看该行自己的
		// base_url / key / enabled。删 %s 时必须同步删这个参数，否则 Sprintf 会错位。
		s.table("submission_row_with_config"), s.table("resource"), s.table("customer_resource_link"),
		s.table("customer_resource_link"),
		s.table("onboarding_node"),
		s.table("standard_model"))

	rows, err := s.db.QueryContext(ctx, query, customerProfileID)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]customer.CustomerModelServiceRow, 0, 8)
	for rows.Next() {
		var (
			row               customer.CustomerModelServiceRow
			primaryState      sql.NullString
			onboardingModelID sql.NullInt64
			flowID            sql.NullInt64
			detailResourceID  sql.NullInt64
		)
		if err := rows.Scan(
			&row.StandardModelID, &row.ModelName, &row.OfficialID, &row.Company, &row.ModelType, &row.Region, &row.Coefficient, &primaryState,
			&row.BoundCount, &row.ActiveCount, &row.DisabledCount, &row.OfflinePendingCount,
			&row.PendingConfig,
			&row.AvailableCount,
			&row.QuotePriceMin, &row.QuotePriceMax,
			&row.OnboardingStatus, &row.QuoteCoefficient,
			&onboardingModelID, &flowID, &detailResourceID,
			&row.ConfigReady, &row.ManualEntry, &row.ConfigAssigneeID,
		); err != nil {
			return nil, mapLinkStorageError(err)
		}
		row.PrimaryState = primaryState.String
		row.OnboardingModelID = onboardingModelID.Int64
		row.FlowID = flowID.Int64
		row.DetailResourceID = detailResourceID.Int64
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, mapLinkStorageError(err)
	}
	return out, nil
}

// ListCustomerLinkDetails 列出某客户**未归档**的绑定明细（「接入模型」展开区）。
//
// 约束只有一条：**只看绑定表本身**。不 join 开通流程 / 不改用 onboarding 投影，
// 因为库里的绑定可能来自历史登记或供应域联动，不一定有对应的开通流程；
// 用流程去反查会让"没有流程的绑定"在界面上永远展不开。
//
// 资源/供应商用 LEFT JOIN：绑定的资源理论上不会丢（有外键），但供应商被删的情况下
// 这里退化成空名字，好过整页报错。
func (s *CustomerResourceLinkStore) ListCustomerLinkDetails(ctx context.Context, customerProfileID int64) ([]customer.CustomerLinkDetail, error) {
	if s == nil || s.db == nil || customerProfileID <= 0 {
		return nil, customer.ErrLinkCustomerIDOutOfRange
	}
	query := fmt.Sprintf(`
SELECT l.id,
       l.standard_model_id,
       l.resource_id,
       COALESCE(r.supplier_id, 0)  AS supplier_id,
       COALESCE(sp.name, '')       AS supplier_name,
       COALESCE(r.region, '')      AS region,
       COALESCE(r.state, '')       AS resource_state,
       l.state,
       l.revision,
       l.activated_at,
       l.created_at,
       l.updated_at,
       COALESCE(tr_conn.connection_ms, ''), COALESCE(tr_perf.rps, ''), COALESCE(tr_perf.tps, ''),
       COALESCE(tr_cache.hit_tokens, ''), COALESCE(tr_cache.input_tokens, '')
  FROM %s l
  LEFT JOIN %s r  ON r.id  = l.resource_id
  LEFT JOIN %s sp ON sp.id = r.supplier_id
  -- 实测指标分属不同报告：连通性测验只写 connection_ms，压测只写 rps/tps，
  -- 缓存命中又只在部分报告里。取「最新一条」会被后一次测验冲成空，
  -- 展开区就成了「未记录」——所以按指标各取最近非空值。
  LEFT JOIN LATERAL (
        SELECT p.connection_ms::text AS connection_ms
          FROM %s p
          LEFT JOIN %s j ON j.id=p.test_job_id
         WHERE p.resource_id = l.resource_id AND p.connection_ms IS NOT NULL
           AND j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'
         ORDER BY p.tested_at DESC NULLS LAST, p.id DESC
         LIMIT 1
       ) tr_conn ON TRUE
  LEFT JOIN LATERAL (
        SELECT p.rps::text AS rps, p.tps::text AS tps
          FROM %s p
          LEFT JOIN %s j ON j.id=p.test_job_id
         WHERE p.resource_id = l.resource_id AND (p.rps IS NOT NULL OR p.tps IS NOT NULL)
           AND j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'
         ORDER BY p.tested_at DESC NULLS LAST, p.id DESC
         LIMIT 1
       ) tr_perf ON TRUE
  LEFT JOIN LATERAL (
        SELECT p.cache_hit_tokens::text AS hit_tokens, p.cache_input_tokens::text AS input_tokens
          FROM %s p
          LEFT JOIN %s j ON j.id=p.test_job_id
         WHERE p.resource_id = l.resource_id AND p.cache_input_tokens IS NOT NULL
           AND j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'
         ORDER BY p.tested_at DESC NULLS LAST, p.id DESC
         LIMIT 1
       ) tr_cache ON TRUE
 WHERE l.customer_profile_id = $1
   AND l.archived = FALSE
 ORDER BY l.standard_model_id ASC, l.id ASC`,
		s.table("customer_resource_link"), s.table("resource"), s.table("supplier"),
		s.table("test_report"), s.table("test_job"), s.table("test_report"), s.table("test_job"),
		s.table("test_report"), s.table("test_job"))

	rows, err := s.db.QueryContext(ctx, query, customerProfileID)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]customer.CustomerLinkDetail, 0, 8)
	for rows.Next() {
		var (
			item      customer.CustomerLinkDetail
			activated sql.NullTime
		)
		var hitTokens, inputTokens string
		if err := rows.Scan(
			&item.LinkID, &item.StandardModelID, &item.ResourceID,
			&item.SupplierID, &item.SupplierName, &item.Region, &item.ResourceState,
			&item.State, &item.Revision, &activated, &item.CreatedAt, &item.UpdatedAt,
			&item.TestConnectionMS, &item.TestRPS, &item.TestTPS, &hitTokens, &inputTokens,
		); err != nil {
			return nil, mapLinkStorageError(err)
		}
		item.TestCacheHitRate = cacheHitRate(hitTokens, inputTokens)
		if activated.Valid {
			at := activated.Time
			item.ActivatedAt = &at
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapLinkStorageError(err)
	}
	return out, nil
}

// nullableLinkInt64 / nullableLinkTime 把 Go 指针转成 SQL NULL 友好的参数。
// （database/sql 不接受 *int64 直接作为参数，必须解引用或给 nil。）
func nullableLinkInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableLinkTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return *value
}

// cacheHitRate 把命中/输入 token 折算成百分比；输入为 0 或解析失败时返回空串。
// 用 float64 足够（只做展示，两位小数），避免为了一个展示值引入 decimal 依赖。
func cacheHitRate(hitTokens, inputTokens string) string {
	hit, errHit := strconv.ParseFloat(strings.TrimSpace(hitTokens), 64)
	input, errInput := strconv.ParseFloat(strings.TrimSpace(inputTokens), 64)
	if errHit != nil || errInput != nil || input <= 0 {
		return ""
	}
	return strconv.FormatFloat(hit/input*100, 'f', 2, 64)
}

// ------------------------------------------------------------------
// 需求 09：重新报价上下文
// ------------------------------------------------------------------

// LoadRepriceFacts 读一条绑定的重新报价上下文（**只读**，不写任何表）。
//
// 一次查询取齐：客户/模型/来源/平台/旧价依据/旧系数 + 写权限要用的两个判据
// （主体责任人、当前开通流程办理人）。分多次查会让"打开重新报价"变成一串 N+1。
func (s *CustomerResourceLinkStore) LoadRepriceFacts(ctx context.Context, linkID, operatorID int64) (*customer.RepriceFacts, error) {
	query := fmt.Sprintf(`
SELECT l.id, l.customer_profile_id, COALESCE(ls.legal_name, ''),
       l.standard_model_id, COALESCE(sm.name, ''),
       COALESCE(l.resource_id, 0), COALESCE(sp.name, ''),
       COALESCE(r.region, ''), COALESCE(r.coefficient::text, ''),
       COALESCE(cq.id, 0), COALESCE(cq.quote_no, ''),
       COALESCE((
         SELECT qi.quotation_coefficient::text
           FROM %s qi
          WHERE qi.customer_quote_id = cq.id AND qi.resource_id = l.resource_id
            AND qi.quotation_coefficient IS NOT NULL
          ORDER BY qi.id DESC LIMIT 1), ''),
       l.state, l.archived,
       cp.owner_sales_operator_id,
       EXISTS (SELECT 1 FROM %s f
                 JOIN %s nd ON nd.flow_id = f.id
                WHERE f.kind = 'CUSTOMER' AND f.owner_id = l.customer_profile_id
                  AND f.status = 'PROCESSING' AND nd.enabled AND nd.assignee_id = $2)
  FROM %s l
  JOIN %s cp ON cp.id = l.customer_profile_id
  LEFT JOIN %s ls ON ls.id = cp.subject_id
  LEFT JOIN %s sm ON sm.id = l.standard_model_id
  LEFT JOIN %s r  ON r.id  = l.resource_id
  LEFT JOIN %s sp ON sp.id = r.supplier_id
  LEFT JOIN %s cq ON cq.id = l.quote_id
 WHERE l.id = $1`,
		s.table("customer_quote_item"),
		s.table("onboarding_flow"), s.table("onboarding_node"),
		s.table("customer_resource_link"), s.table("customer_profile"), s.table("legal_subject"),
		s.table("standard_model"), s.table("resource"), s.table("supplier"), s.table("customer_quote"))
	// $2 是当前操作人：只用来算"是不是该客户进行中流程的办理人"，仓储不掺和鉴权，
	// 是否放行由服务层按 OwnerScope 判定。
	var facts customer.RepriceFacts
	err := s.db.QueryRowContext(ctx, query, linkID, operatorID).Scan(
		&facts.LinkID, &facts.CustomerID, &facts.CustomerName,
		&facts.StandardModelID, &facts.ModelName,
		&facts.ResourceID, &facts.SupplierName,
		&facts.Region, &facts.ResourceCoefficient,
		&facts.QuoteID, &facts.QuoteNo, &facts.QuoteCoefficient,
		&facts.State, &facts.Archived,
		&facts.OwnerSalesID, &facts.OnboardingHandler,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	return &facts, nil
}

// PendingRepriceModelIDs 返回该客户有「进行中改价审批」的模型 id。
//
// 口径：customer_quote_approval.status='PENDING' 且审批行里的模型。
// 设计 §11 提到"暂定按平台区分"，但**审批表没有平台字段**，
// 按平台区分需要改表；本期按「同客户 + 同模型」判，改的时候只是 WHERE 加条件。
func (s *CustomerResourceLinkStore) PendingRepriceModelIDs(ctx context.Context, customerProfileID int64) ([]int64, error) {
	query := fmt.Sprintf(`
SELECT DISTINCT arow.standard_model_id
  FROM %s a
  JOIN %s q ON q.id = a.customer_quote_id
  JOIN %s arow ON arow.approval_id = a.id
 WHERE q.customer_id = $1 AND a.status = 'PENDING'`,
		s.table("customer_quote_approval"), s.table("customer_quote"), s.table("customer_quote_approval_row"))
	rows, err := s.db.QueryContext(ctx, query, customerProfileID)
	if err != nil {
		return nil, mapLinkStorageError(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]int64, 0, 4)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, mapLinkStorageError(err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
