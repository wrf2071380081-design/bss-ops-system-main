package supplypg

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"model_bss/internal/domain/subject"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/subjectpg"
)

type SupplierStore struct {
	db      *sql.DB
	schema  string
	resolve ModelTxResolver
	log     ResourceStateLogAppender
	// dedupe 是主体查重（v2 任务 02）：内部新增/改名与自助注册共用同一实现。
	dedupe *subjectpg.Checker
}

var _ supply.SupplierUnitOfWork = (*SupplierStore)(nil)
var _ supply.SupplierReadStore = (*SupplierStore)(nil)
var _ supply.SupplierQualificationUploadAuthorizer = (*SupplierStore)(nil)
var _ supply.SupplierAliasCapabilityStore = (*SupplierStore)(nil)

func NewSupplierStore(schema string, db *sql.DB, resolve ModelTxResolver, log ResourceStateLogAppender) (*SupplierStore, error) {
	if !modelSchemaName.MatchString(schema) {
		return nil, mappingError("schema")
	}
	if db == nil || resolve == nil || log == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	store := &SupplierStore{db: db, schema: schema, resolve: resolve, log: log}
	store.dedupe = subjectpg.NewChecker(subjectpg.Tables{
		Supplier:        store.table("supplier"),
		CustomerProfile: store.table("customer_profile"),
		LegalSubject:    store.table("legal_subject"),
	})
	return store, nil
}

// supplierTaxRateToDB / supplierTaxRateFromDB 是 supplier.tax_rate 的单位边界。
//
// 迁移 000086 起库列是 numeric(6,4) 的**比率**（0.0600 = 6%），与 customer_profile 一致，
// 所以这两个函数不再做 ×100 / ÷100，只做值域与精度校验 + 4 位小数规范化。
// 历史坑：迁移前这里是「比率↔百分数」换算，删掉换算时务必两边同时改，
// 否则会写进 100 倍的值（由 ck_supplier_tax_rate 兜底拒绝）。
func supplierTaxRateToDB(ratio *string) (any, error) {
	if ratio == nil {
		return nil, nil
	}
	rate, err := decimal.NewFromString(*ratio)
	if err != nil || rate.IsNegative() || rate.GreaterThan(decimal.NewFromInt(1)) {
		return "", &supply.FieldError{Path: "tax_rate", Reason: "expected ratio between zero and one"}
	}
	if !rate.Equal(rate.Round(4)) {
		return "", &supply.FieldError{Path: "tax_rate", Reason: "expected at most four decimal places"}
	}
	return rate.StringFixed(4), nil
}

func supplierTaxRateFromDB(ratio string) (*string, error) {
	rate, err := decimal.NewFromString(ratio)
	if err != nil || rate.IsNegative() || rate.GreaterThan(decimal.NewFromInt(1)) || !rate.Equal(rate.Round(4)) {
		return nil, supply.ErrReadContract
	}
	canonical := rate.StringFixed(4)
	return &canonical, nil
}

func supplierDataEqual(left, right supply.SupplierData) bool { return reflect.DeepEqual(left, right) }

// supplierAliasesEqual 比较曾用名列表，把 nil 与空切片视为等价。
// 两侧都可能用不同方式表示「没有曾用名」：快照里是 "aliases": []（解出空切片），
// 而 supplier_alias 结构检查未通过时读出的是 nil。语义相同就不该因此判为
// 审计不完整——否则一条空别名会永久卡住档案页。
func supplierAliasesEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func validSupplierAuditTimestamp(action string, createdAt, updatedAt, loggedAt time.Time) bool {
	createdAt = createdAt.UTC().Truncate(time.Microsecond)
	updatedAt = updatedAt.UTC().Truncate(time.Microsecond)
	loggedAt = loggedAt.UTC().Truncate(time.Microsecond)
	if createdAt.IsZero() || updatedAt.Before(createdAt) || loggedAt.Before(createdAt) {
		return false
	}
	switch action {
	case "CREATE":
		return updatedAt.Equal(createdAt) && loggedAt.Equal(createdAt)
	case "UPDATE":
		return loggedAt.Equal(updatedAt)
	case "BASELINE":
		// 基线重建和一次正常变更同一口径：流水时间必须等于主行更新时间。
		return loggedAt.Equal(updatedAt)
	case "UPDATE_NOOP":
		return !loggedAt.Before(updatedAt)
	default:
		return false
	}
}

func (s *SupplierStore) table(name string) string { return `"` + s.schema + `"."` + name + `"` }

func (s *SupplierStore) supplierAliasStructureAvailable(ctx context.Context, tx *sql.Tx) (bool, error) {
	if s == nil || tx == nil {
		return false, supply.ErrDependencyUnavailable
	}
	var available bool
	if err := tx.QueryRowContext(ctx, `SELECT count(*) = 5
FROM information_schema.columns
WHERE table_schema=$1 AND table_name='supplier_alias'
  AND (
    (column_name='id' AND data_type='bigint' AND is_nullable='NO' AND (is_identity='YES' OR column_default IS NOT NULL)) OR
    (column_name='supplier_id' AND data_type='bigint' AND is_nullable='NO') OR
    (column_name='alias_name' AND data_type IN ('character varying','text') AND is_nullable='NO' AND COALESCE(character_maximum_length,128)>=128) OR
    (column_name='normalized_name' AND data_type IN ('character varying','text') AND is_nullable='NO' AND COALESCE(character_maximum_length,128)>=128) OR
    (column_name='created_at' AND data_type='timestamp with time zone' AND is_nullable='NO' AND column_default IS NOT NULL)
  )`, s.schema).Scan(&available); err != nil {
		return false, err
	}
	return available, nil
}

func (s *SupplierStore) SupplierAliasesSupported(ctx context.Context) (bool, error) {
	if s == nil || s.db == nil {
		return false, supply.ErrDependencyUnavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	available, err := s.supplierAliasStructureAvailable(ctx, tx)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return available, nil
}

func (s *SupplierStore) Within(ctx context.Context, run func(supply.SupplierTransaction) error) error {
	if s == nil || s.resolve == nil || s.log == nil || run == nil {
		return supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.resolve(ctx)
	if err != nil {
		return err
	}
	if tx == nil {
		return supply.ErrDependencyUnavailable
	}
	unit := &supplierTransaction{store: s, tx: tx}
	if err := run(unit); err != nil {
		return err
	}
	if !unit.logged {
		return supply.ErrReadContract
	}
	return nil
}

type supplierTransaction struct {
	store     *SupplierStore
	tx        *sql.Tx
	allocated string
	current   *supply.Supplier
	created   *supply.Supplier
	staged    *supply.Supplier
	assigned  bool
	logged    bool
}

func (t *supplierTransaction) NextID(ctx context.Context) (string, error) {
	if t == nil || t.tx == nil || t.allocated != "" || t.current != nil || t.created != nil {
		return "", supply.ErrReadContract
	}
	err := t.tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence($1,'id'))::text`, t.store.table("supplier")).Scan(&t.allocated)
	if err != nil {
		return "", err
	}
	if !modelIdentity(t.allocated) {
		return "", supply.ErrReadContract
	}
	return t.allocated, nil
}

func nullableSupplierText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func canonicalSupplierStorage(input *supply.Supplier) (*supply.Supplier, any, error) {
	if input == nil || !modelIdentity(input.ID) || !modelIdentity(input.BuyerID) || input.Revision != 1 || input.Established || input.Status != "ACTIVE" || input.CreatedAt.IsZero() || input.UpdatedAt.Before(input.CreatedAt) {
		return nil, "", supply.ErrReadContract
	}
	canonical, err := supply.NewSupplier(input.ID, input.BuyerID, input.Data, input.CreatedAt)
	if err != nil {
		return nil, "", err
	}
	if !reflect.DeepEqual(canonical.Data, input.Data) || !canonical.CreatedAt.Equal(input.CreatedAt) || !canonical.UpdatedAt.Equal(input.UpdatedAt) {
		return nil, "", supply.ErrReadContract
	}
	taxRate, err := supplierTaxRateToDB(canonical.Data.TaxRate)
	if err != nil {
		return nil, "", err
	}
	return canonical, taxRate, nil
}

func (t *supplierTransaction) CreateSupplier(ctx context.Context, input *supply.Supplier) error {
	if t == nil || t.tx == nil || t.created != nil || t.allocated == "" || input == nil || input.ID != t.allocated {
		return supply.ErrReadContract
	}
	profile, taxRate, err := canonicalSupplierStorage(input)
	if err != nil {
		return err
	}
	// 主体防重（v2 任务 02）：同一事务内查重 + 候选行锁 + 同键 advisory 锁。
	// 命中返回 *subject.DedupError（含候选），由上层翻成 400。
	if err := t.store.dedupe.CheckUnique(ctx, t.tx, subject.PoolSupplier, profile.Data.Name, profile.Data.RegistrationNo, ""); err != nil {
		return err
	}
	_, err = t.tx.ExecContext(ctx, `INSERT INTO `+t.store.table("supplier")+` (id,name,region,registration_no,contact,phone,established,tax_rate,settlement_currency,remark,internal_remark,contact_title,contact_email,default_settlement,default_payment,invoice_preference,min_consumption,data_training_policy,log_retention_policy,default_sla,status,created_at,updated_at,created_by,updated_by,subject_attribute) OVERRIDING SYSTEM VALUE VALUES($1,$2,$3,$4,$5,$6,false,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,'ACTIVE',$20,$20,$21,$21,NULLIF($22,''))`,
		profile.ID, profile.Data.Name, profile.Data.Region, nullableSupplierText(profile.Data.RegistrationNo), nullableSupplierText(profile.Data.Contact), nullableSupplierText(profile.Data.Phone), taxRate, profile.Data.SettlementCurrency, nullableSupplierText(profile.Data.Remark), nullableSupplierText(profile.Data.InternalRemark),
		nullableSupplierText(profile.Data.ContactTitle), nullableSupplierText(profile.Data.ContactEmail), nullableSupplierText(profile.Data.DefaultSettlement), nullableSupplierText(profile.Data.DefaultPayment), nullableSupplierText(profile.Data.InvoicePreference), nullableSupplierText(profile.Data.MinConsumption), nullableSupplierText(profile.Data.DataTrainingPolicy), nullableSupplierText(profile.Data.LogRetentionPolicy), nullableSupplierText(profile.Data.DefaultSLA),
		profile.CreatedAt, profile.BuyerID, profile.Data.SubjectAttribute)
	if err != nil {
		return supplierUniqueError(err)
	}
	t.created = profile.Clone()
	return nil
}

func supplierUniqueError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return supply.ErrIdentityConflict
	}
	return err
}

func (t *supplierTransaction) CreateSupplierAssignment(ctx context.Context, supplierID, buyerID, changedBy string, at time.Time) error {
	if t == nil || t.tx == nil || t.created == nil || t.assigned || supplierID != t.created.ID || buyerID != t.created.BuyerID || changedBy != t.created.BuyerID || !at.Equal(t.created.CreatedAt) {
		return supply.ErrReadContract
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO `+t.store.table("assignment_log")+` (entity_type,entity_id,field,old_staff_id,new_staff_id,changed_by,changed_at) VALUES('supplier',$1,'buyer_id',NULL,$2,$2,$3)`, supplierID, buyerID, at)
	if err != nil {
		return err
	}
	t.assigned = true
	return nil
}

func (t *supplierTransaction) SupplierForUpdate(ctx context.Context, id string) (*supply.Supplier, error) {
	if t == nil || t.tx == nil || t.current != nil || t.created != nil || !modelIdentity(id) {
		return nil, supply.ErrReadContract
	}
	profile, err := t.store.loadSupplier(ctx, t.tx, id, true)
	if err != nil {
		return nil, err
	}
	t.current = profile.Clone()
	return profile, nil
}

func (t *supplierTransaction) UpdateSupplier(ctx context.Context, input *supply.Supplier, expected uint64) error {
	if t == nil || t.tx == nil || t.current == nil || t.staged != nil || input == nil || input.ID != t.current.ID || expected != t.current.Revision || input.Revision != expected+1 || input.BuyerID != t.current.BuyerID || input.Established != t.current.Established || input.Status != t.current.Status || input.CreatedAt != t.current.CreatedAt || input.Revision > math.MaxInt64 {
		return supply.ErrRevisionConflict
	}
	// 基线重建通道（链不可信，Revision==0）允许档案暂时没有归属采购人，
	// 但 canonical 校验要求 buyer 是合法 bigint；这里只借它校验 Data，
	// 所以用占位 ID 走格式校验，行上的 updated_by 仍按 input.BuyerID 落（可能为空）。
	canonicalBuyer := input.BuyerID
	if canonicalBuyer == "" && t.current.Revision == 0 {
		canonicalBuyer = "1"
	}
	canonical, err := supply.NewSupplier(input.ID, canonicalBuyer, input.Data, input.CreatedAt)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(canonical.Data, input.Data) || input.UpdatedAt.Before(t.current.UpdatedAt) || reflect.DeepEqual(input.Data, t.current.Data) {
		return supply.ErrReadContract
	}
	// 0.4.5 需求 3.2：曾用名已退出维护与自动积累，不再校验或改写 supplier_alias（历史记录原样保留）。
	// 改名/换编号要和新建走同一套池内查重（v2 任务 02），排除自身行。
	if subject.NormalizeName(input.Data.Name) != subject.NormalizeName(t.current.Data.Name) ||
		subject.NormalizeRegistrationNo(input.Data.RegistrationNo) != subject.NormalizeRegistrationNo(t.current.Data.RegistrationNo) {
		if err := t.store.dedupe.CheckUnique(ctx, t.tx, subject.PoolSupplier, input.Data.Name, input.Data.RegistrationNo, input.ID); err != nil {
			return err
		}
	}
	taxRate, err := supplierTaxRateToDB(input.Data.TaxRate)
	if err != nil {
		return err
	}
	result, err := t.tx.ExecContext(ctx, `UPDATE `+t.store.table("supplier")+` SET name=$2,region=$3,registration_no=$4,contact=$5,phone=$6,tax_rate=$7,settlement_currency=$8,remark=$9,`+
		`contact_title=$10,contact_email=$11,default_settlement=$12,default_payment=$13,invoice_preference=$14,min_consumption=$15,data_training_policy=$16,log_retention_policy=$17,default_sla=$18,`+
		`updated_at=$19,updated_by=$20,subject_attribute=NULLIF($22,''),internal_remark=$23,registration_country=NULLIF($24,'') WHERE id=$1 AND updated_at=$21`,
		input.ID, input.Data.Name, input.Data.Region, nullableSupplierText(input.Data.RegistrationNo), nullableSupplierText(input.Data.Contact), nullableSupplierText(input.Data.Phone), taxRate, input.Data.SettlementCurrency, nullableSupplierText(input.Data.Remark),
		nullableSupplierText(input.Data.ContactTitle), nullableSupplierText(input.Data.ContactEmail), nullableSupplierText(input.Data.DefaultSettlement), nullableSupplierText(input.Data.DefaultPayment), nullableSupplierText(input.Data.InvoicePreference), nullableSupplierText(input.Data.MinConsumption), nullableSupplierText(input.Data.DataTrainingPolicy), nullableSupplierText(input.Data.LogRetentionPolicy), nullableSupplierText(input.Data.DefaultSLA),
		input.UpdatedAt, nullableSupplierText(input.BuyerID), t.current.UpdatedAt, input.Data.SubjectAttribute, nullableSupplierText(input.Data.InternalRemark), input.Data.RegistrationCountry)
	if err != nil {
		return supplierUniqueError(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return supply.ErrRevisionConflict
	}
	t.staged = input.Clone()
	return nil
}

func normalizeSupplierAlias(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len([]rune(value)) > 128 {
		return "", false
	}
	return strings.ToLower(value), true
}

func (s *SupplierStore) replaceSupplierAliases(ctx context.Context, tx *sql.Tx, supplierID, currentName string, aliases []string) error {
	currentKey, ok := normalizeSupplierAlias(currentName)
	if !ok {
		return supply.ErrReadContract
	}
	wanted := make(map[string]string, len(aliases))
	for _, alias := range aliases {
		key, valid := normalizeSupplierAlias(alias)
		if !valid || key == currentKey {
			return supply.ErrReadContract
		}
		if _, exists := wanted[key]; exists {
			return supply.ErrReadContract
		}
		wanted[key] = strings.TrimSpace(alias)
	}
	aliasTableAvailable, err := s.supplierAliasStructureAvailable(ctx, tx)
	if err != nil {
		return err
	}
	if !aliasTableAvailable {
		if len(aliases) == 0 {
			return nil
		}
		return supply.ErrDependencyUnavailable
	}
	rows, err := tx.QueryContext(ctx, `SELECT alias_name,normalized_name FROM `+s.table("supplier_alias")+` WHERE supplier_id=$1 ORDER BY id`, supplierID)
	if err != nil {
		return err
	}
	existing := make(map[string]string, len(wanted))
	for rows.Next() {
		var alias, normalized string
		if err := rows.Scan(&alias, &normalized); err != nil {
			rows.Close()
			return err
		}
		key, valid := normalizeSupplierAlias(alias)
		if !valid || key != normalized {
			rows.Close()
			return supply.ErrReadContract
		}
		existing[normalized] = alias
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for normalized := range existing {
		if _, keep := wanted[normalized]; !keep {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+s.table("supplier_alias")+` WHERE supplier_id=$1 AND normalized_name=$2`, supplierID, normalized); err != nil {
				return err
			}
		}
	}
	for _, alias := range aliases {
		normalized, _ := normalizeSupplierAlias(alias)
		if _, found := existing[normalized]; found {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.table("supplier_alias")+` (supplier_id,alias_name,normalized_name) VALUES($1,$2,$3)`, supplierID, alias, normalized); err != nil {
			return supplierUniqueError(err)
		}
	}
	return nil
}

func (t *supplierTransaction) SupplierUsage(ctx context.Context, id string) (supply.SupplierUsage, error) {
	if t == nil || t.tx == nil || t.current == nil || id != t.current.ID {
		return supply.SupplierUsage{}, supply.ErrReadContract
	}
	var usage supply.SupplierUsage
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+t.store.table("submission")+` WHERE supplier_id=$1), EXISTS(SELECT 1 FROM `+t.store.table("resource")+` WHERE supplier_id=$1), EXISTS(SELECT 1 FROM `+t.store.table("contract")+` WHERE subject_type='SUPPLIER' AND subject_id=$1)`, id).Scan(&usage.HasSubmissions, &usage.HasResources, &usage.HasContracts); err != nil {
		return supply.SupplierUsage{}, err
	}
	return usage, nil
}

func (t *supplierTransaction) CurrencyEnabled(ctx context.Context, code string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// The v36 schema has no currency directory. The previous native contract
	// exposes only CNY/USD; reject any other code until a shared directory exists.
	return code == "CNY" || code == "USD", nil
}

func (t *supplierTransaction) StaffActive(ctx context.Context, id string) (bool, error) {
	if t == nil || t.tx == nil || !modelIdentity(id) {
		return false, supply.ErrReadContract
	}
	var active bool
	err := t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+t.store.table("internal_staff")+` WHERE id=$1 AND status='ACTIVE')`, id).Scan(&active)
	return active, err
}

// CurrentBuyer 读最新归属；没有任何流水时返回空串（首次补分配的场景，不是错误）。
func (t *supplierTransaction) CurrentBuyer(ctx context.Context, supplierID string) (string, error) {
	if t == nil || t.tx == nil || !modelIdentity(supplierID) {
		return "", supply.ErrDependencyUnavailable
	}
	current, _, err := t.store.supplierBuyerChain(ctx, t.tx, supplierID)
	if err != nil {
		return "", err
	}
	return current, nil
}

// AppendBuyerAssignment 只追加一条归属变更流水。assignment_log 是流水表：
// 最新归属按 ORDER BY id DESC 读，历史行永不改写。
func (t *supplierTransaction) AppendBuyerAssignment(ctx context.Context, supplierID, oldBuyer, newBuyer, changedBy string, at time.Time) error {
	if t == nil || t.tx == nil || !modelIdentity(supplierID) || !modelIdentity(newBuyer) || !modelIdentity(changedBy) || at.IsZero() {
		return supply.ErrDependencyUnavailable
	}
	if oldBuyer != "" && !modelIdentity(oldBuyer) {
		return supply.ErrReadContract
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO `+t.store.table("assignment_log")+` (entity_type,entity_id,field,old_staff_id,new_staff_id,changed_by,changed_at) VALUES('supplier',$1,'buyer_id',NULLIF($2,'')::bigint,$3,$4,$5)`, supplierID, oldBuyer, newBuyer, changedBy, at)
	return err
}

// AdvanceSupplierRevision 只推进 revision/updated_at/updated_by，并登记 staged
// 供审计快照比对。归属不在 supplier 表上，所以这里不写任何档案字段——
// 与 UpdateSupplier 的「Data 必须变」相反，这里正是「Data 不变、只有归属变」的通道。
func (t *supplierTransaction) AdvanceSupplierRevision(ctx context.Context, input *supply.Supplier, expected uint64, actorID string) error {
	if t == nil || t.tx == nil || t.current == nil || t.staged != nil || input == nil || !modelIdentity(actorID) {
		return supply.ErrRevisionConflict
	}
	if input.ID != t.current.ID || expected != t.current.Revision || input.Revision != expected+1 || input.Revision > math.MaxInt64 {
		return supply.ErrRevisionConflict
	}
	if input.BuyerID == t.current.BuyerID || !modelIdentity(input.BuyerID) {
		return supply.ErrReadContract
	}
	if !reflect.DeepEqual(input.Data, t.current.Data) || !reflect.DeepEqual(input.Aliases, t.current.Aliases) ||
		input.Status != t.current.Status || input.Established != t.current.Established || !input.CreatedAt.Equal(t.current.CreatedAt) {
		return supply.ErrReadContract
	}
	// supplier 表没有 revision 列：修订号来自 operation_log 快照（verifySupplierAuditSnapshot
	// 会把它回填到 profile.Revision）。这里只推 updated_at/updated_by，并用 updated_at 做
	// 乐观锁——归属变更不该改任何档案字段。
	result, err := t.tx.ExecContext(ctx, `UPDATE `+t.store.table("supplier")+` SET updated_at=$2,updated_by=$3 WHERE id=$1 AND updated_at=$4`,
		input.ID, input.UpdatedAt, actorID, t.current.UpdatedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return supply.ErrRevisionConflict
	}
	staged := input.Clone()
	staged.AuditStatus = ""
	t.staged = staged
	return nil
}

// BuyerNames 批量取内部员工姓名，供「归属采购人」列展示。
// 只查 internal_staff，不掺权限判断；非法 id 直接忽略（历史脏数据不该炸整页）。
func (s *SupplierStore) BuyerNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if s == nil || s.db == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	clean := make([]string, 0, len(ids))
	seen := map[string]struct{}{}
	for _, id := range ids {
		if !modelIdentity(id) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id::text,name FROM `+s.table("internal_staff")+` WHERE id = ANY($1::bigint[])`, clean)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (t *supplierTransaction) AppendSupplierOperation(ctx context.Context, op supply.SupplierOperation) error {
	if t == nil || t.tx == nil || t.logged || op.EntityType != "supplier" || !modelIdentity(op.EntityID) || !modelIdentity(op.ActorID) || op.Reason == "" || op.RequestID == "" || op.OccurredAt.IsZero() || op.After == nil || op.After.ID != op.EntityID {
		return supply.ErrReadContract
	}
	switch op.Action {
	case "CREATE":
		if t.created == nil || !t.assigned || op.Before != nil || !reflect.DeepEqual(op.After, t.created) || op.ActorID != t.created.BuyerID {
			return supply.ErrReadContract
		}
	case "UPDATE":
		if t.current == nil || t.staged == nil || op.Before == nil || !reflect.DeepEqual(op.Before, t.current) || !reflect.DeepEqual(op.After, t.staged) || op.After.Revision != op.Before.Revision+1 {
			return supply.ErrReadContract
		}
	case "BASELINE":
		// 链不可信（Revision==0）时的基线重建：没有可比的前序版本，
		// 所以只要求 staged 存在、快照等于 staged、并从 rev=1 重新起算。
		if t.current == nil || t.staged == nil || op.Before == nil || !reflect.DeepEqual(op.Before, t.current) || !reflect.DeepEqual(op.After, t.staged) || op.After.Revision != 1 {
			return supply.ErrReadContract
		}
	case "UPDATE_NOOP":
		if t.current == nil || t.staged != nil || op.Before == nil || !reflect.DeepEqual(op.Before, t.current) || !reflect.DeepEqual(op.After, t.current) {
			return supply.ErrReadContract
		}
	default:
		return supply.ErrReadContract
	}
	after, err := json.Marshal(op.After)
	if err != nil {
		return err
	}
	var before json.RawMessage
	if op.Before != nil {
		before, err = json.Marshal(op.Before)
		if err != nil {
			return err
		}
	}
	if err := t.store.log(ctx, t.tx, ResourceStateLog{EntityType: op.EntityType, EntityID: op.EntityID, Action: op.Action, ActorID: op.ActorID, Before: before, After: after, Reason: op.Reason, RequestID: op.RequestID, OccurredAt: op.OccurredAt.UTC().Truncate(time.Microsecond)}); err != nil {
		return err
	}
	t.logged = true
	return nil
}

// LastOperationActor 读某主体最近一条指定动作的审计留痕（维护人姓名快照 + 时间）。
//
// 只给「单字段维护」回显用（需求 10 税率维护）：不参与判定，读不到也不报错——
// 返回空串让前端显示「—」，比整笔操作因为读留痕失败而回滚更合理。
func (t *supplierTransaction) LastOperationActor(ctx context.Context, supplierID, action string) (string, time.Time, error) {
	if t == nil || t.tx == nil || !modelIdentity(supplierID) || strings.TrimSpace(action) == "" {
		return "", time.Time{}, supply.ErrReadContract
	}
	var name string
	var at time.Time
	err := t.tx.QueryRowContext(ctx, `SELECT COALESCE(operator_name_snapshot,''), created_at FROM `+t.store.table("operation_log")+`
WHERE entity_type='supplier' AND entity_id=$1 AND action=$2 ORDER BY id DESC LIMIT 1`, supplierID, action).Scan(&name, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, mapSupplierStorageError(err)
	}
	return name, at, nil
}

func (s *SupplierStore) Get(ctx context.Context, id string) (*supply.Supplier, error) {
	if s == nil || s.db == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if !modelIdentity(id) {
		return nil, &supply.FieldError{Path: "id", Reason: "expected positive bigint string"}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	profile, err := s.loadSupplier(ctx, tx, id, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return profile, nil
}

// sortOrderOf 把入参收敛成 ASC/DESC（非法值一律 ASC，不报错——
// 排序方向错了是体验问题，不该让整个列表 400）。
func sortOrderOf(value string) string {
	if strings.EqualFold(value, "desc") {
		return "DESC"
	}
	return "ASC"
}

func (s *SupplierStore) List(ctx context.Context, query supply.SupplierListQuery) (*supply.SupplierPage, error) {
	if s == nil || s.db == nil || query.Page < 1 || query.Size < 1 || query.Size > 100 {
		return nil, supply.ErrDependencyUnavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 0.4.5 需求 3.2：仅按当前名称与内部备注名搜索，曾用名退出搜索与匹配。
	nameMatch := `name ILIKE '%'||$2||'%' OR COALESCE(internal_remark,'') ILIKE '%'||$2||'%'`
	where := ` WHERE ($1='' OR region=$1) AND ($2='' OR (` + nameMatch + `))`
	// 2026-12-03：「待认领」概念整体取消（文档与原型均无此流程，见 account_store 同处说明）。
	// 筛选参数保留只为不破坏旧调用，但不再产生过滤条件——否则会筛出一批
	// 「没有任何 buyer 流水」的供应商，让这个已废弃的概念继续存在。
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("supplier")+where, query.Region, query.Keyword).Scan(&total); err != nil {
		return nil, err
	}
	// 排序：只按白名单里的列名拼 SQL（值一律来自调用方的枚举校验，不接受任意输入）。
	// 需求 11：主体档案列表的组合列要「注册地 / 主体分类」各自排序。
	orderBy := `updated_at DESC,id DESC`
	switch query.SortBy {
	case "region":
		orderBy = fmt.Sprintf("region %s NULLS LAST,id ASC", sortOrderOf(query.SortOrder))
	case "registration_country":
		orderBy = fmt.Sprintf("registration_country %s NULLS LAST,id ASC", sortOrderOf(query.SortOrder))
	case "subject_attribute":
		orderBy = fmt.Sprintf("CASE WHEN registration_country='CN' THEN 1 WHEN registration_country IS NOT NULL THEN 2 END %s NULLS LAST,id ASC", sortOrderOf(query.SortOrder))
	case "name":
		orderBy = fmt.Sprintf("lower(name) %s,id ASC", sortOrderOf(query.SortOrder))
	case "id":
		orderBy = fmt.Sprintf("id %s", sortOrderOf(query.SortOrder))
	}
	rows, err := tx.QueryContext(ctx, `SELECT id::text FROM `+s.table("supplier")+where+` ORDER BY `+orderBy+` LIMIT $3 OFFSET $4`, query.Region, query.Keyword, query.Size, (query.Page-1)*query.Size)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, query.Size)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	page := &supply.SupplierPage{List: make([]supply.Supplier, 0, len(ids)), Total: total, Page: query.Page, Size: query.Size}
	for _, id := range ids {
		profile, err := s.loadSupplier(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		page.List = append(page.List, *profile)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return page, nil
}

func (s *SupplierStore) loadSupplier(ctx context.Context, tx *sql.Tx, id string, lock bool) (*supply.Supplier, error) {
	if s == nil || tx == nil || !modelIdentity(id) {
		return nil, supply.ErrDependencyUnavailable
	}
	query := `SELECT id::text,name,region,registration_no,contact,phone,established,tax_rate::text,settlement_currency,remark,internal_remark,` +
		`contact_title,contact_email,default_settlement,default_payment,invoice_preference,min_consumption,data_training_policy,log_retention_policy,default_sla,` +
		`status,created_at,updated_at,subject_attribute,COALESCE(registration_country,''),COALESCE(deployment_node,'') FROM ` + s.table("supplier") + ` WHERE id=$1`
	if lock {
		query += ` FOR UPDATE`
	}
	var profile supply.Supplier
	var registration, contact, phone, taxRate, currency, remark, internalRemark sql.NullString
	var contactTitle, contactEmail, defaultSettlement, defaultPayment, invoicePreference sql.NullString
	var minConsumption, dataTrainingPolicy, logRetentionPolicy, defaultSLA sql.NullString
	var subjectAttribute sql.NullString
	var createdAt, updatedAt time.Time
	err := tx.QueryRowContext(ctx, query, id).Scan(&profile.ID, &profile.Data.Name, &profile.Data.Region, &registration, &contact, &phone, &profile.Established, &taxRate, &currency, &remark, &internalRemark,
		&contactTitle, &contactEmail, &defaultSettlement, &defaultPayment, &invoicePreference, &minConsumption, &dataTrainingPolicy, &logRetentionPolicy, &defaultSLA,
		&profile.Status, &createdAt, &updatedAt, &subjectAttribute, &profile.Data.RegistrationCountry, &profile.DeploymentNode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// 以下校验只用来判断「审计链是否完整」，不再中断读取：
	// 一条历史数据不完美，不该让档案页乃至整个列表直接 500。
	auditIncomplete := false
	profile.Data.RegistrationNo, profile.Data.Contact, profile.Data.Phone = registration.String, contact.String, phone.String
	profile.Data.Remark = remark.String
	profile.Data.InternalRemark = internalRemark.String
	// 9 个可选自由文本字段：库里 NULL 与快照里「键不存在」都表达同一件事（未填写），
	// 统一读成空串，才能与旧快照解码出的零值相等。
	profile.Data.ContactTitle = contactTitle.String
	profile.Data.ContactEmail = contactEmail.String
	profile.Data.DefaultSettlement = defaultSettlement.String
	profile.Data.DefaultPayment = defaultPayment.String
	profile.Data.InvoicePreference = invoicePreference.String
	profile.Data.MinConsumption = minConsumption.String
	profile.Data.DataTrainingPolicy = dataTrainingPolicy.String
	profile.Data.LogRetentionPolicy = logRetentionPolicy.String
	profile.Data.DefaultSLA = defaultSLA.String
	if taxRate.Valid {
		if parsed, err := supplierTaxRateFromDB(taxRate.String); err != nil {
			auditIncomplete = true
		} else {
			profile.Data.TaxRate = parsed
		}
	}
	profile.Data.SettlementCurrency = currency.String
	// 主体属性原样读（NULL → 空串）：**不要**在这里回退到 region。
	// Data 会参与 operation_log 快照逐字段比对，一旦把「读取回退值」塞进 Data，
	// 老档案（快照里没有这个键）就会被判成 audit_status=INCOMPLETE、整页只读。
	// 「待核对」的回退展示放在 API 的 DTO 层做。
	profile.Data.SubjectAttribute = subjectAttribute.String
	// 0.4.5 需求 3.2：曾用名退出展示与匹配（历史 supplier_alias 表数据原样保留，不再加载透出）。
	profile.Aliases = nil
	profile.CreatedAt, profile.UpdatedAt = createdAt.UTC().Truncate(time.Microsecond), updatedAt.UTC().Truncate(time.Microsecond)
	if (profile.Status != "ACTIVE" && profile.Status != "FROZEN") || (profile.Data.Region != "CN" && profile.Data.Region != "OVERSEAS") {
		auditIncomplete = true
	}
	canonical, cErr := supply.NewSupplier(id, "1", profile.Data, profile.CreatedAt)
	if cErr != nil || !reflect.DeepEqual(canonical.Data, profile.Data) {
		auditIncomplete = true
	}
	if buyer, err := s.currentSupplierBuyer(ctx, tx, id); err != nil {
		if !errors.Is(err, supply.ErrReadContract) {
			return nil, err
		}
		auditIncomplete = true
	} else {
		profile.BuyerID = buyer
	}
	if err := s.verifySupplierAuditSnapshot(ctx, tx, id, &profile); err != nil {
		if !errors.Is(err, supply.ErrReadContract) {
			return nil, err
		}
		auditIncomplete = true
	}
	if auditIncomplete {
		profile.AuditStatus = supply.SupplierAuditIncomplete
		// 没有可信的流水就没法给出可靠的修订号；置 0 让依赖 revision 的
		// 乐观锁写入自然失效，由调用方按 audit_status 禁用编辑入口。
		profile.Revision = 0
	}
	// 2026-12-03：**取消「待认领」这道闸**。
	//
	// 依据：01 需求规格 §2「供应商自主注册或由运营人员主动引入后即为潜在供应商」；
	// v0.2.2 交接包与 v0.2.3 原型全文都没有「认领」这个概念（检索 0 次）。
	// 这是研发自己加的流程：自助注册档案因为审计快照自洽校验失败被判 INCOMPLETE，
	// 再加上没有归属采购人，就被打上「待认领」，门户的申报与模型管理全部锁死，
	// 必须等超管手工认领才能用——用户换了个手机号注册后依旧卡在这一步。
	//
	// 现在改为：pending_claim 恒为 false，注册完即可申报；
	// audit_status 仍如实返回，只用于限制「档案编辑」这类写入口，不再阻断业务。
	profile.PendingClaim = false
	return profile.Clone(), nil
}

// verifySupplierAuditSnapshot 校验「最新一条建档/变更流水」与当前行是否自洽。
// 失败统一返回 supply.ErrReadContract，由调用方降级为 audit_status=INCOMPLETE，
// 而不是把整条档案（乃至整个列表）判为不可用。
func (s *SupplierStore) verifySupplierAuditSnapshot(ctx context.Context, tx *sql.Tx, id string, profile *supply.Supplier) error {
	if s == nil || tx == nil || profile == nil {
		return supply.ErrDependencyUnavailable
	}
	var raw []byte
	var action, actor, operator, reason, requestID sql.NullString
	var loggedAt time.Time
	err := tx.QueryRowContext(ctx, `SELECT "after",action,operator_id::text,operator_name_snapshot,reason,request_id,created_at FROM `+s.table("operation_log")+` WHERE entity_type='supplier' AND entity_id=$1 AND action IN ('CREATE','UPDATE','UPDATE_NOOP','BASELINE') ORDER BY id DESC LIMIT 1`, id).Scan(&raw, &action, &actor, &operator, &reason, &requestID, &loggedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return supply.ErrReadContract
		}
		return err
	}
	var snapshot supply.Supplier
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return supply.ErrReadContract
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return supply.ErrReadContract
	}
	if snapshot.ID != id || snapshot.Revision == 0 || snapshot.Revision > math.MaxInt64 {
		return supply.ErrReadContract
	}
	// 0.4.5 需求 3.2：曾用名退出维护与展示，不再比对 snapshot.Aliases，避免旧快照中残留 aliases 导致误判审计不完整。
	// Suppliers registered before this field was included in the audit snapshot
	// already had a registration country on the supplier row.
	if snapshot.Data.RegistrationCountry == "" && profile.Data.RegistrationCountry != "" {
		var fields struct {
			Data struct {
				RegistrationCountry *string `json:"registration_country"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			return supply.ErrReadContract
		}
		if fields.Data.RegistrationCountry == nil {
			snapshot.Data.RegistrationCountry = profile.Data.RegistrationCountry
		}
	}
	if snapshot.Established != profile.Established || snapshot.Status != profile.Status || !supplierDataEqual(snapshot.Data, profile.Data) || !snapshot.CreatedAt.UTC().Truncate(time.Microsecond).Equal(profile.CreatedAt) || !snapshot.UpdatedAt.UTC().Truncate(time.Microsecond).Equal(profile.UpdatedAt) {
		return supply.ErrReadContract
	}
	// 操作人两条来源：内部员工建档记 internal_staff.id；供应商自助注册没有
	// staff 身份，只能落 operator_name_snapshot（与 account_store 同一口径）。
	// 有其一即视为可追溯，不再强求必须是内部员工。
	hasStaffActor := actor.Valid && modelIdentity(actor.String)
	hasNamedActor := operator.Valid && strings.TrimSpace(operator.String) != ""
	if !hasStaffActor && !hasNamedActor {
		return supply.ErrReadContract
	}
	// 2026-12-03：**不再要求归属采购人**（去掉 !modelIdentity(profile.BuyerID)）。
	// 依据：产品规则 2「供应商自主注册或由运营人员主动引入后**即为潜在供应商**」，
	// 规则 2/16 只有「内部维护权限」，没有「归属采购人」概念；交互原型里也没有
	// 「待认领/认领」这一步。原判定让每个自助注册主体都停在 audit_status=INCOMPLETE、
	// 门户申报与模型管理被锁死，必须由超管手工认领才能用——这是我们自己加的流程。
	// 归属采购人保留为可选的业务归属记录（assignment_log 历史照旧），但不再是可用前提。
	if !reason.Valid || strings.TrimSpace(reason.String) == "" || !requestID.Valid || !validSupplierAuditTimestamp(action.String, profile.CreatedAt, profile.UpdatedAt, loggedAt) {
		return supply.ErrReadContract
	}
	switch action.String {
	case "CREATE":
		if snapshot.Revision != 1 {
			return supply.ErrReadContract
		}
		// 自助注册本来就不是采购员建档，跳过「建档人必等于归属采购人」的等式。
		if hasStaffActor && actor.String != profile.BuyerID {
			return supply.ErrReadContract
		}
	case "UPDATE":
		if snapshot.Revision < 2 {
			return supply.ErrReadContract
		}
	case "UPDATE_NOOP":
		if snapshot.Revision < 1 {
			return supply.ErrReadContract
		}
	case "BASELINE":
		// 断链档案重建的基线：没有前序版本可比，只要求从 rev=1 起算。
		if snapshot.Revision != 1 {
			return supply.ErrReadContract
		}
	default:
		return supply.ErrReadContract
	}
	profile.Revision = snapshot.Revision
	return nil
}

func (s *SupplierStore) supplierAliases(ctx context.Context, tx *sql.Tx, supplierID, currentName string) ([]string, error) {
	aliasTableAvailable, err := s.supplierAliasStructureAvailable(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !aliasTableAvailable {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT alias_name,normalized_name FROM `+s.table("supplier_alias")+` WHERE supplier_id=$1 ORDER BY id`, supplierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	currentKey, ok := normalizeSupplierAlias(currentName)
	if !ok {
		return nil, supply.ErrReadContract
	}
	aliases := make([]string, 0)
	seen := make(map[string]struct{})
	for rows.Next() {
		var alias, normalized string
		if err := rows.Scan(&alias, &normalized); err != nil {
			return nil, err
		}
		key, valid := normalizeSupplierAlias(alias)
		if !valid || key != normalized || key == currentKey {
			return nil, supply.ErrReadContract
		}
		if _, duplicate := seen[key]; duplicate {
			return nil, supply.ErrReadContract
		}
		seen[key] = struct{}{}
		aliases = append(aliases, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(aliases) == 0 {
		return nil, nil
	}
	return aliases, nil
}

func (s *SupplierStore) currentSupplierBuyer(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	current, found, err := s.supplierBuyerChain(ctx, tx, id)
	if err != nil {
		return "", err
	}
	// 读档口径保持原样：没有流水 = 审计链不完整，由调用方降级为 INCOMPLETE。
	if !found {
		return "", supply.ErrReadContract
	}
	return current, nil
}

// supplierBuyerChain 读最新归属（assignment_log 只追加，最新 = ORDER BY id DESC），
// 并逐条校验链条自洽。found=false 表示一条流水都没有——是否算错误由调用方决定：
// 读档算不完整，变更归属时则允许「首次补分配」。
func (s *SupplierStore) supplierBuyerChain(ctx context.Context, tx *sql.Tx, id string) (current string, found bool, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT old_staff_id::text,new_staff_id::text,changed_by::text FROM `+s.table("assignment_log")+` WHERE entity_type='supplier' AND entity_id=$1 AND field='buyer_id' ORDER BY id`, id)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		var old, next, changedBy sql.NullString
		if err := rows.Scan(&old, &next, &changedBy); err != nil {
			return "", false, err
		}
		if (current == "" && old.Valid) || (current != "" && (!old.Valid || old.String != current)) || !next.Valid || !changedBy.Valid || !modelIdentity(next.String) || !modelIdentity(changedBy.String) {
			return "", false, supply.ErrReadContract
		}
		current = next.String
		found = true
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return current, found, nil
}

// ListQualifications returns only display metadata and the presence of an
// attachment reference. The legacy file_ref may contain a storage path and is
// never returned by this method; downloads require a separate file provider.
func (s *SupplierStore) ListQualifications(ctx context.Context, supplierID string, query supply.SupplierQualificationQuery) (*supply.SupplierQualificationPage, error) {
	if s == nil || s.db == nil || !modelIdentity(supplierID) || query.Page < 1 || query.Size < 1 || query.Size > 100 || query.Page > math.MaxInt/query.Size {
		return nil, supply.ErrDependencyUnavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	metadataSupported, err := qualificationMetadataColumns(ctx, tx, s.schema)
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("supplier_qualification")+` WHERE supplier_id=$1`, supplierID).Scan(&total); err != nil {
		return nil, err
	}
	typeExpr, fromExpr, toExpr, reviewExpr, revisionExpr, createdByExpr := "NULL::text", "NULL::text", "NULL::text", "NULL::text", "NULL::bigint", "NULL::text"
	if metadataSupported {
		typeExpr, fromExpr, toExpr, reviewExpr, revisionExpr, createdByExpr = "qualification_type::text", "valid_from::text", "valid_to::text", "review_status::text", "revision::bigint", "created_by::text"
	}
	rows, err := tx.QueryContext(ctx, `SELECT id::text,supplier_id::text,name,(file_ref IS NOT NULL AND btrim(file_ref)<>'') AS has_attachment,file_ref,uploaded_at,`+typeExpr+`,`+fromExpr+`,`+toExpr+`,`+reviewExpr+`,`+revisionExpr+`,`+createdByExpr+` FROM `+s.table("supplier_qualification")+` WHERE supplier_id=$1 ORDER BY uploaded_at DESC,id DESC LIMIT $2 OFFSET $3`, supplierID, query.Size, (query.Page-1)*query.Size)
	if err != nil {
		return nil, err
	}
	result := &supply.SupplierQualificationPage{List: make([]supply.SupplierQualification, 0), Total: total, Page: query.Page, Size: query.Size, MetadataSupported: metadataSupported}
	for rows.Next() {
		var item supply.SupplierQualification
		var fileRef, qualificationType, validFrom, validTo, reviewStatus, createdBy sql.NullString
		var revision sql.NullInt64
		if err := rows.Scan(&item.ID, &item.SupplierID, &item.Name, &item.HasAttachment, &fileRef, &item.UploadedAt, &qualificationType, &validFrom, &validTo, &reviewStatus, &revision, &createdBy); err != nil {
			rows.Close()
			return nil, err
		}
		item.FileReference = fileRef.String
		item.QualificationType = qualificationType.String
		item.ValidFrom = qualificationDatePointer(validFrom)
		item.ValidTo = qualificationDatePointer(validTo)
		item.ReviewStatus = qualificationStringPointer(reviewStatus)
		item.CreatedBy = qualificationStringPointer(createdBy)
		if revision.Valid {
			if revision.Int64 < 1 || revision.Int64 > math.MaxInt32 {
				rows.Close()
				return nil, supply.ErrReadContract
			}
			value := uint64(revision.Int64)
			item.Revision = &value
		}
		result.List = append(result.List, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *SupplierStore) CreateQualification(ctx context.Context, meta supply.WriteMeta, supplierID, name, fileRef string, at time.Time) (*supply.SupplierQualification, error) {
	return s.createQualification(ctx, meta, supplierID, name, fileRef, nil, at)
}

func (s *SupplierStore) CreateQualificationWithMetadata(ctx context.Context, meta supply.WriteMeta, supplierID, name, fileRef string, details supply.SupplierQualificationMetadata, at time.Time) (*supply.SupplierQualification, error) {
	return s.createQualification(ctx, meta, supplierID, name, fileRef, &details, at)
}

// AuthorizeSupplierQualificationUpload performs a preflight ownership check
// before the domain service writes file bytes. The final write repeats this
// check under the supplier row lock in createQualification.
func (s *SupplierStore) AuthorizeSupplierQualificationUpload(ctx context.Context, meta supply.WriteMeta, supplierID string) error {
	if s == nil || s.resolve == nil || s.log == nil || !modelIdentity(meta.ActorID) || !modelIdentity(supplierID) {
		return supply.ErrDependencyUnavailable
	}
	tx, err := s.resolve(ctx)
	if err != nil {
		return mapSupplierStorageError(err)
	}
	if tx == nil {
		return supply.ErrDependencyUnavailable
	}
	return s.authorizeQualificationWrite(ctx, tx, meta, supplierID, false)
}

func (s *SupplierStore) authorizeQualificationOwner(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, supplierID string, lock bool) (*supply.Supplier, error) {
	profile, err := s.loadSupplier(ctx, tx, supplierID, lock)
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if profile.BuyerID != meta.ActorID && !meta.CanMaintain {
		return nil, supply.ErrForbidden
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+s.table("internal_staff")+` WHERE id=$1 AND status='ACTIVE')`, meta.ActorID).Scan(&active); err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if !active {
		return nil, supply.ErrForbidden
	}
	return profile, nil
}

func (s *SupplierStore) authorizeQualificationWrite(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, supplierID string, lock bool) error {
	profile, err := s.authorizeQualificationOwner(ctx, tx, meta, supplierID, lock)
	if err != nil {
		return err
	}
	if profile.Status != "ACTIVE" {
		return supply.ErrForbidden
	}
	return nil
}

func (s *SupplierStore) createQualification(ctx context.Context, meta supply.WriteMeta, supplierID, name, fileRef string, details *supply.SupplierQualificationMetadata, at time.Time) (*supply.SupplierQualification, error) {
	if s == nil || s.resolve == nil || s.log == nil || !modelIdentity(meta.ActorID) || !modelIdentity(supplierID) || strings.TrimSpace(name) == "" || !validSupplierQualificationFileRef(fileRef) || at.IsZero() {
		return nil, supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tx, err := s.resolve(ctx)
	if err != nil {
		return nil, err
	}
	if tx == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if err := s.authorizeQualificationWrite(ctx, tx, meta, supplierID, true); err != nil {
		return nil, err
	}
	if details != nil {
		ready, err := qualificationMetadataColumns(ctx, tx, s.schema)
		if err != nil {
			return nil, mapSupplierStorageError(err)
		}
		if !ready {
			return nil, supply.ErrDependencyUnavailable
		}
	} else {
		// Keep the legacy upload contract only while the target schema lacks the
		// complete metadata set. Once present, omitted fields must not create a
		// qualification that bypasses the required type/revision metadata.
		ready, err := qualificationMetadataColumns(ctx, tx, s.schema)
		if err != nil {
			return nil, mapSupplierStorageError(err)
		}
		if ready {
			return nil, supply.ErrQualificationMetadataRequired
		}
	}
	row := &supply.SupplierQualification{SupplierID: supplierID, Name: strings.TrimSpace(name), HasAttachment: true, CanDownload: true, FileReference: fileRef, UploadedAt: at.UTC().Truncate(time.Microsecond)}
	var after any = map[string]any{"supplier_id": supplierID, "name": row.Name, "has_attachment": true, "uploaded_at": row.UploadedAt}
	if details == nil {
		if err := tx.QueryRowContext(ctx, `INSERT INTO `+s.table("supplier_qualification")+` (supplier_id,name,file_ref,uploaded_at) VALUES($1,$2,$3,$4) RETURNING id::text`, supplierID, row.Name, fileRef, row.UploadedAt).Scan(&row.ID); err != nil {
			return nil, mapSupplierStorageError(err)
		}
	} else {
		if err := tx.QueryRowContext(ctx, `INSERT INTO `+s.table("supplier_qualification")+` (supplier_id,name,file_ref,uploaded_at,qualification_type,valid_from,valid_to,revision,created_by) VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::date,NULLIF($7,'')::date,1,$8) RETURNING id::text`, supplierID, row.Name, fileRef, row.UploadedAt, details.Type, details.ValidFrom, details.ValidTo, meta.ActorID).Scan(&row.ID); err != nil {
			return nil, mapSupplierStorageError(err)
		}
		revision := uint64(1)
		row.QualificationType, row.ValidFrom, row.ValidTo, row.Revision = details.Type, nullableQualificationDate(details.ValidFrom), nullableQualificationDate(details.ValidTo), &revision
		createdBy := meta.ActorID
		row.CreatedBy = &createdBy
		after = map[string]any{"supplier_id": supplierID, "name": row.Name, "qualification_type": details.Type, "valid_from": details.ValidFrom, "valid_to": details.ValidTo, "revision": "1", "created_by": meta.ActorID, "has_attachment": true, "uploaded_at": row.UploadedAt}
	}
	afterJSON, err := json.Marshal(after)
	if err != nil {
		return nil, err
	}
	if err := s.log(ctx, tx, ResourceStateLog{EntityType: "supplier_qualification", EntityID: row.ID, Action: "UPLOAD", ActorID: meta.ActorID, After: afterJSON, Reason: meta.Reason, RequestID: meta.RequestID, OccurredAt: row.UploadedAt}); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *SupplierStore) UpdateQualificationMetadata(ctx context.Context, meta supply.WriteMeta, supplierID, qualificationID string, expectedRevision uint64, name string, details supply.SupplierQualificationMetadata, at time.Time) (*supply.SupplierQualification, error) {
	if s == nil || s.resolve == nil || s.log == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	for _, field := range []struct{ name, value string }{
		{"actor_id", meta.ActorID}, {"supplier_id", supplierID}, {"qualification_id", qualificationID},
	} {
		if !modelIdentity(field.value) {
			return nil, &supply.FieldError{Path: field.name, Reason: "expected a positive bigint string"}
		}
	}
	if expectedRevision == 0 || expectedRevision >= math.MaxInt32 {
		return nil, &supply.FieldError{Path: "expected_revision", Reason: "expected a positive revision below the storage limit"}
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 128 || at.IsZero() {
		return nil, supply.ErrReadContract
	}
	tx, err := s.resolve(ctx)
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if tx == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if err := s.authorizeQualificationWrite(ctx, tx, meta, supplierID, true); err != nil {
		return nil, err
	}
	ready, err := qualificationMetadataColumns(ctx, tx, s.schema)
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if !ready {
		return nil, supply.ErrDependencyUnavailable
	}
	var before supply.SupplierQualification
	var fileRef, qualificationType, validFrom, validTo, reviewStatus, createdBy sql.NullString
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT id::text,supplier_id::text,name,file_ref,uploaded_at,qualification_type::text,valid_from::text,valid_to::text,review_status::text,revision::bigint,created_by::text FROM `+s.table("supplier_qualification")+` WHERE id=$1 AND supplier_id=$2 FOR UPDATE`, qualificationID, supplierID).Scan(&before.ID, &before.SupplierID, &before.Name, &fileRef, &before.UploadedAt, &qualificationType, &validFrom, &validTo, &reviewStatus, &revision, &createdBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if revision < 1 || revision > math.MaxInt32 {
		return nil, supply.ErrReadContract
	}
	if uint64(revision) != expectedRevision {
		return nil, supply.ErrRevisionConflict
	}
	updated, err := tx.ExecContext(ctx, `UPDATE `+s.table("supplier_qualification")+` SET name=$1,qualification_type=$2,valid_from=NULLIF($3,'')::date,valid_to=NULLIF($4,'')::date,revision=revision+1 WHERE id=$5 AND supplier_id=$6 AND revision=$7`, name, details.Type, details.ValidFrom, details.ValidTo, qualificationID, supplierID, int64(expectedRevision))
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	affected, err := updated.RowsAffected()
	if err != nil {
		return nil, mapSupplierStorageError(err)
	}
	if affected != 1 {
		return nil, supply.ErrRevisionConflict
	}
	row := &supply.SupplierQualification{ID: before.ID, SupplierID: before.SupplierID, Name: name, QualificationType: details.Type,
		ValidFrom: nullableQualificationDate(details.ValidFrom), ValidTo: nullableQualificationDate(details.ValidTo), HasAttachment: fileRef.Valid && strings.TrimSpace(fileRef.String) != "", FileReference: fileRef.String, UploadedAt: before.UploadedAt}
	newRevision := uint64(revision + 1)
	row.Revision = &newRevision
	if reviewStatus.Valid {
		row.ReviewStatus = &reviewStatus.String
	}
	if createdBy.Valid {
		row.CreatedBy = &createdBy.String
	}
	beforeJSON, err := json.Marshal(map[string]any{"supplier_id": supplierID, "name": before.Name, "qualification_type": qualificationType.String, "valid_from": validFrom.String, "valid_to": validTo.String, "revision": strconv.FormatInt(revision, 10), "created_by": createdBy.String, "has_attachment": row.HasAttachment})
	if err != nil {
		return nil, err
	}
	afterJSON, err := json.Marshal(map[string]any{"supplier_id": supplierID, "name": name, "qualification_type": details.Type, "valid_from": details.ValidFrom, "valid_to": details.ValidTo, "revision": strconv.FormatUint(newRevision, 10), "created_by": createdBy.String, "has_attachment": row.HasAttachment})
	if err != nil {
		return nil, err
	}
	if err := s.log(ctx, tx, ResourceStateLog{EntityType: "supplier_qualification", EntityID: row.ID, Action: "UPDATE", ActorID: meta.ActorID, Before: beforeJSON, After: afterJSON, Reason: meta.Reason, RequestID: meta.RequestID, OccurredAt: at.UTC().Truncate(time.Microsecond)}); err != nil {
		return nil, err
	}
	return row, nil
}

func qualificationMetadataColumns(ctx context.Context, query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, schema string) (bool, error) {
	var supported bool
	err := query.QueryRowContext(ctx, `SELECT count(*) = 6
FROM information_schema.columns
WHERE table_schema=$1 AND table_name='supplier_qualification'
  AND (
    (column_name='qualification_type' AND data_type IN ('character varying','text') AND is_nullable='YES') OR
    (column_name='valid_from' AND data_type='date' AND is_nullable='YES') OR
    (column_name='valid_to' AND data_type='date' AND is_nullable='YES') OR
    (column_name='review_status' AND data_type IN ('character varying','text') AND is_nullable='YES') OR
    (column_name='revision' AND data_type IN ('integer','bigint') AND is_nullable='NO') OR
    (column_name='created_by' AND data_type='bigint' AND is_nullable='YES')
  )`, schema).Scan(&supported)
	return supported, err
}

func qualificationStringPointer(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func qualificationDatePointer(value sql.NullString) *string {
	if !value.Valid || strings.TrimSpace(value.String) == "" {
		return nil
	}
	result := value.String
	return &result
}

func nullableQualificationDate(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	result := strings.TrimSpace(value)
	return &result
}

func (s *SupplierStore) QualificationFileReference(ctx context.Context, actorID, supplierID, qualificationID string) (string, string, error) {
	if s == nil || s.db == nil || !modelIdentity(actorID) || !modelIdentity(supplierID) || !modelIdentity(qualificationID) {
		return "", "", supply.ErrDependencyUnavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if _, err := s.authorizeQualificationOwner(ctx, tx, supply.WriteMeta{ActorID: actorID}, supplierID, false); err != nil {
		return "", "", err
	}
	var fileRef sql.NullString
	var name string
	err = tx.QueryRowContext(ctx, `SELECT file_ref,name FROM `+s.table("supplier_qualification")+` WHERE supplier_id=$1 AND id=$2`, supplierID, qualificationID).Scan(&fileRef, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", supply.ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return fileRef.String, name, nil
}

func validSupplierQualificationFileRef(value string) bool {
	if len(value) != len("squal:v1:")+32 || !strings.HasPrefix(value, "squal:v1:") {
		return false
	}
	for _, char := range value[len("squal:v1:"):] {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}
