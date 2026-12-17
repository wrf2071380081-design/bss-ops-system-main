package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"model_bss/internal/domain/supply"

	"github.com/shopspring/decimal"
)

var captureDecimal = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
var captureTokens = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)([km]?)(?:\s+tokens?)?$`)
var captureGroupedTokens = regexp.MustCompile(`(?i)^[0-9]{1,3}(?:,[0-9]{3})+(?:\.[0-9]+)?[km]?(?:\s+tokens?)?$`)
var captureSensitiveKey = regexp.MustCompile(`(?i)(?:^|_)(?:url|endpoint|auth|api_key|token|secret|password)(?:_|$)`)
var errCaptureEdit = errors.New("该字段不支持此修订")

func captureRaw(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

func captureKey(group, key string) string {
	switch {
	case group == "capacity" && key == "context_window":
		return "context_length"
	case group == "lifecycle" && key == "released_at":
		return "release_date"
	default:
		return key
	}
}

func captureDecimalValue(value string) string {
	if captureDecimal.MatchString(value) {
		if d, err := decimal.NewFromString(value); err == nil {
			return d.String()
		}
	}
	return value
}

func captureTokenValue(value string) string {
	value = strings.TrimSpace(value)
	if captureGroupedTokens.MatchString(value) {
		value = strings.ReplaceAll(value, ",", "")
	}
	match := captureTokens.FindStringSubmatch(value)
	if len(match) == 0 {
		return ""
	}
	number, err := decimal.NewFromString(match[1])
	if err != nil || !number.IsPositive() {
		return ""
	}
	switch strings.ToUpper(match[2]) {
	case "K":
		number = number.Shift(3)
	case "M":
		number = number.Shift(6)
	}
	if !number.Equal(number.Truncate(0)) {
		return ""
	}
	return number.String()
}

func captureIsTokenField(key string) bool {
	for _, prefix := range []string{"context_length", "native_context_length", "extended_context_length", "context_window", "max_input", "max_output"} {
		if key == prefix || strings.HasPrefix(key, prefix+"_") {
			return true
		}
	}
	return false
}

// DeepSeek's matching historic USD rows used a short caption for this exact
// official schedule. A change to the actual window remains a distinct price.
func capturePriceCondition(item supply.PriceItem) string {
	period := item.Dimensions["period"]
	const schedule = "01:00 - 04:00 and 06:00 - 10:00 UTC, Monday through Friday, excluding Chinese public holidays. All other hours are off-peak, including weekends and Chinese public holidays in full."
	if item.Currency == "USD" && strings.TrimSuffix(item.SourceURL, "/") == "https://api-docs.deepseek.com/quick_start/pricing" &&
		(period == "PEAK" || period == "OFF_PEAK") && item.Condition == schedule+" · 时段 "+period {
		return "标准 API 计费 · 时段 " + period
	}
	return item.Condition
}

func capturePriceScope(item supply.PriceItem) string {
	dimensions := item.Dimensions
	if len(dimensions) == 0 {
		dimensions = map[string]string{}
	}
	return string(captureRaw([]any{item.TaskType, strings.TrimSpace(item.Label), item.Currency, item.UnitCode,
		captureDecimalValue(item.UnitQuantity), capturePriceCondition(item), dimensions}))
}

type captureFact struct {
	key      string
	value    string
	evidence captureEvidence
}

// Key and value have separate meanings. A change in conditions must not replace
// a different price, and a change in typography or provenance is not a new rate.
func captureReadFact(raw json.RawMessage, path string) (captureFact, bool) {
	group, _, _ := strings.Cut(path, ".")
	switch group {
	case "name", "company", "official_id", "model_type", "input_modalities", "output_modalities":
		var value string
		if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" {
			return captureFact{}, false
		}
		if value == "FILE" && (group == "model_type" || group == "output_modalities") {
			return captureFact{}, false
		}
		key := group
		if group == "input_modalities" || group == "output_modalities" {
			key += "." + value
		}
		return captureFact{key, value, captureEvidence{Value: value}}, true
	case "capacity", "api_access", "lifecycle":
		var item supply.OfficialFact
		if json.Unmarshal(raw, &item) != nil || item.Key == "" {
			return captureFact{}, false
		}
		key := captureKey(group, item.Key)
		value := strings.TrimSpace(item.Value)
		unit := item.Unit
		if group == "capacity" && captureIsTokenField(key) && (unit == "" || strings.EqualFold(unit, "TOKEN") || strings.EqualFold(unit, "TOKENS")) {
			if normalized := captureTokenValue(value); normalized != "" {
				value = normalized
				unit = "TOKEN"
			}
		}
		return captureFact{group + "." + key,
			string(captureRaw([]string{value, unit, item.Semantics, item.Condition, item.Scope, item.Disclosure})),
			captureEvidence{Value: item.Value, Scope: captureTerms(item.Scope, item.Condition, item.Semantics, item.Unit), SourceURL: item.SourceURL, Quote: item.Quote}}, true
	case "abilities":
		var item supply.Ability
		if json.Unmarshal(raw, &item) != nil || item.Key == "" {
			return captureFact{}, false
		}
		return captureFact{group + "." + item.Key, string(captureRaw([]string{item.State, item.Description, item.Condition, item.Scope})),
			captureEvidence{Value: captureTerms(item.State, item.Description), Scope: captureTerms(item.Condition, item.Scope), SourceURL: item.SourceURL, Quote: item.Quote}}, true
	case "price_items":
		var item supply.PriceItem
		if json.Unmarshal(raw, &item) != nil || item.TaskType == "" {
			return captureFact{}, false
		}
		key := capturePriceScope(item)
		dimensions := maps.Clone(item.Dimensions)
		dimensionKeys := slices.Sorted(maps.Keys(dimensions))
		terms := []string{item.Condition}
		for _, k := range dimensionKeys {
			terms = append(terms, k+"="+dimensions[k])
		}
		return captureFact{group + "." + key, captureDecimalValue(item.Amount), captureEvidence{
			Value:    fmt.Sprintf("%s %s / %s %s", item.Amount, item.Currency, item.UnitQuantity, item.UnitCode),
			Currency: item.Currency, Scope: captureTerms(terms...), Dimensions: dimensions, SourceURL: item.SourceURL,
		}}, true
	case "sources":
		var item supply.Source
		if json.Unmarshal(raw, &item) != nil || item.URL == "" {
			return captureFact{}, false
		}
		return captureFact{group + "." + item.URL, item.Kind, captureEvidence{Value: item.URL, SourceURL: item.URL}}, true
	}
	return captureFact{}, false
}

func captureTerms(values ...string) string {
	var terms []string
	for _, value := range values {
		if value != "" {
			terms = append(terms, value)
		}
	}
	return strings.Join(terms, " · ")
}

func captureFieldID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x", sum[:12])
}

func captureStoredFields(data supply.ModelData) map[string][]captureField {
	fields := make(map[string][]captureField)
	add := func(path, label, group string, value any) {
		raw := captureRaw(value)
		fact, ok := captureReadFact(raw, path)
		if !ok {
			return
		}
		field := captureField{ID: captureFieldID(fact.key), Path: path, Label: label, Group: group, Raw: raw, Current: &fact.evidence}
		fields[fact.key] = append(fields[fact.key], field)
	}
	add("company", "原厂", "身份", data.Company)
	add("official_id", "官方 Model ID", "身份", data.OfficialID)
	add("name", "平台模型名称", "身份", data.Name)
	add("model_type", "模型类型", "身份", data.ModelType)
	for _, value := range data.InputModalities {
		add("input_modalities."+value, "输入 · "+value, "模态", value)
	}
	for _, value := range data.OutputModalities {
		add("output_modalities."+value, "输出 · "+value, "模态", value)
	}
	for _, group := range []struct {
		path, label string
		items       []supply.OfficialFact
	}{{"capacity", "规格", data.Capacity}, {"api_access", "API", data.APIAccess}, {"lifecycle", "生命周期", data.Lifecycle}} {
		for _, item := range group.items {
			label := item.Label
			if label == "" {
				label = item.Key
			}
			add(group.path+"."+item.Key, label, group.label, item)
		}
	}
	for _, item := range data.Abilities {
		label := item.Label
		if label == "" {
			label = item.Key
		}
		add("abilities."+item.Key, label, "能力", item)
	}
	for _, item := range data.PriceItems {
		add("price_items."+item.ItemKey, captureTerms(item.Label, item.Dimensions["period"]), "计费", item)
	}
	for _, item := range data.Sources {
		add("sources."+item.URL, item.Label, "来源", item)
	}
	return fields
}

func captureIdentityField(path string) bool {
	switch path {
	case "company", "official_id", "name", "model_type":
		return true
	}
	return false
}

func captureProtectedField(path string, data supply.ModelData) bool {
	return captureIdentityField(path) && (path != "model_type" || data.ModelType != "")
}

func compareModelCapture(observed captureObservedModel, current *supply.StandardModel, identityReason string) (fields, context []captureField) {
	fields, context = []captureField{}, []captureField{}
	old := map[string][]captureField{}
	if current != nil {
		old = captureStoredFields(current.Data)
	}
	observations := make(map[string]int)
	for _, field := range observed.Fields {
		if fact, valid := captureReadFact(field.Raw, field.Path); valid {
			observations[fact.key]++
		}
	}
	seen := make(map[string]bool)
	for _, field := range observed.Fields {
		fact, valid := captureReadFact(field.Raw, field.Path)
		field.Status, field.Current, field.Correction, field.Editor = "pending", nil, "", nil
		field.RequiresConfirmation, field.WarningConfirmed = false, false
		if field.Label == "" {
			field.Label = field.Path
		}
		if field.Candidate.Value == "" && valid {
			field.Candidate.Value = fact.evidence.Value
		}
		if !valid {
			field.CanAdopt = false
			if field.Kind == "" || field.Kind == "added" || field.Kind == "changed" {
				field.Kind = "incompatible"
			}
			field.Status = "reference"
			context = append(context, field)
			continue
		}
		matches := old[fact.key]
		seen[fact.key] = true
		var equal bool
		if len(matches) == 1 {
			field.Current = matches[0].Current
			before, _ := captureReadFact(matches[0].Raw, matches[0].Path)
			equal = before.value == fact.value
		}
		switch {
		case identityReason != "":
			field.Kind, field.Reason, field.CanAdopt = "conflict", identityReason, false
		case observations[fact.key] > 1 || len(matches) > 1:
			field.Kind, field.Reason, field.CanAdopt = "conflict", "同一字段有多个匹配值，请核对来源或计费条件", false
		case equal && (field.CanAdopt || field.Kind == "unchanged"):
			field.Kind, field.Reason, field.CanAdopt = "unchanged", "", false
		case current != nil && captureProtectedField(field.Path, current.Data):
			field.Kind, field.Reason, field.CanAdopt = "incompatible", "官网资料供对照，正式模型身份和展示名由标准模型库维护", false
		case !field.CanAdopt:
			if field.Kind == "" || field.Kind == "added" || field.Kind == "changed" {
				field.Kind = "evidence"
			}
		case len(matches) == 1:
			field.Kind = "changed"
		default:
			field.Kind = "added"
		}
		if !(field.Kind == "evidence" && field.Current != nil && (equal || field.Candidate.Value == field.Current.Value)) {
			captureAddConfirmation(&field)
		}
		field.Editor = modelCaptureEditor(field)
		if field.Kind == "unchanged" || field.Kind == "missing" || field.Kind == "incompatible" ||
			(field.Kind == "evidence" && field.Current != nil &&
				(equal || field.Candidate.Value == field.Current.Value || field.Candidate.Value == "UNVERIFIED")) {
			field.Status = "reference"
			context = append(context, field)
		} else {
			fields = append(fields, field)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(old)) {
		if !seen[key] {
			for _, field := range old[key] {
				field.Status, field.Kind, field.Reason = "reference", "missing", "保留原有资料"
				field.Candidate = captureEvidence{Value: "本次未取得证据"}
				context = append(context, field)
			}
		}
	}
	// Keep legacy candidate IDs usable while resolving duplicates independently.
	ids := make(map[string]int)
	for _, list := range [][]captureField{fields, context} {
		for i := range list {
			field := &list[i]
			if field.ID == "" {
				field.ID = captureFieldID(field.Path)
			}
			id := field.ID
			ids[id]++
			if ids[id] > 1 {
				field.ID = captureFieldID(fmt.Sprintf("%s/%d", id, ids[id]))
			}
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	}
	return fields, context
}

func modelCaptureEditor(field captureField) *captureEditor {
	if !field.CanAdopt {
		return nil
	}
	if field.Path == "name" {
		var value string
		if json.Unmarshal(field.Raw, &value) == nil {
			return &captureEditor{Kind: "name", Value: value}
		}
		return nil
	}
	group, key, _ := strings.Cut(field.Path, ".")
	var item map[string]any
	if json.Unmarshal(field.Raw, &item) != nil {
		return nil
	}
	switch group {
	case "price_items":
		if value, ok := item["amount"].(string); ok {
			return &captureEditor{Kind: "amount", Value: value}
		}
	case "abilities":
		if value, ok := item["state"].(string); ok {
			return &captureEditor{Kind: "state", Value: value}
		}
	case "capacity", "lifecycle", "api_access":
		if group == "api_access" && captureSensitiveKey.MatchString(key) {
			return nil
		}
		if value, ok := item["value"].(string); ok {
			kind := "text"
			if group == "capacity" && captureIsTokenField(key) {
				kind = "tokens"
			}
			return &captureEditor{Kind: kind, Value: value}
		}
	}
	return nil
}

func editCaptureField(field captureField, value string) error {
	_, err := captureEditedRaw(field, value)
	return err
}

func captureEditedRaw(field captureField, value string) (json.RawMessage, error) {
	editor := modelCaptureEditor(field)
	value = strings.TrimSpace(value)
	if editor == nil || value == "" || strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 }) {
		return nil, errCaptureEdit
	}
	if editor.Kind == "name" {
		return captureRaw(value), nil
	}
	var item map[string]json.RawMessage
	if json.Unmarshal(field.Raw, &item) != nil {
		return nil, errCaptureEdit
	}
	switch editor.Kind {
	case "amount":
		var price supply.PriceItem
		if json.Unmarshal(field.Raw, &price) != nil {
			return nil, errCaptureEdit
		}
		price.Amount = value
		if err := supply.ValidatePriceItems([]supply.PriceItem{price}); err != nil {
			return nil, err
		}
		item["amount"] = captureRaw(value)
	case "state":
		if !slices.Contains([]string{"SUPPORTED", "UNSUPPORTED", "UNDISCLOSED", "UNVERIFIED"}, value) {
			return nil, errCaptureEdit
		}
		item["state"] = captureRaw(value)
		if value != editor.Value {
			item["description"] = captureRaw("")
		}
	case "tokens":
		value = captureTokenValue(value)
		if value == "" {
			return nil, errCaptureEdit
		}
		item["value"] = captureRaw(value)
	case "text":
		item["value"] = captureRaw(value)
	}
	return captureRaw(item), nil
}
