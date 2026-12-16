package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"model_bss/pkg/response"
)

func captureTrialVendorID(requestID string) string {
	return "trial-" + strings.ToLower(requestID)
}

var trialHost = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var trialSecret = regexp.MustCompile(`(?i)token|key|auth|secret|signature|password|credential|session|^sig$`)

func captureTrialURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || strings.ContainsAny(raw, "#\\ \r\n\t") || strings.ContainsAny(u.Path, "\\?#") || strings.ContainsFunc(u.Path, unicode.IsControl) ||
		u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || !trialHost.MatchString(host) || net.ParseIP(host) != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	for _, suffix := range []string{".internal", ".local", ".localhost", ".lan", ".home", ".corp", ".arpa", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for key := range params {
		if trialSecret.MatchString(key) {
			return false
		}
	}
	return true
}

func captureTrialSource(scope captureScope) (captureVendorSource, error) {
	source := captureVendorSource{Name: scope.VendorName, OfficialURL: scope.OfficialURL, CatalogURL: scope.CatalogURL, PricingURL: scope.PricingURL}
	if scope.ModelID != "" || len(scope.Vendors) != 0 || source.Name == "" || utf8.RuneCountInString(source.Name) > 128 ||
		strings.ContainsAny(source.Name, "\r\n\t") || !captureTrialURL(source.OfficialURL) ||
		(source.CatalogURL != "" && !captureTrialURL(source.CatalogURL)) || (source.PricingURL != "" && !captureTrialURL(source.PricingURL)) {
		return captureVendorSource{}, errCaptureInvalid
	}
	if trialDomestic(source) {
		source.PriceRegion = "CN_MAINLAND"
	}
	return source, nil
}

func captureSaveTrial(ctx context.Context, db captureSQL, requestID string, source captureVendorSource) error {
	vendor := captureTrialVendorID(requestID)
	if _, err := db.ExecContext(ctx, `INSERT INTO model_catalog.capture_vendors(id,label,companies,enabled,onboarding)
		VALUES($1,$2,ARRAY[$2::text],false,$3)`, vendor, source.Name, captureJSON(source)); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "INSERT INTO model_catalog.capture_jobs(batch_id,vendor) VALUES($1,$2)", requestID, vendor)
	return err
}

type captureEnableInput struct {
	VendorID    string   `json:"vendorId"`
	URLs        []string `json:"urls"`
	PriceRegion string   `json:"priceRegion"`
}

func (s captureStore) enableVendor(ctx context.Context, input captureEnableInput) error {
	id := input.VendorID
	if uuidPart, ok := strings.CutPrefix(id, "trial-"); !ok || !captureUUID(uuidPart) {
		return errCaptureInvalid
	}
	if len(input.URLs) == 0 || len(input.URLs) > 64 || !slices.Contains([]string{"CN_MAINLAND", "INTERNATIONAL"}, input.PriceRegion) {
		return errCaptureInvalid
	}
	_, err := captureTransaction(ctx, s.db, func(tx *sql.Tx) (bool, error) {
		var enabled bool
		var label string
		var raw, snapshot []byte
		err := tx.QueryRowContext(ctx, `SELECT v.enabled,v.label,v.onboarding,j.snapshot->'sourceProfile'
			FROM model_catalog.capture_vendors v JOIN model_catalog.capture_jobs j ON j.vendor=v.id
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id
			WHERE v.id=$1 AND v.onboarding IS NOT NULL AND b.scope->>'kind'='trial' AND b.id=$2
			FOR UPDATE OF v`, id, id[6:]).Scan(&enabled, &label, &raw, &snapshot)
		if errors.Is(err, sql.ErrNoRows) {
			return false, errCaptureNotFound
		}
		if err != nil {
			return false, err
		}
		var source captureVendorSource
		var profile captureSourceProfile
		if json.Unmarshal(raw, &source) != nil || json.Unmarshal(snapshot, &profile) != nil {
			return false, errCaptureStale
		}
		selected, err := profile.confirm(source, input)
		if err != nil {
			return false, err
		}
		if enabled {
			if captureJSON(source) != captureJSON(selected) {
				return false, errCaptureStale
			}
			return true, nil
		}
		var duplicate bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM model_catalog.capture_vendors v WHERE v.enabled AND
			(lower(v.label)=lower($1) OR EXISTS(SELECT 1 FROM unnest(v.companies) AS company WHERE lower(company)=lower($1))))`,
			label).Scan(&duplicate); err != nil {
			return false, err
		}
		if duplicate {
			return false, errCaptureStale
		}
		rows, err := tx.QueryContext(ctx, `SELECT c.profile->'observation' FROM model_catalog.capture_candidates c
			JOIN model_catalog.capture_jobs j ON (j.batch_id,j.vendor)=(c.batch_id,c.vendor)
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id
			WHERE c.vendor=$1 AND b.id=$2 AND c.native_id<>'' AND b.scope->>'kind'='trial' AND j.status IN ('SUCCEEDED','PARTIAL')`, id, id[6:])
		if err != nil {
			return false, err
		}
		evidence := map[string]bool{}
		for rows.Next() {
			var raw []byte
			var observation captureObservedModel
			if err = rows.Scan(&raw); err == nil {
				err = json.Unmarshal(raw, &observation)
			}
			if err != nil {
				rows.Close()
				return false, err
			}
			captureDocumentedSource(observation, evidence)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		if !slices.ContainsFunc(selected.Sources, func(item captureSource) bool { return item.Verified && evidence[item.URL] }) {
			return false, errCaptureStale
		}
		_, err = tx.ExecContext(ctx, "UPDATE model_catalog.capture_vendors SET enabled=true,onboarding=$2 WHERE id=$1", id, captureJSON(selected))
		return err == nil, err
	})
	return err
}

func (s captureStore) httpEnableVendor(c *gin.Context) {
	var input captureEnableInput
	if err := captureDecode(c, &input, 256<<10); err != nil {
		captureError(c, err, false)
		return
	}
	if err := s.enableVendor(c.Request.Context(), input); err != nil {
		captureError(c, err, false)
		return
	}
	response.Success(c, gin.H{"vendorId": input.VendorID})
}

func captureStartResponse(input captureStart, taskID string) gin.H {
	body := gin.H{"protocol": captureProtocol, "requestId": input.RequestID, "taskId": taskID}
	if input.Scope.Kind == "trial" {
		body["vendorId"] = captureTrialVendorID(taskID)
	}
	return body
}
