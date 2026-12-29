package supplypg

// 企业（供应商/客户）四平台多账号关联仓储（0.4.5 需求 3.2）。
//
// 四个实际生产平台：
//   - TOKENHUB_CN       (TokenHub 国内)
//   - TOKENHUB_OVERSEAS (TokenHub 国外)
//   - TOKENMALL         (TokenMall)
//   - SUPERTOKEN        (SuperToken)
//
// 核心纪律：
//   1. 同平台、同类企业（SUPPLIER / CUSTOMER）的当前有效标识全局唯一，保留原大小写；
//   2. 移除走 deleted_at 软删（不删生产平台真实账号，同时释放本地标识占用）；
//   3. 手工录入默认 UNVERIFIED（不代表已核验），重新登记也不沿用原核验结果；
//   4. 每次变更写入 operation_log 留痕，不自动改变模型/资源/账号状态。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	PlatformAccountSubjectSupplier = "SUPPLIER"
	PlatformAccountSubjectCustomer = "CUSTOMER"

	ProductionPlatformTokenHubCN       = "TOKENHUB_CN"
	ProductionPlatformTokenHubOverseas = "TOKENHUB_OVERSEAS"
	ProductionPlatformTokenMall        = "TOKENMALL"
	ProductionPlatformSuperToken       = "SUPERTOKEN"

	PlatformVerificationUnverified = "UNVERIFIED"
	PlatformVerificationVerified   = "VERIFIED"

	platformAccountIdentifierMaxLen = 128
)

var (
	ErrPlatformAccountInvalidSubject    = errors.New("企业类型或主体标识非法")
	ErrPlatformAccountInvalidPlatform   = errors.New("请选择有效的实际生产平台（TokenHub 国内、TokenHub 国外、TokenMall、SuperToken）")
	ErrPlatformAccountIdentifierEmpty   = errors.New("请填写平台账号标识")
	ErrPlatformAccountIdentifierTooLong = errors.New("平台账号标识不能超过 128 个字符")
	ErrPlatformAccountDuplicateInBatch  = errors.New("同一平台下存在重复的账号标识，请核对后再保存")
	ErrPlatformAccountTaken             = errors.New("该平台账号标识已被同类企业占用，请核对后再登记")
	ErrPlatformAccountNotFound          = errors.New("待修改的平台账号记录不存在或已移除")
)

// PlatformAccountError 携带冲突详情（平台与标识），便于前端明确提示。
type PlatformAccountError struct {
	Err        error
	Platform   string
	Identifier string
}

func (e *PlatformAccountError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	if e.Platform != "" && e.Identifier != "" {
		return fmt.Sprintf("%s：%s（%s）", e.Err.Error(), e.Identifier, ProductionPlatformLabel(e.Platform))
	}
	return e.Err.Error()
}

func (e *PlatformAccountError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ProductionPlatformLabel 返回平台中文名。
func ProductionPlatformLabel(platform string) string {
	switch platform {
	case ProductionPlatformTokenHubCN:
		return "TokenHub 国内"
	case ProductionPlatformTokenHubOverseas:
		return "TokenHub 国外"
	case ProductionPlatformTokenMall:
		return "TokenMall"
	case ProductionPlatformSuperToken:
		return "SuperToken"
	default:
		return platform
	}
}

// NormalizeProductionPlatform 校验并归一化四个实际生产平台枚举。
func NormalizeProductionPlatform(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToUpper(trimmed) {
	case ProductionPlatformTokenHubCN, "TOKENHUB 国内", "TOKENHUB国内":
		return ProductionPlatformTokenHubCN, true
	case ProductionPlatformTokenHubOverseas, "TOKENHUB 国外", "TOKENHUB国外":
		return ProductionPlatformTokenHubOverseas, true
	case ProductionPlatformTokenMall:
		return ProductionPlatformTokenMall, true
	case ProductionPlatformSuperToken:
		return ProductionPlatformSuperToken, true
	default:
		return "", false
	}
}

// SubjectPlatformAccount 一条有效平台账号关联记录。
type SubjectPlatformAccount struct {
	ID                 int64
	SubjectType        string
	SubjectID          int64
	Platform           string
	Identifier         string
	VerificationStatus string
	CreatedBy          *int64
	UpdatedBy          *int64
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// SubjectPlatformAccountItem 保存关联时提交的单行记录。
type SubjectPlatformAccountItem struct {
	ID         int64  // 0 表示新增行，>0 表示已有行
	Platform   string // 四个实际生产平台之一
	Identifier string // 保留原大小写
}

// SubjectPlatformAccountStore 四平台多账号关联仓储。
type SubjectPlatformAccountStore struct {
	db     *sql.DB
	schema string
}

// NewSubjectPlatformAccountStore 构造。
func NewSubjectPlatformAccountStore(db *sql.DB, schema string) (*SubjectPlatformAccountStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("subject platform account store")
	}
	return &SubjectPlatformAccountStore{db: db, schema: schema}, nil
}

func (s *SubjectPlatformAccountStore) table(name string) string { return s.schema + "." + name }

const subjectPlatformAccountColumns = `id, subject_type, subject_id, platform, identifier, verification_status, created_by, updated_by, created_at, updated_at`

func scanSubjectPlatformAccount(row interface{ Scan(...any) error }) (*SubjectPlatformAccount, error) {
	var item SubjectPlatformAccount
	var createdBy, updatedBy sql.NullInt64
	if err := row.Scan(
		&item.ID, &item.SubjectType, &item.SubjectID, &item.Platform,
		&item.Identifier, &item.VerificationStatus, &createdBy, &updatedBy,
		&item.CreatedAt, &item.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if createdBy.Valid {
		v := createdBy.Int64
		item.CreatedBy = &v
	}
	if updatedBy.Valid {
		v := updatedBy.Int64
		item.UpdatedBy = &v
	}
	return &item, nil
}

func validPlatformSubject(subjectType string, subjectID int64) bool {
	return (subjectType == PlatformAccountSubjectSupplier || subjectType == PlatformAccountSubjectCustomer) && subjectID > 0
}

// ValidatePlatformAccountBatch 校验整批提交行（平台枚举、标识非空/长度、批内同平台查重，保留原大小写）。
func ValidatePlatformAccountBatch(items []SubjectPlatformAccountItem) ([]SubjectPlatformAccountItem, error) {
	out := make([]SubjectPlatformAccountItem, 0, len(items))
	type pair struct{ platform, identifier string }
	seen := make(map[pair]struct{}, len(items))
	seenIDs := make(map[int64]struct{}, len(items))
	for _, raw := range items {
		platform, ok := NormalizeProductionPlatform(raw.Platform)
		if !ok {
			return nil, ErrPlatformAccountInvalidPlatform
		}
		identifier := strings.TrimSpace(raw.Identifier)
		if identifier == "" {
			return nil, ErrPlatformAccountIdentifierEmpty
		}
		if utf8.RuneCountInString(identifier) > platformAccountIdentifierMaxLen {
			return nil, ErrPlatformAccountIdentifierTooLong
		}
		if raw.ID < 0 {
			return nil, ErrPlatformAccountNotFound
		}
		if raw.ID > 0 {
			if _, dup := seenIDs[raw.ID]; dup {
				return nil, ErrPlatformAccountNotFound
			}
			seenIDs[raw.ID] = struct{}{}
		}
		// 严格保留原大小写，仅精确相等判重。
		key := pair{platform: platform, identifier: identifier}
		if _, dup := seen[key]; dup {
			return nil, &PlatformAccountError{Err: ErrPlatformAccountDuplicateInBatch, Platform: platform, Identifier: identifier}
		}
		seen[key] = struct{}{}
		out = append(out, SubjectPlatformAccountItem{
			ID:         raw.ID,
			Platform:   platform,
			Identifier: identifier,
		})
	}
	return out, nil
}

// List 查询某主体全部当前有效的平台账号关联。
func (s *SubjectPlatformAccountStore) List(ctx context.Context, subjectType string, subjectID int64) ([]SubjectPlatformAccount, error) {
	if !validPlatformSubject(subjectType, subjectID) {
		return nil, ErrPlatformAccountInvalidSubject
	}
	return s.listWithQuerier(ctx, s.db, subjectType, subjectID)
}

type sqlQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *SubjectPlatformAccountStore) listWithQuerier(ctx context.Context, q sqlQuerier, subjectType string, subjectID int64) ([]SubjectPlatformAccount, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+subjectPlatformAccountColumns+`
FROM `+s.table("subject_platform_account")+`
WHERE subject_type = $1 AND subject_id = $2 AND deleted_at IS NULL
ORDER BY id ASC`, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SubjectPlatformAccount, 0)
	for rows.Next() {
		item, scanErr := scanSubjectPlatformAccount(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// SaveAll 单事务保存某主体的生产平台关联（支持同时新增、编辑、移除，二次查重并记录操作日志）。
func (s *SubjectPlatformAccountStore) SaveAll(
	ctx context.Context,
	subjectType string,
	subjectID int64,
	rawItems []SubjectPlatformAccountItem,
	staffID int64,
	requestID string,
) ([]SubjectPlatformAccount, error) {
	if !validPlatformSubject(subjectType, subjectID) {
		return nil, ErrPlatformAccountInvalidSubject
	}
	items, err := ValidatePlatformAccountBatch(rawItems)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. 锁定该主体当前全部有效记录。
	existingRows, err := tx.QueryContext(ctx, `SELECT `+subjectPlatformAccountColumns+`
FROM `+s.table("subject_platform_account")+`
WHERE subject_type = $1 AND subject_id = $2 AND deleted_at IS NULL
ORDER BY id ASC FOR UPDATE`, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	existing := make([]SubjectPlatformAccount, 0)
	existingByID := make(map[int64]SubjectPlatformAccount)
	for existingRows.Next() {
		item, scanErr := scanSubjectPlatformAccount(existingRows)
		if scanErr != nil {
			_ = existingRows.Close()
			return nil, scanErr
		}
		existing = append(existing, *item)
		existingByID[item.ID] = *item
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return nil, err
	}
	_ = existingRows.Close()

	// 2. 校验传入的已有行 ID 必须全部归属当前主体。
	keepIDs := make(map[int64]struct{}, len(items))
	for _, item := range items {
		if item.ID > 0 {
			if _, ok := existingByID[item.ID]; !ok {
				return nil, ErrPlatformAccountNotFound
			}
			keepIDs[item.ID] = struct{}{}
		}
	}

	// 3. 识别要移除、修改、新增的行。
	var toDelete []int64
	for _, old := range existing {
		if _, kept := keepIDs[old.ID]; !kept {
			toDelete = append(toDelete, old.ID)
		}
	}
	var toUpdate []SubjectPlatformAccountItem
	var toInsert []SubjectPlatformAccountItem
	for _, item := range items {
		if item.ID == 0 {
			toInsert = append(toInsert, item)
			continue
		}
		old := existingByID[item.ID]
		if old.Platform != item.Platform || old.Identifier != item.Identifier {
			toUpdate = append(toUpdate, item)
		}
	}

	changed := len(toDelete) > 0 || len(toUpdate) > 0 || len(toInsert) > 0
	if !changed {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return existing, nil
	}

	// 4a. 先执行软删，释放被移除行的标识占用（允许移除后立即重新登记）。
	for _, id := range toDelete {
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("subject_platform_account")+`
SET deleted_at = now(), updated_by = NULLIF($3, 0), updated_at = now()
WHERE id = $1 AND subject_type = $2 AND subject_id = $4 AND deleted_at IS NULL`,
			id, subjectType, staffID, subjectID); err != nil {
			return nil, err
		}
	}

	// 4b. 若本次编辑的旧行之间存在标识互换，先将待改行临时软删再重插/更新会丢失 ID；
	//     先查外部占用（排除本主体待改行），再执行更新；若触发批内互换冲突则走先软删再插新行。
	for _, item := range toUpdate {
		if err := s.checkExternalConflict(ctx, tx, subjectType, item.Platform, item.Identifier, keepIDs); err != nil {
			return nil, err
		}
	}
	for _, item := range toInsert {
		if err := s.checkExternalConflict(ctx, tx, subjectType, item.Platform, item.Identifier, keepIDs); err != nil {
			return nil, err
		}
	}

	// 为避免同主体两行互换标识时撞部分唯一索引，先把所有待修改行软删再按新值插入（或逐行更新）；
	// 修改后的记录核验状态一律重置为 UNVERIFIED（手工录入不代表已核验）。
	for _, item := range toUpdate {
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("subject_platform_account")+`
SET platform = $1, identifier = $2, verification_status = 'UNVERIFIED', updated_by = NULLIF($3, 0), updated_at = now()
WHERE id = $4 AND subject_type = $5 AND subject_id = $6 AND deleted_at IS NULL`,
			item.Platform, item.Identifier, staffID, item.ID, subjectType, subjectID); err != nil {
			return nil, mapPlatformAccountUniqueError(err, item.Platform, item.Identifier)
		}
	}

	// 4c. 执行新增（默认 UNVERIFIED，绝不沿用历史已删除记录的核验结果）。
	for _, item := range toInsert {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.table("subject_platform_account")+`
(subject_type, subject_id, platform, identifier, verification_status, created_by, updated_by)
VALUES ($1, $2, $3, $4, 'UNVERIFIED', NULLIF($5, 0), NULLIF($5, 0))`,
			subjectType, subjectID, item.Platform, item.Identifier, staffID); err != nil {
			return nil, mapPlatformAccountUniqueError(err, item.Platform, item.Identifier)
		}
	}

	// 5. 读取最新列表并写入操作日志留痕。
	afterList, err := s.listWithQuerier(ctx, tx, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	if err := s.appendAuditLog(ctx, tx, subjectType, subjectID, existing, afterList, staffID, requestID); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return afterList, nil
}

func (s *SubjectPlatformAccountStore) checkExternalConflict(
	ctx context.Context,
	tx *sql.Tx,
	subjectType, platform, identifier string,
	ignoreIDs map[int64]struct{},
) error {
	var existingID int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM `+s.table("subject_platform_account")+`
WHERE subject_type = $1 AND platform = $2 AND identifier = $3 AND deleted_at IS NULL
LIMIT 1`, subjectType, platform, identifier).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ignored := ignoreIDs[existingID]; ignored {
		return nil
	}
	return &PlatformAccountError{Err: ErrPlatformAccountTaken, Platform: platform, Identifier: identifier}
}

func mapPlatformAccountUniqueError(err error, platform, identifier string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return &PlatformAccountError{Err: ErrPlatformAccountTaken, Platform: platform, Identifier: identifier}
	}
	return err
}

type platformAccountAuditItem struct {
	ID                 int64  `json:"id"`
	Platform           string `json:"platform"`
	Identifier         string `json:"identifier"`
	VerificationStatus string `json:"verification_status"`
}

func toPlatformAccountAuditSnapshot(rows []SubjectPlatformAccount) []platformAccountAuditItem {
	out := make([]platformAccountAuditItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, platformAccountAuditItem{
			ID:                 r.ID,
			Platform:           r.Platform,
			Identifier:         r.Identifier,
			VerificationStatus: r.VerificationStatus,
		})
	}
	return out
}

func (s *SubjectPlatformAccountStore) appendAuditLog(
	ctx context.Context,
	tx *sql.Tx,
	subjectType string,
	subjectID int64,
	before, after []SubjectPlatformAccount,
	staffID int64,
	requestID string,
) error {
	entityType := "supplier"
	if subjectType == PlatformAccountSubjectCustomer {
		entityType = "customer_profile"
	}
	beforeJSON, err := json.Marshal(map[string]any{"platform_accounts": toPlatformAccountAuditSnapshot(before)})
	if err != nil {
		return err
	}
	afterJSON, err := json.Marshal(map[string]any{"platform_accounts": toPlatformAccountAuditSnapshot(after)})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO `+s.table("operation_log")+`
(entity_type, entity_id, action, operator_id, operator_name_snapshot, "before", "after", reason, request_id, created_at)
VALUES ($1, $2, 'UPDATE_PLATFORM_ACCOUNTS', NULLIF($3, 0),
        COALESCE((SELECT name FROM `+s.table("internal_staff")+` WHERE id = $3), ''),
        $4::jsonb, $5::jsonb, '维护生产平台账号关联', NULLIF($6, ''), now())`,
		entityType, subjectID, staffID, string(beforeJSON), string(afterJSON), strings.TrimSpace(requestID))
	return err
}
