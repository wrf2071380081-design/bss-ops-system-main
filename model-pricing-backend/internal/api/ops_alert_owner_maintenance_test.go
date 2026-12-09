package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func TestOpsOwnerMaintenanceAllStaffPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var employees []struct{ ID, Name string }
	if err := database.Raw("SELECT id::text AS id,name FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2").Scan(&employees).Error; err != nil || len(employees) != 2 {
		t.Fatal("two active employees required", err)
	}
	portal, role := "INTERNAL", "STAFF"
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(context *gin.Context) {
		staff, _ := opsNumber(employees[0].ID)
		context.Set("auth.operator", &middleware.Operator{PortalType: portal, OperatorType: "STAFF", StaffID: staff, OperatorID: staff, Roles: []string{role}})
		context.Set("auth.perms", []string{})
	})
	registerOpsAlertRoutes(group, &OpsAlertStore{DB: database}, repo.NewIdempotencyRepo(database))
	sequence := 0
	call := func(method, path string, input any) (int, map[string]any) {
		t.Helper()
		sequence++
		body, _ := json.Marshal(input)
		request := httptest.NewRequest(method, "/api/internal/"+path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", fmt.Sprintf("simple-ownership-%d", sequence))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var result map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(response.Body.String(), err)
		}
		return response.Code, result
	}
	var ids []string
	for _, employee := range employees {
		status, result := call("POST", "ops-owner-bindings", map[string]any{"platform_id": "token-mall", "username": "中国东信", "ops_staff_id": employee.ID, "customer_name": "东信客户", "customer_tag": "正式用户", "remark": "运营共同维护"})
		if status != 200 {
			t.Fatalf("ordinary staff without board permission must maintain ownership: %d %v", status, result)
		}
		row := result["data"].(map[string]any)
		ids = append(ids, row["id"].(string))
		if row["customer_name"] != "东信客户" || row["customer_tag"] != "正式用户" || row["remark"] != "运营共同维护" {
			t.Fatal("business metadata must persist independently of customer archives", row)
		}
	}
	if ids[0] == ids[1] {
		t.Fatal("adding another operator must create a separate mapping")
	}
	status, result := call("POST", "ops-owner-bindings", map[string]any{"platform_id": "token-mall", "username": "中国东信", "ops_staff_id": employees[0].ID, "customer_name": "东信客户", "customer_tag": "正式用户", "remark": "运营共同维护"})
	if status != 200 || result["data"].(map[string]any)["id"] != ids[0] {
		t.Fatal("repeated identical mapping must not duplicate a record", status, result)
	}
	for _, query := range []string{"?username=%E4%B8%AD%E5%9B%BD%E4%B8%9C%E4%BF%A1", "?customer_name=%E4%B8%9C%E4%BF%A1&customer_tag=%E6%AD%A3%E5%BC%8F"} {
		status, result = call("GET", "ops-owner-bindings"+query, nil)
		if status != 200 || result["data"].(map[string]any)["total"] != float64(2) {
			t.Fatal("search must return all operators for the user", status, result)
		}
	}
	var customer int64
	if err := database.Raw("SELECT id FROM customer_profile ORDER BY id LIMIT 1").Scan(&customer).Error; err != nil || customer == 0 {
		t.Fatal("legacy customer fixture required", err)
	}
	if err := database.Exec("UPDATE ops_owner_binding SET customer_profile_id=? WHERE id=?", customer, ids[0]).Error; err != nil {
		t.Fatal(err)
	}
	status, result = call("POST", "ops-owner-bindings", map[string]any{"id": ids[0], "platform_id": "token-mall", "username": "中国东信", "ops_staff_id": employees[0].ID, "customer_name": ""})
	if status != 200 || result["data"].(map[string]any)["customer_name"] != "" {
		t.Fatal("optional customer text must remain independent of a legacy customer archive link", status, result)
	}
	status, result = call("POST", "ops-owner-bindings", map[string]any{"id": ids[0], "platform_id": "tokenhub", "username": "nexdata", "ops_staff_id": employees[0].ID, "customer_name": "调整后的客户", "customer_tag": "测试阶段", "remark": "已调整"})
	if status != 200 || result["data"].(map[string]any)["id"] != ids[0] {
		t.Fatal("editing by record ID must allow changing platform, username and metadata", status, result)
	}
	for _, value := range []string{"STAFF", "SALES", "FINANCE", "AUDIT_READONLY", "PLATFORM_ADMIN"} {
		role = value
		for _, path := range []string{"ops-owner-bindings", "ops-alert-owner-options"} {
			if status, result = call("GET", path, nil); status != 200 {
				t.Fatal("all internal roles must access maintenance", role, status, result)
			}
		}
	}
	status, result = call("DELETE", "ops-owner-bindings/"+ids[0], nil)
	if status != 200 || result["data"].(map[string]any)["deleted"] != true {
		t.Fatal("ordinary staff must delete a selected mapping", status, result)
	}
	status, result = call("GET", "ops-owner-bindings", nil)
	if status != 200 || result["data"].(map[string]any)["total"] != float64(1) {
		t.Fatal("deleting one mapping must preserve the other", status, result)
	}
	portal = "CUSTOMER"
	if status, _ = call("GET", "ops-owner-bindings", nil); status != 403 {
		t.Fatal("ownership maintenance is not a public or customer endpoint", status)
	}
}

func TestOpsOwnerMultipleOperatorsPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff []int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2").Scan(&staff)
	if len(staff) != 2 {
		t.Fatal("two active staff fixtures required")
	}
	for _, owner := range staff {
		if err := database.Exec("INSERT INTO ops_owner_binding(platform_id,external_user_id,ops_staff_id,updated_by) VALUES ('platform','username:中国东信',?,?)", owner, staff[0]).Error; err != nil {
			t.Fatal("one username must support multiple operators", err)
		}
	}
	store := &OpsAlertStore{DB: database}
	input := opsChannelTestWindow()
	input.Users = []opsWindowUser{{ID: "username:中国东信", Name: "中国东信"}}
	if err := input.normalize(); err != nil {
		t.Fatal(err)
	}
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)
	result, err := store.ingest(context, input)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot string
	var single string
	database.Raw("SELECT snapshot::text FROM ops_alert_incident WHERE id=?", result["incident_id"]).Scan(&snapshot)
	database.Raw("SELECT coalesce(owner_staff_id::text,'') FROM ops_alert_incident WHERE id=?", result["incident_id"]).Scan(&single)
	var metadata struct {
		Owners []struct {
			StaffID string `json:"staff_id"`
		} `json:"owners"`
		Status string `json:"assignment_status"`
	}
	if err := json.Unmarshal([]byte(snapshot), &metadata); err != nil || len(metadata.Owners) != 2 || metadata.Status != "AUTO_ASSIGNED" || single != "" {
		t.Fatal("all matched operators must be retained without arbitrarily selecting one", snapshot, single, err)
	}
	detail, err := opsDetail(database, mustOpsOwnerID(t, result["incident_id"].(string)))
	if err != nil || !strings.Contains(string(detail), "owner_staff_ids") {
		t.Fatal("alert detail must expose multiple notification candidates", string(detail), err)
	}
}

func mustOpsOwnerID(t *testing.T, id string) int64 {
	t.Helper()
	value, err := opsNumber(id)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
