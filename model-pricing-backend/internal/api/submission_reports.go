package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

const submissionReportMaxSize = 5 << 20
const submissionReportRequestLimit = 128 << 20
const submissionReportPrefix = "supplier-performance-reports"

var reportEnvironmentPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

type submissionReportsHandler struct {
	submission *supplierSubmissionHandler
	objects    *supplyfiles.COSObjectStore
	env        string
}

func newSubmissionReportsHandler(h *supplierSubmissionHandler, deps Deps) *submissionReportsHandler {
	objects := deps.Objects
	// A local instance can use the shared bucket for these reports without
	// changing the storage backend of any other feature.
	cfg := supplyfiles.COSObjectConfig{
		SecretID:  strings.TrimSpace(os.Getenv("MODEL_BSS_SUPPLIER_REPORT_COS_SECRET_ID")),
		SecretKey: strings.TrimSpace(os.Getenv("MODEL_BSS_SUPPLIER_REPORT_COS_SECRET_KEY")),
		Region:    strings.TrimSpace(os.Getenv("MODEL_BSS_SUPPLIER_REPORT_COS_REGION")),
		Bucket:    strings.TrimSpace(os.Getenv("MODEL_BSS_SUPPLIER_REPORT_COS_BUCKET")),
	}
	if cfg.SecretID != "" || cfg.SecretKey != "" || cfg.Region != "" || cfg.Bucket != "" {
		var err error
		objects, err = supplyfiles.NewCOSObjectStore(cfg)
		if err != nil {
			log.Printf("supplier performance report COS configuration is incomplete")
		}
	}
	return &submissionReportsHandler{submission: h, objects: objects, env: strings.TrimSpace(os.Getenv("MODEL_BSS_SUPPLIER_REPORT_ENV"))}
}

func (h *submissionReportsHandler) key(submission, row int64, id string) string {
	return fmt.Sprintf("%s/%s/%d/%d/%s", submissionReportPrefix, h.env, submission, row, id)
}

func validSubmissionReportName(name string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 255 || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf", ".docx", ".xlsx", ".csv", ".json", ".png", ".jpg", ".jpeg", ".txt", ".log", ".html":
		return true
	default:
		return false
	}
}

func submissionReportInputError(c *gin.Context, message string) {
	response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, message, http.StatusBadRequest))
}

func (h *submissionReportsHandler) submit(c *gin.Context) {
	supplierID, ok := h.submission.supplierID(c)
	if !ok {
		return
	}
	submissionID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	if h.objects == nil || !reportEnvironmentPattern.MatchString(h.env) {
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "性能报告存储暂未配置", http.StatusServiceUnavailable))
		return
	}
	store := h.submission.svc.store
	ctx := c.Request.Context()
	header, err := store.Get(ctx, supplierID, submissionID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if header.Kind != submissionKindModelNew {
		submissionReportInputError(c, "仅新增模型申报可上传性能报告")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, submissionReportRequestLimit)
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "本次附件请求超过大小限制", http.StatusRequestEntityTooLarge))
		} else {
			submissionReportInputError(c, "无法读取申报附件")
		}
		return
	}
	form := c.Request.MultipartForm
	defer form.RemoveAll()
	expected, err := positiveID(c.Request.PostForm.Get("expected_revision"))
	if err != nil {
		submissionReportInputError(c, "expected_revision 必填")
		return
	}
	if expected != header.Revision {
		writeSubmissionError(c, supply.ErrRevisionConflict)
		return
	}
	if !h.submission.passedSubmissionConnectivity(c, supplierID, submissionID) {
		return
	}

	var reports []supplypg.SubmissionReport
	var files []*multipart.FileHeader
	for field, selected := range form.File {
		rowID, err := positiveID(strings.TrimPrefix(field, "file_"))
		if err != nil || field != "file_"+strconv.FormatInt(rowID, 10) || len(selected) > 5 {
			submissionReportInputError(c, "每个模型最多上传 5 份性能报告")
			return
		}
		for _, file := range selected {
			if file.Size < 0 || file.Size > submissionReportMaxSize || !validSubmissionReportName(file.Filename) {
				submissionReportInputError(c, "报告文件格式不支持，或单份超过 5 MB")
				return
			}
			id := uuid.NewString()
			reports = append(reports, supplypg.SubmissionReport{ID: id, RowID: rowID, Name: file.Filename, Size: file.Size, ObjectKey: h.key(submissionID, rowID, id)})
			files = append(files, file)
		}
	}
	if len(reports) == 0 {
		submissionReportInputError(c, "请选择要提交的性能报告")
		return
	}
	uploader, _ := store.SubmitterName(ctx, supplierID)
	op := middleware.OperatorFrom(c)
	accountID := op.AccountID
	if accountID <= 0 {
		response.Error(c, apperr.ErrForbidden)
		return
	}
	if strings.TrimSpace(uploader) == "" {
		uploader = strconv.FormatInt(accountID, 10)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var attempted []supplypg.SubmissionReport
	upload := func() error {
		for i, file := range files {
			content, err := readSubmissionReport(file)
			if err != nil {
				return err
			}
			report := reports[i]
			attempted = append(attempted, report)
			if err := h.objects.PutNew(ctx, report.ObjectKey, content, "application/octet-stream"); err != nil {
				// COS has definitely not written this key if it reports a conflict.
				if errors.Is(err, supplyfiles.ErrCOSObjectExists) {
					attempted = attempted[:len(attempted)-1]
				}
				log.Printf("submission report upload failed for %s: %v", report.ID, err)
				return apperr.New(apperr.ErrSystem.Code, "性能报告上传失败，请重试", http.StatusServiceUnavailable)
			}
		}
		return nil
	}
	revision, err := store.SubmitWithReports(ctx, supplierID, submissionID, expected,
		[]string{submissionDraft, submissionRejected, submissionWithdrawn, submissionPendingTest},
		submissionPending, uploader, accountID, reports, upload)
	if err != nil {
		if h.cleanupFailedBatch(ctx, attempted) {
			revision = expected + 1
		} else {
			writeSubmissionError(c, err)
			return
		}
	}
	response.Success(c, gin.H{"id": strconv.FormatInt(submissionID, 10), "revision": strconv.FormatInt(revision, 10), "status": submissionPending})
}

func readSubmissionReport(file *multipart.FileHeader) ([]byte, error) {
	body, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, submissionReportMaxSize+1))
	if err == nil && int64(len(data)) != file.Size {
		return nil, errors.New("unexpected submission report size")
	}
	return data, err
}

func (h *submissionReportsHandler) cleanupFailedBatch(ctx context.Context, attempted []supplypg.SubmissionReport) bool {
	if len(attempted) == 0 {
		return false
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// All references are in one transaction. Confirm its outcome before removing files.
	committed, err := h.submission.svc.store.SubmissionReportCommitted(cleanup, attempted[0].ID)
	if err != nil {
		log.Printf("submission report commit outcome unavailable for batch %s: %v", attempted[0].ID, err)
		return false
	}
	if committed {
		return true
	}
	for _, file := range attempted {
		for tries := 0; tries < 2; tries++ {
			err = h.objects.Delete(cleanup, file.ObjectKey)
			if err == nil {
				break
			}
		}
		if err != nil {
			log.Printf("submission report batch cleanup failed for %s: %v", file.ObjectKey, err)
		}
	}
	return false
}

func (h *submissionReportsHandler) read(supplier, resource bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var supplierID, submissionID, rowID, resourceID int64
		var err error
		if supplier {
			var ok bool
			supplierID, ok = h.submission.supplierID(c)
			if !ok {
				return
			}
		}
		if resource {
			resourceID, err = positiveID(c.Param("id"))
		} else {
			submissionID, err = positiveID(c.Param("id"))
			if rawRow := c.Param("rowId"); err == nil && rawRow != "" {
				rowID, err = positiveID(rawRow)
			}
		}
		if err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		fileID := c.Param("attachmentId")
		if fileID != "" && uuid.Validate(fileID) != nil {
			writeSubmissionError(c, supply.ErrNotFound)
			return
		}
		reports, err := h.submission.svc.store.SubmissionReports(c.Request.Context(), supplierID, submissionID, rowID, resourceID, fileID)
		if err != nil {
			writeSubmissionError(c, err)
			return
		}
		if fileID == "" {
			response.Success(c, reports)
			return
		}
		if len(reports) != 1 {
			writeSubmissionError(c, supply.ErrNotFound)
			return
		}
		a := reports[0]
		if h.objects == nil || !reportEnvironmentPattern.MatchString(h.env) || a.ObjectKey != h.key(a.SubmissionID, a.RowID, a.ID) {
			supplyHTTPError(c, supply.ErrDependencyUnavailable)
			return
		}
		content, err := h.objects.Get(c.Request.Context(), a.ObjectKey)
		if err != nil || int64(len(content)) != a.Size {
			response.Error(c, apperr.New(apperr.ErrNotFound.Code, "报告原件暂不可用", http.StatusNotFound))
			return
		}
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "sandbox; default-src 'none'")
		c.Data(http.StatusOK, "application/octet-stream", content)
	}
}
