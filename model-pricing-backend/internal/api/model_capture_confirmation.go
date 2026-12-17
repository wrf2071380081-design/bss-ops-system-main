package api

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"model_bss/internal/domain/supply"
)

func catalogQueueKey(value string) bool {
	return value != "" && utf8.RuneCountInString(value) <= 512 && strings.TrimSpace(value) == value &&
		utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (d captureDecisionInput) valid() bool {
	if !captureUUID(d.RequestID) || len(d.Items) == 0 || len(d.Items) > 50 ||
		utf8.RuneCountInString(d.Reason) > 500 {
		return false
	}
	switch d.Decision {
	case "approve", "reject", "recollect":
	default:
		return false
	}
	seen := make(map[string]bool)
	for _, item := range d.Items {
		if !catalogQueueKey(item.ID) || !catalogQueueKey(item.Version) || seen[item.ID] || len(item.FieldIDs) == 0 || len(item.FieldIDs) > 500 {
			return false
		}
		seen[item.ID] = true
		fields := make(map[string]bool)
		for _, field := range item.FieldIDs {
			if !catalogQueueKey(field) || fields[field] {
				return false
			}
			fields[field] = true
		}
		for _, edit := range item.Edits {
			if d.Decision != "approve" || !fields[edit.FieldID] || strings.TrimSpace(edit.Value) == "" ||
				utf8.RuneCountInString(edit.Value) > 500 || strings.IndexFunc(edit.Value, unicode.IsControl) >= 0 {
				return false
			}
			delete(fields, edit.FieldID)
		}
	}
	for _, item := range d.Items {
		seen := make(map[string]bool, len(item.AcknowledgedFieldIDs))
		for _, id := range item.AcknowledgedFieldIDs {
			if d.Decision != "approve" || seen[id] || !slices.Contains(item.FieldIDs, id) {
				return false
			}
			seen[id] = true
		}
	}
	return true
}

// Confirming a warning covers missing excerpts, not absent values or an
// observation whose typed data cannot be applied to the standard model.
func captureMayConfirmEvidence(field captureField) bool {
	if field.Kind != "evidence" || field.Status != "pending" || strings.TrimSpace(field.Candidate.Value) == "" {
		return false
	}
	group, key, _ := strings.Cut(field.Path, ".")
	switch group {
	case "model_type", "input_modalities", "output_modalities", "price_items":
	case "capacity", "lifecycle", "api_access":
		var fact supply.OfficialFact
		if json.Unmarshal(field.Raw, &fact) != nil || strings.TrimSpace(fact.Value) == "" || fact.Disclosure == "UNDISCLOSED" {
			return false
		}
		if group == "capacity" && captureIsTokenField(captureKey(group, fact.Key)) && captureTokenValue(fact.Value) == "" {
			return false
		}
		if group == "api_access" && (captureSensitiveKey.MatchString(key) || captureSensitiveKey.MatchString(fact.Key)) {
			return false
		}
	case "abilities":
		var ability supply.Ability
		if json.Unmarshal(field.Raw, &ability) != nil || (ability.State != "SUPPORTED" && ability.State != "UNSUPPORTED") {
			return false
		}
	default:
		return false
	}
	var model supply.ModelData
	field.Correction = ""
	if err := captureMergeField(&model, field, false); err != nil {
		return false
	}
	_, err := supply.NewStandardModel("1", "1", model, time.Time{})
	return err == nil
}

func captureAddConfirmation(field *captureField) {
	if !captureMayConfirmEvidence(*field) {
		return
	}
	field.CanAdopt = true
	field.RequiresConfirmation = true
	field.Editor = modelCaptureEditor(*field)
}

func captureApprovalMessage(field captureField, acknowledged bool) string {
	if !field.CanAdopt {
		return "存在无法采纳的字段，请核对候选值或入库格式"
	}
	if field.RequiresConfirmation && !acknowledged {
		return "请核对并确认所选字段的证据提示后再通过"
	}
	return ""
}

func captureFieldCanPublish(field captureField) bool {
	return field.CanAdopt && (!field.RequiresConfirmation || field.WarningConfirmed)
}
