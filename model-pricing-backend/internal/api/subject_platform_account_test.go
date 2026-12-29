package api

import (
	"errors"
	"strings"
	"testing"

	"model_bss/internal/infra/supplypg"
)

func TestValidatePlatformAccountBatch(t *testing.T) {
	t.Run("accepts four platforms and preserves original case", func(t *testing.T) {
		got, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "TOKENHUB_CN", Identifier: " Demo-CS-01 "},
			{Platform: "TOKENHUB_CN", Identifier: "demo-cs-01"}, // case-sensitive: distinct
			{Platform: "TOKENHUB_OVERSEAS", Identifier: "tide-NA"},
			{Platform: "TOKENMALL", Identifier: "CH-3101"},
			{Platform: "SUPERTOKEN", Identifier: "CH-4201"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 5 {
			t.Fatalf("len = %d, want 5", len(got))
		}
		if got[0].Identifier != "Demo-CS-01" || got[1].Identifier != "demo-cs-01" {
			t.Fatalf("case must be preserved: %#v", got[:2])
		}
	})

	t.Run("rejects exact duplicate on same platform", func(t *testing.T) {
		_, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "TOKENMALL", Identifier: "CH-3101"},
			{Platform: "TOKENMALL", Identifier: " CH-3101 "},
		})
		if !errors.Is(err, supplypg.ErrPlatformAccountDuplicateInBatch) {
			t.Fatalf("err = %v, want ErrPlatformAccountDuplicateInBatch", err)
		}
	})

	t.Run("allows same identifier on different platforms", func(t *testing.T) {
		_, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "TOKENMALL", Identifier: "ID-100"},
			{Platform: "SUPERTOKEN", Identifier: "ID-100"},
		})
		if err != nil {
			t.Fatalf("same identifier on different platforms must be allowed, got: %v", err)
		}
	})

	t.Run("rejects invalid platform and empty or too long identifier", func(t *testing.T) {
		if _, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "CN", Identifier: "x"},
		}); !errors.Is(err, supplypg.ErrPlatformAccountInvalidPlatform) {
			t.Fatalf("err = %v, want ErrPlatformAccountInvalidPlatform", err)
		}
		if _, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "TOKENHUB_CN", Identifier: "   "},
		}); !errors.Is(err, supplypg.ErrPlatformAccountIdentifierEmpty) {
			t.Fatalf("err = %v, want ErrPlatformAccountIdentifierEmpty", err)
		}
		if _, err := supplypg.ValidatePlatformAccountBatch([]supplypg.SubjectPlatformAccountItem{
			{Platform: "TOKENHUB_CN", Identifier: strings.Repeat("a", 129)},
		}); !errors.Is(err, supplypg.ErrPlatformAccountIdentifierTooLong) {
			t.Fatalf("err = %v, want ErrPlatformAccountIdentifierTooLong", err)
		}
	})
}
