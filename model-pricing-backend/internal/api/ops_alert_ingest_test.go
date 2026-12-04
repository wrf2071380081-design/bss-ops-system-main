package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestOpsWindowGroupIdentity(t *testing.T) {
	input := opsWindowInput{Kind: "CHANNEL_ERROR", Severity: "HIGH", PlatformID: "p", ChannelID: "c", ModelID: "m", ErrorTypeCode: "RATE", WindowType: "ROLLING", WindowSeconds: 180, Users: []opsWindowUser{{ID: "001", Name: "A"}, {ID: "002", Name: "B"}}}
	first := input.groupKey()
	input.Users = []opsWindowUser{{ID: "002", Name: "renamed"}, {ID: "001", Name: "A"}, {ID: "001", Name: "A"}}
	if input.groupKey() != first {
		t.Fatal("order, duplicate UID or name changed group")
	}
	input.Users = append(input.Users, opsWindowUser{ID: "003"})
	if input.groupKey() == first {
		t.Fatal("different users collapsed")
	}
	input.Users = []opsWindowUser{{ID: "001"}, {ID: "002"}}
	input.WindowType = "FIXED"
	if input.groupKey() == first {
		t.Fatal("different window definition collapsed")
	}
}

func TestOpsWindowOptionalMetadata(t *testing.T) {
	end := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	total, failures := int64(10), int64(2)
	input := opsWindowInput{SourceID: "test-monitor", EventID: "optional", Signal: "ALERT", Severity: "HIGH", PlatformID: "p", PlatformName: "平台", ChannelID: "c", ChannelName: "渠道", ModelID: "m", ModelName: "模型", ErrorTypeCode: "RATE", ErrorTypeName: "限流", WindowType: "ROLLING", WindowSeconds: 180, WindowStart: end.Add(-3 * time.Minute), WindowEnd: end, FirstTriggered: end, Users: []opsWindowUser{{ID: "000042"}}}
	input.Metrics.Total, input.Metrics.Errors = &total, &failures
	if err := input.normalize(); err != nil {
		t.Fatalf("optional metadata must be defaulted: %v", err)
	}
	if input.SchemaVersion != "1" || input.Kind != "CHANNEL_ERROR" || input.Revision != 1 || !input.ObservedAt.Equal(end) || !input.EmittedAt.IsZero() {
		t.Fatal("incorrect metadata defaults")
	}
	copyInput := input
	if err := copyInput.normalize(); err != nil || opsHash(input) != opsHash(copyInput) {
		t.Fatal("defaults must remain stable for retries")
	}
	for _, field := range []string{"schema", "revision", "observed", "signal"} {
		t.Run(field, func(t *testing.T) {
			invalid := input
			switch field {
			case "schema":
				invalid.SchemaVersion = "2"
			case "revision":
				invalid.Revision = -1
			case "observed":
				invalid.ObservedAt = end.Add(time.Second)
			case "signal":
				invalid.Signal = ""
			}
			if invalid.normalize() == nil {
				t.Fatal("invalid explicit value accepted")
			}
		})
	}
	recovery := opsWindowInput{SourceID: "test-monitor", EventID: "recovery-optional", Signal: "RECOVERY", IncidentID: "1", ObservedAt: end}
	if err := recovery.normalize(); err != nil || recovery.Kind != "CHANNEL_ERROR" || !recovery.EmittedAt.IsZero() {
		t.Fatal("minimal recovery must be accepted without inventing an emitted time", err)
	}
	recovery.ObservedAt = time.Time{}
	if recovery.normalize() == nil {
		t.Fatal("recovery must include actual recovery time")
	}
}

func TestOpsWindowSupplierSnapshot(t *testing.T) {
	var input opsWindowInput
	if err := json.Unmarshal([]byte(`{"kind":"CHANNEL_ERROR","supplier_name":"网宿科技"}`), &input); err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(opsSnapshot(input)), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot["supplier_name"] != "网宿科技" {
		t.Fatal("source supplier must be preserved for display", snapshot)
	}
	var withoutSupplier opsWindowInput
	json.Unmarshal([]byte(`{"kind":"CHANNEL_ERROR"}`), &withoutSupplier)
	if input.groupKey() != withoutSupplier.groupKey() {
		t.Fatal("supplier must not change seven-dimensional grouping")
	}
	encoded, err := json.Marshal(withoutSupplier)
	if err != nil || bytes.Contains(encoded, []byte("supplier_name")) || strings.Contains(opsSnapshot(withoutSupplier), "supplier_name") {
		t.Fatal("omitted supplier must preserve legacy digests and not clear existing display")
	}
}

func TestOpsWindowInferredIdentifiers(t *testing.T) {
	end := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	total, failures := int64(10), int64(2)
	input := opsWindowInput{SourceID: "test-monitor", EventID: "names-only", Signal: "ALERT", Severity: "HIGH", PlatformID: "p", PlatformName: "平台", ChannelID: "c", ChannelName: "渠道", ModelName: "stable-model", ErrorTypeName: "请求失败", WindowType: "ROLLING", WindowSeconds: 300, WindowEnd: end, FirstTriggered: end, Users: []opsWindowUser{{ID: "000042"}}}
	input.Metrics.Total, input.Metrics.Errors = &total, &failures
	if err := input.normalize(); err != nil {
		t.Fatalf("stable names should supply omitted identifiers: %v", err)
	}
	if input.ModelID != input.ModelName || input.ErrorTypeCode != input.ErrorTypeName {
		t.Fatal("unexpected name-based identifiers")
	}
	legacy := input
	if err := legacy.normalize(); err != nil || opsHash(legacy) != opsHash(input) {
		t.Fatal("equivalent explicit identifiers must preserve retry hash")
	}
	legacy.ModelID, legacy.ErrorTypeCode = "existing-model-id", "EXISTING_ERROR"
	if err := legacy.normalize(); err != nil || legacy.ModelID != "existing-model-id" || legacy.ErrorTypeCode != "EXISTING_ERROR" {
		t.Fatal("existing explicit identifiers must not be replaced")
	}
	for _, field := range []string{"model", "error"} {
		missing := input
		if field == "model" {
			missing.ModelID, missing.ModelName = "", ""
		} else {
			missing.ErrorTypeCode, missing.ErrorTypeName = "", ""
		}
		if missing.normalize() == nil {
			t.Fatal("missing business identity must not be fabricated", field)
		}
	}
}

func TestOpsWindowInferredStart(t *testing.T) {
	end := time.Date(2026, 12, 3, 10, 15, 0, 0, time.UTC)
	total, failures := int64(10), int64(2)
	input := opsWindowInput{SourceID: "test-monitor", EventID: "inferred-start", Signal: "ALERT", Severity: "HIGH", PlatformID: "p", PlatformName: "平台", ChannelID: "c", ChannelName: "渠道", ModelID: "m", ModelName: "模型", ErrorTypeCode: "RATE", ErrorTypeName: "限流", WindowType: "ROLLING", WindowSeconds: 300, WindowEnd: end, FirstTriggered: end.Add(-15 * time.Minute), Users: []opsWindowUser{{ID: "000042"}}}
	input.Metrics.Total, input.Metrics.Errors = &total, &failures
	if err := input.normalize(); err != nil {
		t.Fatalf("start must be inferred from source window end: %v", err)
	}
	if !input.WindowStart.Equal(end.Add(-5*time.Minute)) || input.WindowStart.Equal(input.FirstTriggered) {
		t.Fatal("first trigger time must not replace window start")
	}
	legacy := input
	legacy.WindowStart = end.Add(-5 * time.Minute)
	if err := legacy.normalize(); err != nil || opsHash(input) != opsHash(legacy) {
		t.Fatal("explicit and inferred start must normalize identically")
	}
	next := input
	next.WindowEnd, next.ObservedAt = end.Add(5*time.Minute), end.Add(5*time.Minute)
	next.WindowStart = time.Time{}
	if err := next.normalize(); err != nil || next.groupKey() != input.groupKey() {
		t.Fatal("later window with same definition must stay in same group", err)
	}
	for _, seconds := range []int{0, -1, 9223372037} {
		invalid := input
		invalid.WindowSeconds, invalid.WindowStart = seconds, time.Time{}
		if invalid.normalize() == nil {
			t.Fatal("invalid window length accepted", seconds)
		}
	}
	invalid := input
	invalid.WindowStart = input.FirstTriggered
	if invalid.normalize() == nil {
		t.Fatal("inconsistent explicit start must be rejected")
	}
	invalid = input
	invalid.WindowEnd, invalid.ObservedAt, invalid.WindowStart = time.Time{}, time.Time{}, time.Time{}
	if invalid.normalize() == nil {
		t.Fatal("source statistical time must not be replaced with current time")
	}
}

func TestOpsAlertIngestPostgres(t *testing.T) {
	dsn := os.Getenv("OPS_ALERT_TEST_DSN")
	if dsn == "" {
		t.Skip("dedicated database required")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	database.Raw("SELECT current_database()").Scan(&name)
	if !strings.HasPrefix(name, "bss_alert_test_") {
		t.Fatal("dedicated database required")
	}
	if err := database.Exec("TRUNCATE ops_alert_receipt,ops_alert_timeline,ops_alert_observation,ops_alert_incident,ops_alert_group RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("s", 40)
	router := gin.New()
	registerOpsAlertIngress(router, &OpsAlertStore{DB: database}, "test-monitor", secret)
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	total, errors, rpm := int64(10), int64(8), 74.0
	input := opsWindowInput{SchemaVersion: "1", SourceID: "test-monitor", EventID: "one", Revision: 1, Kind: "CHANNEL_ERROR", Signal: "ALERT", Severity: "HIGH", PlatformID: "p", PlatformName: "平台", ChannelID: "c", ChannelName: "渠道", ModelID: "m", ModelName: "模型", ErrorTypeCode: "RATE", ErrorTypeName: "限流", WindowType: "ROLLING", WindowSeconds: 180, WindowStart: at.Add(-3 * time.Minute), WindowEnd: at, ObservedAt: at, FirstTriggered: at, EmittedAt: at, Users: []opsWindowUser{{ID: "000042", Name: "user"}}}
	input.Metrics.Total = &total
	input.Metrics.Errors = &errors
	call := func(value opsWindowInput, token string) (int, map[string]any) {
		body, _ := json.Marshal(value)
		request := httptest.NewRequest("POST", "/api/integration/ops-alert-windows", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		result := map[string]any{}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return response.Code, result
	}
	status, _ := call(input, "wrong")
	if status != 401 {
		t.Fatal(status)
	}
	wrongSource := input
	wrongSource.SourceID = "another-monitor"
	status, _ = call(wrongSource, secret)
	if status != 403 {
		t.Fatal(status)
	}
	invalid := input
	invalid.Metrics.Total = nil
	status, _ = call(invalid, secret)
	if status != 400 {
		t.Fatal(status)
	}
	status, body := call(input, secret)
	if status != 200 {
		t.Fatal(body)
	}
	incident := body["data"].(map[string]any)["incident_id"]
	copyWindow := input
	copyWindow.EventID = "same-window-new-transport-id"
	status, body = call(copyWindow, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal(body)
	}
	status, body = call(input, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal(body)
	}
	changed := input
	changed.ModelName = "different"
	status, _ = call(changed, secret)
	if status != 409 {
		t.Fatal(status)
	}
	revision := input
	revision.EventID = "revision"
	revision.Revision = 2
	newTotal := int64(20)
	revision.Metrics.Total = &newTotal
	status, body = call(revision, secret)
	if status != 200 {
		t.Fatal(body)
	}
	olderRevision := input
	olderRevision.EventID = "older-revision"
	status, body = call(olderRevision, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "stale" {
		t.Fatal(body)
	}
	newer := input
	newer.EventID = "two"
	newer.WindowStart = at
	newer.WindowEnd = at.Add(3 * time.Minute)
	newer.ObservedAt = newer.WindowEnd
	status, body = call(newer, secret)
	if status != 200 || body["data"].(map[string]any)["incident_id"] != incident {
		t.Fatal(body)
	}
	if err := database.Exec("UPDATE ops_alert_incident SET status='HANDLING' WHERE id=?", incident).Error; err != nil {
		t.Fatal(err)
	}
	newer.EventID = "three"
	newer.WindowStart = at.Add(3 * time.Minute)
	newer.WindowEnd = at.Add(6 * time.Minute)
	newer.ObservedAt = newer.WindowEnd
	status, body = call(newer, secret)
	if status != 200 {
		t.Fatal(body)
	}
	var pending int
	database.Raw("SELECT pending_count FROM ops_alert_incident WHERE id=?", incident).Scan(&pending)
	if pending != 3 {
		t.Fatal("handling must accumulate", pending)
	}
	late := input
	late.EventID = "late"
	late.WindowStart = at.Add(-6 * time.Minute)
	late.WindowEnd = at.Add(-3 * time.Minute)
	late.ObservedAt = late.WindowEnd
	late.FirstTriggered = late.WindowEnd
	status, body = call(late, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "stale" {
		t.Fatal(body)
	}
	row, err := opsDetail(database, 1)
	if err != nil {
		t.Fatal(err)
	}
	var detail map[string]any
	json.Unmarshal(row, &detail)
	latest, parseErr := time.Parse(time.RFC3339, detail["latest"].(map[string]any)["observed_at"].(string))
	if parseErr != nil || !latest.Equal(newer.ObservedAt) {
		t.Fatal(detail)
	}
	other := newer
	other.EventID = "other-users"
	other.Users = []opsWindowUser{{ID: "000043"}}
	status, body = call(other, secret)
	if status != 200 || body["data"].(map[string]any)["incident_id"] == incident {
		t.Fatal(body)
	}
	if err := database.Exec("UPDATE ops_alert_incident SET status='RESOLVED',recovery_status='RECOVERED',recovered_at=?,pending_count=0 WHERE id=?", newer.ObservedAt.Add(time.Second), incident).Error; err != nil {
		t.Fatal(err)
	}
	status, body = call(newer, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal(body)
	}
	future := newer
	future.EventID = "recurrence"
	future.WindowStart = at.Add(6 * time.Minute)
	future.WindowEnd = at.Add(9 * time.Minute)
	future.ObservedAt = future.WindowEnd
	status, body = call(future, secret)
	if status != 200 || body["data"].(map[string]any)["incident_id"] == incident {
		t.Fatal(body)
	}
	surge := future
	surge.EventID = "surge"
	surge.Kind = "CUSTOMER_SURGE"
	surge.ErrorTypeCode = ""
	surge.ErrorTypeName = ""
	surge.Metrics.Total = nil
	surge.Metrics.Errors = nil
	surge.Metrics.RPM = &rpm
	status, body = call(surge, secret)
	if status != 200 {
		t.Fatal(body)
	}
	concurrent := future
	concurrent.EventID = "concurrent"
	concurrent.ModelID = "concurrent-model"
	var wait sync.WaitGroup
	statuses := make(chan int, 8)
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() { defer wait.Done(); code, _ := call(concurrent, secret); statuses <- code }()
	}
	wait.Wait()
	close(statuses)
	for code := range statuses {
		if code != 200 {
			t.Fatal(code)
		}
	}
	var count int64
	database.Raw("SELECT count(*) FROM ops_alert_incident WHERE snapshot->>'model_id'='concurrent-model'").Scan(&count)
	if count != 1 {
		t.Fatal("concurrent duplicate incidents", count)
	}
	simple := future
	simple.EventID, simple.ModelID = "simple", "simplified-model"
	simple.ModelName, simple.ModelID, simple.ErrorTypeCode = "simplified-model", "", ""
	simple.SchemaVersion, simple.SourceID, simple.Kind = "", "", ""
	simple.Revision = 0
	simple.ObservedAt, simple.EmittedAt = time.Time{}, time.Time{}
	simple.WindowStart = time.Time{}
	status, body = call(simple, secret)
	if status != 200 {
		t.Fatal("minimal request rejected", body)
	}
	simpleIncident := body["data"].(map[string]any)["incident_id"].(string)
	status, body = call(simple, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal("minimal request retry must be idempotent", body)
	}
	simple.SchemaVersion, simple.SourceID, simple.Kind = "1", "test-monitor", "CHANNEL_ERROR"
	simple.Revision, simple.ObservedAt = 1, simple.WindowEnd
	simple.ModelID, simple.ErrorTypeCode = simple.ModelName, simple.ErrorTypeName
	simple.WindowStart = future.WindowStart
	status, body = call(simple, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal("explicit defaults and inferred defaults must be equivalent", body)
	}
	minimalRecovery := opsWindowInput{EventID: "simple-recovery", Signal: "RECOVERY", IncidentID: simpleIncident, ObservedAt: simple.WindowEnd.Add(time.Second)}
	status, body = call(minimalRecovery, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "recovered" {
		t.Fatal("minimal recovery rejected", body)
	}
	status, body = call(minimalRecovery, secret)
	if status != 200 || body["data"].(map[string]any)["outcome"] != "duplicate" {
		t.Fatal("minimal recovery retry must be idempotent", body)
	}
}
