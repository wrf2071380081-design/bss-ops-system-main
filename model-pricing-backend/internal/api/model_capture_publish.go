package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplypg"

	"github.com/gin-gonic/gin"
)

var (
	errCaptureVerified = errors.New("更新会重置模型核验状态，请通过标准模型库维护")
	errCaptureIdentity = errors.New("正式资料身份有冲突，请核对模型名称和调用标识")
	errCaptureNoFields = errors.New("没有已通过且可入库的字段")
)

type untypedCaptureWriter interface {
	CreateUntypedCapture(context.Context, supply.WriteMeta, supply.ModelData) (*supply.StandardModel, error)
	CompleteUntypedCapture(context.Context, supply.WriteMeta, string, uint64, supply.ModelData) (*supply.StandardModel, error)
}

func captureMergeItem[T any](items []T, next T, key func(T) string, keep func(T, T) T) ([]T, error) {
	result := slices.Clone(items)
	target := key(next)
	match := -1
	for i, item := range result {
		if key(item) != target {
			continue
		}
		if match >= 0 {
			return nil, errCaptureIdentity
		}
		match = i
	}
	if match >= 0 {
		result[match] = keep(next, result[match])
	} else {
		result = append(result, next)
	}
	return result, nil
}

func captureMergeField(data *supply.ModelData, field captureField, updating bool) error {
	raw := field.Raw
	var err error
	if field.Correction != "" {
		raw, err = captureEditedRaw(field, field.Correction)
		if err != nil {
			return err
		}
	}
	fact, valid := captureReadFact(raw, field.Path)
	if !valid {
		return errors.New("该字段无法写入现有标准模型")
	}
	if captureIdentityField(field.Path) {
		if updating && captureProtectedField(field.Path, *data) {
			return errCaptureIdentity
		}
		switch field.Path {
		case "company":
			data.Company = fact.value
		case "official_id":
			data.OfficialID = fact.value
		case "name":
			data.Name = fact.value
		case "model_type":
			data.ModelType = fact.value
		}
		return nil
	}
	group, _, _ := strings.Cut(field.Path, ".")
	switch group {
	case "input_modalities":
		if !slices.Contains(data.InputModalities, fact.value) {
			data.InputModalities = append(slices.Clone(data.InputModalities), fact.value)
		}
	case "output_modalities":
		if !slices.Contains(data.OutputModalities, fact.value) {
			data.OutputModalities = append(slices.Clone(data.OutputModalities), fact.value)
		}
	case "capacity", "api_access", "lifecycle":
		var next supply.OfficialFact
		if err = json.Unmarshal(raw, &next); err != nil {
			return err
		}
		if field.RequiresConfirmation && field.WarningConfirmed && next.Disclosure == "UNVERIFIED" {
			// The decision receipt retains the warning acknowledgement. The
			// reviewed value can be displayed without fabricating a source quote.
			next.Disclosure = "DISCLOSED"
		}
		switch group {
		case "capacity":
			data.Capacity, err = mergeCaptureFact(data.Capacity, next, group)
		case "api_access":
			data.APIAccess, err = mergeCaptureFact(data.APIAccess, next, group)
		case "lifecycle":
			data.Lifecycle, err = mergeCaptureFact(data.Lifecycle, next, group)
		}
	case "abilities":
		var next supply.Ability
		if err = json.Unmarshal(raw, &next); err != nil {
			return err
		}
		data.Abilities, err = captureMergeItem(data.Abilities, next, func(i supply.Ability) string { return i.Key },
			func(value, _ supply.Ability) supply.Ability { return value })
	case "price_items":
		var next supply.PriceItem
		if err = json.Unmarshal(raw, &next); err != nil {
			return err
		}
		if err = supply.ValidatePriceItems([]supply.PriceItem{next}); err != nil {
			return err
		}
		data.PriceItems, err = captureMergeItem(data.PriceItems, next, capturePriceScope, func(value, old supply.PriceItem) supply.PriceItem {
			value.ItemKey = old.ItemKey
			return value
		})
	case "sources":
		var next supply.Source
		if err = json.Unmarshal(raw, &next); err != nil {
			return err
		}
		data.Sources, err = captureMergeItem(data.Sources, next, func(i supply.Source) string { return i.URL },
			func(value, _ supply.Source) supply.Source { return value })
	default:
		return errors.New("该字段无法写入现有标准模型")
	}
	return err
}

func mergeCaptureFact(items []supply.OfficialFact, next supply.OfficialFact, group string) ([]supply.OfficialFact, error) {
	return captureMergeItem(items, next, func(i supply.OfficialFact) string { return captureKey(group, i.Key) },
		func(value, old supply.OfficialFact) supply.OfficialFact {
			value.Key = old.Key
			return value
		})
}

func capturePublicationData(before *supply.StandardModel, fields []captureField) (supply.ModelData, error) {
	var data supply.ModelData
	if before != nil {
		data = before.Clone().Data
	}
	applied := 0
	for _, field := range fields {
		if field.Status != "approved" {
			continue
		}
		if !captureFieldCanPublish(field) {
			return supply.ModelData{}, errors.New("已通过字段存在未核实资料")
		}
		if err := captureMergeField(&data, field, before != nil); err != nil {
			return supply.ModelData{}, err
		}
		applied++
	}
	if applied == 0 {
		return supply.ModelData{}, errCaptureNoFields
	}
	if before == nil && (data.Company == "" || data.OfficialID == "" || data.Name == "") {
		return supply.ModelData{}, errors.New("新增模型需确认原厂、官方 ID 和名称")
	}
	return data, nil
}

func captureRegistrationField(field captureField) bool {
	return field.Path == "company" || field.Path == "official_id" || field.Path == "name"
}

func captureRegistrationFields(fields []captureField) []captureField {
	return slices.DeleteFunc(slices.Clone(fields), func(field captureField) bool {
		return !captureRegistrationField(field)
	})
}

// The supplier workbook resolves an active model by official ID or display name,
// without a vendor in the matching key. Protect that path for capture-created
// models only, while continuing to use the existing database uniqueness check.
func captureCheckImportIdentity(ctx context.Context, tx *sql.Tx, data supply.ModelData) error {
	var ambiguous bool
	const query = `SELECT EXISTS(SELECT 1 FROM public.standard_model
		WHERE status='ACTIVE' AND (lower(trim(official_id)) IN (lower(trim($1)),lower(trim($2)))
		   OR lower(trim(name)) IN (lower(trim($1)),lower(trim($2)))))`
	if err := tx.QueryRowContext(ctx, query, data.OfficialID, data.Name).Scan(&ambiguous); err != nil {
		return err
	}
	if ambiguous {
		return errCaptureIdentity
	}
	return nil
}

// The caller has locked the candidate and owns the idempotent transaction. Model
// versions, business logs and the capture receipt use that same transaction.
func publishModelCapture(c *gin.Context, deps *SupplyDeps, savedModelID string, savedRevision uint64, fields []captureField) (*supply.StandardModel, error) {
	if deps == nil || deps.Writer == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if !supplyCanMaintain(c) {
		return nil, supply.ErrForbidden
	}
	meta, err := supplyWriteMeta(c, "模型抓取审核确认")
	if err != nil {
		return nil, err
	}
	ctx := c.Request.Context()
	tx, err := supplypg.GORMModelTxFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if savedModelID == "" {
		values, err := capturePublicationData(nil, fields)
		if err != nil {
			return nil, err
		}
		if err := captureCheckImportIdentity(ctx, tx, values); err != nil {
			return nil, err
		}
		if values.ModelType == "" {
			writer, ok := deps.Writer.(untypedCaptureWriter)
			if !ok {
				return nil, supply.ErrDependencyUnavailable
			}
			return writer.CreateUntypedCapture(ctx, meta, values)
		}
		return deps.Writer.Create(ctx, meta, values)
	}
	work, err := supplypg.NewModelUnitOfWork("public", supplypg.GORMModelTxFromContext, supplypg.AppendModelOperationLog)
	if err != nil {
		return nil, err
	}
	var result *supply.StandardModel
	err = work.Within(ctx, func(models supply.ModelTransaction) error {
		before, err := models.GetForUpdate(ctx, savedModelID)
		if err != nil {
			return err
		}
		if before == nil || before.Revision != savedRevision {
			return supply.ErrRevisionConflict
		}
		if before.VerifyStatus == "VERIFIED" {
			return errCaptureVerified
		}
		values, err := capturePublicationData(before, fields)
		if err != nil {
			return err
		}
		if before.Status == "INACTIVE" && before.Data.ModelType == "" && values.ModelType != "" {
			var pendingCapture bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM model_catalog.capture_receipts
				WHERE result->>'modelId'=$1 AND result->>'awaitingType'='true')`, before.ID).Scan(&pendingCapture); err != nil {
				return err
			}
			if pendingCapture {
				if err := captureCheckImportIdentity(ctx, tx, values); err != nil {
					return err
				}
				writer, ok := deps.Writer.(untypedCaptureWriter)
				if !ok {
					return supply.ErrDependencyUnavailable
				}
				result, err = writer.CompleteUntypedCapture(ctx, meta, before.ID, savedRevision, values)
				return err
			}
		}
		result, err = deps.Writer.Update(ctx, meta, before.ID, savedRevision, values)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("模型入库未完成: %w", err)
	}
	return result, nil
}
