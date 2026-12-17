package api

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/response"
)

type capturePriceChange struct {
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Before    string `json:"before,omitempty"`
	After     string `json:"after"`
	Currency  string `json:"currency"`
	Unit      string `json:"unit"`
	Condition string `json:"condition,omitempty"`
}

type capturePriceRow struct {
	Vendor     string               `json:"vendor"`
	Name       string               `json:"name"`
	OfficialID string               `json:"officialId"`
	Changes    []capturePriceChange `json:"changes"`
	Unpriced   bool                 `json:"unpriced"`
}

type capturePriceReport struct {
	BatchID    string            `json:"batchId"`
	Status     string            `json:"status"`
	Completed  int               `json:"completed"`
	Total      int               `json:"total"`
	Failed     int               `json:"failed"`
	Models     int               `json:"models"`
	Increased  int               `json:"increased"`
	Decreased  int               `json:"decreased"`
	Added      int               `json:"added"`
	Unpriced   int               `json:"unpriced"`
	Unchanged  int               `json:"unchanged"`
	Unverified int               `json:"unverified"`
	Items      []capturePriceRow `json:"items"`
}

func isCapturePrice(field captureField) bool {
	return strings.HasPrefix(field.Path, "price_items.") || strings.HasPrefix(field.Path, "agent.price.")
}

// A new priced model still needs its three identity fields for the existing reviewer
// and sync flow. An unpriced model is an observation, never an identity-only task.
func captureKeepPrices(p *captureProfile) {
	newPriced := p.BssID == "" && slices.ContainsFunc(p.Fields, func(f captureField) bool {
		return strings.HasPrefix(f.Path, "price_items.")
	})
	p.Fields = slices.DeleteFunc(p.Fields, func(f captureField) bool {
		return !isCapturePrice(f) && !(newPriced && captureIdentityField(f.Path) && f.Path != "model_type")
	})
	p.ContextFields = slices.DeleteFunc(p.ContextFields, func(f captureField) bool { return !isCapturePrice(f) })
}

func capturePriceDelta(field captureField) (capturePriceChange, bool) {
	var item supply.PriceItem
	if !strings.HasPrefix(field.Path, "price_items.") || field.Kind == "missing" || json.Unmarshal(field.Raw, &item) != nil ||
		!captureDecimal.MatchString(item.Amount) || item.Currency == "" || item.UnitCode == "" || item.UnitQuantity == "" {
		return capturePriceChange{}, false
	}
	fact, valid := captureReadFact(field.Raw, field.Path)
	if !valid {
		return capturePriceChange{}, false
	}
	change := capturePriceChange{Label: field.Label, Kind: "unverified", After: item.Amount, Currency: item.Currency,
		Unit: item.UnitQuantity + " " + item.UnitCode, Condition: fact.evidence.Scope}
	if field.Kind == "unchanged" {
		change.Kind = "unchanged"
	} else if field.Kind == "added" && field.CanAdopt && field.Current == nil {
		change.Kind = "added"
	} else if field.Kind == "changed" && field.CanAdopt && field.Current != nil {
		// captureReadFact formats the matched formal amount first. Only compare
		// prices that BSS matched by currency, billing unit, scope and dimensions.
		before, _, _ := strings.Cut(field.Current.Value, " ")
		if captureDecimal.MatchString(before) && field.Current.Currency == item.Currency {
			old, errOld := decimal.NewFromString(before)
			next, errNext := decimal.NewFromString(item.Amount)
			if errOld == nil && errNext == nil {
				change.Before = before
				switch next.Cmp(old) {
				case -1:
					change.Kind = "decreased"
				case 1:
					change.Kind = "increased"
				case 0:
					change.Kind = "unchanged"
				}
			}
		}
	}
	return change, true
}

// Store the comparison at collection time. Later edits and partial syncs must
// not change the totals reported for an existing chat receipt.
func capturePriceSnapshot(snapshot json.RawMessage, v captureVendor, models []captureProfile, targets []captureTarget, status string) json.RawMessage {
	var data map[string]json.RawMessage
	if json.Unmarshal(snapshot, &data) != nil || data == nil {
		data = map[string]json.RawMessage{}
	}
	report := capturePriceReport{}
	// Keep one example of each change kind per vendor for chat. Every priced
	// field is still available in the ordinary candidate review.
	seen := map[string]bool{}
	matched := map[string]bool{}
	for _, p := range models {
		o := p.Observation
		row := capturePriceRow{Vendor: v.ID, Name: p.DisplayName, OfficialID: o.NativeID, Changes: []capturePriceChange{}, Unpriced: true}
		if row.Name == "" {
			row.Name = o.ModelName
		}
		if row.Name == "" {
			row.Name = row.OfficialID
		}
		matched[p.BssID] = true
		report.Models++
		for _, fields := range [][]captureField{p.Fields, p.ContextFields} {
			for _, f := range fields {
				change, found := capturePriceDelta(f)
				if !found {
					continue
				}
				row.Unpriced = false
				switch change.Kind {
				case "increased":
					report.Increased++
				case "decreased":
					report.Decreased++
				case "added":
					report.Added++
				case "unverified":
					report.Unverified++
				case "unchanged":
					report.Unchanged++
					continue
				}
				if !seen[change.Kind] {
					change.Condition = assistSnippet(change.Condition, 240)
					row.Changes = append(row.Changes, change)
					seen[change.Kind] = true
				}
			}
		}
		if row.Unpriced {
			report.Unpriced++
		}
		if len(row.Changes) > 0 || (row.Unpriced && report.Unpriced == 1) {
			report.Items = append(report.Items, row)
		}
	}
	// Account for formal IDs absent from a successful catalog response as well.
	// A failed vendor is reported separately, without claiming any price changes.
	if status == "SUCCEEDED" || status == "PARTIAL" {
		for _, t := range targets {
			if !matched[t.id] && captureVendorCompany(v, t.company) {
				report.Models++
				report.Unpriced++
				if report.Unpriced == 1 {
					report.Items = append(report.Items, capturePriceRow{Vendor: v.ID, Name: t.name, OfficialID: t.officialID, Changes: []capturePriceChange{}, Unpriced: true})
				}
			}
		}
	}
	data["priceReport"] = captureRaw(report)
	return captureRaw(data)
}

func (r *capturePriceReport) addVendor(status string, raw []byte) error {
	r.Total++
	if status == "QUEUED" || status == "RUNNING" {
		return nil
	}
	r.Completed++
	if status == "FAILED" {
		r.Failed++
	}
	if status == "FAILED" || status == "PARTIAL" {
		r.Status = "partial"
	}
	if len(raw) == 0 {
		return nil
	}
	var part capturePriceReport
	if err := json.Unmarshal(raw, &part); err != nil {
		return err
	}
	r.Unchanged += part.Unchanged
	r.Increased += part.Increased
	r.Decreased += part.Decreased
	r.Added += part.Added
	r.Unpriced += part.Unpriced
	r.Unverified += part.Unverified
	r.Models += part.Models
	r.Items = append(r.Items, part.Items...)
	return nil
}

func (s captureStore) httpPrices(c *gin.Context) {
	batchID := c.Param("batchId")
	if !captureUUID(batchID) {
		captureError(c, errCaptureInvalid, false)
		return
	}
	actor := middleware.OperatorFrom(c).StaffID
	rows, err := s.db.QueryContext(c.Request.Context(), `SELECT j.status,j.snapshot->'priceReport'
		FROM model_catalog.capture_jobs j JOIN model_catalog.capture_batches b ON b.id=j.batch_id
		WHERE b.id=$1 AND b.actor=$2 AND b.scope->>'kind'='prices' ORDER BY j.vendor`, batchID, actor)
	if err != nil {
		captureError(c, err, false)
		return
	}
	defer rows.Close()
	report := capturePriceReport{BatchID: batchID, Status: "completed", Items: []capturePriceRow{}}
	for rows.Next() {
		var status string
		var raw []byte
		if err = rows.Scan(&status, &raw); err != nil || report.addVendor(status, raw) != nil {
			captureError(c, errCaptureUnavailable, false)
			return
		}
	}
	if err = rows.Err(); err != nil {
		captureError(c, err, false)
		return
	}
	switch {
	case report.Total == 0:
		captureError(c, errCaptureNotFound, false)
		return
	case report.Completed < report.Total:
		report.Status = "running"
	case report.Failed == report.Total:
		report.Status = "failed"
	}
	response.Success(c, report)
}
