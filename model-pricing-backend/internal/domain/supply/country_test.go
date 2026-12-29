package supply

import "testing"

func TestRegistrationCountryRules(t *testing.T) {
	if got := NormalizeRegistrationCountry(" cn "); got != "CN" {
		t.Fatalf("expected CN, got %q", got)
	}
	if got := NormalizeRegistrationCountry("sg"); got != "SG" {
		t.Fatalf("expected SG, got %q", got)
	}
	if got := NormalizeRegistrationCountry("XX"); got != "" {
		t.Fatalf("expected empty for invalid code, got %q", got)
	}
	if got := SubjectAttributeForCountry("CN"); got != SubjectAttributeDomestic {
		t.Fatalf("expected DOMESTIC for CN, got %q", got)
	}
	for _, code := range []string{"HK", "MO", "TW", "SG", "US", "JP", "GB"} {
		if got := SubjectAttributeForCountry(code); got != SubjectAttributeOverseas {
			t.Fatalf("expected OVERSEAS for %s, got %q", code, got)
		}
		rate := DefaultTaxRateForCountry(code)
		if rate == nil || *rate != "0.0000" {
			t.Fatalf("expected 0.0000 tax rate for %s, got %v", code, rate)
		}
	}
	cnRate := DefaultTaxRateForCountry("CN")
	if cnRate == nil || *cnRate != "0.0600" {
		t.Fatalf("expected 0.0600 tax rate for CN, got %v", cnRate)
	}
}

func TestNormalizeDeploymentNode(t *testing.T) {
	cases := map[string]string{
		"CN":       DeploymentNodeCN,
		"cn":       DeploymentNodeCN,
		"国内":       DeploymentNodeCN,
		"OVERSEAS": DeploymentNodeOverseas,
		"海外":       DeploymentNodeOverseas,
		"invalid":  "",
		"":         "",
	}
	for in, want := range cases {
		if got := NormalizeDeploymentNode(in); got != want {
			t.Fatalf("NormalizeDeploymentNode(%q) = %q, want %q", in, got, want)
		}
	}
}
