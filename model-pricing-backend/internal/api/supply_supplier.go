package api

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

type supplySupplierHandler struct {
	writer             SupplySupplierWriter
	reader             *supply.SupplierReader
	qualificationFiles *supply.SupplierQualificationService
}

const supplierQualificationRequestMaxBytes = 3 << 20

type supplierQualificationUploadRequest struct {
	Name              string          `json:"name"`
	QualificationType json.RawMessage `json:"qualification_type"`
	ValidFrom         json.RawMessage `json:"valid_from"`
	ValidTo           json.RawMessage `json:"valid_to"`
	FileName          string          `json:"file_name"`
	ContentBase64     string          `json:"content_base64"`
	Reason            string          `json:"reason"`
}

type supplierQualificationUpdateRequest struct {
	Name              string `json:"name"`
	QualificationType string `json:"qualification_type"`
	ValidFrom         string `json:"valid_from"`
	ValidTo           string `json:"valid_to"`
	ExpectedRevision  string `json:"expected_revision"`
	Reason            string `json:"reason"`
}

type supplySupplierDTO struct {
	ID string `json:"id"`
	// BuyerID 是归属采购人的 internal_staff.id；BuyerName 由后端 JOIN 出来，
	// 前端别再拿 ID 自己猜名字（v2 任务 06）。
	BuyerID            string   `json:"buyer_id"`
	BuyerName          string   `json:"buyer_name"`
	Name               string   `json:"name"`
	Aliases            []string `json:"aliases"`
	AliasesSupported   bool     `json:"aliases_supported"`
	Region             string   `json:"region"`
	RegistrationNo     string   `json:"registration_no"`
	Contact            string   `json:"contact"`
	Phone              string   `json:"phone"`
	TaxRate            *string  `json:"tax_rate"`
	SettlementCurrency string   `json:"settlement_currency"`
	// SettleCurrency 是 settlement_currency 的同值别名：v2 契约里这个字段叫 settle_currency，
	// 但库里 000028 起就叫 settlement_currency（不新增同义列），所以两个键都返回。
	SettleCurrency string `json:"settle_currency"`
	// SubjectAttribute 是商务主体属性（DOMESTIC/OVERSEAS）。
	// 历史数据库里为 NULL，这里回退成 region 的映射；两者都空才是空串（前端显示「待核对」）。
	SubjectAttribute string `json:"subject_attribute"`
	Remark           string `json:"remark"`
	// 9 个可选自由文本字段（迁移 000083）：联系人职务/邮箱 + 主体默认商务与合规条款。
	// 空串表示「未填写」，前端按 placeholder 提示，不写默认值。
	ContactTitle       string `json:"contact_title"`
	ContactEmail       string `json:"contact_email"`
	DefaultSettlement  string `json:"default_settlement"`
	DefaultPayment     string `json:"default_payment"`
	InvoicePreference  string `json:"invoice_preference"`
	MinConsumption     string `json:"min_consumption"`
	DataTrainingPolicy string `json:"data_training_policy"`
	LogRetentionPolicy string `json:"log_retention_policy"`
	DefaultSLA         string `json:"default_sla"`
	// PendingClaim：自助注册后尚未认领（无归属流水 + 审计不完整）。前端据此显示「待认领」。
	PendingClaim bool      `json:"pending_claim"`
	Established  bool      `json:"established"`
	Status       string    `json:"status"`
	Revision     uint64    `json:"revision,string"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	CanEdit      bool      `json:"can_edit"`
	// AuditStatus 为 INCOMPLETE 时表示档案本身可读，但缺少可信的建档/变更流水
	// （典型来源：供应商自助注册只建了 supplier 与 account）。前端据此提示
	// 「审计信息不完整」并禁用编辑。
	AuditStatus string `json:"audit_status"`
}

type supplySupplierPageDTO struct {
	List             []supplySupplierDTO `json:"list"`
	Total            int64               `json:"total"`
	Page             int                 `json:"page"`
	Size             int                 `json:"size"`
	AliasesSupported bool                `json:"aliases_supported"`
}

type supplySupplierRequest struct {
	Name               string  `json:"name"`
	Region             string  `json:"region"`
	RegistrationNo     string  `json:"registration_no"`
	Contact            string  `json:"contact"`
	Phone              string  `json:"phone"`
	TaxRate            *string `json:"tax_rate"`
	SettlementCurrency string  `json:"settlement_currency"`
	// SubjectAttribute：新建必填；更新时仅内部员工可改（本接口本来就只在内部门户挂载）。
	// settlement_currency 由后端按属性派生，前端传了不一致的值会被 400 拒掉。
	SubjectAttribute   string `json:"subject_attribute"`
	Remark             string `json:"remark"`
	ContactTitle       string `json:"contact_title"`
	ContactEmail       string `json:"contact_email"`
	DefaultSettlement  string `json:"default_settlement"`
	DefaultPayment     string `json:"default_payment"`
	InvoicePreference  string `json:"invoice_preference"`
	MinConsumption     string `json:"min_consumption"`
	DataTrainingPolicy string `json:"data_training_policy"`
	LogRetentionPolicy string `json:"log_retention_policy"`
	DefaultSLA         string `json:"default_sla"`
	ExpectedRevision   string `json:"expected_revision"`
	Reason             string `json:"reason"`
}

// supplyCanEditSupplier 判定"除归属采购人之外是否另有维护授权"：
// 持 M3:E 的内部人员可以维护任意供应商档案（与标准模型的 supplyCanMaintain 同一套思路）。
// 只放开基础资料/资质的编辑，不放开归属变更与建档。
func supplyCanEditSupplier(c *gin.Context) bool {
	op := middleware.OperatorFrom(c)
	if op == nil {
		return false
	}
	return slices.Contains(op.Perms, perm.M3Edit)
}

func supplierDTO(profile *supply.Supplier, actor string, canMaintain bool, aliasesSupported bool, buyerName string) supplySupplierDTO {
	aliases := append([]string{}, profile.Aliases...)
	// 编辑入口只看「是不是归属采购人 / 有没有 M3:E 维护授权」，不再看审计链完整度。
	// 审计不完整（自助注册、历史数据）时 revision 不可信，保存走「重建基线」通道
	// （见 SupplierService.Update），由服务端用行锁 + updated_at 兜住并发，
	// 因此这里不能因为 audit_status 就把入口关掉（2026-11-23 业务确认）。
	canEdit := actor == profile.BuyerID || canMaintain
	return supplySupplierDTO{
		ID: profile.ID, BuyerID: profile.BuyerID, BuyerName: buyerName, Name: profile.Data.Name,
		Aliases: aliases, AliasesSupported: aliasesSupported,
		Region: profile.Data.Region, RegistrationNo: profile.Data.RegistrationNo,
		Contact: profile.Data.Contact, Phone: profile.Data.Phone,
		TaxRate: profile.Data.TaxRate, SettlementCurrency: profile.Data.SettlementCurrency,
		SettleCurrency:     profile.Data.SettlementCurrency,
		SubjectAttribute:   effectiveSubjectAttribute(profile.Data.SubjectAttribute, profile.Data.Region),
		Remark:             profile.Data.Remark,
		ContactTitle:       profile.Data.ContactTitle,
		ContactEmail:       profile.Data.ContactEmail,
		DefaultSettlement:  profile.Data.DefaultSettlement,
		DefaultPayment:     profile.Data.DefaultPayment,
		InvoicePreference:  profile.Data.InvoicePreference,
		MinConsumption:     profile.Data.MinConsumption,
		DataTrainingPolicy: profile.Data.DataTrainingPolicy,
		LogRetentionPolicy: profile.Data.LogRetentionPolicy,
		DefaultSLA:         profile.Data.DefaultSLA,
		PendingClaim:       profile.PendingClaim,
		Established:        profile.Established, Status: profile.Status,
		Revision: profile.Revision, CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
		CanEdit: canEdit, AuditStatus: profile.AuditStatus,
	}
}

func (h *supplySupplierHandler) list(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	values, err := supplyQuery(c, "page", "size", "keyword", "region", "pending_claim", "sort_by", "sort_order")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	page, size, err := supplyPageParams(values)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// pending_claim=1 只看待认领；其余值一律当作不筛选，避免前端传 "false" 被当成 true。
	pendingClaim, err := strconv.ParseBool(values.Get("pending_claim"))
	if err != nil {
		pendingClaim = false
	}
	// 需求 11：主体档案列表的组合列要「注册地 / 主体分类」各自排序，
	// 所以排序参数走服务端（这里分页，前端排序只能排当前页）。
	// 白名单之外的键一律忽略，别把任意列名拼进 SQL。
	sortBy := strings.TrimSpace(values.Get("sort_by"))
	switch sortBy {
	case "region", "subject_attribute", "name", "id":
	default:
		sortBy = ""
	}
	result, err := h.reader.List(c.Request.Context(), supply.SupplierListQuery{
		Page: page, Size: size, Keyword: values.Get("keyword"), Region: values.Get("region"), PendingClaim: pendingClaim,
		SortBy: sortBy, SortOrder: strings.TrimSpace(values.Get("sort_order")),
	})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	aliasesSupported, err := h.reader.AliasesSupported(c.Request.Context())
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 归属采购人姓名：整页一次批量查，别每行一条 SQL。
	buyerIDs := make([]string, 0, len(result.List))
	for i := range result.List {
		buyerIDs = append(buyerIDs, result.List[i].BuyerID)
	}
	buyerNames, err := h.reader.BuyerNames(c.Request.Context(), buyerIDs)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	dto := supplySupplierPageDTO{List: make([]supplySupplierDTO, 0, len(result.List)), Total: result.Total, Page: result.Page, Size: result.Size, AliasesSupported: aliasesSupported}
	for i := range result.List {
		dto.List = append(dto.List, supplierDTO(&result.List[i], supplyActor(c), supplyCanEditSupplier(c), aliasesSupported, buyerNames[result.List[i].BuyerID]))
	}
	response.Success(c, dto)
}

func (h *supplySupplierHandler) get(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return
	}
	id := c.Param("id")
	if _, err := planPositiveID(id); err != nil {
		supplyHTTPError(c, err)
		return
	}
	profile, err := h.reader.Get(c.Request.Context(), id)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	aliasesSupported, err := h.reader.AliasesSupported(c.Request.Context())
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	names, err := h.reader.BuyerNames(c.Request.Context(), []string{profile.BuyerID})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	response.Success(c, supplierDTO(profile, supplyActor(c), supplyCanEditSupplier(c), aliasesSupported, names[profile.BuyerID]))
}

func (h *supplySupplierHandler) qualifications(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	values, err := supplyQuery(c, "page", "size")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	id := c.Param("id")
	if _, err := planPositiveID(id); err != nil {
		supplyHTTPError(c, err)
		return
	}
	page, size, err := supplyPageParams(values)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	result, err := h.reader.ListQualifications(c.Request.Context(), id, page, size)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	profile, err := h.reader.Get(c.Request.Context(), id)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 归属采购人本人，或持 M3:E 的维护人，都可以下载资质附件。
	canDownload := profile.BuyerID == supplyActor(c) || supplyCanEditSupplier(c)
	for i := range result.List {
		if result.List[i].SupplierID != id {
			supplyHTTPError(c, supply.ErrReadContract)
			return
		}
		if !canDownload {
			result.List[i].CanDownload = false
			result.List[i].FileName = ""
			continue
		}
		if h.qualificationFiles != nil {
			fileName, canDownload := h.qualificationFiles.DownloadableFileName(c.Request.Context(), result.List[i].FileReference)
			result.List[i].CanDownload = canDownload
			if canDownload {
				result.List[i].FileName = fileName
			}
		}
	}
	response.Success(c, result)
}

func (h *supplySupplierHandler) uploadQualification(c *gin.Context) {
	if h == nil || h.qualificationFiles == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return
	}
	supplierID := c.Param("id")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req supplierQualificationUploadRequest
	if err := decodeSupplyRequestLimit(c, &req, []string{"name", "file_name", "content_base64", "reason"}, supplierQualificationRequestMaxBytes); err != nil {
		supplyHTTPError(c, err)
		return
	}
	content, err := base64.StdEncoding.Strict().DecodeString(req.ContentBase64)
	if err != nil || len(content) == 0 || len(content) > supply.SupplierQualificationMaxFileBytes {
		supplyHTTPError(c, supplyRequestError("file", "invalid qualification attachment or size exceeds 2 MiB"))
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	// 供应商档案的"额外维护授权"看 M3:E，而不是标准模型用的 M1:E。
	meta.CanMaintain = supplyCanEditSupplier(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	qualificationType, err := supplierQualificationText(req.QualificationType, "qualification_type")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	validFrom, err := supplierQualificationText(req.ValidFrom, "valid_from")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	validTo, err := supplierQualificationText(req.ValidTo, "valid_to")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	var row *supply.SupplierQualification
	metadataProvided := len(req.QualificationType) > 0 || len(req.ValidFrom) > 0 || len(req.ValidTo) > 0
	if metadataProvided {
		row, err = h.qualificationFiles.UploadWithMetadata(c.Request.Context(), meta, supplierID, req.Name, req.FileName, content, supply.SupplierQualificationMetadata{Type: qualificationType, ValidFrom: validFrom, ValidTo: validTo})
	} else {
		row, err = h.qualificationFiles.Upload(c.Request.Context(), meta, supplierID, req.Name, req.FileName, content)
	}
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if row == nil || row.ID == "" || row.SupplierID != supplierID || !row.HasAttachment || !row.CanDownload {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	middleware.SetIdempotencyResult(c, row)
	response.Success(c, row)
}

func supplierQualificationText(raw json.RawMessage, field string) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", supplyRequestError(field, "expected text when the field is provided")
	}
	return *value, nil
}

func (h *supplySupplierHandler) updateQualification(c *gin.Context) {
	if h == nil || h.qualificationFiles == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return
	}
	supplierID, qualificationID := c.Param("id"), c.Param("qualificationId")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(qualificationID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req supplierQualificationUpdateRequest
	if err := decodeSupplyRequest(c, &req, []string{"name", "qualification_type", "valid_from", "valid_to", "expected_revision", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	expected, err := strconv.ParseUint(req.ExpectedRevision, 10, 64)
	if err != nil || expected == 0 || expected >= math.MaxInt32 || strconv.FormatUint(expected, 10) != req.ExpectedRevision {
		supplyHTTPError(c, supplyRequestError("expected_revision", "expected a current positive revision"))
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	// 供应商档案的"额外维护授权"看 M3:E，而不是标准模型用的 M1:E。
	meta.CanMaintain = supplyCanEditSupplier(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	row, err := h.qualificationFiles.UpdateMetadata(c.Request.Context(), meta, supplierID, qualificationID, expected, req.Name, supply.SupplierQualificationMetadata{Type: req.QualificationType, ValidFrom: req.ValidFrom, ValidTo: req.ValidTo})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if row == nil || row.ID != qualificationID || row.SupplierID != supplierID || row.Revision == nil || *row.Revision != expected+1 {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	middleware.SetIdempotencyResult(c, row)
	response.Success(c, row)
}

func (h *supplySupplierHandler) qualificationFile(c *gin.Context) {
	if h == nil || h.qualificationFiles == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return
	}
	supplierID, qualificationID := c.Param("id"), c.Param("qualificationId")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(qualificationID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	file, err := h.qualificationFiles.Download(c.Request.Context(), supplyActor(c), supplierID, qualificationID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if file == nil || file.Size != len(file.Content) || file.Size < 1 || file.Size > supply.SupplierQualificationMaxFileBytes || file.Name == "" || strings.ContainsAny(file.Name, `/\\`) {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	contentType := ""
	switch file.ContentType {
	case "application/pdf", "image/png", "image/jpeg":
		contentType = file.ContentType
	default:
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})
	if disposition == "" {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", disposition)
	c.Data(http.StatusOK, contentType, file.Content)
}

func (h *supplySupplierHandler) ready(c *gin.Context) bool {
	if h == nil || h.writer == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return false
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return false
	}
	return true
}

func (h *supplySupplierHandler) create(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	var req supplySupplierRequest
	// 新建必须显式给商务主体属性（v2 任务 01）：它决定结算币种与区域。
	// 注意 subject_attribute 故意**不放进 required 列表**：那里缺失只会返回
	// 「字段校验失败：subject_attribute」这种机械文案；交给领域层校验才能给出
	// 「请选择商务主体属性（国内/海外）」这句给用户看的话（单一校验点）。
	//
	// settlement_currency 也不再要求出现（2026-12-17）：它是**派生值**，
	// 前端已按需求 10 停止上送（送错还会被 ErrSubjectCurrencyMismatch 拦）。
	// 仍要求出现等于逼前端送一个后端根本不采信的字段，只会把「少送一个键」
	// 变成「新建供应商标 400」。
	if err := decodeSupplyRequest(c, &req, []string{"name", "region", "tax_rate", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	// 供应商档案的"额外维护授权"看 M3:E，而不是标准模型用的 M1:E。
	meta.CanMaintain = supplyCanEditSupplier(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	profile, err := h.writer.Create(c.Request.Context(), meta, supplierData(req))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if profile == nil || profile.ID == "" || profile.BuyerID != meta.ActorID || profile.Revision != 1 || profile.Established || profile.Status != "ACTIVE" || profile.CreatedAt.IsZero() || profile.UpdatedAt.Before(profile.CreatedAt) {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	h.result(c, profile)
}

func (h *supplySupplierHandler) update(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	id := c.Param("id")
	if _, err := planPositiveID(id); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req supplySupplierRequest
	if err := decodeSupplyRequest(c, &req, []string{"expected_revision", "name", "region", "tax_rate", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 断链档案没有可信修订号，客户端会显式传 "0" 表示「我知道这条链是断的，
	// 按重建基线处理」；完整档案仍要求正整数修订号。
	expected, err := planRevisionToken(req.ExpectedRevision)
	if err != nil {
		supplyHTTPError(c, supplyRequestError("expected_revision", "invalid revision"))
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	// 供应商档案的"额外维护授权"看 M3:E，而不是标准模型用的 M1:E。
	meta.CanMaintain = supplyCanEditSupplier(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	profile, err := h.writer.Update(c.Request.Context(), meta, id, expected, supplierData(req))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 基线重建（expected==0）不要求 BuyerID 非空：自助注册的档案本来就没有归属人。
	if profile == nil || profile.ID != id || profile.Revision < expected || profile.Revision > expected+1 || expected >= math.MaxInt64 || (expected > 0 && profile.BuyerID == "") {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	h.result(c, profile)
}

// supplyTaxRateRequest 税率独立维护入参（需求 10 §4.3）。
//
// tax_rate 用指针：不传或传 null = 清空（落 NULL，显示「未登记」）；
// 传 "0" = 明确零税率。两者在业务上是两件事，不能合并。
type supplyTaxRateRequest struct {
	TaxRate          *string `json:"tax_rate"`
	ExpectedRevision string  `json:"expected_revision"`
	Note             string  `json:"note"`
}

type supplyTaxRateDTO struct {
	TaxRate string                     `json:"tax_rate"`
	TaxMeta supply.SupplierTaxRateMeta `json:"tax_meta"`
}

// updateTaxRate 维护供应商税率（PUT /supplier-entities/:id/tax-rate）。
//
// 与客户侧 `PUT /internal/customers/:id/tax-rate` 同形：note 必填（写进审计 reason），
// 带 expected_revision 乐观锁——供应商档案是版本化实体，并发编辑必须能被挡住。
func (h *supplySupplierHandler) updateTaxRate(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	id := c.Param("id")
	if _, err := planPositiveID(id); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req supplyTaxRateRequest
	if err := decodeSupplyRequest(c, &req, []string{"expected_revision", "note"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	note := strings.TrimSpace(req.Note)
	if note == "" {
		supplyHTTPError(c, supplyRequestError("note", "请填写修改说明"))
		return
	}
	expected, err := planRevisionToken(req.ExpectedRevision)
	if err != nil {
		supplyHTTPError(c, supplyRequestError("expected_revision", "invalid revision"))
		return
	}
	meta, err := supplyWriteMeta(c, note)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 与资料维护同口径：维护授权看 M3:E，归属/在办流程由服务层判。
	meta.CanMaintain = supplyCanEditSupplier(c)
	result, err := h.writer.UpdateTaxRate(c.Request.Context(), meta, id, expected, req.TaxRate)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if result == nil {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	dto := supplyTaxRateDTO{TaxMeta: supply.SupplierTaxRateMeta{By: result.Meta.By, At: result.Meta.At}}
	if result.TaxRate != nil {
		dto.TaxRate = *result.TaxRate
	}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}

type supplyBuyerChangeRequest struct {
	StaffID string `json:"staff_id"`
	Reason  string `json:"reason"`
}

type supplyBuyerChangeDTO struct {
	BuyerID   string `json:"buyer_id"`
	BuyerName string `json:"buyer_name"`
	Revision  uint64 `json:"revision,string"`
}

// changeBuyer 变更归属采购人（POST /supplier-entities/:id/buyer）。
//
// 权限口径：**仅 LEADER**。理由：归属变更等于「把这个主体派给谁」，
// 属于管理动作；如果放开给当前归属人（转交），一旦误转就没人能改回来——
// 当前归属人自己无权再改，只有超管能救。本批按最小面实现，产品若要「可转交」再单独放开。
func (h *supplySupplierHandler) changeBuyer(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	op := middleware.OperatorFrom(c)
	if op == nil || !perm.AnyRoleCan(op.Roles, func(code string) bool { return code == perm.RoleLeader }) {
		response.Error(c, apperr.New(apperr.ErrForbidden.Code, "仅平台管理员可以变更归属采购人", apperr.ErrForbidden.Status))
		return
	}
	id := c.Param("id")
	if _, err := planPositiveID(id); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req supplyBuyerChangeRequest
	if err := decodeSupplyRequest(c, &req, []string{"staff_id", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	updated, err := h.writer.ChangeBuyer(c.Request.Context(), meta, id, strings.TrimSpace(req.StaffID))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	names, err := h.reader.BuyerNames(c.Request.Context(), []string{updated.BuyerID})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	dto := supplyBuyerChangeDTO{BuyerID: updated.BuyerID, BuyerName: names[updated.BuyerID], Revision: updated.Revision}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}

// planRevisionToken 解析档案保存携带的修订号，允许 0 表示「档案链不可信，按重建基线处理」。
// 其余口径与 planPositiveID 一致：必须是规范化的十进制串。
func planRevisionToken(value string) (uint64, error) {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || n > math.MaxInt64 || strconv.FormatUint(n, 10) != value {
		return 0, supplyRequestError("expected_revision", "expected canonical bigint string")
	}
	return n, nil
}

func supplierData(req supplySupplierRequest) supply.SupplierData {
	return supply.SupplierData{Name: req.Name, Region: req.Region, SubjectAttribute: req.SubjectAttribute, RegistrationNo: req.RegistrationNo, Contact: req.Contact, Phone: req.Phone, TaxRate: req.TaxRate, SettlementCurrency: req.SettlementCurrency, Remark: req.Remark,
		ContactTitle: req.ContactTitle, ContactEmail: req.ContactEmail, DefaultSettlement: req.DefaultSettlement, DefaultPayment: req.DefaultPayment, InvoicePreference: req.InvoicePreference, MinConsumption: req.MinConsumption, DataTrainingPolicy: req.DataTrainingPolicy, LogRetentionPolicy: req.LogRetentionPolicy, DefaultSLA: req.DefaultSLA}
}

func (h *supplySupplierHandler) result(c *gin.Context, profile *supply.Supplier) {
	aliasesSupported, err := h.reader.AliasesSupported(c.Request.Context())
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	names, err := h.reader.BuyerNames(c.Request.Context(), []string{profile.BuyerID})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	dto := supplierDTO(profile, supplyActor(c), supplyCanEditSupplier(c), aliasesSupported, names[profile.BuyerID])
	if _, err := strconv.ParseInt(dto.ID, 10, 64); err != nil {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}
