package api

import (
	"database/sql"
	"math"
	"strings"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/response"
)

type supplyFormalConfigHandler struct {
	writer      SupplyFormalConfigWriter
	reader      SupplyFormalConfigReader
	binder      SupplyResourceConfigBinder
	accessLines *resourceAccessLineHandler
	admission   *supplyResourceOperationHandler
}

type createFormalConfigRequest struct {
	Scope             string  `json:"scope"`
	BaseURL           string  `json:"base_url"`
	APIKey            *string `json:"api_key"`
	ExternalConfirmed bool    `json:"external_confirmed"`
	ConfigGroupID     *int64  `json:"config_group_id"`
	// Region 是这条配置服务的部署节点（资源的 region）。不传则回退供应商主体区域——
	// 但同一个供应商可能同时有国内/海外资源，按主体推会让配置与资源区域不一致，
	// 前端绑定校验直接报「只能绑定同一供应商和区域」。
	Region string `json:"region"`
	// Note 是「说明」（任务 19 / D8-a），可选；只落 note 列，不参与任何校验。
	Note                       string  `json:"note"`
	Reason                     string  `json:"reason"`
	BindResourceID             string  `json:"bind_resource_id"`
	ExpectedResourceRevision   string  `json:"expected_resource_revision"`
	AccessLineID               string  `json:"access_line_id"`
	ExpectedAccessLineRevision string  `json:"expected_access_line_revision"`
	AdmissionCompletionNote    *string `json:"admission_completion_note"`
}

type updateFormalConfigRequest struct {
	ExpectedRevision  string  `json:"expected_revision"`
	Scope             string  `json:"scope"`
	BaseURL           string  `json:"base_url"`
	APIKey            *string `json:"api_key"`
	ExternalConfirmed bool    `json:"external_confirmed"`
	ConfigGroupID     *int64  `json:"config_group_id"`
	Note              string  `json:"note"`
	Reason            string  `json:"reason"`
}

type disableFormalConfigRequest struct {
	ExpectedRevision string `json:"expected_revision"`
	Reason           string `json:"reason"`
}

func (h *supplyFormalConfigHandler) list(c *gin.Context) {
	if h == nil || h.reader == nil {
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
	views, err := h.reader.List(c.Request.Context(), supplierID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	result := make([]supply.FormalConfigView, 0, len(views))
	for _, view := range views {
		if !validFormalConfigView(view, supplierID) {
			supplyHTTPError(c, supply.ErrReadContract)
			return
		}
		result = append(result, *view)
	}
	response.Success(c, result)
}

func (h *supplyFormalConfigHandler) ready(c *gin.Context) bool {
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

func (h *supplyFormalConfigHandler) create(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	supplierID := c.Param("id")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req createFormalConfigRequest
	if err := decodeSupplyRequest(c, &req, []string{"scope", "external_confirmed", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	fromLine := req.AccessLineID != "" || req.ExpectedAccessLineRevision != ""
	if req.AdmissionCompletionNote != nil && internalSuperAdmin(middleware.OperatorFrom(c)) {
		supplyHTTPError(c, supply.ErrForbidden)
		return
	}
	if req.AdmissionCompletionNote != nil && (!fromLine || strings.TrimSpace(*req.AdmissionCompletionNote) == "") {
		supplyHTTPError(c, supplyRequestError("admission_completion_note", "a saved access line and completion evidence are required"))
		return
	}
	if !req.ExternalConfirmed || (!fromLine && (req.APIKey == nil || strings.TrimSpace(*req.APIKey) == "")) {
		supplyHTTPError(c, supplyRequestError("configuration", "a nonempty API key and explicit external confirmation are required"))
		return
	}
	if fromLine {
		_, lineErr := planPositiveID(req.AccessLineID)
		_, revisionErr := planPositiveID(req.ExpectedAccessLineRevision)
		if lineErr != nil || revisionErr != nil || req.BindResourceID == "" || req.APIKey != nil || req.BaseURL != "" {
			supplyHTTPError(c, supplyRequestError("access_line_id", "select a current saved access line for the resource"))
			return
		}
		if h.accessLines == nil || h.accessLines.store == nil {
			supplyHTTPError(c, supply.ErrDependencyUnavailable)
			return
		}
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	ctx := c.Request.Context()
	var tx *sql.Tx
	var expectedResourceRevision uint64
	if req.BindResourceID != "" || req.ExpectedResourceRevision != "" {
		if _, err := planPositiveID(req.BindResourceID); err != nil {
			supplyHTTPError(c, supplyRequestError("bind_resource_id", "invalid resource ID"))
			return
		}
		expectedResourceRevision, err = planPositiveID(req.ExpectedResourceRevision)
		if err != nil || expectedResourceRevision >= math.MaxInt64 ||
			(req.AdmissionCompletionNote != nil && expectedResourceRevision >= math.MaxInt64-1) {
			supplyHTTPError(c, supplyRequestError("expected_resource_revision", "invalid incrementable revision"))
			return
		}
		if h.binder == nil {
			supplyHTTPError(c, supply.ErrDependencyUnavailable)
			return
		}
		tx, err = supplypg.GORMModelTxFromContext(ctx)
		if err != nil {
			supplyHTTPError(c, err)
			return
		}
		var sameSupplier bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM public.resource WHERE id=$1 AND supplier_id=$2)`, req.BindResourceID, supplierID).Scan(&sameSupplier); err != nil {
			supplyHTTPError(c, err)
			return
		}
		if !sameSupplier {
			supplyHTTPError(c, supply.ErrNotFound)
			return
		}
		if _, err = tx.ExecContext(ctx, "SAVEPOINT create_and_bind_config"); err != nil {
			supplyHTTPError(c, err)
			return
		}
	}
	var testJobID string
	if fromLine {
		target, region, job, targetErr := h.accessLines.store.RegistrationTarget(ctx, tx, supplierID,
			req.BindResourceID, req.AccessLineID, req.ExpectedAccessLineRevision)
		err = targetErr
		if err == nil {
			key := target.SourceKey
			if target.SealedKey != "" {
				key, err = h.accessLines.openLineKey(req.BindResourceID, target.SealedKey)
			}
			req.BaseURL, req.APIKey, req.Region, testJobID = target.BaseURL, &key, region, job
		}
	}
	var view *supply.FormalConfigView
	if err == nil {
		view, err = h.writer.Create(ctx, meta, supplierID, supply.FormalConfigInput{
			Scope: req.Scope, BaseURL: req.BaseURL, APIKey: req.APIKey, ExternalConfirmed: req.ExternalConfirmed,
			ConfigGroupID: req.ConfigGroupID, Note: req.Note, Region: req.Region,
		})
	}
	if err == nil && (!validFormalConfigView(view, supplierID) || view.Status != "ACTIVE" || view.Revision != 1 || view.ConfirmedRevision != 1 || view.CreatedBy != meta.ActorID || view.UpdatedBy != meta.ActorID || view.ConfirmedBy != meta.ActorID || !view.HasAPIKey) {
		err = supply.ErrReadContract
	}
	if err == nil && tx != nil {
		change, bindErr := h.binder.BindFormalConfig(ctx, meta, supply.ResourceConfigBindingCommand{
			ResourceID: req.BindResourceID, ExpectedRevision: expectedResourceRevision,
			ConfigID: view.ID, ExpectedConfigRevision: view.Revision,
		})
		err = bindErr
		if err == nil && (change == nil || change.Resource == nil || !change.Changed ||
			change.Resource.ID != req.BindResourceID || change.Resource.SupplierID != supplierID ||
			change.Resource.Revision != expectedResourceRevision+1 || change.Resource.FormalConfigID != view.ID ||
			change.Resource.FormalConfigRevision != view.Revision) {
			err = supply.ErrReadContract
		}
	}
	if err == nil && fromLine {
		err = supplypg.RecordPreparedAccessLine(ctx, tx, meta, req.BindResourceID, view.ID,
			uintString(view.Revision), req.AccessLineID, testJobID)
	}
	var admission resourceAdmissionReceipt
	if err == nil && req.AdmissionCompletionNote != nil {
		admission, err = h.admission.registerAdmission(ctx, meta, supply.ResourceAdmissionCommand{
			ResourceID: req.BindResourceID, ExpectedRevision: expectedResourceRevision + 1,
			ExternalConfirmed: req.ExternalConfirmed, CompletionNote: *req.AdmissionCompletionNote,
		})
	}
	if err != nil {
		if tx != nil {
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT create_and_bind_config"); rollbackErr != nil {
				err = rollbackErr
			}
		}
		supplyHTTPError(c, err)
		return
	}
	if tx != nil {
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT create_and_bind_config"); err != nil {
			supplyHTTPError(c, err)
			return
		}
		if req.AdmissionCompletionNote != nil {
			middleware.SetIdempotencyResult(c, admission)
			response.Success(c, admission)
			return
		}
		result := struct {
			supply.FormalConfigView
			ResourceRevision string `json:"resource_revision"`
		}{*view, uintString(expectedResourceRevision + 1)}
		middleware.SetIdempotencyResult(c, result)
		response.Success(c, result)
		return
	}
	h.result(c, view)
}

func (h *supplyFormalConfigHandler) update(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	supplierID, configID := c.Param("id"), c.Param("configId")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(configID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req updateFormalConfigRequest
	if err := decodeSupplyRequest(c, &req, []string{"expected_revision", "scope", "base_url", "external_confirmed", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	expected, err := planPositiveID(req.ExpectedRevision)
	if err != nil {
		supplyHTTPError(c, supplyRequestError("expected_revision", "invalid revision"))
		return
	}
	if !req.ExternalConfirmed || (req.APIKey != nil && strings.TrimSpace(*req.APIKey) == "") {
		supplyHTTPError(c, supplyRequestError("configuration", "external confirmation is required and a supplied API key cannot be empty"))
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	view, err := h.writer.Update(c.Request.Context(), meta, supplierID, configID, expected, supply.FormalConfigInput{
		Scope: req.Scope, BaseURL: req.BaseURL, APIKey: req.APIKey, ExternalConfirmed: req.ExternalConfirmed,
		ConfigGroupID: req.ConfigGroupID, Note: req.Note,
	})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if !validFormalConfigView(view, supplierID) || view.ID != configID || view.Status != "ACTIVE" || view.Revision < expected || (view.Revision != expected && view.Revision != expected+1) || view.ConfirmedRevision != view.Revision || !view.HasAPIKey {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	h.result(c, view)
}

func (h *supplyFormalConfigHandler) disable(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	supplierID, configID := c.Param("id"), c.Param("configId")
	if _, err := planPositiveID(supplierID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(configID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req disableFormalConfigRequest
	if err := decodeSupplyRequest(c, &req, []string{"expected_revision", "reason"}); err != nil {
		supplyHTTPError(c, err)
		return
	}
	expected, err := planPositiveID(req.ExpectedRevision)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	view, err := h.writer.Disable(c.Request.Context(), meta, supplierID, configID, expected)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	validRevision := view != nil && (view.Revision == expected || (expected < math.MaxInt64 && view.Revision == expected+1))
	if !validFormalConfigView(view, supplierID) || view.ID != configID || view.Status != "INACTIVE" || !validRevision {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	h.result(c, view)
}

func validFormalConfigView(view *supply.FormalConfigView, supplierID string) bool {
	if view == nil || view.SupplierID != supplierID || !positiveBigintString(view.ID) || (view.Region != "CN" && view.Region != "OVERSEAS") || strings.TrimSpace(view.Scope) == "" || strings.TrimSpace(view.BaseURL) == "" || (view.Status != "ACTIVE" && view.Status != "INACTIVE") || view.Revision == 0 || view.Revision > math.MaxInt64 || view.ConfirmedRevision == 0 || view.ConfirmedRevision > view.Revision || !positiveBigintString(view.CreatedBy) || !positiveBigintString(view.UpdatedBy) || !positiveBigintString(view.ConfirmedBy) || view.CreatedAt.IsZero() || view.UpdatedAt.Before(view.CreatedAt) || view.ConfirmedAt.Before(view.CreatedAt) || view.ConfirmedAt.After(view.UpdatedAt) {
		return false
	}
	if view.Status == "ACTIVE" && view.ConfirmedRevision != view.Revision {
		return false
	}
	if view.HasAPIKey != (view.APIKeyMask == "********") {
		return false
	}
	return true
}

func positiveBigintString(value string) bool {
	_, err := planPositiveID(value)
	return err == nil
}

func (h *supplyFormalConfigHandler) result(c *gin.Context, view *supply.FormalConfigView) {
	copy := *view
	middleware.SetIdempotencyResult(c, copy)
	response.Success(c, copy)
}
