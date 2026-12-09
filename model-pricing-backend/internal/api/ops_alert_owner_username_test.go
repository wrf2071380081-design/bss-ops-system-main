package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
	"model_bss/internal/api/middleware"
)

func TestOpsBindingIdentity(t *testing.T) {
	for _, test := range []struct {
		name, uid, username, want string
		provided, invalid         bool
	}{
		{name: "username", username: " CaiH_ShuJiao ", provided: true, want: "username:CaiH_ShuJiao"},
		{name: "legacy UID", uid: " CaiH_ShuJiao ", want: "CaiH_ShuJiao"},
		{name: "explicit UID preserved", uid: "000123", username: "CaiH_ShuJiao", provided: true, want: "000123"},
		{name: "normalized roundtrip", uid: "username:CaiH_ShuJiao", username: "CaiH_ShuJiao", provided: true, want: "username:CaiH_ShuJiao"},
		{name: "missing", invalid: true},
		{name: "blank username", username: "  ", provided: true, invalid: true},
		{name: "empty namespace", uid: "username:", invalid: true},
		{name: "control character", username: "a\nb", provided: true, invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var username *string
			if test.provided {
				username = &test.username
			}
			got, err := opsBindingIdentity(test.uid, username)
			if (err != nil) != test.invalid || got != test.want {
				t.Fatalf("got %q, %v; want %q invalid=%v", got, err, test.want, test.invalid)
			}
		})
	}
}

func TestOpsOwnerUsernameAPIPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	var staff int64
	if err := database.Raw("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1").Scan(&staff).Error; err != nil || staff == 0 {
		t.Fatal("active staff required", err)
	}
	store := &OpsAlertStore{DB: database}
	router := gin.New()
	router.Use(func(context *gin.Context) { context.Set("auth.operator", &middleware.Operator{StaffID: staff}) })
	router.POST("/bindings", store.saveBinding)
	router.GET("/bindings", store.bindings)
	router.GET("/export", store.bindingExport)
	call := func(method, path string, input any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	for _, identity := range []map[string]any{{"username": " CaiH_ShuJiao "}, {"external_user_id": "CaiH_ShuJiao", "username": nil}} {
		identity["platform_id"], identity["ops_staff_id"], identity["expected_revision"] = "platform", fmt.Sprint(staff), 0
		response := call("POST", "/bindings", identity)
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	for _, query := range []string{"?username=CaiH_ShuJiao", "?external_user_id=CaiH_ShuJiao"} {
		response := call("GET", "/bindings"+query, nil)
		var result struct {
			Data struct {
				Total int
				Items []struct {
					UID      string  `json:"external_user_id"`
					Username *string `json:"username"`
				}
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || result.Data.Total != 1 || len(result.Data.Items) != 1 {
			t.Fatal("identities must query separately", response.Body.String(), err)
		}
		item := result.Data.Items[0]
		if strings.HasPrefix(query, "?username=") {
			if item.UID != "username:CaiH_ShuJiao" || item.Username == nil || *item.Username != "CaiH_ShuJiao" {
				t.Fatal("derived username required", item)
			}
		} else if item.UID != "CaiH_ShuJiao" || item.Username != nil {
			t.Fatal("legacy UID must not be inferred", item)
		}
	}
	for _, query := range []string{"?username=", "?username=%20", "?username=a%0Ab"} {
		if response := call("GET", "/bindings"+query, nil); response.Code != 400 {
			t.Fatal("invalid username query accepted", response.Body.String())
		}
	}
	for _, username := range []any{"", " "} {
		response := call("POST", "/bindings", map[string]any{"platform_id": "platform", "username": username, "ops_staff_id": fmt.Sprint(staff)})
		if response.Code != 200 {
			t.Fatal("blank optional username must save without inventing an identity", response.Body.String())
		}
	}
	for _, username := range []any{"a\nb", 123} {
		response := call("POST", "/bindings", map[string]any{"platform_id": "platform", "username": username, "ops_staff_id": fmt.Sprint(staff)})
		if response.Code != 400 {
			t.Fatal("invalid username accepted", response.Body.String())
		}
	}
	response := call("GET", "/export?username=CaiH_ShuJiao", nil)
	book, err := excelize.OpenReader(bytes.NewReader(response.Body.Bytes()))
	if err != nil || response.Code != 200 {
		t.Fatal("export failed", err, response.Body.String())
	}
	defer book.Close()
	header, _ := book.GetCellValue(opsBindingSheet, "A1")
	username, _ := book.GetCellValue(opsBindingSheet, "A2")
	if header != "用户名称" || username != "CaiH_ShuJiao" {
		t.Fatal("simple Excel must show the affected username without an internal namespace", header, username)
	}
	rows, err := opsParseBindingWorkbook(response.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	preview, err := opsValidateBindingRows(database, rows)
	if err != nil || preview.Errors != 0 || preview.Unchanged != 1 {
		t.Fatal("username Excel must roundtrip", preview, err)
	}
}

func TestOpsOwnerUsernameWorkbook(t *testing.T) {
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetSheetName("Sheet1", opsBindingSheet); err != nil {
		t.Fatal(err)
	}
	headers := []string{"平台标识", "平台UID", "运营员工ID", "运营姓名（核对）", "BSS客户ID（可选）", "客户名称（核对）", "版本号", "平台用户名"}
	for index, values := range [][]string{headers, {"platform", "", "7", "", "", "", "0", " CaiH_ShuJiao "}} {
		for column, value := range values {
			cell, _ := excelize.CoordinatesToCellName(column+1, index+1)
			if err := book.SetCellStr(opsBindingSheet, cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(rows) != 1 {
		t.Fatal("username-only workbook must parse", rows, err)
	}
	if rows[0].UID != "username:CaiH_ShuJiao" || len(rows[0].Errors) != 0 {
		t.Fatal("username must use its own namespace and preserve case", rows)
	}
	for _, value := range []string{"", "  ", "a\nb"} {
		if err := book.SetCellStr(opsBindingSheet, "H2", value); err != nil {
			t.Fatal(err)
		}
		buffer, _ = book.WriteToBuffer()
		rows, err = opsParseBindingWorkbook(buffer.Bytes())
		if err != nil || len(rows) != 1 {
			t.Fatal("partial workbook rows must parse", rows, err)
		}
		if strings.TrimSpace(value) == "" && (len(rows[0].Errors) != 0 || rows[0].UID != "") {
			t.Fatal("blank username must remain an incomplete record", rows)
		}
		if strings.TrimSpace(value) != "" && len(rows[0].Errors) == 0 {
			t.Fatal("control characters must not form a matching identity", rows)
		}
	}
	if err := book.SetCellInt(opsBindingSheet, "H2", 123); err != nil {
		t.Fatal(err)
	}
	buffer, _ = book.WriteToBuffer()
	rows, err = opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(rows[0].Errors) == 0 || !strings.Contains(strings.Join(rows[0].Errors, ","), "文本") {
		t.Fatal("numeric username must not be guessed", rows, err)
	}
}
