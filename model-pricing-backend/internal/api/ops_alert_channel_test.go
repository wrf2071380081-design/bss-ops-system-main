package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func opsChannelTestWindow() opsWindowInput {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	total, failures := int64(10), int64(8)
	return opsWindowInput{SchemaVersion: "1", SourceID: "channel-monitor", EventID: "channel-one", Revision: 1, Kind: "CHANNEL_ERROR", Signal: "ALERT", Severity: "HIGH", PlatformID: "platform", PlatformName: "平台", ChannelID: "channel", ChannelName: "渠道", ModelID: "model", ModelName: "模型", ErrorTypeCode: "RATE", ErrorTypeName: "限流", WindowType: "ROLLING", WindowSeconds: 180, WindowStart: at.Add(-3 * time.Minute), WindowEnd: at, ObservedAt: at, FirstTriggered: at, EmittedAt: at, Users: []opsWindowUser{{ID: "001", Name: "用户"}}, Metrics: opsWindowMetrics{Total: &total, Errors: &failures}}
}

func TestOpsChannelClosurePostgres(t *testing.T) {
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
	var staff int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff)
	if staff == 0 {
		t.Fatal("test staff required")
	}
	var todoBefore, inboxBefore int64
	if err := database.Raw("SELECT count(*) FROM todo_task").Scan(&todoBefore).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Raw("SELECT count(*) FROM v_work_item").Scan(&inboxBefore).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(context *gin.Context) {
		context.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: staff, OperatorID: staff})
		context.Set("auth.perms", []string{"M12:V"})
	})
	store := &OpsAlertStore{DB: database}
	registerOpsAlertRoutes(group, store, repo.NewIdempotencyRepo(database))
	secret := strings.Repeat("r", 40)
	registerOpsAlertIngress(router, store, "channel-monitor", secret)
	call := func(method, path string, input any, key string) (int, map[string]any) {
		body, _ := json.Marshal(input)
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var envelope map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(response.Body.String())
		}
		return response.Code, envelope
	}
	send := func(input opsWindowInput) map[string]any {
		status, envelope := call("POST", "/api/integration/ops-alert-windows", input, "")
		if status != 200 {
			t.Fatalf("ingress status %d: %v", status, envelope)
		}
		return envelope["data"].(map[string]any)
	}
	board := func(query string) map[string]any {
		status, envelope := call("GET", "/api/internal/alert-board?kind=CHANNEL_ERROR"+query, nil, "")
		if status != 200 {
			t.Fatal(envelope)
		}
		return envelope["data"].(map[string]any)
	}
	detail := func(id string) map[string]any {
		status, envelope := call("GET", "/api/internal/ops-alerts/"+id, nil, "")
		if status != 200 {
			t.Fatal(envelope)
		}
		return envelope["data"].(map[string]any)
	}
	resolve := func(id, key string) {
		status, envelope := call("POST", "/api/internal/ops-alerts/"+id+"/actions", map[string]any{"action": "RESOLVE", "expected_revision": detail(id)["workflow_revision"]}, key)
		if status != 200 {
			t.Fatal(envelope)
		}
		if result := envelope["data"].(map[string]any); result["is_closed"] == true && result["pending_count"] != float64(0) {
			t.Fatal("only final closure clears backlog", result)
		}
	}
	input := opsChannelTestWindow()
	first := send(input)["incident_id"].(string)
	for index := 0; index < 2; index++ {
		input.EventID = fmt.Sprintf("channel-open-%d", index)
		input.WindowStart = input.WindowEnd
		input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
		input.ObservedAt = input.WindowEnd
		if send(input)["incident_id"] != first {
			t.Fatal("open alerts must accumulate in the same round")
		}
	}
	if detail(first)["pending_count"] != float64(3) || detail(first)["sms_eligible"] != true {
		t.Fatal("three open alerts must meet the SMS business condition", detail(first))
	}
	status, envelope := call("POST", "/api/internal/ops-alerts/"+first+"/actions", map[string]any{"action": "ACCEPT", "expected_revision": 1}, "v2-accept")
	if status != 200 {
		t.Fatal(envelope)
	}
	input.EventID = "channel-handling-new-window"
	input.WindowStart = input.WindowEnd
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	if send(input)["incident_id"] != first || detail(first)["pending_count"] != float64(4) || detail(first)["sms_eligible"] != false {
		t.Fatal("handling must accumulate without SMS", detail(first))
	}
	resolve(first, "channel-closure-first")
	input.EventID = "channel-done-before-recovery"
	input.WindowStart = input.WindowEnd
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	if send(input)["incident_id"] != first || detail(first)["pending_count"] != float64(5) || detail(first)["sms_eligible"] != false {
		t.Fatal("completed but unrecovered alerts must stay in the same round and accumulate", detail(first))
	}
	result := board("")
	if result["pinned"].(map[string]any)["total"] != float64(1) || result["resolved"].(map[string]any)["total"] != float64(0) || result["channel_stats"].(map[string]any)["waiting_recovery"] != float64(1) {
		t.Fatal("manual completion must remain visible until recovery", result)
	}
	recovery := opsWindowInput{SchemaVersion: "1", SourceID: input.SourceID, EventID: "channel-recovery-first", Revision: 1, Kind: "CHANNEL_ERROR", Signal: "RECOVERY", IncidentID: first, ObservedAt: input.ObservedAt.Add(time.Minute), EmittedAt: input.EmittedAt.Add(time.Minute)}
	if send(recovery)["outcome"] != "recovered" || detail(first)["is_closed"] != true {
		t.Fatal("completion then recovery must close the incident")
	}
	var timelineBefore, timelineAfter int64
	database.Raw("SELECT count(*) FROM ops_alert_timeline WHERE incident_id=?", first).Scan(&timelineBefore)
	if send(recovery)["outcome"] != "duplicate" {
		t.Fatal("recovery delivery must be idempotent")
	}
	database.Raw("SELECT count(*) FROM ops_alert_timeline WHERE incident_id=?", first).Scan(&timelineAfter)
	if timelineBefore != timelineAfter || detail(first)["observation_count"] != float64(5) {
		t.Fatal("recovery must not add observations or duplicate timeline entries")
	}
	conflict := recovery
	conflict.ObservedAt = conflict.ObservedAt.Add(time.Minute)
	status, _ = call("POST", "/api/integration/ops-alert-windows", conflict, "")
	if status != 409 {
		t.Fatal("same source message with different contents must conflict", status)
	}
	input.EventID = "channel-recurrence"
	input.WindowStart = input.WindowEnd
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	second := send(input)["incident_id"].(string)
	if second == first {
		t.Fatal("a window after dual closure must start a new round")
	}
	recovery.EventID = "late-old-round-recovery"
	send(recovery)
	if detail(second)["recovery_status"] != "UNRECOVERED" {
		t.Fatal("old recovery must not close a newer incident")
	}
	recovery.IncidentID = second
	recovery.EventID = "stale-second-recovery"
	if send(recovery)["outcome"] != "recovered" {
		t.Fatal("a valid recovery for this round must mark it recovered")
	}
	recovery.EventID = "second-recovery"
	recovery.ObservedAt = input.ObservedAt.Add(time.Minute)
	recovery.EmittedAt = recovery.ObservedAt
	send(recovery)
	if detail(second)["is_closed"] != false || detail(second)["status"] != "OPEN" {
		t.Fatal("system recovery must not complete manual handling")
	}
	input.EventID = "second-alert-after-recovery"
	input.WindowStart = input.WindowEnd
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	if send(input)["incident_id"] != second || detail(second)["recovery_status"] != "RECOVERED" {
		t.Fatal("new alert before closure must retain recovery already received")
	}
	send(recovery)
	if detail(second)["recovery_status"] != "RECOVERED" {
		t.Fatal("redelivery must retain the recorded recovery")
	}
	resolve(second, "channel-closure-second")
	recovery.EventID = "second-final-recovery"
	recovery.ObservedAt = input.ObservedAt.Add(time.Minute)
	recovery.EmittedAt = recovery.ObservedAt
	send(recovery)
	for _, severity := range []string{"MEDIUM", "LOW"} {
		ordinary := input
		ordinary.Severity, ordinary.EventID = severity, "channel-"+severity
		id := send(ordinary)["incident_id"].(string)
		if detail(id)["pending_count"] != float64(0) || detail(id)["recovery_status"] != nil {
			t.Fatal("middle/low alerts must not have workflow backlog or recovery state")
		}
		status, _ := call("POST", "/api/internal/ops-alerts/"+id+"/actions", map[string]any{"action": "RESOLVE", "expected_revision": 1}, "channel-no-workflow-"+severity)
		if status != 400 {
			t.Fatal("middle/low handling must be rejected", status)
		}
		invalidRecovery := recovery
		invalidRecovery.IncidentID, invalidRecovery.EventID = id, "invalid-recovery-"+severity
		status, _ = call("POST", "/api/integration/ops-alert-windows", invalidRecovery, "")
		if status != 400 {
			t.Fatal("middle/low recovery must be rejected", status)
		}
	}
	result = board("")
	if result["resolved"].(map[string]any)["total"] != float64(2) || result["others"].(map[string]any)["total"] != float64(2) {
		t.Fatal("closed high alerts and ordinary alerts must be separate", result)
	}
	input.ModelID, input.EventID = "recover-first-model", "recover-first-alert"
	recoveredFirst := send(input)["incident_id"].(string)
	recovery.IncidentID, recovery.EventID = recoveredFirst, "recovery-before-manual-completion"
	send(recovery)
	if detail(recoveredFirst)["is_closed"] != false {
		t.Fatal("recovery alone must not close an incident")
	}
	resolve(recoveredFirst, "completion-after-recovery")
	if detail(recoveredFirst)["is_closed"] != true {
		t.Fatal("manual completion after recovery must close the incident")
	}
	input.ModelID, input.EventID = "race-model", "race-alert"
	raceID := send(input)["incident_id"].(string)
	recovery.IncidentID, recovery.EventID = raceID, "race-recovery"
	var wait sync.WaitGroup
	statuses := make(chan int, 2)
	wait.Add(2)
	go func() {
		defer wait.Done()
		code, _ := call("POST", "/api/integration/ops-alert-windows", recovery, "")
		statuses <- code
	}()
	go func() {
		defer wait.Done()
		code, _ := call("POST", "/api/internal/ops-alerts/"+raceID+"/actions", map[string]any{"action": "RESOLVE", "expected_revision": 1}, "race-completion")
		statuses <- code
	}()
	wait.Wait()
	close(statuses)
	for code := range statuses {
		if code != 200 {
			t.Fatal("concurrent completion and recovery failed", code)
		}
	}
	if detail(raceID)["is_closed"] != true {
		t.Fatal("concurrent completion and recovery must produce one closed incident")
	}
	for _, fixture := range []struct {
		severity, state, recovery string
		count                     int
	}{{"HIGH", "OPEN", "UNRECOVERED", 25}, {"HIGH", "HANDLING", "UNRECOVERED", 3}, {"HIGH", "RESOLVED", "UNKNOWN", 4}, {"HIGH", "RESOLVED", "RECOVERED", 5}, {"MEDIUM", "OPEN", "UNKNOWN", 2}, {"LOW", "OPEN", "UNKNOWN", 3}} {
		if err := database.Exec(`INSERT INTO ops_alert_incident(kind,severity,platform,snapshot,status,first_triggered_at,recovery_status,recovered_at) SELECT 'CHANNEL_ERROR',?,'bulk','{}'::jsonb,?,'2026-12-01T10:00:00Z',?,CASE WHEN ?='RECOVERED' THEN now() ELSE NULL END FROM generate_series(1,?)`, fixture.severity, fixture.state, fixture.recovery, fixture.recovery, fixture.count).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Exec(`INSERT INTO ops_alert_observation(incident_id,observed_at,payload) SELECT id,'2026-12-01T10:00:00Z','{}'::jsonb FROM ops_alert_incident WHERE platform='bulk'`).Error; err != nil {
		t.Fatal(err)
	}
	result = board("&platform=bulk&size=2")
	counts := result["channel_stats"].(map[string]any)
	for key, wanted := range map[string]float64{"active_high": 32, "medium_low": 5, "closed": 5, "open": 25, "handling": 3, "waiting_recovery": 4} {
		if counts[key] != wanted {
			t.Fatal("global statistics must not count only the current page", key, counts)
		}
	}
	page := result["pinned"].(map[string]any)
	if len(page["items"].([]any)) != 2 || page["next_cursor"] != "2" || page["total"] != float64(32) {
		t.Fatal(page)
	}
	filtered := board("&platform=bulk&size=2&status=HANDLING")
	if filtered["pinned"].(map[string]any)["total"] != float64(3) || filtered["others"].(map[string]any)["total"] != float64(5) || filtered["resolved"].(map[string]any)["total"] != float64(5) || filtered["channel_stats"].(map[string]any)["open"] != float64(25) {
		t.Fatal("status filter must affect active high list, not global counts or other sections", filtered)
	}
	medium := board("&platform=bulk&severity=MEDIUM")
	if medium["others"].(map[string]any)["total"] != float64(2) {
		t.Fatal(fmt.Sprint(medium))
	}
	var todoAfter, inboxAfter int64
	if err := database.Raw("SELECT count(*) FROM todo_task").Scan(&todoAfter).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Raw("SELECT count(*) FROM v_work_item").Scan(&inboxAfter).Error; err != nil {
		t.Fatal(err)
	}
	if todoBefore != todoAfter || inboxBefore != inboxAfter {
		t.Fatal("channel alerts must not create tasks or appear in workbench inbox", todoBefore, todoAfter, inboxBefore, inboxAfter)
	}
}

func TestOpsChannelSignalNormalization(t *testing.T) {
	t.Run("medium channel alert", func(t *testing.T) {
		input := opsChannelTestWindow()
		input.Severity = "MEDIUM"
		if err := input.normalize(); err != nil {
			t.Fatal("medium channel alerts must be accepted", err)
		}
	})
	t.Run("recovery without window metrics", func(t *testing.T) {
		var input opsWindowInput
		if err := json.Unmarshal([]byte(`{"schema_version":"1","source_id":"channel-monitor","source_event_id":"recovery-one","source_revision":1,"kind":"CHANNEL_ERROR","signal":"RECOVERY","incident_id":"123","observed_at":"2026-12-01T10:03:00Z","emitted_at":"2026-12-01T10:03:00Z"}`), &input); err != nil {
			t.Fatal(err)
		}
		if err := input.normalize(); err != nil {
			t.Fatal("recovery must target one incident without requiring alert metrics", err)
		}
	})
	t.Run("recovery must identify a round", func(t *testing.T) {
		input := opsChannelTestWindow()
		input.Signal = "RECOVERY"
		if input.normalize() == nil {
			t.Fatal("recovery without an incident must be rejected")
		}
	})
	t.Run("medium remains channel only", func(t *testing.T) {
		input := opsChannelTestWindow()
		input.Kind = "CUSTOMER_SURGE"
		input.Severity = "MEDIUM"
		if input.normalize() == nil {
			t.Fatal("legacy surge severity must not change")
		}
	})
}
