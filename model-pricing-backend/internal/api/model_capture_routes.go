package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

func captureFlag(name string) bool {
	value := os.Getenv(name)
	return value == "1" || strings.EqualFold(value, "true")
}

func captureDecode(c *gin.Context, dst any, maximum int64) error {
	request := http.MaxBytesReader(c.Writer, c.Request.Body, maximum)
	parser := json.NewDecoder(request)
	parser.DisallowUnknownFields()
	if err := parser.Decode(dst); err != nil {
		return errCaptureInvalid
	}
	var extra any
	if err := parser.Decode(&extra); err != io.EOF {
		return errCaptureInvalid
	}
	return nil
}

func captureError(c *gin.Context, err error, worker bool) {
	status, message := http.StatusServiceUnavailable, errCaptureUnavailable.Error()
	switch {
	case errors.Is(err, errCaptureInvalid):
		status, message = http.StatusBadRequest, errCaptureInvalid.Error()
	case errors.Is(err, errCaptureNotFound):
		status, message = http.StatusNotFound, errCaptureNotFound.Error()
	case errors.Is(err, errCaptureStale):
		status, message = http.StatusConflict, errCaptureStale.Error()
	case errors.Is(err, errCatalogForbidden):
		status, message = http.StatusForbidden, "当前账号没有该采集权限"
	}
	if worker {
		c.JSON(status, gin.H{"error": message})
		return
	}
	response.Error(c, apperr.New(56003, message, status))
}

func captureServiceAuth(secret string) gin.HandlerFunc {
	expected := sha256.Sum256([]byte("Bearer " + secret))
	return func(c *gin.Context) {
		got := sha256.Sum256([]byte(c.GetHeader("Authorization")))
		if len(secret) < 32 || subtle.ConstantTimeCompare(expected[:], got[:]) != 1 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

func captureStartActor(c *gin.Context, sessions auth.SessionReader) (int64, error) {
	token := c.GetHeader("X-BSS-Employee-Token")
	if token == "" {
		return 0, nil
	}
	if sessions == nil {
		return 0, errCaptureUnavailable
	}
	h := sha256.Sum256([]byte(token))
	session, err := sessions.FindSessionByTokenHash(c.Request.Context(), hex.EncodeToString(h[:]))
	if err != nil || session == nil || session.Revoked || time.Now().After(session.ExpiresAt) || session.Snapshot == nil {
		return 0, errCatalogForbidden
	}
	data := session.Snapshot
	if data.PortalType != "INTERNAL" || data.OperatorType != "STAFF" || data.StaffID <= 0 || !hasCatalogPerm(data.Perms, "M1:E") {
		return 0, errCatalogForbidden
	}
	return data.StaffID, nil
}

func registerCaptureWorker(router *gin.Engine, catalog *CatalogBusinessStore, deps *SupplyDeps, sessions auth.SessionReader, secret string) {
	if catalog == nil || catalog.db == nil {
		return
	}
	s := captureStore{db: catalog.db, deps: deps}
	group := router.Group("/api/agent/model-capture")
	group.Use(captureServiceAuth(secret))
	group.POST("/start", func(c *gin.Context) {
		var input captureStart
		if err := captureDecode(c, &input, 128<<10); err != nil {
			captureError(c, err, true)
			return
		}
		actor, err := captureStartActor(c, sessions)
		if err != nil {
			captureError(c, err, true)
			return
		}
		// Scheduled requests can be retried after the same schedule slot.
		out, err := captureTransaction(c.Request.Context(), s.db, func(tx *sql.Tx) (string, error) {
			return s.start(c.Request.Context(), tx, input, actor)
		})
		if err != nil {
			captureError(c, err, true)
			return
		}
		c.JSON(http.StatusOK, captureStartResponse(input, out))
	})
	group.POST("/claim", func(c *gin.Context) {
		var input struct {
			Vendors               []captureVendor `json:"vendors"`
			SupportsVendorSources bool            `json:"supportsVendorSources,omitempty"`
		}
		if err := captureDecode(c, &input, 128<<10); err != nil {
			captureError(c, err, true)
			return
		}
		job, err := s.claimWithVendorSources(c.Request.Context(), input.Vendors, input.SupportsVendorSources)
		if err != nil {
			captureError(c, err, true)
			return
		}
		body := gin.H{}
		if job != nil {
			body["job"] = job
		}
		c.JSON(http.StatusOK, body)
	})
	group.POST("/result", func(c *gin.Context) {
		var input captureDelivery
		if err := captureDecode(c, &input, 64<<20); err != nil {
			captureError(c, err, true)
			return
		}
		if err := s.deliver(c.Request.Context(), input); err != nil {
			captureError(c, err, true)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
}

func registerCaptureEmployee(group *gin.RouterGroup, catalog *CatalogBusinessStore, deps *SupplyDeps) {
	g := group.Group("/model-capture")
	g.Use(requireSupplyInternalStaff, func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if catalog == nil || catalog.db == nil {
			captureError(c, errCaptureUnavailable, false)
			c.Abort()
			return
		}
		c.Next()
	})
	if catalog == nil { // Keep the queue error response available if the database is absent.
		g.GET("/queue", func(c *gin.Context) { captureError(c, errCaptureUnavailable, false) })
		return
	}
	s := captureStore{db: catalog.db, deps: deps}
	assistant := configuredCaptureAssistant(os.Getenv("MODEL_BSS_AGENT_WEB_ORIGIN"), os.Getenv("MODEL_BSS_AGENT_CATALOG_TOKEN"))
	prefill := configuredCaptureAgent(os.Getenv("MODEL_BSS_AGENT_WEB_ORIGIN"), os.Getenv("MODEL_BSS_AGENT_CATALOG_TOKEN"), "/internal/bss/model-capture/prefill")
	g.GET("/queue", func(c *gin.Context) { s.httpQueue(c, assistant != nil) })
	g.POST("/assist", s.httpAssist(assistant))
	g.POST("/prefill", middleware.RequirePerm(perm.M1Edit), s.httpPrefill(prefill))
	g.GET("/prefill/:taskId", middleware.RequirePerm(perm.M1Edit), s.httpPrefill(prefill))
	g.GET("/prices/:batchId", middleware.RequirePerm(perm.M1Edit), s.httpPrices)
	g.POST("/tasks", middleware.RequirePerm(perm.M1Edit), s.httpStart)
	g.POST("/vendors/enable", middleware.RequirePerm(perm.M1Edit), s.httpEnableVendor)
	g.POST("/decisions", s.httpDecide)
	g.POST("/sync", middleware.RequirePerm(perm.M1Edit), func(c *gin.Context) {
		if s.deps == nil || s.deps.IdemStore == nil || s.deps.Writer == nil || !captureFlag("MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED") {
			captureError(c, errCaptureUnavailable, false)
			c.Abort()
			return
		}
		var input captureSyncInput
		original, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
		if err != nil || json.Unmarshal(original, &input) != nil || !captureUUID(input.RequestID) ||
			input.RequestID != c.GetHeader("Idempotency-Key") || !captureUUID(input.ID) {
			captureError(c, errCaptureInvalid, false)
			c.Abort()
			return
		}
		c.Request.Body = io.NopCloser(strings.NewReader(string(original)))
		c.Set("model_capture_sync", input)
		// Use the existing write transaction resolver only on the add-on route.
		middleware.Idempotency(s.deps.IdemStore, middleware.ClientKeyBizKey)(c)
	}, s.httpSync)
}

func (s captureStore) httpStart(c *gin.Context) {
	var input captureStart
	if err := captureDecode(c, &input, 128<<10); err != nil {
		captureError(c, err, false)
		return
	}
	op := middleware.OperatorFrom(c)
	out, err := captureTransaction(c.Request.Context(), s.db, func(tx *sql.Tx) (string, error) {
		return s.start(c.Request.Context(), tx, input, op.StaffID)
	})
	if err != nil {
		captureError(c, err, false)
		return
	}
	response.Success(c, captureStartResponse(input, out))
}

func (s captureStore) httpQueue(c *gin.Context, assistantEnabled bool) {
	values, err := supplyQuery(c, "id", "page", "size", "status", "source", "batchId", "vendor")
	if err != nil {
		captureError(c, errCaptureInvalid, false)
		return
	}
	op := middleware.OperatorFrom(c)
	canViewBasis := hasCatalogPerm(op.Perms, perm.M1View)
	canRead := canViewBasis || hasCatalogPerm(op.Perms, perm.M1Edit)
	if id := values.Get("id"); id != "" {
		if !captureUUID(id) || len(values) != 1 {
			captureError(c, errCaptureInvalid, false)
			return
		}
		row, err := s.candidate(c.Request.Context(), s.db, id, false)
		if err != nil {
			captureError(c, err, false)
			return
		}
		event := s.present(row, true)
		if canRead && row.Profile.BssID != "" && s.deps != nil && s.deps.Reader != nil {
			current, err := s.deps.Reader.Get(c.Request.Context(), row.Profile.BssID)
			switch {
			case errors.Is(err, supply.ErrNotFound):
				event["baseline"] = "changed"
			case err == nil && current != nil && current.Revision != row.Profile.Revision:
				event["baseline"] = "changed"
			case err == nil && current != nil:
				event["baseline"] = "live"
				if info := s.reviewInternalInfo(c.Request.Context(), row, current.Data.CheckedAt, canViewBasis); info != nil {
					event["internalInfo"] = info
				}
			}
		}
		if assistantEnabled && event["baseline"] != "changed" {
			if notes, err := s.assistance(c.Request.Context(), row); err == nil {
				eligible := []string{}
				for _, fields := range [][]captureField{row.Profile.Fields, row.Profile.ContextFields} {
					for _, field := range fields {
						if _, _, ok := captureAssistanceInput(field); ok {
							eligible = append(eligible, field.ID)
						}
					}
				}
				event["assistFieldIds"] = eligible
				event["assistance"] = notes
			}
		}
		response.Success(c, gin.H{"protocol": captureProtocol, "event": event})
		return
	}
	page, size, err := supplyPageParams(values)
	status, source, batch := values.Get("status"), values.Get("source"), values.Get("batchId")
	if err != nil || size > 100 || (status != "" && status != "all" && status != "pending") ||
		(source != "" && source != "manual" && source != "scheduled") || (batch != "" && !captureUUID(batch)) {
		captureError(c, errCaptureInvalid, false)
		return
	}
	canEdit := hasCatalogPerm(op.Perms, "M1:E")
	out, err := s.queue(c.Request.Context(), page, size, status, source, batch, values.Get("vendor"), canEdit,
		canEdit && s.deps != nil && s.deps.IdemStore != nil && s.deps.Writer != nil && captureFlag("MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED"))
	if err != nil {
		captureError(c, err, false)
		return
	}
	response.Success(c, out)
}

func (s captureStore) httpDecide(c *gin.Context) {
	var input captureDecisionInput
	if err := captureDecode(c, &input, 128<<10); err != nil || !input.valid() {
		captureError(c, errCaptureInvalid, false)
		return
	}
	op := middleware.OperatorFrom(c)
	if input.Decision == "recollect" && !hasCatalogPerm(op.Perms, "M1:E") {
		captureError(c, errCatalogForbidden, false)
		return
	}
	reviewer := strconv.FormatInt(op.StaffID, 10)
	if snapshot := middleware.SnapshotFrom(c); snapshot != nil && snapshot.StaffName != "" {
		reviewer = snapshot.StaffName
	}
	receipts := make([]captureResult, 0, len(input.Items))
	for _, item := range input.Items {
		receipt := captureResult{ID: item.ID, Message: "请求参数无效"}
		if captureUUID(item.ID) {
			out, err := s.decideOne(c.Request.Context(), item, input.Decision, input.Reason, input.RequestID, op.StaffID, reviewer)
			receipt = out
			if err != nil {
				receipt.Message = "暂时无法保存，请刷新后重试"
				if errors.Is(err, errCaptureStale) || errors.Is(err, errCaptureNotFound) {
					receipt.Message = err.Error()
				}
			}
		}
		receipts = append(receipts, receipt)
	}
	response.Success(c, gin.H{"results": receipts})
}

func (s captureStore) httpSync(c *gin.Context) {
	input := c.MustGet("model_capture_sync").(captureSyncInput)
	ctx := c.Request.Context()
	op := middleware.OperatorFrom(c)
	tx, err := supplypg.GORMModelTxFromContext(ctx)
	if err != nil {
		captureError(c, err, false)
		return
	}
	row, err := s.candidate(ctx, tx, input.ID, true)
	if err != nil {
		captureError(c, err, false)
		return
	}
	action := captureJSON(gin.H{"sync": input})
	if prior, err := capturePrior(ctx, tx, row.ID, op.StaffID, input.RequestID, action); err != nil {
		captureError(c, err, false)
		return
	} else if prior != nil {
		response.Success(c, *prior)
		return
	}
	ready := captureSyncReady(row)
	fields := row.Profile.Fields
	if input.IdentityOnly {
		ready = captureIdentitySyncReady(row)
		fields = captureRegistrationFields(fields)
	}
	if strconv.FormatInt(row.Version, 10) != input.Version || !ready {
		captureError(c, errCaptureStale, false)
		return
	}
	if _, err = tx.ExecContext(ctx, "SAVEPOINT model_capture_publish"); err != nil {
		captureError(c, err, false)
		return
	}
	model, writeErr := publishModelCapture(c, s.deps, row.Profile.BssID, row.Profile.Revision, fields)
	result := captureResult{ID: row.ID}
	status, syncState := row.Status, "failed"
	switch {
	case writeErr == nil && model != nil:
		result.AwaitingType = row.Profile.BssID == "" && model.Data.ModelType == "" && model.Status == "INACTIVE"
		for i := range row.Profile.Fields {
			if row.Profile.Fields[i].Status == "approved" && (!input.IdentityOnly || captureRegistrationField(row.Profile.Fields[i])) {
				row.Profile.Fields[i].Status = "synced"
			}
		}
		row.Profile.BssID, row.Profile.Revision = model.ID, model.Revision
		status, syncState = captureReviewState(row.Profile.Fields)
		result.OK = true
		result.Message = "已入库"
		if status == "partial" {
			result.Message = "已通过字段已入库，其余字段继续待审核"
		}
		if result.AwaitingType {
			result.Message = "已建档 · 类型待补齐，补齐前暂不进入供应商选型"
		}
		result.ModelID = model.ID
		result.Revision = strconv.FormatUint(model.Revision, 10)
		if _, err = tx.ExecContext(ctx, `INSERT INTO model_catalog.capture_identities(vendor,native_id,standard_model_id)
			VALUES($1,$2,$3) ON CONFLICT(vendor,native_id) DO NOTHING`, row.Vendor, row.NativeID, model.ID); err != nil {
			captureError(c, err, false)
			return
		}
		var binding string
		if err = tx.QueryRowContext(ctx, `SELECT standard_model_id::text FROM model_catalog.capture_identities WHERE vendor=$1 AND native_id=$2`,
			row.Vendor, row.NativeID).Scan(&binding); err != nil || binding != model.ID {
			_, _ = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT model_capture_publish")
			captureError(c, errCaptureStale, false)
			return
		}
	default:
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT model_capture_publish"); err != nil {
			captureError(c, err, false)
			return
		}
		result.Message = "无法写入正式模型，请核对入库凭据后重试"
		switch {
		case errors.Is(writeErr, errCaptureVerified):
			syncState = "blocked"
			result.Message = errCaptureVerified.Error()
		case errors.Is(writeErr, supply.ErrRevisionConflict), errors.Is(writeErr, supply.ErrIdentityConflict), errors.Is(writeErr, errCaptureIdentity), errors.Is(writeErr, errCaptureStale):
			syncState = "blocked"
			result.Message = "正式模型已变更或存在身份冲突，请重新抓取后核对"
		case errors.Is(writeErr, errCaptureNoFields):
			syncState = "blocked"
			result.Message = errCaptureNoFields.Error()
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE model_catalog.capture_candidates SET status=$2,sync_status=$3,
		sync_message=$4,version=version+1,profile=$5 WHERE id=$1`, row.ID, status, syncState, result.Message, captureJSON(row.Profile)); err != nil {
		captureError(c, err, false)
		return
	}
	if err = captureSaveReceipt(ctx, tx, row.ID, op.StaffID, input.RequestID, action, result); err != nil {
		captureError(c, err, false)
		return
	}
	response.Success(c, result)
}
