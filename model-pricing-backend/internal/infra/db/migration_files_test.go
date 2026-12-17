package db

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Versions are shared by all branches, regardless of the migration's description.
func TestMigrationVersionsAreUnique(t *testing.T) {
	entries, err := os.ReadDir("../../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`^(\d{6}|\d{14})_(.+)\.(up|down)\.sql$`)
	seen := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		match := pattern.FindStringSubmatch(entry.Name())
		if match == nil {
			t.Errorf("invalid migration name: %s", entry.Name())
			continue
		}
		if version := match[1]; len(version) == 6 {
			if version > "000116" {
				t.Errorf("use YYYYMMDDHHMMSS after 000116: %s", entry.Name())
			}
		} else if _, err := time.Parse("20060102150405", version); err != nil || version[0] == '0' {
			t.Errorf("invalid migration timestamp: %s", entry.Name())
		}
		key := match[1] + "." + match[3]
		if previous, ok := seen[key]; ok {
			t.Errorf("duplicate migration %s: %s and %s", key, previous, entry.Name())
		}
		seen[key] = entry.Name()
	}
	for _, name := range seen {
		match := pattern.FindStringSubmatch(name)
		other := "down"
		if match[3] == "down" {
			other = "up"
		}
		want := match[1] + "_" + match[2] + "." + other + ".sql"
		if seen[match[1]+"."+other] != want {
			t.Errorf("migration %s needs matching %s", name, want)
		}
	}
}

// Including the whole 113 file would commit the legacy upgrade before its version update.
func TestLegacyCaptureUpgradeIncludesCreditMigration(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile("../../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
	}
	credit := read("migrations/000113_credit_line_status.up.sql")
	body := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(credit, "BEGIN;"), "COMMIT;"))
	upgrade := read("scripts/upgrade-legacy-model-capture.sql")
	if body == "" || !strings.Contains(upgrade, body) {
		t.Fatal("legacy capture upgrade must include the full 000113 credit migration body")
	}
}
