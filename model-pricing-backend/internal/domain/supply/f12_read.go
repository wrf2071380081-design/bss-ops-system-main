package supply

import (
	"context"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type F12ContractQuery struct {
	SubjectType, SubjectID, Status string
	ContractKey                    string
	LatestOnly                     bool
	Page, Size                     int
}

type F12CreditQuery struct {
	SubjectType, SubjectID, Direction, Currency string
	AsOf                                        *time.Time
	Page, Size                                  int
}

type F12ContractRecord struct {
	ID                 string     `json:"id"`
	ContractKey        string     `json:"contract_key,omitempty"`
	SubjectType        string     `json:"subject_type"`
	SubjectID          string     `json:"subject_id"`
	Status             string     `json:"status"`
	DocumentName       string     `json:"document_name,omitempty"`
	DocumentNo         string     `json:"document_no,omitempty"`
	FileID             string     `json:"file_id,omitempty"`
	SourceFlowID       string     `json:"source_flow_id,omitempty"`
	SourceModuleKey    string     `json:"source_module_key,omitempty"`
	SourceFlowRevision uint64     `json:"source_flow_revision,string,omitempty"`
	Reason             string     `json:"reason,omitempty"`
	CreatedBy          string     `json:"created_by,omitempty"`
	IsLatest           bool       `json:"is_latest,omitempty"`
	Version            uint64     `json:"version"`
	HasAttachment      bool       `json:"has_attachment"`
	SignedAt           *time.Time `json:"signed_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	// AppliesToPlatforms 适用业务平台（v2 任务 02）；空 = 未登记适用范围。
	AppliesToPlatforms []string `json:"applies_to_platforms"`
}

type F12CreditRecord struct {
	ID                 string     `json:"id"`
	SubjectType        string     `json:"subject_type"`
	SubjectID          string     `json:"subject_id"`
	Direction          string     `json:"direction"`
	Amount             string     `json:"amount"`
	Currency           string     `json:"currency"`
	DocumentName       string     `json:"document_name,omitempty"`
	DocumentNo         string     `json:"document_no,omitempty"`
	FileID             string     `json:"file_id,omitempty"`
	SourceFlowID       string     `json:"source_flow_id,omitempty"`
	SourceModuleKey    string     `json:"source_module_key,omitempty"`
	SourceFlowRevision uint64     `json:"source_flow_revision,string,omitempty"`
	HasAttachment      bool       `json:"has_attachment"`
	Reason             string     `json:"reason,omitempty"`
	CreatedBy          string     `json:"created_by,omitempty"`
	Version            uint64     `json:"version"`
	EffectiveAt        *time.Time `json:"effective_at"`
	CreatedAt          time.Time  `json:"created_at"`
	// Platform 适用业务平台（v2 任务 02）；空串 = 历史未登记。
	Platform string `json:"platform,omitempty"`
}

type F12CurrentCredit struct {
	Direction string `json:"direction"`
	Currency  string `json:"currency"`
	// Platform 是该份授信的适用业务平台（CN/OVERSEAS）；空串 = 历史未登记。
	Platform      string           `json:"platform,omitempty"`
	Status        string           `json:"status"`
	LatestVersion uint64           `json:"latest_version"`
	Record        *F12CreditRecord `json:"record,omitempty"`
}

type F12ContractPage struct {
	List  []*F12ContractRecord `json:"list"`
	Total int64                `json:"total"`
	Page  int                  `json:"page"`
	Size  int                  `json:"size"`
}

type F12CreditPage struct {
	List    []*F12CreditRecord  `json:"list"`
	Current []*F12CurrentCredit `json:"current_credit"`
	Total   int64               `json:"total"`
	Page    int                 `json:"page"`
	Size    int                 `json:"size"`
}

// F12ReadStore exposes only the compatibility fields present in native v36.
// The store must never copy contract.file_ref or contract.note into these DTOs.
type F12ReadStore interface {
	ListF12Contracts(context.Context, F12ContractQuery) ([]*F12ContractRecord, int64, error)
	ListF12Credits(context.Context, F12CreditQuery) ([]*F12CreditRecord, int64, []*F12CreditRecord, error)
}

type F12Reader struct{ store F12ReadStore }

func NewF12Reader(store F12ReadStore) *F12Reader { return &F12Reader{store: store} }

func normalizeF12Subject(subjectType, subjectID string, page, size int) (int, int, error) {
	if subjectType != "SUPPLIER" && subjectType != "CUSTOMER" {
		return 0, 0, invalid("subject_type", "expected SUPPLIER or CUSTOMER")
	}
	if !validID(subjectID) {
		return 0, 0, invalid("subject_id", "expected a positive bigint string")
	}
	return readPagination(page, size)
}

func (r *F12Reader) ListContracts(ctx context.Context, q F12ContractQuery) (*F12ContractPage, error) {
	if r == nil || r.store == nil {
		return nil, ErrDependencyUnavailable
	}
	var err error
	q.Page, q.Size, err = normalizeF12Subject(q.SubjectType, q.SubjectID, q.Page, q.Size)
	if err != nil {
		return nil, err
	}
	if q.Status != "" && q.Status != "PROCESSING" && q.Status != "ARCHIVED" {
		return nil, invalid("status", "expected PROCESSING or ARCHIVED")
	}
	if (q.ContractKey != "" && !validID(q.ContractKey)) || (q.LatestOnly && q.ContractKey == "") {
		return nil, invalid("contract_key", "latest contract lookup requires a valid archive key")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, total, err := r.store.ListF12Contracts(ctx, q)
	if err != nil {
		return nil, err
	}
	if total < int64(len(rows)) || len(rows) > q.Size {
		return nil, ErrReadContract
	}
	if q.LatestOnly && total > 1 {
		return nil, ErrRevisionConflict
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row != nil && ((row.ContractKey != "" && !validID(row.ContractKey)) || (q.ContractKey != "" && row.ContractKey != q.ContractKey) || (q.LatestOnly && !row.IsLatest)) {
			return nil, ErrReadContract
		}
		if row == nil || !validID(row.ID) || row.SubjectType != q.SubjectType || row.SubjectID != q.SubjectID || (row.Status != "PROCESSING" && row.Status != "ARCHIVED") || (q.Status != "" && row.Status != q.Status) || row.Version == 0 || row.Version > math.MaxInt32 || !validF12SourceContext(row.SourceFlowID, row.SourceModuleKey, row.SourceFlowRevision, true) || row.CreatedAt.IsZero() || row.UpdatedAt.Before(row.CreatedAt) || seen[row.ID] {
			return nil, ErrReadContract
		}
		seen[row.ID] = true
	}
	if rows == nil {
		rows = []*F12ContractRecord{}
	}
	return &F12ContractPage{List: rows, Total: total, Page: q.Page, Size: q.Size}, nil
}

var f12AmountText = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,2})?$`)

func validF12CreditRecord(row *F12CreditRecord, q F12CreditQuery) bool {
	expectedDirection := f12CreditDirection(q.SubjectType)
	if expectedDirection == "" || row == nil || !validID(row.ID) || row.SubjectType != q.SubjectType || row.SubjectID != q.SubjectID || row.Direction != expectedDirection || (q.Direction != "" && row.Direction != q.Direction) || !currencyCode.MatchString(row.Currency) || (q.Currency != "" && row.Currency != q.Currency) || row.Version == 0 || row.Version > math.MaxInt32 || !validF12SourceContext(row.SourceFlowID, row.SourceModuleKey, row.SourceFlowRevision, true) || row.CreatedAt.IsZero() || !f12AmountText.MatchString(row.Amount) {
		return false
	}
	parts := strings.SplitN(strings.TrimPrefix(row.Amount, "-"), ".", 2)
	if len(parts[0]) > 18 {
		return false
	}
	_, err := decimal.NewFromString(row.Amount)
	return err == nil
}

func f12CreditDirection(subjectType string) string {
	switch subjectType {
	case "SUPPLIER":
		return "SUPPLIER_TO_US"
	case "CUSTOMER":
		return "US_TO_CUSTOMER"
	default:
		return ""
	}
}

// f12CreditDimension 是「一份授信」的身份：方向 + 币种 + 适用平台。
//
// v2 任务 02 起同一主体可以有两份授信（国内平台 + 海外平台），
// 只按方向+币种分组会把它们误判成同一份的版本冲突（AMBIGUOUS_VERSION）。
func f12CreditDimension(row *F12CreditRecord) string {
	return row.Direction + "\x00" + row.Currency + "\x00" + row.Platform
}

func (r *F12Reader) ListCredits(ctx context.Context, q F12CreditQuery) (*F12CreditPage, error) {
	if r == nil || r.store == nil {
		return nil, ErrDependencyUnavailable
	}
	var err error
	q.Page, q.Size, err = normalizeF12Subject(q.SubjectType, q.SubjectID, q.Page, q.Size)
	if err != nil {
		return nil, err
	}
	if direction := f12CreditDirection(q.SubjectType); q.Direction != "" && q.Direction != direction {
		return nil, invalid("direction", "credit direction does not match subject type")
	}
	if q.Currency != "" && !currencyCode.MatchString(q.Currency) {
		return nil, invalid("currency", "expected a three-letter uppercase currency")
	}
	if q.AsOf != nil {
		asOf := q.AsOf.UTC()
		if asOf.IsZero() {
			return nil, invalid("as_of", "expected a valid RFC3339 timestamp")
		}
		q.AsOf = &asOf
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, total, latest, err := r.store.ListF12Credits(ctx, q)
	if err != nil {
		return nil, err
	}
	if total < int64(len(rows)) || len(rows) > q.Size {
		return nil, ErrReadContract
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if !validF12CreditRecord(row, q) || seen[row.ID] || (q.AsOf != nil && row.CreatedAt.After(*q.AsOf)) {
			return nil, ErrReadContract
		}
		seen[row.ID] = true
	}
	groups := map[string][]*F12CreditRecord{}
	maxVersions := map[string]uint64{}
	for _, row := range latest {
		if !validF12CreditRecord(row, q) || (q.AsOf != nil && row.CreatedAt.After(*q.AsOf)) || seen["latest:"+row.ID] {
			return nil, ErrReadContract
		}
		seen["latest:"+row.ID] = true
		key := f12CreditDimension(row)
		if row.Version < maxVersions[key] {
			return nil, ErrReadContract
		}
		if row.Version > maxVersions[key] {
			maxVersions[key] = row.Version
			groups[key] = nil
		}
		groups[key] = append(groups[key], row)
	}
	for _, row := range rows {
		if maxVersions[f12CreditDimension(row)] < row.Version {
			return nil, ErrReadContract
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	current := make([]*F12CurrentCredit, 0, len(keys))
	for _, key := range keys {
		candidates := groups[key]
		row := candidates[0]
		projection := &F12CurrentCredit{Direction: row.Direction, Currency: row.Currency, Platform: row.Platform, LatestVersion: row.Version}
		switch {
		case len(candidates) > 1:
			projection.Status = "AMBIGUOUS_VERSION"
		case !decimal.RequireFromString(row.Amount).IsPositive():
			projection.Status = "INVALID_LEGACY_AMOUNT"
		default:
			projection.Status = "AVAILABLE"
			copy := *row
			projection.Record = &copy
		}
		current = append(current, projection)
	}
	if rows == nil {
		rows = []*F12CreditRecord{}
	}
	return &F12CreditPage{List: rows, Current: current, Total: total, Page: q.Page, Size: q.Size}, nil
}
