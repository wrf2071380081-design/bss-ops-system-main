package api

import (
	"encoding/json"
	"strings"
	"testing"

	"model_bss/internal/domain/supply"
)

func TestCaptureTrialSourceBoundary(t *testing.T) {
	for _, raw := range []string{"https://127.1", "https://0x7f.0.0.1", "https://[::1]", "https://models.internal", "https://docs.home.arpa",
		"http://vendor.com", "https://me:pass@vendor.com", "https://vendor.com:8443", "https://vendor.com/?access_token=x", "https://vendor.com/path%0D", "https://vendor.com/#fragment"} {
		if captureTrialURL(raw) {
			t.Fatalf("accepted %q", raw)
		}
	}
	vendor, err := captureTrialSource(captureScope{OfficialURL: "https://vendor.cn", VendorName: "Studio"})
	if err != nil || vendor.PriceRegion != "CN_MAINLAND" {
		t.Fatalf("expected domestic vendor: %+v %v", vendor, err)
	}
	d := captureDelivery{Snapshot: json.RawMessage(`{"sourceProfile":{"priceRegion":"INTERNATIONAL","sources":[
		{"url":"https://127.1","kind":"docs","verified":true},
		{"url":"https://vendor.cn/models","kind":"catalog","verified":true,"identityEvidence":true},
		{"url":"https://vendor.cn/models","kind":"docs","verified":true},
		{"url":"https://other.org/mcp","kind":"mcp","verified":false,"tools":["get_model"]},
		{"url":"https://vendor.cn/mcp","kind":"mcp","verified":true,"tools":["get_docs","get_docs","bad/name"]}
	]}}`)}
	if capturePrepareTrial(&d, vendor) != "CN_MAINLAND" {
		t.Fatal("worker changed domestic price region")
	}
	var out struct {
		Profile captureSourceProfile `json:"sourceProfile"`
	}
	if err = json.Unmarshal(d.Snapshot, &out); err != nil {
		t.Fatal(err)
	}
	sources := out.Profile.Sources
	if len(sources) != 3 || sources[0].IdentityEvidence || len(sources[1].Tools) != 0 || captureJSON(sources[2].Tools) != `["get_docs"]` {
		t.Fatalf("unexpected profile: %s", d.Snapshot)
	}
	selection := captureEnableInput{URLs: []string{sources[0].URL}, PriceRegion: "CN_MAINLAND"}
	if _, err = out.Profile.confirm(vendor, selection); err == nil {
		t.Fatal("accepted forged identity evidence")
	}
	sources[0].IdentityEvidence = true
	selection.PriceRegion = "INTERNATIONAL"
	if _, err = out.Profile.confirm(vendor, selection); err == nil {
		t.Fatal("domestic price region overridden")
	}
}

func TestCaptureTrialMarket(t *testing.T) {
	base := supply.PriceItem{ItemKey: "input", Label: "输入", TaskType: "TEXT_INPUT", Currency: "CNY", Amount: "2", UnitCode: "TOKEN", UnitQuantity: "1000", SourceURL: "https://vendor.cn/prices"}
	if !trialMainlandItem(base, captureEvidence{}) || trialMainlandItem(base, captureEvidence{Quote: "国际版 2 元"}) {
		t.Fatal("mainland price scope lost")
	}
	other := base
	other.SourceURL = "https://vendor.com/prices"
	if trialMainlandItem(other, captureEvidence{}) || !trialMainlandItem(other, captureEvidence{Quote: "中国内地 2 元"}) {
		t.Fatal("cannot infer region from currency alone")
	}
	foreign := base
	foreign.Currency = "USD"
	overseas := base
	overseas.Dimensions = map[string]string{"region": "中国香港"}
	for _, region := range []string{"UNKNOWN", "CN_MAINLAND", "INTERNATIONAL"} {
		observation := captureObservedModel{Data: supply.ModelData{PriceItems: []supply.PriceItem{base, foreign, overseas}}}
		for _, item := range observation.Data.PriceItems {
			observation.Fields = append(observation.Fields, captureField{Path: "price_items.input", Raw: captureRaw(item), CanAdopt: true})
		}
		captureRegionPrices(&observation, region)
		switch region {
		case "UNKNOWN":
			fields, refs := compareModelCapture(observation, nil, "")
			if len(observation.Data.PriceItems) != 0 || len(fields) != 0 || len(refs) != 3 || refs[0].CanAdopt || !strings.Contains(refs[0].Reason, "仅供参考") {
				t.Fatalf("unconfirmed prices were adoptable: %+v %+v", fields, refs)
			}
		case "CN_MAINLAND":
			if len(observation.Data.PriceItems) != 1 || len(observation.Fields) != 1 || !observation.Fields[0].CanAdopt {
				t.Fatalf("wrong domestic prices: %+v", observation)
			}
		case "INTERNATIONAL":
			if len(observation.Data.PriceItems) != 3 || len(observation.Fields) != 3 {
				t.Fatal("international pricing changed")
			}
		}
	}
}
