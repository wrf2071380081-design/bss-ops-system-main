package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"log"
	"math"
	"model_bss/internal/domain/supply"
	appdb "model_bss/internal/infra/db"
	"reflect"
	"regexp"
	"strconv"
	"time"
)

type ModelTxResolver func(context.Context) (*sql.Tx, error)
type ModelLogAppender func(context.Context, *sql.Tx, supply.ModelOperation) error

// GORMModelTxFromContext adapts the public idempotency middleware's GORM
// transaction to the native SQL transaction used by supply repositories.
// Missing or non-SQL transaction contexts fail closed so model writes cannot
// escape the request's shared commit/rollback boundary.
func GORMModelTxFromContext(ctx context.Context) (*sql.Tx, error) {
	if ctx == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	gormTx := appdb.FromContext(ctx)
	if gormTx == nil || gormTx.Statement == nil || gormTx.Statement.ConnPool == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	tx, ok := gormTx.Statement.ConnPool.(*sql.Tx)
	if !ok || tx == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	return tx, nil
}

type ModelUnitOfWork struct {
	schema  string
	resolve ModelTxResolver
	log     ModelLogAppender
}

var modelSchemaName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
var _ supply.ModelUnitOfWork = (*ModelUnitOfWork)(nil)

func NewModelUnitOfWork(schema string, resolve ModelTxResolver, log ModelLogAppender) (*ModelUnitOfWork, error) {
	if !modelSchemaName.MatchString(schema) {
		return nil, mappingError("schema")
	}
	return &ModelUnitOfWork{schema: schema, resolve: resolve, log: log}, nil
}

// Within only joins the caller transaction. The caller owns rollback on any
// error and must commit before publishing a model or idempotent response.
func (w *ModelUnitOfWork) Within(ctx context.Context, run func(supply.ModelTransaction) error) error {
	if w == nil || w.resolve == nil || w.log == nil || run == nil {
		return supply.ErrDependencyUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := w.resolve(ctx)
	if err != nil {
		return err
	}
	if tx == nil {
		return supply.ErrDependencyUnavailable
	}
	return run(&modelWriteTransaction{tx: tx, schema: w.schema, log: w.log})
}

type modelWriteTransaction struct {
	tx     *sql.Tx
	schema string
	log    ModelLogAppender
}

var _ supply.ModelTransaction = (*modelWriteTransaction)(nil)

func (w *modelWriteTransaction) table(name string) string { return `"` + w.schema + `"."` + name + `"` }
func modelIdentity(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}
func (w *modelWriteTransaction) NextID(ctx context.Context) (string, error) {
	var id string
	err := w.tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence($1,'id'))::text`, w.table("standard_model")).Scan(&id)
	if err != nil {
		return "", err
	}
	if !modelIdentity(id) {
		return "", supply.ErrReadContract
	}
	return id, nil
}
func (w *modelWriteTransaction) GetForUpdate(ctx context.Context, id string) (*supply.StandardModel, error) {
	if !modelIdentity(id) {
		return nil, mappingError("id")
	}
	// Acquire the current row first. A fresh statement then sees the version
	// committed by a previous lock holder under READ COMMITTED.
	var locked string
	if err := w.tx.QueryRowContext(ctx, `SELECT id::text FROM `+w.table("standard_model")+` WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, supply.ErrNotFound
		}
		return nil, err
	}
	return scanStandardModel(w.tx.QueryRowContext(ctx, `SELECT `+modelProjection(w.table("standard_model_version"))+` FROM `+w.table("standard_model")+` m WHERE m.id=$1`, id))
}

func modelVersionValue(table, expression string) string {
	return `(SELECT ` + expression + ` FROM ` + table + ` v WHERE v.standard_model_id=m.id ORDER BY v.version_no DESC,v.id DESC LIMIT 1)`
}
func modelProjection(versions string) string {
	return `m.id::text,m.status,m.created_at,m.updated_at,
 m.company,m.name,m.official_id,m.model_type,to_json(m.input_modalities),to_json(m.output_modalities),m.capacity,m.abilities,m.price_items,m.api_access,m.lifecycle,m.sources,m.checked_at,m.series,` + modelVersionValue(versions, "v.version_no") + `,` + modelVersionValue(versions, "v.snapshot")
}

// rawModelRow 是列表投影未经解析的原始值。Scan 只做类型映射、不做契约校验，
// 所以单行数据不合契约时，仍能拿到可展示的平面列（名称/公司/类型/状态）用于降级展示。
type rawModelRow struct {
	id, status           string
	createdAt, updatedAt time.Time
	row                  ModelDataRow
	inputs, outputs      []byte
	version              sql.NullInt64
	series               sql.NullString
	snapshot             []byte
}

func scanRawModel(source interface{ Scan(...any) error }) (rawModelRow, error) {
	var raw rawModelRow
	err := source.Scan(&raw.id, &raw.status, &raw.createdAt, &raw.updatedAt,
		&raw.row.Company, &raw.row.Name, &raw.row.OfficialID, &raw.row.ModelType, &raw.inputs, &raw.outputs, &raw.row.Capacity, &raw.row.Abilities, &raw.row.PriceItems, &raw.row.APIAccess, &raw.row.Lifecycle, &raw.row.Sources, &raw.row.CheckedAt, &raw.series, &raw.version, &raw.snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return raw, supply.ErrNotFound
	}
	return raw, err
}

// model 把原始行解析成领域模型，校验分两级（2026-12-07 事故后调整）。
//
// **严格拦截**只留给「结构真坏」：快照 JSON 解不开、缺 model.id/version_no、
// 平面列字段类型不对、违反领域不变量（NewStandardModel 失败）。这类行确实读不出
// 可用内容，继续降级是对的。
//
// **不再拒绝**的三类「无害差异」（它们曾经把 152 个模型全判成「资料异常」）：
//   - status：状态是**行级当前值**，快照里的那份可能落后；筛选/排序也按表列走，直接用列值；
//   - created_at / updated_at：同理，时间戳以表列为准（快照里的时间只是写入那一刻）；
//   - Data 与平面列的差异：按产品口径（01 §51/§55/§67「缺失据实标注、留空，保留有效旧值」）
//     继续返回快照值，只记一条 warn 便于定位漂移来源。
//
// 调用方仍按返回值分派：严格读取（单条/写前锁）拿错误，列表走 entry() 单行降级。
func (raw rawModelRow) model() (*supply.StandardModel, error) {
	row := raw.row
	if !raw.version.Valid || raw.version.Int64 <= 0 {
		return nil, supply.ErrReadContract
	}
	m, err := decodeModelSnapshot(raw.snapshot, raw.id, uint64(raw.version.Int64))
	if err != nil {
		return nil, err
	}
	m.Series = raw.series.String
	if row.InputModalities, err = modelModalities(raw.inputs, "input_modalities"); err != nil {
		return nil, err
	}
	if row.OutputModalities, err = modelModalities(raw.outputs, "output_modalities"); err != nil {
		return nil, err
	}
	data, err := row.DomainData()
	if err != nil {
		return nil, err
	}
	// JSONB arrays decode empty lists as non-nil slices. Restore the domain's
	// canonical form so re-saving unchanged data remains an actual NOOP.
	canonical, err := supply.NewStandardModel(m.ID, m.MaintainerID, data, m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	// 状态与时间戳以**表列**为准：它们是行的当前事实，快照只是写入那一刻的副本。
	m.Status = raw.status
	m.CreatedAt = raw.createdAt.UTC().Truncate(time.Microsecond)
	m.UpdatedAt = raw.updatedAt.UTC().Truncate(time.Microsecond)
	// 快照与平面列不一致不再判死：快照是历史版本，平面列可能被后续维护改过。
	// 返回快照值（尊重写入时的完整快照），同时留一条 warn 供排查漂移来源。
	// canonical 仍然要算——它的作用从「判定拒绝」变成「发现差异」。
	if !reflect.DeepEqual(m.Data, canonical.Data) {
		log.Printf("standard model snapshot drift: model_id=%s fields=%v", m.ID, diffModelDataKeys(canonical.Data, m.Data))
	}
	return m, nil
}

// diffModelDataKeys 只给出「哪些字段漂移」，不做元素级 diff：
// 排查时要的是「上下文长度变了」而不是逐条 JSON 路径，后者噪声大且不稳定。
func diffModelDataKeys(left, right supply.ModelData) []string {
	lv, rv := reflect.ValueOf(left), reflect.ValueOf(right)
	keys := make([]string, 0, 4)
	for i := 0; i < lv.NumField(); i++ {
		if !reflect.DeepEqual(lv.Field(i).Interface(), rv.Field(i).Interface()) {
			keys = append(keys, lv.Type().Field(i).Name)
		}
	}
	return keys
}

// entry 把原始行转成列表中的一行：解析成功就是完整模型，失败就降级成占位行，
// 让这一行显示「资料异常」，而不是把整页打掉（2026-11-25）。
func (raw rawModelRow) entry() supply.ModelEntry {
	m, err := raw.model()
	if err == nil {
		return supply.ModelEntry{Model: m}
	}
	// 降级原因只进日志、不进界面（界面用固定文案），排查时必须能看到真实 err。
	log.Printf("standard model degraded: model_id=%s reason=%v", raw.id, err)
	failure := &supply.ModelFailure{
		ID: raw.id, Name: raw.row.Name, Company: raw.row.Company, ModelType: raw.row.ModelType,
		Status: raw.status, UpdatedAt: raw.updatedAt, Reason: err.Error(),
		OfficialID: raw.row.OfficialID, Series: raw.series.String,
	}
	// 来源是平面列上的 JSONB，与快照无关：降级也带出去，保证官方文档可跳转。
	if len(raw.row.Sources) > 0 {
		var sources []supply.Source
		if json.Unmarshal(raw.row.Sources, &sources) == nil {
			failure.Sources = sources
		}
	}
	return supply.ModelEntry{Failure: failure}
}

// scanStandardModel 是严格版本：单条读取与写前加锁用它，一行不合格就是错误。
func scanStandardModel(source interface{ Scan(...any) error }) (*supply.StandardModel, error) {
	raw, err := scanRawModel(source)
	if err != nil {
		return nil, err
	}
	return raw.model()
}
func validateStoredModel(m *supply.StandardModel) error {
	if m == nil || !modelIdentity(m.ID) || !modelIdentity(m.MaintainerID) || m.Revision == 0 || m.Revision > math.MaxInt64 || m.VersionNo == 0 || m.VersionNo > m.Revision || m.CreatedAt.IsZero() || m.UpdatedAt.Before(m.CreatedAt) {
		return supply.ErrReadContract
	}
	if m.Status != "ACTIVE" && m.Status != "INACTIVE" {
		return supply.ErrReadContract
	}
	// Domain validation permits incomplete drafts but rejects illegal supplied
	// values. Never reconstruct ownership or verification from missing columns.
	if _, err := supply.NewStandardModel(m.ID, m.MaintainerID, m.Data, m.UpdatedAt); err != nil {
		return err
	}
	switch m.VerifyStatus {
	case "VERIFIED":
		if !modelIdentity(m.CheckedBy) || m.Data.CheckedAt == "" || len(m.MissingFields()) != 0 {
			return supply.ErrReadContract
		}
	case "INCOMPLETE":
		if m.CheckedBy != "" || len(m.MissingFields()) == 0 {
			return supply.ErrReadContract
		}
	case "UNVERIFIED":
		if m.CheckedBy != "" || len(m.MissingFields()) != 0 {
			return supply.ErrReadContract
		}
	default:
		return supply.ErrReadContract
	}
	return nil
}
func modelWriteValues(m *supply.StandardModel) ([]any, error) {
	if err := validateStoredModel(m); err != nil {
		return nil, err
	}
	row, err := EncodeModelData(m.Data)
	if err != nil {
		return nil, err
	}
	return []any{m.ID, m.MaintainerID, m.Status, m.CreatedAt, m.UpdatedAt,
		row.Company, row.Name, row.OfficialID, row.ModelType, row.InputModalities, row.OutputModalities, string(row.Capacity), string(row.Abilities), string(row.PriceItems), string(row.APIAccess), string(row.Lifecycle), string(row.Sources), row.CheckedAt}, nil
}
func modelUniqueError(err error, conflict error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return conflict
	}
	return err
}
func (w *modelWriteTransaction) Create(ctx context.Context, m *supply.StandardModel) error {
	values, err := modelWriteValues(m)
	if err != nil {
		return err
	}
	if m.Revision != 1 || m.VersionNo != 1 {
		return supply.ErrReadContract
	}
	_, err = w.tx.ExecContext(ctx, `INSERT INTO `+w.table("standard_model")+` (id,created_by,updated_by,status,created_at,updated_at,
 company,name,official_id,model_type,input_modalities,output_modalities,capacity,abilities,price_items,api_access,lifecycle,sources,checked_at)
 OVERRIDING SYSTEM VALUE VALUES($1,$2,$2,$3,$4,$5,$6,$7,$8,$9,$10::text[],$11::text[],$12::jsonb,$13::jsonb,$14::jsonb,$15::jsonb,$16::jsonb,$17::jsonb,$18)`, values...)
	return modelUniqueError(err, supply.ErrIdentityConflict)
}
func (w *modelWriteTransaction) Update(ctx context.Context, m *supply.StandardModel, expected uint64) error {
	values, err := modelWriteValues(m)
	if err != nil {
		return err
	}
	if expected == 0 || expected >= math.MaxInt64 || m.Revision != expected+1 {
		return supply.ErrRevisionConflict
	}
	current, err := w.GetForUpdate(ctx, m.ID)
	if err != nil {
		return err
	}
	if current.Revision != expected || current.MaintainerID != m.MaintainerID || m.VersionNo != current.VersionNo+1 {
		return supply.ErrRevisionConflict
	}
	// The row lock plus the current snapshot revision above is the CAS boundary.
	// Snapshot timestamps retain Go nanoseconds, while PostgreSQL timestamptz
	// stores microseconds; comparing the snapshot timestamp to the row would
	// reject valid writes after a create on most clocks.
	updateValues := make([]any, 0, len(values)-1)
	updateValues = append(updateValues, values[:3]...)
	updateValues = append(updateValues, values[4:]...)
	result, err := w.tx.ExecContext(ctx, `UPDATE `+w.table("standard_model")+` SET status=$3,updated_at=$4,updated_by=$2,
 company=$5,name=$6,official_id=$7,model_type=$8,input_modalities=$9::text[],output_modalities=$10::text[],capacity=$11::jsonb,abilities=$12::jsonb,price_items=$13::jsonb,api_access=$14::jsonb,lifecycle=$15::jsonb,sources=$16::jsonb,checked_at=$17
 WHERE id=$1`, updateValues...)
	if err != nil {
		return modelUniqueError(err, supply.ErrIdentityConflict)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return supply.ErrRevisionConflict
	}
	return nil
}
func (w *modelWriteTransaction) AppendVersion(ctx context.Context, m *supply.StandardModel) error {
	if err := validateStoredModel(m); err != nil {
		return err
	}
	if m.VersionNo > math.MaxInt32 {
		return &supply.FieldError{Path: "version_no", Reason: "exceeds schema34 integer range"}
	}
	raw, err := json.Marshal(struct {
		Contract      string                `json:"contract"`
		SchemaVersion int                   `json:"schema_version"`
		Model         *supply.StandardModel `json:"model"`
	}{"supply.standard_model", 1, m})
	if err != nil {
		return err
	}
	_, err = w.tx.ExecContext(ctx, `INSERT INTO `+w.table("standard_model_version")+` (standard_model_id,version_no,snapshot,checked_at,created_at) VALUES($1,$2,$3::jsonb,$4,$5)`, m.ID, m.VersionNo, string(raw), nullableModelDate(m.Data.CheckedAt), m.UpdatedAt)
	return modelUniqueError(err, supply.ErrRevisionConflict)
}
func nullableModelDate(value string) any {
	if value == "" {
		return nil
	}
	return value
}
func (w *modelWriteTransaction) AppendOperation(ctx context.Context, op supply.ModelOperation) error {
	if op.EntityType != "standard_model" || !modelIdentity(op.EntityID) || !modelIdentity(op.ActorID) || op.After == nil || op.After.ID != op.EntityID {
		return supply.ErrReadContract
	}
	return w.log(ctx, w.tx, op)
}

// AppendModelOperationLog maps the typed F1 operation to the shared public
// operation_log table using the caller's transaction. It does not create a
// second audit store or commit independently.
func AppendModelOperationLog(ctx context.Context, tx *sql.Tx, op supply.ModelOperation) error {
	if ctx == nil {
		return supply.ErrReadContract
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if tx == nil || op.EntityType != "standard_model" || !modelIdentity(op.EntityID) || !modelIdentity(op.ActorID) || op.Action == "" || op.After == nil || op.After.ID != op.EntityID || op.OccurredAt.IsZero() {
		return supply.ErrReadContract
	}
	if err := validateStoredModel(op.After); err != nil {
		return err
	}
	var before any
	if op.Before != nil {
		if op.Before.ID != op.EntityID {
			return supply.ErrReadContract
		}
		if err := validateStoredModel(op.Before); err != nil {
			return err
		}
		encoded, err := json.Marshal(op.Before)
		if err != nil {
			return err
		}
		before = string(encoded)
	}
	after, err := json.Marshal(op.After)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO operation_log(entity_type,entity_id,action,operator_id,operator_name_snapshot,"before","after",reason,request_id,created_at)
 VALUES($1,$2,$3,$4,(SELECT name FROM public.internal_staff WHERE id=$4),$5::jsonb,$6::jsonb,$7,$8,$9)`, op.EntityType, op.EntityID, op.Action, op.ActorID, before, string(after), op.Reason, op.RequestID, op.OccurredAt.UTC())
	return err
}
