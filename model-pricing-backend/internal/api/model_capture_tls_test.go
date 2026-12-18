package api

import (
	"strings"
	"testing"
)

func TestSharedCaptureTrustScope(t *testing.T) {
	for _, tc := range []struct {
		origin    string
		useTestCA bool
	}{
		{"https://10.19.218.33", true},
		{"https://10.19.218.33:443", true},
		{"https://10.19.218.33:8443", true},
		{"https://10.19.218.33:4443", false},
		{"https://10.19.218.33.invalid", false},
		{"http://127.0.0.1:3080", false},
	} {
		a := configuredCaptureAgent(tc.origin, strings.Repeat("a", 64), "/internal/bss/model-capture")
		if a == nil || (a.client.Transport == sharedCaptureTransport()) != tc.useTestCA {
			t.Fatal(tc.origin)
		}
		want := tc.origin + "/internal/bss/model-capture"
		if tc.origin == "https://10.19.218.33:8443" {
			want = "https://10.19.218.33/internal/bss/model-capture"
		}
		if a.endpoint != want {
			t.Fatalf("got endpoint %s, want %s", a.endpoint, want)
		}
		if configuredCaptureAgent(tc.origin, "", "/internal/bss/model-capture") != nil {
			t.Fatal("missing bearer accepted")
		}
	}
}
