package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func opsOwnerTestDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("OPS_ALERT_TEST_DSN")
	if dsn == "" {
		t.Skip("dedicated database required")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := database.Raw("SELECT current_database()").Scan(&name).Error; err != nil || !strings.HasPrefix(name, "bss_alert_test_") {
		t.Fatal("dedicated database required", err)
	}
	if err := database.Exec("TRUNCATE ops_alert_receipt,ops_alert_timeline,ops_alert_observation,ops_alert_incident,ops_alert_group,ops_owner_binding RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	if database.Migrator().HasTable("ops_owner_customer") {
		if err := database.Exec("TRUNCATE ops_owner_customer_responsible,ops_owner_customer RESTART IDENTITY CASCADE").Error; err != nil {
			t.Fatal(err)
		}
	}
	return database
}

func TestOpsOwnerAutomaticAssignmentPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff []int64
	database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2").Scan(&staff)
	if len(staff) != 2 {
		t.Fatal("two active staff fixtures required")
	}
	store := &OpsAlertStore{DB: database}
	input := opsChannelTestWindow()
	input.Users = []opsWindowUser{{ID: "001", Name: "甲"}, {ID: "002", Name: "乙"}}
	bind := func(uid string, owner int64) {
		t.Helper()
		if err := database.Exec("DELETE FROM ops_owner_binding WHERE platform_id='platform' AND external_user_id=?", uid).Error; err != nil {
			t.Fatal(err)
		}
		if err := database.Exec(`INSERT INTO ops_owner_binding(platform_id,external_user_id,ops_staff_id,updated_by) VALUES ('platform',?,?,?)`, uid, owner, staff[0]).Error; err != nil {
			t.Fatal(err)
		}
	}
	send := func() string {
		t.Helper()
		if err := input.normalize(); err != nil {
			t.Fatal(err)
		}
		context, _ := gin.CreateTestContext(nil)
		context.Request = httptest.NewRequest("POST", "/", nil)
		result, err := store.ingest(context, input)
		if err != nil {
			t.Fatal(err)
		}
		return result["incident_id"].(string)
	}
	owner := func(id string) string {
		var value string
		database.Raw("SELECT coalesce(owner_staff_id::text,'') FROM ops_alert_incident WHERE id=?", id).Scan(&value)
		return value
	}
	bind("001", staff[0])
	bind("002", staff[0])
	id := send()
	if owner(id) != strconv.FormatInt(staff[0], 10) {
		t.Fatal("uniform platform UID bindings must automatically assign an operator")
	}
	bind("002", staff[1])
	input.EventID = "owner-preserved"
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.WindowStart = input.WindowEnd.Add(-3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	if send() != id || owner(id) != strconv.FormatInt(staff[0], 10) {
		t.Fatal("binding updates must not overwrite assigned incidents")
	}
	input.ChannelID = "other-channel"
	input.EventID = "mixed-owners"
	mixed := send()
	if owner(mixed) != "" {
		t.Fatal("multiple operators must not arbitrarily select a single owner")
	}
	bind("002", staff[0])
	input.Users = append(input.Users, opsWindowUser{ID: "003", Name: "丙"})
	input.ChannelID = "late-binding"
	input.EventID = "waiting-for-binding"
	late := send()
	if owner(late) != "" {
		t.Fatal("a missing user binding must remain unassigned")
	}
	bind("003", staff[0])
	input.EventID = "owner-filled"
	input.WindowEnd = input.WindowEnd.Add(3 * time.Minute)
	input.WindowStart = input.WindowEnd.Add(-3 * time.Minute)
	input.ObservedAt = input.WindowEnd
	if send() != late || owner(late) != strconv.FormatInt(staff[0], 10) {
		t.Fatal("unassigned incidents should match again on a new effective window")
	}
	input.ChannelID = "missing-binding"
	input.EventID = "missing-owner"
	input.Users = append(input.Users, opsWindowUser{ID: "004", Name: "丁"})
	if owner(send()) != "" {
		t.Fatal("missing user bindings must not be randomly assigned")
	}
	var snapshot string
	database.Raw("SELECT snapshot::text FROM ops_alert_incident WHERE id=?", mixed).Scan(&snapshot)
	var metadata map[string]any
	if json.Unmarshal([]byte(snapshot), &metadata) != nil || metadata["assignment_status"] != "AUTO_ASSIGNED" {
		t.Fatal("assignment metadata must survive later window updates", snapshot)
	}
	bind("004", staff[0])
	if err := database.Exec("UPDATE internal_staff SET status='INACTIVE' WHERE id=?", staff[0]).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Exec("UPDATE internal_staff SET status='ACTIVE' WHERE id=?", staff[0]) })
	input.ChannelID = "inactive-owner"
	input.EventID = "inactive-owner"
	if owner(send()) != "" {
		t.Fatal("inactive operators cannot receive automatic assignments")
	}
}

func TestOpsOwnerExcelPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff struct{ ID, Name string }
	database.Raw("SELECT id::text AS id,name FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff)
	customers, err := opsCustomerOptions(database)
	if err != nil || staff.ID == "" || len(customers) == 0 {
		t.Fatal("staff and customer fixtures required", err)
	}
	role := "STAFF"
	allowed := true
	portal := "INTERNAL"
	operator := "STAFF"
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(context *gin.Context) {
		id, _ := strconv.ParseInt(staff.ID, 10, 64)
		context.Set("auth.operator", &middleware.Operator{PortalType: portal, OperatorType: operator, StaffID: id, OperatorID: id, Roles: []string{role}})
		perms := []string{}
		if allowed {
			perms = append(perms, "M12:V")
		}
		context.Set("auth.perms", perms)
	})
	registerOpsAlertRoutes(group, &OpsAlertStore{DB: database}, repo.NewIdempotencyRepo(database))
	sequence := 0
	call := func(path string, input any) (int, opsBindingPreview) {
		t.Helper()
		sequence++
		body, _ := json.Marshal(input)
		request := httptest.NewRequest("POST", "/api/internal/ops-owner-bindings/import/"+path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", fmt.Sprintf("owner-import-%d", sequence))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var envelope struct {
			Data opsBindingPreview `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(response.Body.String())
		}
		return response.Code, envelope.Data
	}
	book, err := opsBindingWorkbook(database, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	for index, value := range []string{"平台标识", "平台UID", "运营员工ID", "运营姓名（核对）", "BSS客户ID（可选）", "客户名称（核对）", "版本号", "平台用户名"} {
		cell, _ := excelize.CoordinatesToCellName(index+1, 1)
		if err := book.SetCellStr(opsBindingSheet, cell, value); err != nil {
			t.Fatal(err)
		}
	}
	values := []string{"platform", "00012345678901234567890", staff.ID, staff.Name, customers[0].ID, customers[0].Name, "0"}
	for index, value := range values {
		cell, _ := excelize.CoordinatesToCellName(index+1, 2)
		if err := book.SetCellStr(opsBindingSheet, cell, value); err != nil {
			t.Fatal(err)
		}
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(parsed) != 1 || parsed[0].UID != values[1] {
		t.Fatal("text UID must retain all leading zeros and long digits", parsed, err)
	}
	preview, err := opsValidateBindingRows(database, parsed)
	if err != nil || preview.Errors != 0 || preview.Creates != 1 {
		t.Fatal("valid workbook must preview a new binding", preview, err)
	}
	var count int64
	database.Raw("SELECT count(*) FROM ops_owner_binding").Scan(&count)
	if count != 0 {
		t.Fatal("preview must not write bindings")
	}
	status, result := call("confirm", map[string]any{"rows": preview.Rows})
	if status != 200 || !result.Applied || result.Creates != 1 {
		t.Fatal("confirmation should persist bindings", status, result)
	}
	status, result = call("confirm", map[string]any{"rows": preview.Rows})
	if status != 200 || !result.Applied || result.Unchanged != 1 {
		t.Fatal("reimporting identical mappings must not increment versions", status, result)
	}
	changed := preview.Rows[0]
	changed.Customer, changed.Name, changed.Revision = nil, "", 1
	status, result = call("confirm", map[string]any{"rows": []opsBindingImportRow{changed}})
	if status != 200 || !result.Applied || result.Updates != 1 {
		t.Fatal("exported revision should permit updating a binding", status, result)
	}
	fresh := preview.Rows[0]
	fresh.UID = "fresh-user"
	stale := preview.Rows[0]
	stale.Revision = 1
	status, result = call("confirm", map[string]any{"rows": []opsBindingImportRow{fresh, stale}})
	if status != 200 || result.Applied || result.Errors != 1 {
		t.Fatal("stale workbook must fail without partial writes", status, result)
	}
	database.Raw("SELECT count(*) FROM ops_owner_binding").Scan(&count)
	if count != 1 {
		t.Fatal("invalid batch must not partially save")
	}
	duplicate, err := opsValidateBindingRows(database, []opsBindingImportRow{fresh, fresh})
	if err != nil || duplicate.Errors != 0 || duplicate.Creates != 1 || duplicate.Unchanged != 1 {
		t.Fatal("identical Excel rows must be deduplicated without rejecting the import", duplicate, err)
	}
	if err := book.SetCellInt(opsBindingSheet, "B2", 123); err != nil {
		t.Fatal(err)
	}
	buffer, _ = book.WriteToBuffer()
	parsed, err = opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(parsed[0].Errors) == 0 {
		t.Fatal("numeric UID must be rejected instead of guessing lost zeros", parsed, err)
	}
	if err := book.SetCellStr(opsBindingSheet, "B2", values[1]); err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellFormula(opsBindingSheet, "C2", "1+1"); err != nil {
		t.Fatal(err)
	}
	buffer, _ = book.WriteToBuffer()
	parsed, err = opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(parsed[0].Errors) == 0 {
		t.Fatal("formula cells must not be evaluated as binding IDs", parsed, err)
	}
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	part, _ := writer.CreateFormFile("file", "bindings.xlsx")
	part.Write(buffer.Bytes())
	writer.Close()
	request := httptest.NewRequest("POST", "/api/internal/ops-owner-bindings/import/preview", &upload)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "不能使用公式") {
		t.Fatal("upload preview must return row feedback", response.Code, response.Body.String())
	}
	for _, path := range []string{"template", "export"} {
		request := httptest.NewRequest("GET", "/api/internal/ops-owner-bindings/"+path, nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		download, err := excelize.OpenReader(bytes.NewReader(response.Body.Bytes()))
		if response.Code != 200 || err != nil {
			t.Fatal("download must be a valid workbook", path, response.Code, err)
		}
		if path == "export" {
			uid, _ := download.GetCellValue(opsBindingSheet, "B2")
			if uid != values[1] {
				t.Fatal("export must retain exact platform UID", uid)
			}
		}
		download.Close()
	}
	for _, query := range []string{"", "?platform_id=platform&external_user_id=" + values[1]} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", "/api/internal/ops-owner-bindings"+query, nil))
		if response.Code != 200 || !strings.Contains(response.Body.String(), values[1]) {
			t.Fatal("all internal staff with board permission must be able to query bindings", response.Code, response.Body.String())
		}
	}
	for _, value := range []string{"STAFF", "LEADER", "OPS_ADMIN", "MODEL_OPS", "PRICING_OP", "PROCUREMENT", "SALES", "FINANCE", "RETRO_OP", "AUDIT_READONLY", "PLATFORM_ADMIN"} {
		role = value
		status, result = call("confirm", map[string]any{"rows": []opsBindingImportRow{fresh}})
		if status != 200 || !result.Applied {
			t.Fatal("all employee roles must be able to maintain bindings", role, status, result)
		}
		for _, path := range []string{"ops-alert-owner-options", "ops-owner-bindings/template", "ops-owner-bindings/export"} {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest("GET", "/api/internal/"+path, nil))
			if response.Code != 200 {
				t.Fatal("all employee roles must access maintenance options and workbooks", role, path, response.Code)
			}
		}
	}
	for _, outside := range []bool{false, true} {
		allowed = outside
		if outside {
			portal, operator = "CUSTOMER", "CUSTOMER"
		}
		status, _ = call("confirm", map[string]any{"rows": []opsBindingImportRow{fresh}})
		want := 200
		if outside {
			want = 403
		}
		if status != want {
			t.Fatal("all internal employees may maintain ownership without board permission; external identities may not", status)
		}
		for _, path := range []string{"ops-owner-bindings", "ops-alert-owner-options", "ops-owner-bindings/template", "ops-owner-bindings/export"} {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest("GET", "/api/internal/"+path, nil))
			if response.Code != want {
				t.Fatal("maintenance must check internal identity rather than role or board permission", path, response.Code)
			}
		}
	}
}
