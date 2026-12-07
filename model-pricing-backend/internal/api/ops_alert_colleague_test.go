package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const opsColleagueSample = `{"source_event_id":"token-mall:189:HIGH:1796646245:1796646545","source_incident_id":"token-mall:189:HIGH:1796646245","signal":"ALERT","severity":"HIGH","platform_id":"token-mall","platform_name":"Token Mall","channel_id":"189","channel_name":"网宿科技/DoubaoSeed","model_name":["doubao-seed-2-0-mini","doubao-seed-2-0-vision"],"error_type_name":"上游故障","window_type":"ROLLING","window_seconds":300,"window_end_at":"2026-12-07T15:06:05+08:00","first_triggered_at":"2026-12-07T15:01:05+08:00","affected_users":[{"username":"caih_shujiao"}],"metrics":{"total_requests":120,"error_requests":80,"error_rate_percent":66.67,"threshold_percent":50},"error_preview":"status_code=502, upstream error: do request failed","request_id":"202612071504051234567890abcdef"}`

func opsColleagueInput(t *testing.T, body string) opsWindowInput {
	t.Helper()
	var input opsWindowInput
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	input.SourceID = "colleague-monitor"
	if err := input.normalize(); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestOpsColleaguePostgres(t *testing.T) {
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
	if err := database.Exec("TRUNCATE ops_alert_receipt,ops_alert_timeline,ops_alert_observation,ops_alert_incident,ops_alert_group,ops_owner_binding RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	var staff int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff)
	if staff == 0 {
		t.Fatal("active staff required")
	}
	if err := database.Exec("INSERT INTO ops_owner_binding(platform_id,external_user_id,ops_staff_id,updated_by) VALUES ('token-mall','username:caih_shujiao',?,?)", staff, staff).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	secret := strings.Repeat("c", 40)
	registerOpsAlertIngress(router, &OpsAlertStore{DB: database}, "colleague-monitor", secret)
	push := func(body string) map[string]any {
		t.Helper()
		request := httptest.NewRequest("POST", "/api/integration/ops-alert-windows", bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var result map[string]any
		if json.Unmarshal(response.Body.Bytes(), &result) != nil || response.Code != 200 {
			t.Fatalf("push failed %d: %s", response.Code, response.Body.String())
		}
		return result["data"].(map[string]any)
	}
	created := push(opsColleagueSample)
	id := created["incident_id"]
	if created["outcome"] != "created" || push(opsColleagueSample)["outcome"] != "duplicate" {
		t.Fatal("create or retry failed")
	}
	var row struct {
		Owner     int64
		Pending   int
		Models    string
		Supplier  string
		Threshold float64
		Total     int
		Errors    int
	}
	if err := database.Raw("SELECT owner_staff_id AS owner,pending_count AS pending,snapshot->>'models' AS models,snapshot->>'supplier_name' AS supplier,(snapshot->>'error_threshold')::numeric AS threshold,(o.payload->>'total')::int AS total,(o.payload->>'errors')::int AS errors FROM ops_alert_incident i JOIN ops_alert_observation o ON o.incident_id=i.id WHERE i.id=?", id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Owner != staff || row.Pending != 1 || row.Supplier != "网宿科技" || row.Threshold != 50 || row.Total != 120 || row.Errors != 80 || !strings.Contains(row.Models, "doubao-seed-2-0-vision") {
		t.Fatalf("incorrect stored snapshot/ownership: %+v", row)
	}
	next := strings.Replace(opsColleagueSample, `"source_event_id":"token-mall:189:HIGH:1796646245:1796646545"`, `"source_event_id":"second-window"`, 1)
	next = strings.Replace(next, `"window_end_at":"2026-12-07T15:06:05+08:00"`, `"window_end_at":"2026-12-07T15:11:05+08:00"`, 1)
	next = strings.Replace(next, `["doubao-seed-2-0-mini","doubao-seed-2-0-vision"]`, `["doubao-seed-2-0-vision","doubao-seed-2-0-mini","doubao-seed-2-0-mini"]`, 1)
	if result := push(next); result["incident_id"] != id || result["outcome"] != "updated" {
		t.Fatal("same model set must accumulate one group", result)
	}
	subset := strings.Replace(next, `"source_event_id":"second-window"`, `"source_event_id":"subset-window"`, 1)
	subset = strings.Replace(subset, `["doubao-seed-2-0-vision","doubao-seed-2-0-mini","doubao-seed-2-0-mini"]`, `["doubao-seed-2-0-mini"]`, 1)
	if result := push(subset); result["incident_id"] == id || result["outcome"] != "created" {
		t.Fatal("model subset must create another group", result)
	}
	otherUser := strings.Replace(next, `"source_event_id":"second-window"`, `"source_event_id":"another-user"`, 1)
	otherUser = strings.Replace(otherUser, "caih_shujiao", "unbound-user", 1)
	if result := push(otherUser); result["incident_id"] == id || result["outcome"] != "created" {
		t.Fatal("different username must create another group", result)
	}
	recovered := push(`{"source_event_id":"recovery-message","signal":"RECOVERY","source_incident_id":"token-mall:189:HIGH:1796646245","observed_at":"2026-12-07T15:16:05+08:00"}`)
	if recovered["outcome"] != "recovered" || len(recovered["incident_ids"].([]any)) != 3 {
		t.Fatal("source recovery must cover all associated model/user groups", recovered)
	}
	var incidents, observations int64
	database.Table("ops_alert_incident").Count(&incidents)
	database.Table("ops_alert_observation").Count(&observations)
	if incidents != 3 || observations != 4 {
		t.Fatal("aggregate stats must not be split per model", incidents, observations)
	}
}

func TestOpsColleagueArrayAndUsernameInput(t *testing.T) {
	input := opsColleagueInput(t, opsColleagueSample)
	if len(input.Users) != 1 || input.Users[0].ID != "username:caih_shujiao" || input.Users[0].Name != "caih_shujiao" {
		t.Fatalf("username-only identity not normalized: %+v", input.Users)
	}
	if input.Thresholds.Error == nil || *input.Thresholds.Error != 50 {
		t.Fatal("metrics.threshold_percent not read")
	}
	var snapshot map[string]any
	json.Unmarshal([]byte(opsSnapshot(input)), &snapshot)
	if snapshot["supplier_name"] != "网宿科技" || len(snapshot["models"].([]any)) != 2 {
		t.Fatalf("missing supplier/model set: %v", snapshot)
	}
	reversed := strings.Replace(opsColleagueSample, `["doubao-seed-2-0-mini","doubao-seed-2-0-vision"]`, `["doubao-seed-2-0-vision","doubao-seed-2-0-mini","doubao-seed-2-0-mini"]`, 1)
	other := opsColleagueInput(t, reversed)
	if input.groupKey() != other.groupKey() || opsHash(input) != opsHash(other) {
		t.Fatal("order or duplicate models changed normalized group/retry hash")
	}
	single := opsColleagueInput(t, strings.Replace(opsColleagueSample, `["doubao-seed-2-0-mini","doubao-seed-2-0-vision"]`, `["doubao-seed-2-0-mini"]`, 1))
	if input.groupKey() == single.groupKey() {
		t.Fatal("model subset must form separate group")
	}
	legacy := opsColleagueInput(t, strings.Replace(opsColleagueSample, `["doubao-seed-2-0-mini","doubao-seed-2-0-vision"]`, `"doubao-seed-2-0-mini"`, 1))
	if single.groupKey() != legacy.groupKey() || opsHash(single) != opsHash(legacy) {
		t.Fatal("single array must preserve legacy string normalization")
	}
	legacyUID := opsColleagueInput(t, strings.Replace(opsColleagueSample, `{"username":"caih_shujiao"}`, `{"external_user_id":"caih_shujiao","username":"caih_shujiao"}`, 1))
	if input.groupKey() == legacyUID.groupKey() {
		t.Fatal("username identity must not silently match a legacy UID")
	}
	otherPlatform := opsColleagueInput(t, strings.Replace(opsColleagueSample, `"platform_id":"token-mall"`, `"platform_id":"another-platform"`, 1))
	if input.groupKey() == otherPlatform.groupKey() {
		t.Fatal("same username on different platforms must not collapse")
	}
	repeated := input
	if err := repeated.normalize(); err != nil || opsHash(input) != opsHash(repeated) {
		t.Fatal("normalizing twice changed normalized input", err)
	}
}

func TestOpsColleagueThresholdAndModelValidation(t *testing.T) {
	for _, value := range []string{`[]`, `[""]`, `[" "]`, `["model",null]`, `[1]`, `42`, `null`} {
		t.Run(value, func(t *testing.T) {
			body := strings.Replace(opsColleagueSample, `["doubao-seed-2-0-mini","doubao-seed-2-0-vision"]`, value, 1)
			var input opsWindowInput
			if json.Unmarshal([]byte(body), &input) == nil {
				input.SourceID = "colleague-monitor"
				if input.normalize() == nil {
					t.Fatal("invalid models accepted")
				}
			}
		})
	}
	for _, value := range []string{"-1", "101"} {
		var input opsWindowInput
		json.Unmarshal([]byte(strings.Replace(opsColleagueSample, `"threshold_percent":50`, `"threshold_percent":`+value, 1)), &input)
		input.SourceID = "colleague-monitor"
		if input.normalize() == nil {
			t.Fatal("invalid threshold accepted", value)
		}
	}
	var conflicting opsWindowInput
	json.Unmarshal([]byte(strings.Replace(opsColleagueSample, `"metrics":`, `"thresholds":{"error_rate_percent":40},"metrics":`, 1)), &conflicting)
	conflicting.SourceID = "colleague-monitor"
	if conflicting.normalize() == nil {
		t.Fatal("conflicting thresholds silently accepted")
	}
	for _, name := range []string{"普通渠道", "https://example.com/channel", "/channel", "供应商/"} {
		input := opsColleagueInput(t, strings.Replace(opsColleagueSample, "网宿科技/DoubaoSeed", name, 1))
		var snapshot map[string]any
		json.Unmarshal([]byte(opsSnapshot(input)), &snapshot)
		if _, exists := snapshot["supplier_name"]; exists {
			t.Fatal("ambiguous channel must not invent supplier", name)
		}
	}
	input := opsColleagueInput(t, strings.Replace(opsColleagueSample, `"channel_name":`, `"supplier_name":"来源指定供应商","channel_name":`, 1))
	if !strings.Contains(opsSnapshot(input), "来源指定供应商") {
		t.Fatal("explicit source supplier must win")
	}
}
