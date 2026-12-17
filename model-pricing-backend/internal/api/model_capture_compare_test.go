package api

import (
	"slices"
	"testing"

	"model_bss/internal/domain/supply"
)

func captureTestField(path string, raw any) captureField {
	value := captureRaw(raw)
	fact, _ := captureReadFact(value, path)
	return captureField{ID: captureFieldID(path), Path: path, Label: path, Candidate: fact.evidence, CanAdopt: true, Raw: value}
}

func TestModelCaptureComparesWithoutReplacingVendorIdentityOrOtherPrices(t *testing.T) {
	oldUSD := supply.PriceItem{
		ItemKey: "prior_usd", Label: "输出", TaskType: "TEXT_OUTPUT", Amount: "3.96000000",
		Currency: "USD", UnitCode: "TOKEN", UnitQuantity: "1000000",
		Condition: "标准 API 计费 · 时段 PEAK", Dimensions: map[string]string{"period": "PEAK"},
		SourceURL: "https://api-docs.deepseek.com/quick_start/pricing/",
	}
	english := oldUSD
	english.ItemKey = "english"
	english.Amount = "3.96"
	english.Condition = "01:00 - 04:00 and 06:00 - 10:00 UTC, Monday through Friday, excluding Chinese public holidays. All other hours are off-peak, including weekends and Chinese public holidays in full. · 时段 PEAK"
	chinese := english
	chinese.ItemKey, chinese.Currency, chinese.Amount = "chinese", "CNY", "27"
	chinese.SourceURL = "https://api-docs.deepseek.com/zh-cn/quick_start/pricing/"
	baseline := &supply.StandardModel{ID: "8", Data: supply.ModelData{
		Company: "DeepSeek", OfficialID: "deepseek-v4-pro", Name: "Deepseek V4 Pro 0813",
		ModelType: "TEXT", InputModalities: []string{"TEXT", "AUDIO"},
		Capacity:   []supply.OfficialFact{{Key: "context_window", Value: "1M", Disclosure: "DISCLOSED"}},
		PriceItems: []supply.PriceItem{oldUSD},
	}}
	observed := captureObservedModel{NativeID: "deepseek-v4-pro", Fields: []captureField{
		captureTestField("name", "DeepSeek-V4-Pro"),
		captureTestField("capacity.context_length", supply.OfficialFact{Key: "context_length", Value: "1000000", Disclosure: "DISCLOSED", Unit: "TOKEN"}),
		captureTestField("price_items.english", english),
		captureTestField("price_items.chinese", chinese),
		captureTestField("input_modalities.IMAGE", "IMAGE"),
	}}
	fields, refs := compareModelCapture(observed, baseline, "")
	if len(fields) != 2 {
		t.Fatalf("want CNY and image only, got %+v", fields)
	}
	for _, path := range []string{"name", "price_items.english", "capacity.context_length", "input_modalities.AUDIO"} {
		if !slices.ContainsFunc(refs, func(f captureField) bool { return f.Path == path && !f.CanAdopt }) {
			t.Fatalf("missing readonly %q", path)
		}
	}
	for i := range fields {
		fields[i].Status = "approved"
		if fields[i].Path == "price_items.chinese" {
			fields[i].Correction = "28.00"
		}
	}
	result, err := capturePublicationData(baseline, fields)
	if err != nil || result.Name != baseline.Data.Name || len(result.PriceItems) != 2 ||
		result.PriceItems[0].Amount != oldUSD.Amount || result.PriceItems[1].Amount != "28.00" ||
		!slices.Equal(result.InputModalities, []string{"TEXT", "AUDIO", "IMAGE"}) {
		t.Fatalf("unexpected selected write: %+v %v", result, err)
	}
}

func TestModelCaptureFileInputOnly(t *testing.T) {
	before := &supply.StandardModel{Data: supply.ModelData{InputModalities: []string{"TEXT"}}}
	observation := captureObservedModel{Fields: []captureField{
		captureTestField("input_modalities.FILE", "FILE"),
		captureTestField("output_modalities.FILE", "FILE"),
		captureTestField("model_type", "FILE"),
	}}
	fields, refs := compareModelCapture(observation, before, "")
	if len(fields) != 1 || fields[0].Path != "input_modalities.FILE" || !fields[0].CanAdopt ||
		slices.ContainsFunc(refs, func(f captureField) bool { return f.CanAdopt }) {
		t.Fatalf("unexpected file candidates: %+v %+v", fields, refs)
	}
	fields[0].Status = "approved"
	data, err := capturePublicationData(before, fields)
	if err != nil || !slices.Equal(data.InputModalities, []string{"TEXT", "FILE"}) {
		t.Fatal(data, err)
	}
}

func TestModelCapturePreservesAmbiguousIdentityAndUnsupportedPrice(t *testing.T) {
	price := captureTestField("agent.price.credit", map[string]any{"display": "5 credits"})
	price.CanAdopt, price.Kind = false, "incompatible"
	observation := captureObservedModel{NativeID: "provider/namespacE:v2", Fields: []captureField{
		captureTestField("official_id", "provider/namespacE:v2"), price,
	}}
	fields, refs := compareModelCapture(observation, nil, "可能是已有模型")
	if len(fields) != 1 || len(refs) != 1 || fields[0].Kind != "conflict" || fields[0].CanAdopt {
		t.Fatalf("unexpected candidate: %+v %+v", fields, refs)
	}
	fields[0].Status = "approved"
	if _, err := capturePublicationData(nil, fields); err == nil {
		t.Fatal("ambiguous candidate was eligible")
	}
}

func TestModelCaptureNewModelKeepsOpaqueOfficialIdentifier(t *testing.T) {
	var fields []captureField
	for path, value := range map[string]string{
		"company": "Example", "name": "Example 2.5", "official_id": "vendor/Model.2.5:preview", "model_type": "TEXT",
	} {
		field := captureTestField(path, value)
		field.Status = "approved"
		fields = append(fields, field)
	}
	data, err := capturePublicationData(nil, fields)
	if err != nil || data.OfficialID != "vendor/Model.2.5:preview" {
		t.Fatalf("model ID was changed: %+v %v", data, err)
	}
}

func TestModelCaptureCanPartiallyPublishAfterNewIdentityIsApproved(t *testing.T) {
	row := captureCandidateRow{Status: "partial", SyncStatus: "pending"}
	for path, value := range map[string]string{
		"company": "Example", "name": "Example 2.5", "official_id": "vendor/Model.2.5:preview", "model_type": "TEXT",
	} {
		field := captureTestField(path, value)
		field.Status = "approved"
		if path == "official_id" {
			field.Status = "pending"
		}
		row.Profile.Fields = append(row.Profile.Fields, field)
	}
	if captureSyncReady(row) {
		t.Fatal("new model must not publish before its official ID is approved")
	}
	for i := range row.Profile.Fields {
		if row.Profile.Fields[i].Path != "model_type" {
			row.Profile.Fields[i].Status = "approved"
		} else {
			row.Profile.Fields[i].Status = "pending"
		}
	}
	row.Profile.Fields = append(row.Profile.Fields, captureField{Path: "capacity.context_length", Status: "pending"})
	if !captureSyncReady(row) {
		t.Fatal("a pending type or specification must not block a new model with complete approved identity")
	}
	data, err := capturePublicationData(nil, row.Profile.Fields)
	if err != nil || data.ModelType != "" {
		t.Fatalf("expected a new model with a pending type: %+v %v", data, err)
	}
	model := &supply.StandardModel{Data: data}
	observed := captureObservedModel{Fields: []captureField{captureTestField("model_type", "IMAGE")}}
	fields, _ := compareModelCapture(observed, model, "")
	if len(fields) != 1 || !fields[0].CanAdopt {
		t.Fatalf("the missing type should be reviewable: %+v", fields)
	}
	fields[0].Status = "approved"
	filled, err := capturePublicationData(model, fields)
	if err != nil || filled.ModelType != "IMAGE" || filled.OfficialID != data.OfficialID {
		t.Fatalf("the later publication must fill the type of the same model: %+v %v", filled, err)
	}
	model.Data.ModelType = "VIDEO"
	if _, err = capturePublicationData(model, fields); err == nil {
		t.Fatal("capture must not overwrite an assigned model type")
	}
}
