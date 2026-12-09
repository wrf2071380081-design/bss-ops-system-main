package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func TestOpsAlertPostgres(t *testing.T) {
	dsn := os.Getenv("OPS_ALERT_TEST_DSN")
	if dsn == "" {
		t.Skip("dedicated alert test database required")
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
	if err := database.Exec("TRUNCATE ops_alert_timeline,ops_alert_observation,ops_alert_incident,ops_owner_binding RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	var staff int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff)
	if staff == 0 {
		t.Fatal("test staff required")
	}
	allowed := true
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(c *gin.Context) {
		roles := []string{"STAFF"}
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: staff, OperatorID: staff, Roles: roles})
		perms := []string{}
		if allowed {
			perms = append(perms, "M12:V")
		}
		c.Set("auth.perms", perms)
	})
	registerOpsAlertRoutes(group, &OpsAlertStore{DB: database}, repo.NewIdempotencyRepo(database))
	call := func(method, path, body, key string) (int, map[string]any) {
		request := httptest.NewRequest(method, "/api/internal"+path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var value map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("%s: %s", path, response.Body.String())
		}
		return response.Code, value
	}
	status, body := call("GET", "/alert-board?kind=CHANNEL_ERROR", "", "")
	if status != 200 || body["data"].(map[string]any)["pinned"].(map[string]any)["total"] != float64(0) {
		t.Fatal(body)
	}
	snapshot := `{"channel":"demo-channel","model":"demo-model","error_type":"限流","window_seconds":180,"users":["demo-user"],"uid":null,"error_threshold":10,"rpm_threshold":null,"tpm_threshold":null}`
	if err := database.Exec("INSERT INTO ops_alert_incident(kind,severity,platform,snapshot,first_triggered_at,owner_staff_id,pending_count) VALUES ('CHANNEL_ERROR','HIGH','demo',?::jsonb,'2026-11-30T10:00:00Z',?,3)", snapshot, staff).Error; err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 3; index++ {
		payload := fmt.Sprintf(`{"total":%d,"errors":1,"rpm":null,"tpm":null,"request_id":"demo-request","preview":"redacted"}`, index+1)
		if err := database.Exec("INSERT INTO ops_alert_observation(incident_id,observed_at,payload) VALUES (1,?::timestamptz,?::jsonb)", fmt.Sprintf("2026-11-30T10:0%d:00Z", index*3), payload).Error; err != nil {
			t.Fatal(err)
		}
	}
	status, body = call("GET", "/alert-board?kind=CHANNEL_ERROR", "", "")
	data := body["data"].(map[string]any)
	if status != 200 || data["stats"].(map[string]any)["high"] != float64(1) {
		t.Fatal(body)
	}
	row := data["pinned"].(map[string]any)["items"].([]any)[0].(map[string]any)
	anchor := row["latest"].(map[string]any)["id"].(string)
	status, body = call("GET", "/ops-alerts/1/observations?latest_observation_id="+anchor, "", "")
	if status != 200 || body["data"].(map[string]any)["total"] != float64(2) {
		t.Fatal(body)
	}
	for index, action := range []string{"ACCEPT", "RETURN_TO_OPEN", "RESOLVE", "ACCEPT"} {
		input := fmt.Sprintf(`{"action":%q,"expected_revision":%d}`, action, index+1)
		key := fmt.Sprintf("alert-test-state-%d", index)
		status, body = call("POST", "/ops-alerts/1/actions", input, key)
		if status != 200 {
			t.Fatal(body)
		}
		result := body["data"].(map[string]any)
		if result["workflow_revision"] != float64(index+2) {
			t.Fatal(result)
		}
		if action == "RESOLVE" && result["pending_count"] != float64(3) {
			t.Fatal(result)
		}
		replayStatus, replay := call("POST", "/ops-alerts/1/actions", input, key)
		if replayStatus != 200 || replay["data"].(map[string]any)["workflow_revision"] != result["workflow_revision"] {
			t.Fatal(replay)
		}
	}
	status, _ = call("POST", "/ops-alerts/1/actions", `{"action":"RESOLVE","expected_revision":1}`, "alert-test-stale")
	if status != 409 {
		t.Fatalf("stale status %d", status)
	}
	status, body = call("GET", "/ops-alerts/1/timeline", "", "")
	if status != 200 || body["data"].(map[string]any)["total"] != float64(4) {
		t.Fatal(body)
	}
	binding := fmt.Sprintf(`{"platform_id":"demo","external_user_id":"000042","ops_staff_id":"%d","customer_profile_id":null,"expected_revision":0}`, staff)
	status, body = call("POST", "/ops-owner-bindings", binding, "alert-binding-create")
	if status != 200 {
		t.Fatal(body)
	}
	status, body = call("GET", "/ops-owner-bindings", "", "")
	if status != 200 || body["data"].(map[string]any)["total"] != float64(1) {
		t.Fatal(body)
	}
	allowed = false
	status, _ = call("POST", "/ops-alerts/1/reassign", fmt.Sprintf(`{"owner_staff_id":"%d","reason":"交接","expected_revision":5}`, staff), "alert-reassign-no-permission")
	if status != 403 {
		t.Fatal(status)
	}
	allowed = true
	status, body = call("POST", "/ops-alerts/1/reassign", fmt.Sprintf(`{"owner_staff_id":"%d","reason":"交接","expected_revision":5}`, staff), "alert-reassign-staff")
	if status != 200 || body["data"].(map[string]any)["workflow_revision"] != float64(6) {
		t.Fatal(body)
	}
	update := fmt.Sprintf(`{"platform_id":"demo","external_user_id":"000042","ops_staff_id":"%d","customer_profile_id":null,"expected_revision":1}`, staff)
	status, body = call("POST", "/ops-owner-bindings", update, "alert-binding-update")
	if status != 200 || body["data"].(map[string]any)["revision"] != float64(2) {
		t.Fatal(body)
	}
	status, _ = call("POST", "/ops-owner-bindings", update, "alert-binding-stale")
	if status != 409 {
		t.Fatal(status)
	}
	allowed = false
	status, _ = call("GET", "/ops-owner-bindings", "", "")
	if status != 200 {
		t.Fatalf("all internal staff may maintain bindings without board permission: %d", status)
	}
	status, _ = call("GET", "/ops-alerts/1", "", "")
	if status != 403 {
		t.Fatal(status)
	}
}
