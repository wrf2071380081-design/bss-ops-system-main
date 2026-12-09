package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func TestOpsCustomerOwnershipOptionalRecordsPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff string
	database.Raw("SELECT id::text FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff)
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(context *gin.Context) {
		id, _ := opsNumber(staff)
		context.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: id, OperatorID: id, Roles: []string{"STAFF"}})
		context.Set("auth.perms", []string{})
	})
	registerOpsAlertRoutes(group, &OpsAlertStore{DB: database}, repo.NewIdempotencyRepo(database))
	sequence := 0
	call := func(input map[string]any) map[string]any {
		t.Helper()
		sequence++
		payload, _ := json.Marshal(input)
		request := httptest.NewRequest("POST", "/api/internal/ops-owner-bindings", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", fmt.Sprintf("customer-owner-%d", sequence))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != 200 {
			t.Fatalf("incomplete maintenance information must be saved: %d %s", response.Code, response.Body.String())
		}
		var body struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}
	partial := call(map[string]any{"username": "中国东信", "customer_name": "客户甲"})
	if partial["username"] != "中国东信" || partial["ops_staff_id"] != nil {
		t.Fatal(partial)
	}
	owner := call(map[string]any{"customer_name": "客户甲", "ops_staff_id": staff, "owner_phone": "0086-13800138000", "wecom_account": "chen.xin"})
	account := call(map[string]any{"platform_id": "platform", "username": "nexdata", "customer_name": "客户甲"})
	if account["ownership_customer_id"] != owner["ownership_customer_id"] {
		t.Fatal("accounts must share a stable customer identity", owner, account)
	}
	owners, ok := account["customer_responsibles"].([]any)
	if !ok || len(owners) != 1 || owners[0].(map[string]any)["phone"] != "0086-13800138000" || owners[0].(map[string]any)["wecom_account"] != "chen.xin" {
		t.Fatal("customer-level contacts must be inherited", account)
	}
	call(map[string]any{})
	phoneOnlyA := call(map[string]any{"owner_phone": "010-11111111"})
	phoneOnlyB := call(map[string]any{"owner_phone": "020-22222222"})
	if phoneOnlyA["id"] == phoneOnlyB["id"] {
		t.Fatal("separate incomplete records must not overwrite one another")
	}
	request := httptest.NewRequest("GET", "/api/internal/ops-owner-bindings", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatal("partial records must remain queryable", response.Body.String())
	}
	input := opsChannelTestWindow()
	input.Users = []opsWindowUser{{ID: "username:nexdata", Name: "nexdata"}}
	if err := input.normalize(); err != nil {
		t.Fatal(err)
	}
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)
	result, err := (&OpsAlertStore{DB: database}).ingest(context, input)
	if err != nil {
		t.Fatal(err)
	}
	var assigned string
	database.Raw("SELECT coalesce(owner_staff_id::text,'') FROM ops_alert_incident WHERE id=?", result["incident_id"]).Scan(&assigned)
	if assigned != staff {
		t.Fatal("the affected account must inherit its customer's responsible employee", assigned)
	}
}

func TestOpsCustomerOwnershipAcrossAccountsPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff []int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2").Scan(&staff)
	if len(staff) != 2 {
		t.Fatal("two active employees required")
	}
	save := func(row opsBindingImportRow) int64 {
		t.Helper()
		row.Simple = true
		var id int64
		err := database.Transaction(func(tx *gorm.DB) error {
			var err error
			id, err = opsPersistBindingRecord(tx, row, staff[0])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	firstOwner := opsBindingImportRow{Name: "跨平台客户", Staff: fmt.Sprint(staff[0]), Phone: "0013800000000", Wecom: "operator.a"}
	firstID := save(firstOwner)
	secondOwner := opsBindingImportRow{Name: "跨平台客户", Staff: fmt.Sprint(staff[1]), Phone: "+86 13900000000", Wecom: "operator.b"}
	save(secondOwner)
	save(opsBindingImportRow{Platform: "platform", UID: "username:中国东信", Name: "跨平台客户"})
	save(opsBindingImportRow{Platform: "overseas", UID: "username:nexdata", Name: "跨平台客户"})
	save(opsBindingImportRow{Platform: "other", UID: "username:nexdata", Name: "其他客户"})
	for index, platform := range []string{"platform", "overseas", "other"} {
		input := opsChannelTestWindow()
		input.PlatformID = platform
		input.EventID = fmt.Sprintf("customer-platform-%d", index)
		username := "nexdata"
		if index == 0 {
			username = "中国东信"
		}
		input.Users = []opsWindowUser{{ID: "username:" + username, Name: username}}
		if err := input.normalize(); err != nil {
			t.Fatal(err)
		}
		context, _ := gin.CreateTestContext(nil)
		context.Request = httptest.NewRequest("POST", "/", nil)
		result, err := (&OpsAlertStore{DB: database}).ingest(context, input)
		if err != nil {
			t.Fatal(err)
		}
		var payload string
		database.Raw("SELECT coalesce(snapshot->'owners','[]'::jsonb)::text FROM ops_alert_incident WHERE id=?", result["incident_id"]).Scan(&payload)
		var owners []struct {
			Staff string `json:"staff_id"`
			Phone string `json:"phone"`
			Wecom string `json:"wecom_account"`
		}
		if err := json.Unmarshal([]byte(payload), &owners); err != nil {
			t.Fatal(err)
		}
		if index < 2 && (len(owners) != 2 || owners[0].Staff != fmt.Sprint(staff[0]) || owners[0].Phone != "0013800000000" || owners[1].Wecom != "operator.b") {
			t.Fatal("all customer responsibilities must apply across platforms and accounts", platform, payload)
		}
		if index == 2 && len(owners) != 0 {
			t.Fatal("same username on a different platform must not inherit another customer's owners", payload)
		}
	}
	firstOwner.ID = fmt.Sprint(firstID)
	firstOwner.Phone = "010-12345678"
	save(firstOwner)
	var phone string
	database.Raw("SELECT phone FROM ops_owner_customer_responsible WHERE staff_id=? AND customer_id=(SELECT id FROM ops_owner_customer WHERE name='跨平台客户')", staff[0]).Scan(&phone)
	if phone != "010-12345678" {
		t.Fatal("customer contact edits must update the shared contact", phone)
	}
	input := opsChannelTestWindow()
	input.EventID = "incomplete-no-customer"
	input.WindowStart = input.WindowStart.Add(time.Hour)
	input.WindowEnd = input.WindowEnd.Add(time.Hour)
	input.ObservedAt = input.WindowEnd
	input.Users = []opsWindowUser{{ID: "username:未关联客户", Name: "未关联客户"}}
	save(opsBindingImportRow{Platform: "platform", UID: "username:未关联客户", Staff: fmt.Sprint(staff[0])})
	if err := input.normalize(); err != nil {
		t.Fatal(err)
	}
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest("POST", "/", nil)
	result, err := (&OpsAlertStore{DB: database}).ingest(context, input)
	if err != nil {
		t.Fatal(err)
	}
	var owner string
	database.Raw("SELECT coalesce(owner_staff_id::text,'') FROM ops_alert_incident WHERE id=?", result["incident_id"]).Scan(&owner)
	if owner != "" {
		t.Fatal("new incomplete customer mapping must not bypass the customer relationship", owner)
	}
}
