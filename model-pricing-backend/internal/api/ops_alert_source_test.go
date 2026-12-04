package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestOpsSourceRecoveryInput(t *testing.T) {
	var input opsWindowInput
	err := json.Unmarshal([]byte(`{"source_id":"monitor","source_event_id":"message-2","source_incident_id":"alert-100","signal":"RECOVERY","observed_at":"2026-12-03T10:00:00Z"}`), &input)
	if err != nil || input.normalize() != nil {
		t.Fatal("source event recovery must not require a BSS incident ID", err)
	}
}

func TestOpsSourceIncidentPostgres(t *testing.T) {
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
	router := gin.New()
	secret := strings.Repeat("s", 40)
	registerOpsAlertIngress(router, &OpsAlertStore{DB: database}, "channel-monitor", secret)
	call := func(input map[string]any, status int) map[string]any {
		encoded, _ := json.Marshal(input)
		request := httptest.NewRequest("POST", "/api/integration/ops-alert-windows", bytes.NewReader(encoded))
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var body map[string]any
		json.Unmarshal(response.Body.Bytes(), &body)
		if response.Code != status {
			t.Fatalf("expected %d, got %d: %v", status, response.Code, body)
		}
		if status == 200 {
			return body["data"].(map[string]any)
		}
		return nil
	}
	window := opsChannelTestWindow()
	payload := func(event, sourceIncident string) map[string]any {
		encoded, _ := json.Marshal(window)
		var input map[string]any
		json.Unmarshal(encoded, &input)
		input["source_event_id"], input["source_incident_id"] = event, sourceIncident
		return input
	}
	first := payload("first", "alert-100")
	result := call(first, 200)
	id := result["incident_id"].(string)
	if result["source_incident_id"] != "alert-100" {
		t.Fatal("response must echo source event ID", result)
	}
	if call(first, 200)["outcome"] != "duplicate" {
		t.Fatal("source event retry must be idempotent")
	}
	window.WindowStart = window.WindowEnd
	window.WindowEnd = window.WindowEnd.Add(3 * time.Minute)
	window.ObservedAt = window.WindowEnd
	if call(payload("next", "alert-100"), 200)["incident_id"] != id {
		t.Fatal("later source window must update original event")
	}
	changedUsers := payload("changed-users", "alert-100")
	changedUsers["affected_users"] = []map[string]string{{"external_user_id": "002", "username": "另一个用户"}}
	otherGroup := call(changedUsers, 200)["incident_id"].(string)
	if otherGroup == id {
		t.Fatal("different user sets must create different BSS groups despite identical source event ID")
	}
	window.WindowStart = window.WindowEnd
	window.WindowEnd = window.WindowEnd.Add(3 * time.Minute)
	window.ObservedAt = window.WindowEnd
	if call(payload("another-source-event", "alert-other"), 200)["incident_id"] != id {
		t.Fatal("same seven dimensions must stay grouped despite different source IDs")
	}
	var pending int
	database.Raw("SELECT pending_count FROM ops_alert_incident WHERE id=?", id).Scan(&pending)
	if pending != 3 {
		t.Fatal("same group must accumulate new windows across source event IDs", pending)
	}
	recovery := map[string]any{"source_event_id": "recovery", "source_incident_id": "alert-100", "signal": "RECOVERY", "observed_at": window.WindowEnd.Add(time.Second)}
	unknown := map[string]any{"source_event_id": "unknown", "source_incident_id": "not-found", "signal": "RECOVERY", "observed_at": window.WindowEnd}
	call(unknown, 404)
	recovered := call(recovery, 200)
	if len(recovered["incident_ids"].([]any)) != 2 || call(recovery, 200)["outcome"] != "duplicate" {
		t.Fatal("recovery must find original event by source ID")
	}
	var otherStatus string
	database.Raw("SELECT recovery_status FROM ops_alert_incident WHERE id=?", otherGroup).Scan(&otherStatus)
	if otherStatus != "RECOVERED" {
		t.Fatal("source recovery must cover all groups bound to this source event")
	}
	if err := database.Exec("UPDATE ops_alert_incident SET status='RESOLVED',pending_count=0 WHERE id=?", id).Error; err != nil {
		t.Fatal(err)
	}
	window.WindowStart = window.WindowEnd
	window.WindowEnd = window.WindowEnd.Add(3 * time.Minute)
	window.ObservedAt = window.WindowEnd
	second := call(payload("reused-round", "alert-100"), 200)
	if call(payload("new-round", "alert-101"), 200)["incident_id"] != second["incident_id"] {
		t.Fatal("different source ID must not split a live BSS group")
	}
	if second["incident_id"] == id {
		t.Fatal("new source round must map to a new BSS event")
	}
	recovery["source_event_id"] = "late-recovery"
	call(recovery, 200)
	var status string
	database.Raw("SELECT recovery_status FROM ops_alert_incident WHERE id=?", second["incident_id"]).Scan(&status)
	if status != "UNRECOVERED" {
		t.Fatal("old source recovery must not recover new round")
	}
	var mappings int64
	database.Raw("SELECT count(*) FROM ops_alert_source_incident").Scan(&mappings)
	if mappings != 5 {
		t.Fatal("expected durable source mappings", mappings)
	}
	router = gin.New()
	registerOpsAlertIngress(router, &OpsAlertStore{DB: database}, "another-monitor", secret)
	recovery["source_event_id"] = "foreign-recovery"
	call(recovery, 404)
}
