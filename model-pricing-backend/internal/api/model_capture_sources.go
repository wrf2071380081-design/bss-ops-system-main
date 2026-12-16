package api

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

func trialDomestic(v captureVendorSource) bool {
	u, err := url.Parse(v.OfficialURL)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Hostname()), ".cn") ||
		strings.Contains(v.Name, "中国") || strings.Contains(v.Name, "国内")
}

var trialToolName = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,120}$`)

func (s captureSource) valid() bool {
	return captureTrialURL(s.URL) && slices.Contains([]string{"catalog", "pricing", "release", "api", "detail", "docs", "mcp"}, s.Kind)
}

// Rebuild all presentation flags from this delivery. Never trust a worker's
// identityEvidence flag or accept tools on an unverified endpoint.
func capturePrepareTrial(d *captureDelivery, vendor captureVendorSource) string {
	var snapshot map[string]json.RawMessage
	if json.Unmarshal(d.Snapshot, &snapshot) != nil || snapshot == nil {
		snapshot = map[string]json.RawMessage{}
	}
	var profile captureSourceProfile
	if json.Unmarshal(snapshot["sourceProfile"], &profile) != nil {
		profile = captureSourceProfile{}
	}
	if trialDomestic(vendor) {
		profile.PriceRegion = "CN_MAINLAND"
	} else if profile.PriceRegion != "CN_MAINLAND" && profile.PriceRegion != "INTERNATIONAL" {
		profile.PriceRegion = "UNKNOWN"
	}
	evidence := map[string]bool{}
	for _, model := range d.Models {
		captureDocumentedSource(model, evidence)
	}
	if _, provided := snapshot["sourceProfile"]; !provided {
		// Older workers only expose employee-supplied seed URLs.
		for _, s := range []captureSource{{URL: vendor.CatalogURL, Kind: "catalog"}, {URL: vendor.PricingURL, Kind: "pricing"}, {URL: vendor.OfficialURL, Kind: "docs"}} {
			s.Verified = evidence[s.URL]
			profile.Sources = append(profile.Sources, captureTrialEntry{captureSource: s})
		}
	}
	seen := map[string]bool{}
	entries := []captureTrialEntry{}
	for _, entry := range profile.Sources {
		if len(entries) == 64 {
			break
		}
		if !entry.valid() || seen[entry.URL] {
			continue
		}
		seen[entry.URL] = true
		entry.IdentityEvidence = entry.Verified && evidence[entry.URL]
		tools := entry.Tools
		entry.Tools = nil
		if entry.Verified && entry.Kind == "mcp" {
			for _, tool := range tools {
				if len(entry.Tools) == 32 {
					break
				}
				if trialToolName.MatchString(tool) && !slices.Contains(entry.Tools, tool) {
					entry.Tools = append(entry.Tools, tool)
				}
			}
		}
		entries = append(entries, entry)
	}
	profile.Sources = entries
	snapshot["sourceProfile"] = captureRaw(profile)
	d.Snapshot = captureRaw(snapshot)
	return profile.PriceRegion
}

func (profile captureSourceProfile) confirm(source captureVendorSource, input captureEnableInput) (captureVendorSource, error) {
	if (trialDomestic(source) || profile.PriceRegion == "CN_MAINLAND") && input.PriceRegion != "CN_MAINLAND" {
		return captureVendorSource{}, errCaptureInvalid
	}
	selection := map[string]bool{}
	for _, raw := range input.URLs {
		if selection[raw] || !captureTrialURL(raw) {
			return captureVendorSource{}, errCaptureInvalid
		}
		selection[raw] = true
	}
	result := captureVendorSource{Name: source.Name, OfficialURL: source.OfficialURL, PriceRegion: input.PriceRegion}
	hasEvidence := false
	for _, entry := range profile.Sources {
		if !entry.valid() {
			return captureVendorSource{}, errCaptureInvalid
		}
		if !selection[entry.URL] {
			result.ExcludedURLs = append(result.ExcludedURLs, entry.URL)
			continue
		}
		delete(selection, entry.URL)
		hasEvidence = hasEvidence || entry.Verified && entry.IdentityEvidence
		result.Sources = append(result.Sources, entry.captureSource)
		if entry.Kind == "catalog" && result.CatalogURL == "" {
			result.CatalogURL = entry.URL
		}
		if entry.Kind == "pricing" && result.PricingURL == "" {
			result.PricingURL = entry.URL
		}
	}
	if len(selection) > 0 || !hasEvidence {
		return captureVendorSource{}, errCaptureInvalid
	}
	return result, nil
}
