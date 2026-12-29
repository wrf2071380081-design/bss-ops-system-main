// Package api 的 supplier_account.go：供应商门户「账户设置」（M2，2026-10-27）。
//
// 与 supplier_portal_profile.go（批次 7a，只读、打码、读旧模型 supplier_profile+legal_subject）的分工：
//   - 本文件服务于**页面「账户设置」**：读新模型 `supplier`（A/B 线共用那张表），字段明文、可写；
//   - 旧的主体档案接口已在任务 09 §2.3 下线，账户设置不再与它并存。
//
// 鉴权：供应商门户**不挂 RequirePerm**（SUPPLIER 角色零内部权限点，挂了必然 403），只走 AuthN；
// 隔离靠「供应商身份只从登录态解析」——account.owner_type/owner_id → supplier.id
// （见 supplypg.AccountStore.ResolveSupplierID），绝不接受请求参数指定 supplier_id。
package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// 账户设置的业务错误（复用通用错误码，只改 message，前端直接展示）。
var (
	errAccountNameRequired    = apperr.New(apperr.ErrInvalidParams.Code, "企业资料必填", 400)
	errAccountContactRequired = apperr.New(apperr.ErrInvalidParams.Code, "请填写联系人姓名", 400)
	errAccountFieldTooLong    = apperr.New(apperr.ErrInvalidParams.Code, "字段长度超出上限", 400)
	errAccountRegionLocked    = apperr.New(apperr.ErrIdempotency.Code, "主体属性变更前须无资源、无申报", 409)
	errAccountNotFound        = apperr.New(apperr.ErrNotFound.Code, "账户档案不存在", 404)
	errLicenseMissing         = apperr.New(apperr.ErrInvalidParams.Code, "请选择企业证明文件", 400)
	errLicenseTooLarge        = apperr.New(apperr.ErrInvalidParams.Code, "企业证明不能超过 10 MB", 400)
	errLicenseType            = apperr.New(apperr.ErrInvalidParams.Code, "企业证明仅支持 pdf / png / jpg / jpeg / txt", 400)
)

// 字段上限与列宽一致（supplier.name varchar(128) 等），超长在应用层拦掉，别等数据库报错。
const (
	accountNameMaxLen    = 128
	accountRegNoMaxLen   = 64
	accountContactMaxLen = 64
	accountTitleMaxLen   = 64
	accountEmailMaxLen   = 128
	accountTermMaxLen    = 128
	licenseMaxBytes      = 10 << 20
)

// SupplierAccountService 是账户设置的读/写服务。
type SupplierAccountService struct {
	store *supplypg.AccountStore
}

// NewSupplierAccountService 构造。
func NewSupplierAccountService(store *supplypg.AccountStore) *SupplierAccountService {
	return &SupplierAccountService{store: store}
}

// Resolve 把登录态解析成 supplier.id；解析不到返回 errAccountNotFound。
// handler 先解析一次，后面所有读写都只认这个 id，避免各方法重复解析出现不一致。
func (s *SupplierAccountService) Resolve(ctx context.Context, accountID, operatorID int64) (int64, error) {
	supplierID, err := s.store.ResolveSupplierID(ctx, accountID, operatorID)
	if err != nil {
		return 0, err
	}
	if supplierID <= 0 {
		return 0, errAccountNotFound
	}
	return supplierID, nil
}

// supplierLicenseDTO 企业证明。license 为 null 表示还没上传；licenses 为全部已上传证明（最新在前）。
type supplierLicenseDTO struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	FileRef    string `json:"fileRef"`
	UploadedBy string `json:"uploadedBy,omitempty"`
	UploadedAt string `json:"uploadedAt,omitempty"`
}

// supplierAccountDTO 是 GET/PUT 的统一响应体（camelCase，与前端 SupplierAccountDTO 逐字一致）。
type supplierAccountDTO struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	RegistrationNo      string  `json:"registrationNo"`
	RegistrationCountry string  `json:"registrationCountry"`
	DeploymentNode      string  `json:"deploymentNode"`
	SubjectAttribute    string  `json:"subjectAttribute"`
	SettlementCurrency  string  `json:"settlementCurrency"`
	TaxRate             *string `json:"taxRate"`
	Contact             string  `json:"contact"`
	Phone               string  `json:"phone"`
	Region              string  `json:"region"`
	RegionLocked        bool    `json:"regionLocked"`
	RegionLockReason    string  `json:"regionLockReason,omitempty"`
	// 联系人职务/邮箱 + 主体默认商务与合规条款（迁移 000083），全部可选自由文本。
	ContactTitle       string               `json:"contactTitle"`
	ContactEmail       string               `json:"contactEmail"`
	DefaultSettlement  string               `json:"defaultSettlement"`
	DefaultPayment     string               `json:"defaultPayment"`
	InvoicePreference  string               `json:"invoicePreference"`
	MinConsumption     string               `json:"minConsumption"`
	DataTrainingPolicy string               `json:"dataTrainingPolicy"`
	LogRetentionPolicy string               `json:"logRetentionPolicy"`
	DefaultSLA         string               `json:"defaultSla"`
	License            *supplierLicenseDTO  `json:"license"`
	Licenses           []supplierLicenseDTO `json:"licenses"`
	// PendingClaim：平台还没认领这家企业（自助注册后的初始状态）。
	// 门户据此显示引导、禁用暂时不能用的入口，而不是让人撞「记录不存在」。
	PendingClaim bool   `json:"pendingClaim"`
	UpdatedAt    string `json:"updatedAt"`
}

// supplierAccountUpdateRequest 刻意不含 region：原型与 PRD 都把「首次登记区域」
// 从账户设置里去掉，区域只作为历史事实留在 supplier 表，门户保存不碰它。
type supplierAccountUpdateRequest struct {
	Name               string `json:"name"`
	RegistrationNo     string `json:"registrationNo"`
	Contact            string `json:"contact"`
	ContactTitle       string `json:"contactTitle"`
	ContactEmail       string `json:"contactEmail"`
	DefaultSettlement  string `json:"defaultSettlement"`
	DefaultPayment     string `json:"defaultPayment"`
	InvoicePreference  string `json:"invoicePreference"`
	MinConsumption     string `json:"minConsumption"`
	DataTrainingPolicy string `json:"dataTrainingPolicy"`
	LogRetentionPolicy string `json:"logRetentionPolicy"`
	DefaultSLA         string `json:"defaultSla"`
}

type supplierOperationLogDTO struct {
	ID         string         `json:"id"`
	Action     string         `json:"action"`
	Object     string         `json:"object"`
	Operator   string         `json:"operator"`
	OperatedAt string         `json:"operatedAt"`
	Payload    map[string]any `json:"payload,omitempty"`
}

type supplierOperationLogPage struct {
	List  []supplierOperationLogDTO `json:"list"`
	Total int64                     `json:"total"`
	Page  int                       `json:"page"`
	Size  int                       `json:"size"`
}

// actionLabels 把 operation_log 里的动作码翻成原型文案。
// 未知码原样返回——宁可露出英文码，也不要让前端空白。
var actionLabels = map[string]string{
	"UPDATE_PROFILE":  "维护企业资料",
	"UPDATE_LICENSE":  "上传企业证明",
	"CHANGE_PASSWORD": "修改登录密码",
	"RESET_PASSWORD":  "找回并重设密码",
	"REBIND_PHONE":    "更换绑定手机号",
}

// normalizeAccountUpdate 做入场校验与裁剪，返回可直接落库的结构。
// 纯函数，单测覆盖（不依赖数据库）。
func normalizeAccountUpdate(in supplierAccountUpdateRequest) (supplypg.AccountUpdate, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return supplypg.AccountUpdate{}, errAccountNameRequired
	}
	if utf8.RuneCountInString(name) > accountNameMaxLen {
		return supplypg.AccountUpdate{}, errAccountFieldTooLong
	}
	registrationNo := strings.TrimSpace(in.RegistrationNo)
	if utf8.RuneCountInString(registrationNo) > accountRegNoMaxLen {
		return supplypg.AccountUpdate{}, errAccountFieldTooLong
	}
	contact := strings.TrimSpace(in.Contact)
	if contact == "" {
		return supplypg.AccountUpdate{}, errAccountContactRequired
	}
	if utf8.RuneCountInString(contact) > accountContactMaxLen {
		return supplypg.AccountUpdate{}, errAccountFieldTooLong
	}
	// 9 个可选自由文本字段：只 trim + 拦超长（对齐列宽），不做枚举/格式校验。
	// 邮箱按业务口径暂时也是自由文本，不套正则。
	texts := []struct {
		value string
		max   int
	}{
		{in.ContactTitle, accountTitleMaxLen},
		{in.ContactEmail, accountEmailMaxLen},
		{in.DefaultSettlement, accountTermMaxLen},
		{in.DefaultPayment, accountTermMaxLen},
		{in.InvoicePreference, accountTermMaxLen},
		{in.MinConsumption, accountTermMaxLen},
		{in.DataTrainingPolicy, accountTermMaxLen},
		{in.LogRetentionPolicy, accountTermMaxLen},
		{in.DefaultSLA, accountTermMaxLen},
	}
	trimmed := make([]string, len(texts))
	for i, item := range texts {
		trimmed[i] = strings.TrimSpace(item.value)
		if utf8.RuneCountInString(trimmed[i]) > item.max {
			return supplypg.AccountUpdate{}, errAccountFieldTooLong
		}
	}
	return supplypg.AccountUpdate{
		Name: name, RegistrationNo: registrationNo, Contact: contact,
		ContactTitle: trimmed[0], ContactEmail: trimmed[1],
		DefaultSettlement: trimmed[2], DefaultPayment: trimmed[3], InvoicePreference: trimmed[4],
		MinConsumption: trimmed[5], DataTrainingPolicy: trimmed[6], LogRetentionPolicy: trimmed[7], DefaultSLA: trimmed[8],
	}, nil
}

// regionLockReason 生成 label 后缀文案（原型：「主体属性（有上架历史，已锁定）」）。
func regionLockReason(rec *supplypg.AccountRecord) string {
	if !supplypg.CurrentRegionLocked(rec) {
		return ""
	}
	if rec.EverAdmitted {
		return "有上架历史，已锁定"
	}
	return "已有资源或申报，已锁定"
}

func buildSupplierAccountDTO(rec *supplypg.AccountRecord) supplierAccountDTO {
	attribute, currency, taxRate := registrationDefaults(rec.RegistrationCountry)
	dto := supplierAccountDTO{
		PendingClaim:        rec.PendingClaim,
		ID:                  fmt.Sprintf("%d", rec.ID),
		Name:                rec.Name,
		RegistrationNo:      rec.RegistrationNo,
		RegistrationCountry: rec.RegistrationCountry,
		DeploymentNode:      rec.DeploymentNode,
		SubjectAttribute:    attribute,
		SettlementCurrency:  currency,
		TaxRate:             taxRate,
		Contact:             rec.Contact,
		Phone:               rec.Phone,
		Region:              rec.Region,
		RegionLocked:        supplypg.CurrentRegionLocked(rec),
		RegionLockReason:    regionLockReason(rec),
		ContactTitle:        rec.ContactTitle,
		ContactEmail:        rec.ContactEmail,
		DefaultSettlement:   rec.DefaultSettlement,
		DefaultPayment:      rec.DefaultPayment,
		InvoicePreference:   rec.InvoicePreference,
		MinConsumption:      rec.MinConsumption,
		DataTrainingPolicy:  rec.DataTrainingPolicy,
		LogRetentionPolicy:  rec.LogRetentionPolicy,
		DefaultSLA:          rec.DefaultSLA,
		UpdatedAt:           rec.UpdatedAt.Format(time.RFC3339),
	}
	if rec.LicenseName != "" || rec.LicenseRef != "" {
		license := &supplierLicenseDTO{Name: rec.LicenseName, FileRef: rec.LicenseRef}
		if rec.LicenseUploadedAt != nil {
			license.UploadedAt = rec.LicenseUploadedAt.Format(time.RFC3339)
		}
		dto.License = license
	}
	licenses := make([]supplierLicenseDTO, 0, len(rec.Licenses))
	for _, item := range rec.Licenses {
		row := supplierLicenseDTO{
			ID:         fmt.Sprintf("%d", item.ID),
			Name:       item.Name,
			FileRef:    item.FileRef,
			UploadedBy: item.UploadedBy,
		}
		if item.UploadedAt != nil {
			row.UploadedAt = item.UploadedAt.Format(time.RFC3339)
		}
		licenses = append(licenses, row)
	}
	dto.Licenses = licenses
	return dto
}

// Get 读账户资料。
func (s *SupplierAccountService) Get(ctx context.Context, supplierID int64) (*supplierAccountDTO, error) {
	rec, err := s.store.Load(ctx, supplierID)
	if err != nil {
		return nil, err
	}
	dto := buildSupplierAccountDTO(rec)
	return &dto, nil
}

// Update 保存账户资料。区域已不在门户可写范围内，仓储层也不再做区域锁定校验。
func (s *SupplierAccountService) Update(ctx context.Context, supplierID int64, in supplierAccountUpdateRequest, requestID string) (*supplierAccountDTO, error) {
	update, err := normalizeAccountUpdate(in)
	if err != nil {
		return nil, err
	}
	// 操作人取对接负责人：供应商侧没有 operation_log 的 staff 外键，只能落名字快照。
	rec, err := s.store.Update(ctx, supplierID, update, update.Contact, requestID)
	if err != nil {
		return nil, err
	}
	dto := buildSupplierAccountDTO(rec)
	return &dto, nil
}

// Logs 分页读账户留痕。
func (s *SupplierAccountService) Logs(ctx context.Context, supplierID int64, page, size int) (*supplierOperationLogPage, error) {
	rec, err := s.store.Load(ctx, supplierID)
	if err != nil {
		return nil, err
	}
	rows, total, err := s.store.ListLogs(ctx, supplierID, page, size)
	if err != nil {
		return nil, err
	}
	list := make([]supplierOperationLogDTO, 0, len(rows))
	for _, row := range rows {
		label := actionLabels[row.Action]
		if label == "" {
			label = row.Action
		}
		list = append(list, supplierOperationLogDTO{
			ID:         fmt.Sprintf("%d", row.ID),
			Action:     label,
			Object:     rec.Name,
			Operator:   row.Operator,
			OperatedAt: row.CreatedAt.Format(time.RFC3339),
			Payload:    row.Payload,
		})
	}
	return &supplierOperationLogPage{List: list, Total: total, Page: page, Size: size}, nil
}

// SaveLicense 追加登记企业证明（文件已由 handler 落盘）。
func (s *SupplierAccountService) SaveLicense(ctx context.Context, supplierID int64, name, fileRef, operatorName, requestID string) (*supplierLicenseDTO, error) {
	row, err := s.store.SaveLicense(ctx, supplierID, name, fileRef, operatorName, requestID)
	if err != nil {
		return nil, err
	}
	result := &supplierLicenseDTO{
		ID:         fmt.Sprintf("%d", row.ID),
		Name:       row.Name,
		FileRef:    row.FileRef,
		UploadedBy: row.UploadedBy,
	}
	if row.UploadedAt != nil {
		result.UploadedAt = row.UploadedAt.Format(time.RFC3339)
	}
	return result, nil
}

// GetLicense 读取单份企业证明元数据（用于查看/下载原件）。
func (s *SupplierAccountService) GetLicense(ctx context.Context, supplierID, licenseID int64) (*supplypg.AccountLicenseRow, error) {
	return s.store.GetLicense(ctx, supplierID, licenseID)
}

// ListLicenses 列出供应商全部企业证明（最新在前），供供应商门户与内部详情页共用。
func (s *SupplierAccountService) ListLicenses(ctx context.Context, supplierID int64) ([]supplierLicenseDTO, error) {
	rec, err := s.store.Load(ctx, supplierID)
	if err != nil {
		return nil, err
	}
	dto := buildSupplierAccountDTO(rec)
	return dto.Licenses, nil
}

// ---- handler ----

// SupplierAccountHandler 是账户设置的 HTTP 入口。
type SupplierAccountHandler struct {
	svc       *SupplierAccountService
	uploadDir string
	// objects 非空时营业执照直接进 COS（数据库只存 key）；为空则落本地磁盘（开发环境兜底）。
	objects *supplyfiles.COSObjectStore
}

// NewSupplierAccountHandler 构造。uploadDir 为企业证明落盘根目录。
func NewSupplierAccountHandler(svc *SupplierAccountService, uploadDir string) *SupplierAccountHandler {
	return &SupplierAccountHandler{svc: svc, uploadDir: uploadDir}
}

// WithObjectStore 挂上 COS 存储（2026-12-09）：营业执照上传改为"进桶、库里存 key"。
func (h *SupplierAccountHandler) WithObjectStore(store *supplyfiles.COSObjectStore) *SupplierAccountHandler {
	if h != nil {
		h.objects = store
	}
	return h
}

// supplierOperator 取出供应商登录态；非供应商身份一律 401（与 7a 的 /profile 同口径）。
func supplierOperator(c *gin.Context) (*middleware.Operator, bool) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.PortalType != "SUPPLIER" {
		response.Error(c, apperr.ErrUnauthorized)
		return nil, false
	}
	return op, true
}

// resolveSupplier 解析本请求对应的 supplier.id；失败时已写好响应，返回 ok=false。
func (h *SupplierAccountHandler) resolveSupplier(c *gin.Context, op *middleware.Operator) (int64, bool) {
	supplierID, err := h.svc.Resolve(c.Request.Context(), op.AccountID, op.OperatorID)
	if err != nil {
		writeAccountError(c, err)
		return 0, false
	}
	return supplierID, true
}

// writeAccountError 把领域/仓储错误翻译成对外错误码。
func writeAccountError(c *gin.Context, err error) {
	var appErr apperr.Error
	switch {
	case errors.Is(err, supplypg.ErrRegionLocked):
		response.Error(c, errAccountRegionLocked)
	case errors.Is(err, supplypg.ErrAccountMissing), errors.Is(err, supplypg.ErrAccountUnresolved):
		response.Error(c, errAccountNotFound)
	case errors.As(err, &appErr):
		response.Error(c, appErr)
	default:
		response.Error(c, apperr.ErrSystem)
	}
}

// get 读账户资料。
//
//	@Summary	供应商账户设置（读）
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/account [get]
func (h *SupplierAccountHandler) get(c *gin.Context) {
	op, ok := supplierOperator(c)
	if !ok {
		return
	}
	supplierID, ok := h.resolveSupplier(c, op)
	if !ok {
		return
	}
	dto, err := h.svc.Get(c.Request.Context(), supplierID)
	if err != nil {
		writeAccountError(c, err)
		return
	}
	response.Success(c, dto)
}

// update 保存账户资料（PUT）。
//
//	@Summary	供应商账户设置（写）
//	@Tags		供应商门户
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/account [put]
func (h *SupplierAccountHandler) update(c *gin.Context) {
	op, ok := supplierOperator(c)
	if !ok {
		return
	}
	var body supplierAccountUpdateRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, errAccountNameRequired)
		return
	}
	supplierID, ok := h.resolveSupplier(c, op)
	if !ok {
		return
	}
	dto, err := h.svc.Update(c.Request.Context(), supplierID, body, c.GetString("request_id"))
	if err != nil {
		writeAccountError(c, err)
		return
	}
	response.Success(c, dto)
}

// logs 分页读操作记录。
//
//	@Summary	供应商账户操作记录
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/account/operation-logs [get]
func (h *SupplierAccountHandler) logs(c *gin.Context) {
	op, ok := supplierOperator(c)
	if !ok {
		return
	}
	page, err := positiveIntQuery(c, "page", 1, 10000)
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	size, err := positiveIntQuery(c, "size", 20, 100)
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	supplierID, ok := h.resolveSupplier(c, op)
	if !ok {
		return
	}
	result, err := h.svc.Logs(c.Request.Context(), supplierID, page, size)
	if err != nil {
		writeAccountError(c, err)
		return
	}
	response.Success(c, result)
}

// 企业证明允许的扩展名（与前端 accept 保持一致）。
var licenseExts = map[string]struct{}{".pdf": {}, ".png": {}, ".jpg": {}, ".jpeg": {}, ".txt": {}}

// licenseContentTypes 给 COS 对象标 Content-Type（下载时浏览器才按图片/PDF 处理）。
var licenseContentTypes = map[string]string{
	".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".txt": "text/plain; charset=utf-8",
}

// uploadLicense 上传/替换企业证明（multipart 字段名 file）。
//
// 落盘路径：<uploadDir>/supplier-license/<supplierID>/<时间戳><ext>，库里只存相对路径。
// 不做幂等：文件内容不适合作为幂等签名，重复上传按「替换」语义处理（旧记录保留，取最新一条）。
func (h *SupplierAccountHandler) uploadLicense(c *gin.Context) {
	op, ok := supplierOperator(c)
	if !ok {
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil || fileHeader == nil {
		response.Error(c, errLicenseMissing)
		return
	}
	if fileHeader.Size > licenseMaxBytes {
		response.Error(c, errLicenseTooLarge)
		return
	}
	ext := strings.ToLower(path.Ext(fileHeader.Filename))
	if _, allowed := licenseExts[ext]; !allowed {
		response.Error(c, errLicenseType)
		return
	}
	supplierID, ok := h.resolveSupplier(c, op)
	if !ok {
		return
	}

	stored := fmt.Sprintf("%d%s", time.Now().UnixNano(), ext)
	var fileRef string
	// 优先 COS：数据库只存 key（licenses/<supplierID>/<时间戳><ext>），服务器不落盘。
	if h.objects != nil {
		src, openErr := fileHeader.Open()
		if openErr != nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		body, readErr := io.ReadAll(io.LimitReader(src, licenseMaxBytes+1))
		_ = src.Close()
		if readErr != nil || len(body) == 0 || len(body) > licenseMaxBytes {
			response.Error(c, errLicenseTooLarge)
			return
		}
		key := path.Join("licenses", fmt.Sprintf("%d", supplierID), stored)
		if putErr := h.objects.Put(c.Request.Context(), key, body, licenseContentTypes[ext]); putErr != nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		fileRef = key
	} else {
		// 没配 COS：退回本地（开发/演示环境）。启动日志里已经 warn 过一次。
		dir := path.Join("supplier-license", fmt.Sprintf("%d", supplierID))
		absDir := path.Join(h.uploadDir, dir)
		if err := os.MkdirAll(absDir, 0o755); err != nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		if err := c.SaveUploadedFile(fileHeader, path.Join(absDir, stored)); err != nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		fileRef = path.Join(dir, stored)
	}
	operatorName := strings.TrimSpace(c.PostForm("operator_name"))
	result, err := h.svc.SaveLicense(c.Request.Context(), supplierID, fileHeader.Filename, fileRef, operatorName, c.GetString("request_id"))
	if err != nil {
		// 写入成功但入库失败：删掉孤儿对象/文件，别把存储变成垃圾场。
		if h.objects != nil {
			_ = h.objects.Delete(c.Request.Context(), fileRef)
		} else {
			_ = os.Remove(path.Join(h.uploadDir, fileRef))
		}
		writeAccountError(c, err)
		return
	}
	response.Success(c, result)
}

// downloadLicense 查看或下载企业证明原件（GET /api/supplier/account/licenses/:licenseId/file）。
// 默认 attachment 下载；带 ?inline=1 时返回 inline 便于浏览器预览。
func (h *SupplierAccountHandler) downloadLicense(c *gin.Context) {
	op, ok := supplierOperator(c)
	if !ok {
		return
	}
	licenseID, err := strconv.ParseInt(c.Param("licenseId"), 10, 64)
	if err != nil || licenseID <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	supplierID, ok := h.resolveSupplier(c, op)
	if !ok {
		return
	}
	serveSupplierLicenseFile(c, h.svc, h.uploadDir, h.objects, supplierID, licenseID)
}

// InternalListSupplierLicensesHandler 内部人员只读查看供应商全部企业证明（GET /api/internal/supplier-entities/:id/licenses）。
func InternalListSupplierLicensesHandler(svc *SupplierAccountService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if svc == nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		supplierID, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || supplierID <= 0 {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		list, err := svc.ListLicenses(c.Request.Context(), supplierID)
		if err != nil {
			writeAccountError(c, err)
			return
		}
		response.Success(c, gin.H{"list": list})
	}
}

// InternalDownloadSupplierLicenseHandler 内部人员查看/下载供应商企业证明原件（GET /api/internal/supplier-entities/:id/licenses/:licenseId/file）。
func InternalDownloadSupplierLicenseHandler(svc *SupplierAccountService, uploadDir string, objects *supplyfiles.COSObjectStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if svc == nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		supplierID, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || supplierID <= 0 {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		licenseID, err := strconv.ParseInt(c.Param("licenseId"), 10, 64)
		if err != nil || licenseID <= 0 {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		serveSupplierLicenseFile(c, svc, uploadDir, objects, supplierID, licenseID)
	}
}

// serveSupplierLicenseFile 供应商门户与内部详情页共用的企业证明原件读取与输出。
func serveSupplierLicenseFile(c *gin.Context, svc *SupplierAccountService, uploadDir string, objects *supplyfiles.COSObjectStore, supplierID, licenseID int64) {
	row, err := svc.GetLicense(c.Request.Context(), supplierID, licenseID)
	if err != nil {
		writeAccountError(c, err)
		return
	}
	if strings.TrimSpace(row.FileRef) == "" {
		response.Error(c, apperr.ErrNotFound)
		return
	}

	var body []byte
	if objects != nil {
		body, err = objects.Get(c.Request.Context(), row.FileRef)
		if err != nil {
			response.Error(c, apperr.ErrNotFound)
			return
		}
	} else {
		baseDir := uploadDir
		if strings.TrimSpace(baseDir) == "" {
			baseDir = "var/uploads"
		}
		absBase, baseErr := filepath.Abs(baseDir)
		if baseErr != nil {
			response.Error(c, apperr.ErrSystem)
			return
		}
		absTarget, targetErr := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(row.FileRef)))
		if targetErr != nil || !strings.HasPrefix(absTarget, absBase+string(os.PathSeparator)) {
			response.Error(c, apperr.ErrNotFound)
			return
		}
		body, err = os.ReadFile(absTarget)
		if err != nil {
			response.Error(c, apperr.ErrNotFound)
			return
		}
	}

	ext := strings.ToLower(path.Ext(row.Name))
	if ext == "" {
		ext = strings.ToLower(path.Ext(row.FileRef))
	}
	contentType := licenseContentTypes[ext]
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	dispType := "attachment"
	if c.Query("inline") == "1" {
		dispType = "inline"
	}
	fileName := filepath.Base(strings.TrimSpace(row.Name))
	if fileName == "" || fileName == "." {
		fileName = fmt.Sprintf("license-%d%s", row.ID, ext)
	}
	if disp := mime.FormatMediaType(dispType, map[string]string{"filename": fileName}); disp != "" {
		c.Header("Content-Disposition", disp)
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, body)
}

// positiveIntQuery 读正整数查询参数；缺省用 def，越界直接判非法（不静默截断）。
func positiveIntQuery(c *gin.Context, key string, def, max int) (int, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return def, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	if value < 1 || value > max {
		return 0, fmt.Errorf("%s out of range", key)
	}
	return value, nil
}
