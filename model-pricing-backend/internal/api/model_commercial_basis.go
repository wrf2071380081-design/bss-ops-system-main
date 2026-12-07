package api

// 商业基准（model_commercial_basis）第一期：能确认、能看、官方变动只提示。
//
// 产品口径（01 §54–56）：
//   - 官方计费是外部事实（standard_model.price_items），逐行保留原厂名称/定义/分类/币种/
//     单价/计量基数/适用条件/来源；
//   - 有权内部人员核对后**确认商业基准**，落版本 + 依据来源 + 确认人/时间 + 差异；
//   - 官方资料更新**不直接生效商业价**：这里只在读取时给「官方有变动，待核对」的提示，
//     绝不自动生成新版、绝不改任何基准行。
//
// 一期明确**不碰报价取价**：customer_quote_item.unit_price 的生成口径与导出拦截都没动，
// 报价仍然是「官方价 × 报价系数」，商业基准目前只用于"确认与展示"。
//
// 本文件自带 SQL（不经过 supply 域的 UnitOfWork）：商业基准不是标准模型快照的一部分，
// 走独立表 + 独立事务，避免把"模型资料不可变版本"那套规则套到基准上。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// commercialBasisRuntime 是商业基准的读写入口（独立于 supply 域的事务封装）。
type CommercialBasisRuntime struct{ raw *sql.DB }

func NewCommercialBasisRuntime(raw *sql.DB) *CommercialBasisRuntime {
	return &CommercialBasisRuntime{raw: raw}
}

// CommercialBasisItem 是确认后的一行计价依据。
//
// 与官方计费行（standard_model.price_items）一一对应，额外允许人工调整展示名/分类；
// 单价可以改，但**必须带 reason**（防"随手改价"），并随行落库备查。
type CommercialBasisItem struct {
	UsageKey     string `json:"usage_key"`
	Label        string `json:"label"`
	DisplayName  string `json:"display_name"`
	Category     string `json:"category"`
	Currency     string `json:"currency"`
	UnitPrice    string `json:"unit_price"`
	UnitQuantity string `json:"unit_quantity"`
	UnitCode     string `json:"unit_code"`
	Condition    string `json:"condition"`
	SourceURL    string `json:"source_url"`
	// Reason 只在「单价与官方不同」时必填，其余情况可为空。
	Reason string `json:"reason,omitempty"`
}

// CommercialBasisVersion 是一版基准（当前版或历史版）。
type CommercialBasisVersion struct {
	VersionNo    int                   `json:"version_no"`
	Currency     string                `json:"currency"`
	Items        []CommercialBasisItem `json:"items"`
	BasisSource  string                `json:"basis_source"`
	ConfirmedBy  string                `json:"confirmed_by"`
	ConfirmedAt  string                `json:"confirmed_at"`
	SupersededAt string                `json:"superseded_at"`
	OfficialDiff json.RawMessage       `json:"official_diff,omitempty"`
}

// CommercialBasisDTO 是详情页「有效商业计价依据」一屏所需。
type CommercialBasisDTO struct {
	ModelID   string                   `json:"standard_model_id"`
	ModelName string                   `json:"model_name"`
	Current   *CommercialBasisVersion  `json:"current"`
	History   []CommercialBasisVersion `json:"history"`
	// OfficialChanged 表示「确认之后官方计费变过」，只有提示作用，不改基准。
	OfficialChanged bool `json:"official_changed"`
	// OfficialChangeSummary 是给人看的差异说明（新增/删除/价格变化各几行）。
	OfficialChangeSummary []string `json:"official_change_summary"`
	// OfficialCurrency / OfficialCheckedAt 供确认弹窗带入官方行时展示。
	OfficialCurrency  string `json:"official_currency"`
	OfficialCheckedAt string `json:"official_checked_at"`
}

// officialPriceRow 是 standard_model.price_items 的元素（只取这里用得到的字段）。
type officialPriceRow struct {
	ItemKey      string `json:"item_key"`
	Label        string `json:"label"`
	TaskType     string `json:"task_type"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	UnitCode     string `json:"unit_code"`
	UnitQuantity string `json:"unit_quantity"`
	Condition    string `json:"condition"`
	SourceURL    string `json:"source_url"`
}

var (
	errBasisModelNotFound = errors.New("standard model not found")
	errBasisConflict      = errors.New("commercial basis revision conflict")
)

// loadOfficial 读模型当前官方计费行 + 币种 + 核验日期。
func (rt *CommercialBasisRuntime) loadOfficial(ctx context.Context, q queryer, modelID int64) (string, string, []officialPriceRow, error) {
	var name, checkedAt, raw string
	err := q.QueryRowContext(ctx, `SELECT name, COALESCE(checked_at::text,''), COALESCE(price_items::text,'[]')
  FROM standard_model WHERE id=$1`, modelID).Scan(&name, &checkedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, errBasisModelNotFound
	}
	if err != nil {
		return "", "", nil, err
	}
	var items []officialPriceRow
	if json.Unmarshal([]byte(raw), &items) != nil {
		items = nil
	}
	return name, checkedAt, items, nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Get 读当前基准 + 历史 + 官方变动提示。
func (rt *CommercialBasisRuntime) Get(ctx context.Context, modelID int64) (*CommercialBasisDTO, error) {
	name, checkedAt, official, err := rt.loadOfficial(ctx, rt.raw, modelID)
	if err != nil {
		return nil, err
	}
	dto := &CommercialBasisDTO{
		ModelID: strconv.FormatInt(modelID, 10), ModelName: name,
		History: []CommercialBasisVersion{}, OfficialChangeSummary: []string{},
		OfficialCheckedAt: checkedAt, OfficialCurrency: officialCurrency(official),
	}
	rows, err := rt.raw.QueryContext(ctx, `
		SELECT version_no, currency, items::text, basis_source, confirmed_by,
		       confirmed_at, superseded_at, COALESCE(official_snapshot::text,'[]'), COALESCE(official_diff::text,'')
		  FROM model_commercial_basis
		 WHERE standard_model_id=$1
		 ORDER BY version_no DESC`, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type loaded struct {
		version    CommercialBasisVersion
		snapshot   []officialPriceRow
		superseded sql.NullTime
	}
	var current *loaded
	for rows.Next() {
		var (
			item        CommercialBasisVersion
			itemsRaw    string
			snapshot    string
			diffRaw     string
			confirmed   time.Time
			superseded  sql.NullTime
			confirmedBy int64
			currency    string
		)
		if err := rows.Scan(&item.VersionNo, &currency, &itemsRaw, &item.BasisSource, &confirmedBy,
			&confirmed, &superseded, &snapshot, &diffRaw); err != nil {
			return nil, err
		}
		item.Currency = currency
		item.ConfirmedAt = confirmed.UTC().Format(time.RFC3339)
		item.ConfirmedBy = strconv.FormatInt(confirmedBy, 10)
		if superseded.Valid {
			item.SupersededAt = superseded.Time.UTC().Format(time.RFC3339)
		}
		_ = json.Unmarshal([]byte(itemsRaw), &item.Items)
		if item.Items == nil {
			item.Items = []CommercialBasisItem{}
		}
		if diffRaw != "" {
			item.OfficialDiff = json.RawMessage(diffRaw)
		}
		var snap []officialPriceRow
		_ = json.Unmarshal([]byte(snapshot), &snap)
		entry := &loaded{version: item, snapshot: snap, superseded: superseded}
		if !superseded.Valid && current == nil {
			current = entry
		} else {
			dto.History = append(dto.History, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 确认人姓名：取一次 staff 表，避免前端再拉人员字典。
	if current != nil {
		current.version.ConfirmedBy = rt.staffName(ctx, current.version.ConfirmedBy)
		dto.Current = &current.version
		// 官方变动检测：只比较「确认时钉住的官方快照」与「当前官方」，不碰基准行。
		dto.OfficialChanged, dto.OfficialChangeSummary = diffOfficial(current.snapshot, official)
	}
	for i := range dto.History {
		dto.History[i].ConfirmedBy = rt.staffName(ctx, dto.History[i].ConfirmedBy)
	}
	return dto, nil
}

func (rt *CommercialBasisRuntime) staffName(ctx context.Context, id string) string {
	value, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if err != nil || value <= 0 {
		return id
	}
	var name string
	if err := rt.raw.QueryRowContext(ctx, `SELECT COALESCE(name,'') FROM internal_staff WHERE id=$1`, value).Scan(&name); err != nil {
		return id
	}
	if strings.TrimSpace(name) == "" {
		return id
	}
	return name
}

// diffOfficial 给出「官方计费相对确认时刻的变化」摘要。
//
// 只比 key 集合与单价：这是产品要求的「新增 / 删除 / 价格变化」三类。
func diffOfficial(pinned, now []officialPriceRow) (bool, []string) {
	before := make(map[string]officialPriceRow, len(pinned))
	for _, item := range pinned {
		before[item.ItemKey] = item
	}
	after := make(map[string]officialPriceRow, len(now))
	for _, item := range now {
		after[item.ItemKey] = item
	}
	added, removed, repriced := []string{}, []string{}, []string{}
	for key := range after {
		if _, ok := before[key]; !ok {
			added = append(added, key)
		}
	}
	for key := range before {
		if _, ok := after[key]; !ok {
			removed = append(removed, key)
		}
	}
	for key, old := range before {
		if next, ok := after[key]; ok && strings.TrimSpace(old.Amount) != strings.TrimSpace(next.Amount) {
			repriced = append(repriced, key)
		}
	}
	if len(added)+len(removed)+len(repriced) == 0 {
		return false, []string{}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(repriced)
	summary := make([]string, 0, 3)
	if len(added) > 0 {
		summary = append(summary, fmt.Sprintf("新增 %d 行（%s）", len(added), strings.Join(added, "、")))
	}
	if len(removed) > 0 {
		summary = append(summary, fmt.Sprintf("删除 %d 行（%s）", len(removed), strings.Join(removed, "、")))
	}
	if len(repriced) > 0 {
		summary = append(summary, fmt.Sprintf("价格变化 %d 行（%s）", len(repriced), strings.Join(repriced, "、")))
	}
	return true, summary
}

func officialCurrency(items []officialPriceRow) string {
	for _, item := range items {
		if strings.TrimSpace(item.Currency) != "" {
			return item.Currency
		}
	}
	return ""
}

// basisFromOfficial 把官方计费行转成基准行（确认弹窗的"带入官方计费"默认值）。
func basisFromOfficial(items []officialPriceRow) []CommercialBasisItem {
	out := make([]CommercialBasisItem, 0, len(items))
	for _, item := range items {
		out = append(out, CommercialBasisItem{
			UsageKey: item.ItemKey, Label: item.Label, DisplayName: item.Label,
			Category: categoryFromTaskType(item.TaskType), Currency: item.Currency,
			UnitPrice: item.Amount, UnitQuantity: item.UnitQuantity, UnitCode: item.UnitCode,
			Condition: item.Condition, SourceURL: item.SourceURL,
		})
	}
	return out
}

// categoryFromTaskType 把官方 task_type 归到「分类」列：INPUT / OUTPUT / CACHE / OTHER。
// 人工可以在确认弹窗里改，这里只是给个合理默认。
func categoryFromTaskType(taskType string) string {
	value := strings.ToUpper(strings.TrimSpace(taskType))
	switch {
	case strings.Contains(value, "CACHE"):
		return "CACHE"
	case strings.HasSuffix(value, "INPUT"):
		return "INPUT"
	case strings.HasSuffix(value, "OUTPUT"):
		return "OUTPUT"
	case value == "":
		return "OTHER"
	default:
		return value
	}
}

// ConfirmBasisInput 是确认/换版请求。
type ConfirmBasisInput struct {
	Items       []CommercialBasisItem `json:"items"`
	BasisSource string                `json:"basis_source"`
	// ExpectedRevision 是「当前基准版本号」，首次确认传 0（文案沿用任务的 revision）。
	ExpectedRevision    int64  `json:"-"`
	ExpectedRevisionRaw string `json:"expected_revision"`
	Reason              string `json:"reason"`
}

// Confirm 确认一版商业基准（首次 = v1；换版 = 旧版失效 + 新版插入，单事务）。
func (rt *CommercialBasisRuntime) Confirm(ctx context.Context, operatorID int64, requestID string, modelID int64, in ConfirmBasisInput) (*CommercialBasisDTO, error) {
	_, _, official, err := rt.loadOfficial(ctx, rt.raw, modelID)
	if err != nil {
		return nil, err
	}
	if len(in.Items) == 0 {
		return nil, fmt.Errorf("items 不能为空")
	}
	officialByKey := make(map[string]officialPriceRow, len(official))
	for _, row := range official {
		officialByKey[row.ItemKey] = row
	}
	currency := ""
	seen := make(map[string]bool, len(in.Items))
	for i := range in.Items {
		item := &in.Items[i]
		item.UsageKey = strings.TrimSpace(item.UsageKey)
		item.UnitPrice = strings.TrimSpace(item.UnitPrice)
		item.Currency = strings.TrimSpace(item.Currency)
		if item.UsageKey == "" {
			return nil, fmt.Errorf("第 %d 行的 Usage Key 不能为空", i+1)
		}
		if seen[item.UsageKey] {
			return nil, fmt.Errorf("Usage Key 重复：%s", item.UsageKey)
		}
		seen[item.UsageKey] = true
		if item.Currency == "" {
			item.Currency = officialByKey[item.UsageKey].Currency
		}
		if currency == "" {
			currency = item.Currency
		} else if currency != item.Currency {
			return nil, fmt.Errorf("同一份基准只能有一个币种（%s / %s）", currency, item.Currency)
		}
		if strings.TrimSpace(item.DisplayName) == "" {
			item.DisplayName = item.Label
		}
		if item.Category == "" {
			item.Category = categoryFromTaskType(officialByKey[item.UsageKey].TaskType)
		}
		// 改价必须给理由：这是防"随手改价"的唯一闸门。
		if officialRow, ok := officialByKey[item.UsageKey]; ok {
			if strings.TrimSpace(officialRow.Amount) != item.UnitPrice && strings.TrimSpace(item.Reason) == "" {
				return nil, fmt.Errorf("%s 的单价与官方计费不同（官方 %s），必须填写改价理由", item.UsageKey, officialRow.Amount)
			}
		}
	}
	if strings.TrimSpace(in.BasisSource) == "" {
		return nil, fmt.Errorf("请填写依据来源（官方文档 URL / 合同编号 / 内部核定单号）")
	}

	tx, err := rt.raw.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 行锁 + 版本 CAS：同一模型并发确认只能有一个成功。
	var currentVersion int64
	err = tx.QueryRowContext(ctx, `SELECT version_no FROM model_commercial_basis
 WHERE standard_model_id=$1 AND superseded_at IS NULL FOR UPDATE`, modelID).Scan(&currentVersion)
	if errors.Is(err, sql.ErrNoRows) {
		currentVersion = 0
	} else if err != nil {
		return nil, err
	}
	if in.ExpectedRevision != currentVersion {
		return nil, errBasisConflict
	}

	// 差异：上一版基准行（首次则是官方行）→ 本次提交的行。
	base := basisFromOfficial(official)
	if currentVersion > 0 {
		var prev string
		if err := tx.QueryRowContext(ctx, `SELECT items::text FROM model_commercial_basis
 WHERE standard_model_id=$1 AND superseded_at IS NULL`, modelID).Scan(&prev); err == nil {
			var previous []CommercialBasisItem
			if json.Unmarshal([]byte(prev), &previous) == nil && len(previous) > 0 {
				base = previous
			}
		}
	}
	diff := basisDiff(base, in.Items)

	now := time.Now().UTC()
	if currentVersion > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE model_commercial_basis
   SET superseded_at=$2 WHERE standard_model_id=$1 AND superseded_at IS NULL`, modelID, now); err != nil {
			return nil, err
		}
	}
	itemsJSON, err := json.Marshal(in.Items)
	if err != nil {
		return nil, err
	}
	snapshotJSON, err := json.Marshal(official)
	if err != nil {
		return nil, err
	}
	diffJSON, err := json.Marshal(diff)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO model_commercial_basis
 (standard_model_id, version_no, currency, items, basis_source, confirmed_by, confirmed_at, official_snapshot, official_diff)
 VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7,$8::jsonb,$9::jsonb)`,
		modelID, currentVersion+1, currency, string(itemsJSON), strings.TrimSpace(in.BasisSource),
		operatorID, now, string(snapshotJSON), string(diffJSON)); err != nil {
		return nil, err
	}
	// 审计（红线 10）：确认商业基准是"定价依据"的动作，必须留痕。
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log
 (operator_id, operator_role, action, target_type, target_id, before_value, after_value, reason, source_type, request_id, created_at, updated_at, created_by)
 VALUES ($1,'STAFF','COMMERCIAL_BASIS_CONFIRMED','STANDARD_MODEL',$2,$3::jsonb,$4::jsonb,$5,'HUMAN',$6,$7,$7,$1)`,
		operatorID, modelID,
		nullableJSON(map[string]any{"version_no": currentVersion}),
		string(itemsJSON), strings.TrimSpace(in.Reason), requestID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return rt.Get(ctx, modelID)
}

func nullableJSON(value map[string]any) any {
	if len(value) == 0 {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return string(raw)
}

// basisChange 是 official_diff 的结构：新增/删除/改价三类。
type basisChange struct {
	Added    []string        `json:"added"`
	Removed  []string        `json:"removed"`
	Repriced []basisRepriced `json:"repriced"`
}

type basisRepriced struct {
	UsageKey string `json:"usage_key"`
	From     string `json:"from"`
	To       string `json:"to"`
	Reason   string `json:"reason,omitempty"`
}

func basisDiff(before, after []CommercialBasisItem) basisChange {
	prev := make(map[string]CommercialBasisItem, len(before))
	for _, item := range before {
		prev[item.UsageKey] = item
	}
	next := make(map[string]CommercialBasisItem, len(after))
	for _, item := range after {
		next[item.UsageKey] = item
	}
	change := basisChange{Added: []string{}, Removed: []string{}, Repriced: []basisRepriced{}}
	for key := range next {
		if _, ok := prev[key]; !ok {
			change.Added = append(change.Added, key)
		}
	}
	for key, old := range prev {
		current, ok := next[key]
		if !ok {
			change.Removed = append(change.Removed, key)
			continue
		}
		if strings.TrimSpace(old.UnitPrice) != strings.TrimSpace(current.UnitPrice) {
			change.Repriced = append(change.Repriced, basisRepriced{
				UsageKey: key, From: old.UnitPrice, To: current.UnitPrice, Reason: current.Reason,
			})
		}
	}
	sort.Strings(change.Added)
	sort.Strings(change.Removed)
	return change
}

// ---- HTTP ----

// @Summary 读商业基准（当前版 + 历史 + 官方变动提示）
// @Tags 标准模型
// @Security BearerAuth
// @Param id path int64 true "standard_model.id"
// @Success 200 {object} APIResponse{data=CommercialBasisDTO}
// @Failure 401,403,404,503 {object} APIResponse
// @Router /api/internal/standard-models/{id}/commercial-basis [get]
func (rt *CommercialBasisRuntime) GetHandler(c *gin.Context) {
	modelID, err := positiveInt64(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	dto, err := rt.Get(c.Request.Context(), modelID)
	if errors.Is(err, errBasisModelNotFound) {
		response.Error(c, apperr.ErrNotFound)
		return
	}
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, dto)
}

// @Summary 确认 / 换版商业基准
// @Tags 标准模型
// @Security BearerAuth
// @Param id path int64 true "standard_model.id"
// @Param Idempotency-Key header string true "幂等键"
// @Success 200 {object} APIResponse{data=CommercialBasisDTO}
// @Failure 400,401,403,404,409,503 {object} APIResponse
// @Router /api/internal/standard-models/{id}/commercial-basis [post]
func (rt *CommercialBasisRuntime) ConfirmHandler(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	modelID, err := positiveInt64(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	var body ConfirmBasisInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体格式不正确", 400))
		return
	}
	expected, convErr := strconv.ParseInt(strings.TrimSpace(body.ExpectedRevisionRaw), 10, 64)
	if convErr != nil || expected < 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "expected_revision 必填（首次确认传 0）", 400))
		return
	}
	body.ExpectedRevision = expected
	dto, err := rt.Confirm(c.Request.Context(), op.StaffID, requestIDOf(c), modelID, body)
	switch {
	case err == nil:
		middleware.SetIdempotencyResult(c, dto)
		response.Success(c, dto)
	case errors.Is(err, errBasisConflict):
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "商业基准已被其他人更新，请刷新后重试", 409))
	case errors.Is(err, errBasisModelNotFound):
		response.Error(c, apperr.ErrNotFound)
	default:
		// 校验类错误带原因回前端（"改价必须填理由"这类提示要原样展示）。
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, err.Error(), 400))
	}
}

// positiveInt64 复用同包的 positiveID（供应商申报那边定义的 id 解析），错误类型一致。
func positiveInt64(value string) (int64, error) { return positiveID(value) }
