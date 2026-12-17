package api

import (
	"testing"

	"github.com/google/uuid"
	"model_bss/internal/domain/supply"
)

func TestModelCaptureEvidenceWarningCanBeConfirmedWithoutInventingProof(t *testing.T) {
	lifecycle := captureTestField("lifecycle.retirement_date", supply.OfficialFact{
		Key: "retirement_date", Disclosure: "UNVERIFIED", Value: "Not sooner than June 9, 2027", SourceURL: "https://example.com/lifecycle",
	})
	modelType := captureTestField("model_type", "IMAGE")
	missing := captureTestField("capacity.max_input", supply.OfficialFact{Key: "max_input", Disclosure: "UNVERIFIED"})
	nonToken := captureTestField("capacity.max_output", supply.OfficialFact{Key: "max_output", Disclosure: "UNVERIFIED", Value: "The maximum number of tokens"})
	blocked := []captureField{missing, nonToken, captureTestField("model_type", "OTHER"), captureTestField("official_id", "model-v1"),
		captureTestField("api_access.openai_base_url", supply.OfficialFact{Key: "openai_base_url", Disclosure: "UNVERIFIED", Value: "https://example.com/"})}
	for _, field := range blocked {
		field.Kind, field.CanAdopt, field.Status = "evidence", false, "pending"
		captureAddConfirmation(&field)
		if field.RequiresConfirmation || field.CanAdopt {
			t.Fatalf("accepted an unsuitable field: %+v", field)
		}
	}
	for _, field := range []captureField{lifecycle, modelType} {
		field.Kind, field.CanAdopt, field.Reason = "evidence", false, "缺少可核对的官方证据"
		pending, _ := compareModelCapture(captureObservedModel{Fields: []captureField{field}}, nil, "")
		if len(pending) != 1 || !pending[0].RequiresConfirmation || !pending[0].CanAdopt || pending[0].Kind != "evidence" {
			t.Fatalf("new candidate did not expose the warning: %+v", pending)
		}
		field.Status = "pending"
		captureAddConfirmation(&field) // existing historical candidate independently normalized on read
		if !field.CanAdopt || !field.RequiresConfirmation || captureApprovalMessage(field, false) == "" || captureApprovalMessage(field, true) != "" {
			t.Fatalf("unexpected warning admission for %+v", field)
		}
		field.Status = "approved"
		if _, err := capturePublicationData(&supply.StandardModel{}, []captureField{field}); err == nil {
			t.Fatal("unacknowledged warning entered publication")
		}
		field.WarningConfirmed = true
		data, err := capturePublicationData(&supply.StandardModel{}, []captureField{field})
		if err != nil {
			t.Fatal(err)
		}
		if field.Path == "lifecycle.retirement_date" {
			if len(data.Lifecycle) != 1 || data.Lifecycle[0].Value != lifecycle.Candidate.Value ||
				data.Lifecycle[0].Quote != "" || data.Lifecycle[0].Disclosure != "DISCLOSED" {
				t.Fatalf("lifecycle date lost its qualifier or invented an excerpt: %+v", data.Lifecycle)
			}
		} else if data.ModelType != "IMAGE" {
			t.Fatalf("selected image model type not applied: %+v", data)
		}
	}
	lifecycle.Kind, lifecycle.CanAdopt, lifecycle.Status = "evidence", false, "pending"
	conflicting, _ := compareModelCapture(captureObservedModel{Fields: []captureField{lifecycle}}, nil, "已有模型身份冲突")
	if len(conflicting) != 1 || conflicting[0].CanAdopt || conflicting[0].RequiresConfirmation {
		t.Fatalf("identity conflict became eligible: %+v", conflicting)
	}
}

func TestModelCaptureOnlyAcknowledgesSelectedApprovalFields(t *testing.T) {
	item := captureDecisionItem{catalogQueueItem: catalogQueueItem{ID: uuid.NewString(), Version: "1", FieldIDs: []string{"example"}},
		AcknowledgedFieldIDs: []string{"example"}}
	input := captureDecisionInput{RequestID: uuid.NewString(), Decision: "approve", Items: []captureDecisionItem{item}}
	if !input.valid() {
		t.Fatal("valid acknowledgement rejected")
	}
	for _, ids := range [][]string{{"example", "example"}, {"different"}} {
		input.Items[0].AcknowledgedFieldIDs = ids
		if input.valid() {
			t.Fatalf("invalid acknowledgement accepted: %v", ids)
		}
	}
	input.Items[0], input.Decision = item, "reject"
	if input.valid() {
		t.Fatal("acknowledgement for reject accepted")
	}
}

func TestModelCaptureDecisionRejectsDuplicateAndUnselectedEdits(t *testing.T) {
	valid := catalogFieldEdit{FieldID: "context", Value: "128K"}
	for _, tc := range []struct {
		decision string
		fields   []string
		edits    []catalogFieldEdit
		valid    bool
	}{
		{"approve", []string{"context"}, []catalogFieldEdit{valid}, true},
		{"approve", []string{"context", "context"}, nil, false},
		{"approve", []string{"context"}, []catalogFieldEdit{valid, valid}, false},
		{"approve", []string{"other"}, []catalogFieldEdit{valid}, false},
		{"reject", []string{"context"}, []catalogFieldEdit{valid}, false},
		{"approve", []string{"context"}, []catalogFieldEdit{{FieldID: "context", Value: "\n"}}, false},
	} {
		item := captureDecisionItem{catalogQueueItem: catalogQueueItem{ID: uuid.NewString(), Version: "1", FieldIDs: tc.fields, Edits: tc.edits}}
		d := captureDecisionInput{RequestID: uuid.NewString(), Decision: tc.decision, Items: []captureDecisionItem{item}}
		if d.valid() != tc.valid {
			t.Errorf("unexpected validity: %+v", tc)
		}
		d.Items = append(d.Items, item)
		if d.valid() {
			t.Fatal("duplicate candidate accepted")
		}
	}
}
