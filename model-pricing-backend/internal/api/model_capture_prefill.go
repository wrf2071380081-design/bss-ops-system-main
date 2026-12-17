package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/response"
)

type prefillInput struct {
	Company     string `json:"company,omitempty"`
	Name        string `json:"name,omitempty"`
	OfficialID  string `json:"officialId,omitempty"`
	OfficialURL string `json:"officialUrl,omitempty"`
	ModelType   string `json:"modelType,omitempty"`
}

// Exclude ambiguous hosts (including abbreviated numeric IPs), credentials,
// queries and fragments. The agent checks the vendor's registered origins.
var prefillURLShape = regexp.MustCompile(`(?i)^https://(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}(?::443)?(?:/[^?#\\\s]*)?$`)

func (in *prefillInput) normalize() error {
	for _, v := range []*string{&in.Company, &in.Name, &in.OfficialID, &in.ModelType} {
		*v = strings.TrimSpace(*v)
		if strings.ContainsAny(*v, "\r\n\t\x00") || utf8.RuneCountInString(*v) > 256 {
			return errCaptureInvalid
		}
	}
	if (in.Name == "" && in.OfficialID == "") || utf8.RuneCountInString(in.ModelType) > 64 || in.ModelType == "FILE" {
		return errCaptureInvalid
	}
	in.OfficialURL = strings.TrimSpace(in.OfficialURL)
	if len(in.OfficialURL) > 1024 || !prefillURLShape.MatchString(in.OfficialURL) || !captureTrialURL(in.OfficialURL) {
		in.OfficialURL = ""
	}
	return nil
}

type prefillVendor struct {
	Vendor       string               `json:"vendor"`
	Company      string               `json:"company"`
	VendorSource *captureVendorSource `json:"vendorSource,omitempty"`
}

// The employee's optional officialUrl stays separate from registered sources.
// BSS supplies the actor, registry, aliases and existing model sources.
type prefillRequest struct {
	prefillInput
	ActorID        string                `json:"actorId"`
	TaskID         string                `json:"taskId,omitempty"`
	Vendor         string                `json:"vendor,omitempty"`
	VendorSource   *captureVendorSource  `json:"vendorSource,omitempty"`
	OfficialIDHint string                `json:"officialIdHint,omitempty"`
	NativeIDs      []string              `json:"nativeIds,omitempty"`
	Sources        []captureTargetSource `json:"sources,omitempty"`
	Choices        []prefillInput        `json:"choices,omitempty"`
	Vendors        []prefillVendor       `json:"vendors,omitempty"`
}

type prefillDifference struct {
	Label  string `json:"label"`
	Before string `json:"before,omitempty"`
	After  string `json:"after"`
}

type prefillReply struct {
	TaskID   string            `json:"taskId"`
	Status   string            `json:"status"`
	Message  string            `json:"message,omitempty"`
	Revision *uint64           `json:"revision,omitempty"`
	Issues   []string          `json:"issues,omitempty"`
	Model    *supply.ModelData `json:"model,omitempty"`
	Choices  []prefillInput    `json:"choices,omitempty"`
}

type prefillResult struct {
	prefillReply
	ExistingModelID string              `json:"existingModelId,omitempty"`
	Differences     []prefillDifference `json:"differences,omitempty"`
}

func prefillMatchVendor(vendors []captureVendor, company string) (captureVendor, bool) {
	var match captureVendor
	for _, v := range vendors {
		if captureVendorCompany(v, company) {
			if match.ID != "" {
				return captureVendor{}, false
			}
			match = v
		}
	}
	return match, match.ID != ""
}

func (r *prefillRequest) resolve(vendors []captureVendor, targets []captureTarget) string {
	v, _ := prefillMatchVendor(vendors, r.Company)
	var targetID string
	for _, t := range targets {
		if r.Company != "" && !strings.EqualFold(t.company, r.Company) && (v.ID == "" || !captureVendorCompany(v, t.company)) {
			continue
		}
		if r.OfficialID != "" {
			if t.officialID != r.OfficialID {
				continue
			}
		} else if !strings.EqualFold(t.name, r.Name) && !strings.EqualFold(t.officialID, r.Name) {
			continue
		}
		choice := prefillInput{Name: t.name, Company: t.company, OfficialID: t.officialID}
		if strings.TrimSpace(choice.Name) == choice.OfficialID {
			choice.Name = ""
		}
		r.Choices = append(r.Choices, choice)
		targetID = t.id
	}
	if len(r.Choices) > 1 {
		return ""
	}
	if len(r.Choices) == 1 {
		t := r.Choices[0]
		r.Choices = nil
		if r.Company == "" {
			r.Company = t.Company
		}
		if r.OfficialID == "" {
			// A stored display name may be a local alias. The agent must
			// independently match it before accepting this search hint.
			r.OfficialIDHint = t.OfficialID
		}
	}
	if vendor, ok := prefillMatchVendor(vendors, r.Company); ok {
		r.Vendor, r.VendorSource = vendor.ID, vendor.onboarding
	} else if r.Company == "" {
		for _, v := range vendors {
			r.Vendors = append(r.Vendors, prefillVendor{Vendor: v.ID, Company: v.Label, VendorSource: v.onboarding})
		}
	}
	return targetID
}

func (s captureStore) prefillHints(ctx context.Context, request *prefillRequest) error {
	vendors, err := captureVendors(ctx, s.db)
	if err != nil {
		return err
	}
	targets, err := captureTargetList(ctx, s.db, "")
	if err != nil {
		return err
	}
	if id := request.resolve(vendors, targets); id != "" && request.Vendor != "" {
		if hint := s.captureModelHint(ctx, id, request.Vendor); hint != nil {
			request.NativeIDs = hint.NativeIDs
			request.Sources = hint.Sources
		}
	}
	return nil
}

func (a *captureAssistant) prefill(ctx context.Context, input prefillRequest) (prefillReply, error) {
	var out prefillReply
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader(captureRaw(input)))
	if err != nil {
		return out, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(request)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return out, errCaptureNotFound
	}
	if resp.StatusCode == http.StatusBadRequest {
		return out, errCaptureInvalid
	}
	if resp.StatusCode != http.StatusOK {
		return out, errCaptureUnavailable
	}
	const maxResult = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResult+1))
	if err != nil || len(body) > maxResult || json.Unmarshal(body, &out) != nil || !captureUUID(out.TaskID) ||
		(input.TaskID != "" && input.TaskID != out.TaskID) {
		return prefillReply{}, errCaptureUnavailable
	}
	switch out.Status {
	case "SUCCEEDED":
		if out.Model == nil || strings.TrimSpace(out.Model.OfficialID) == "" || strings.TrimSpace(out.Model.Company) == "" {
			return prefillReply{}, errCaptureUnavailable
		}
	case "AMBIGUOUS":
		if len(out.Choices) == 0 {
			return prefillReply{}, errCaptureUnavailable
		}
		for i := range out.Choices {
			choice := &out.Choices[i]
			if choice.normalize() != nil || choice.OfficialID == "" || choice.Company == "" {
				return prefillReply{}, errCaptureUnavailable
			}
		}
		out.Model = nil
	case "RUNNING":
		// Each poll carries the latest cumulative draft, possibly without identity.
	case "FAILED", "QUEUED":
		out.Model = nil
	default:
		return prefillReply{}, errCaptureUnavailable
	}
	if out.Model != nil && out.Model.ValidateModalities() != nil {
		return prefillReply{}, errCaptureUnavailable
	}
	return out, nil
}

// Compare with the formal record without publishing a shared candidate. Only
// matched public facts are summarized, never API credentials or the whole baseline.
func prefillDifferences(current, next supply.ModelData) []prefillDifference {
	old := captureStoredFields(current)
	var result []prefillDifference
	for key, fields := range captureStoredFields(next) {
		for _, field := range fields {
			if captureProtectedField(field.Path, current) || strings.HasPrefix(field.Path, "sources.") ||
				(strings.HasPrefix(field.Path, "api_access.") && captureSensitiveKey.MatchString(strings.TrimPrefix(field.Path, "api_access."))) {
				continue
			}
			diff := prefillDifference{Label: field.Label, After: captureTerms(field.Current.Value, field.Current.Scope)}
			if len(old[key]) > 1 {
				continue
			}
			if len(old[key]) == 1 {
				prev := old[key][0]
				a, _ := captureReadFact(prev.Raw, prev.Path)
				b, _ := captureReadFact(field.Raw, field.Path)
				if a.value == b.value {
					continue
				}
				diff.Before = captureTerms(prev.Current.Value, prev.Current.Scope)
			}
			result = append(result, diff)
		}
	}
	slices.SortFunc(result, func(a, b prefillDifference) int { return strings.Compare(a.Label+"\n"+a.After, b.Label+"\n"+b.After) })
	return result
}

func (s captureStore) prefillExisting(ctx context.Context, out *prefillResult) error {
	data := out.Model
	vendors, err := captureVendors(ctx, s.db)
	if err != nil {
		return err
	}
	v, _ := prefillMatchVendor(vendors, data.Company)
	if v.onboarding != nil && v.onboarding.PriceRegion == "CN_MAINLAND" {
		data.PriceItems = slices.DeleteFunc(data.PriceItems, func(item supply.PriceItem) bool {
			return !trialMainlandItem(item, captureEvidence{})
		})
	}
	if v.ID == "" {
		v.Label = data.Company
	}
	targets, err := captureTargetList(ctx, s.db, "")
	if err != nil {
		return err
	}
	identity, err := s.identify(ctx, v, captureObservedModel{NativeID: data.OfficialID, ModelName: data.Name, Data: *data}, targets)
	if err != nil {
		return err
	}
	if identity.target == nil {
		return nil
	}
	out.ExistingModelID = identity.target.id
	if s.deps != nil && s.deps.Reader != nil {
		if current, readErr := s.deps.Reader.Get(ctx, out.ExistingModelID); readErr == nil && current != nil {
			out.Differences = prefillDifferences(current.Data, *data)
		}
	}
	return nil
}

func (s captureStore) httpPrefill(agent *captureAssistant) gin.HandlerFunc {
	return func(c *gin.Context) {
		if agent == nil {
			captureError(c, errCaptureUnavailable, false)
			return
		}
		ctx := c.Request.Context()
		input := prefillRequest{ActorID: strconv.FormatInt(middleware.OperatorFrom(c).StaffID, 10)}
		if c.Request.Method == http.MethodGet {
			input.TaskID = c.Param("taskId")
			if !captureUUID(input.TaskID) {
				captureError(c, errCaptureInvalid, false)
				return
			}
		} else {
			if captureDecode(c, &input.prefillInput, 16<<10) != nil || input.normalize() != nil {
				captureError(c, errCaptureInvalid, false)
				return
			}
			if err := s.prefillHints(ctx, &input); err != nil {
				captureError(c, err, false)
				return
			}
		}
		reply, err := agent.prefill(ctx, input)
		if err != nil {
			captureError(c, err, false)
			return
		}
		out := prefillResult{prefillReply: reply}
		if out.Status == "SUCCEEDED" {
			if err = s.prefillExisting(ctx, &out); err != nil {
				captureError(c, err, false)
				return
			}
		}
		response.Success(c, out)
	}
}
