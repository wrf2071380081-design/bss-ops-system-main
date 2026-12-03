package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/repo"
)

func TestOpsReceiptQueryPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	for index := 1; index <= 21; index++ {
		result, _ := json.Marshal(map[string]any{"outcome": "created", "incident_id": "123", "observation_id": "456"})
		if err := database.Exec("INSERT INTO ops_alert_receipt(source_id,source_event_id,digest,result,received_at) VALUES ('monitor',?,'private-digest',?::jsonb,now()+(?*interval '1 second'))", fmt.Sprintf("msg%02d", index), string(result), index).Error; err != nil {
			t.Fatal(err)
		}
	}
	allowed, internal := true, true
	router := gin.New()
	group := router.Group("/api/internal")
	group.Use(func(context *gin.Context) {
		portal, operator := "INTERNAL", "STAFF"
		if !internal {
			portal, operator = "SUPPLIER", "SUPPLIER"
		}
		context.Set("auth.operator", &middleware.Operator{PortalType: portal, OperatorType: operator, StaffID: 1, OperatorID: 1, Roles: []string{"STAFF"}})
		perms := []string{}
		if allowed {
			perms = append(perms, "M12:V")
		}
		context.Set("auth.perms", perms)
	})
	registerOpsAlertRoutes(group, &OpsAlertStore{DB: database}, repo.NewIdempotencyRepo(database))
	call := func(query string) (int, opsPage, string) {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", "/api/internal/ops-alert-receipts"+query, nil))
		var envelope struct {
			Data opsPage `json:"data"`
		}
		json.Unmarshal(response.Body.Bytes(), &envelope)
		return response.Code, envelope.Data, response.Body.String()
	}
	status, page, body := call("?size=20")
	if status != 200 || page.Total != 21 || len(page.Items) != 20 || page.Next == nil || *page.Next != "20" {
		t.Fatal("receipt paging unavailable", status, body)
	}
	if strings.Contains(body, "private-digest") || strings.Contains(body, "digest") {
		t.Fatal("internal digest must not be exposed")
	}
	status, page, body = call("?source_id=monitor&source_event_id=msg21&incident_id=123&outcome=created")
	if status != 200 || page.Total != 1 || !strings.Contains(body, "received_at") || !strings.Contains(body, "observation_id") {
		t.Fatal("exact filters or result fields unavailable", status, body)
	}
	status, page, body = call("?cursor=20&size=20")
	if status != 200 || len(page.Items) != 1 || page.Next != nil {
		t.Fatal("last page invalid", status, body)
	}
	for _, query := range []string{"?outcome=unknown", "?incident_id=abc", "?size=101", "?cursor=-1"} {
		if status, _, _ := call(query); status != 400 {
			t.Fatal("invalid filter accepted", query, status)
		}
	}
	allowed = false
	if status, _, _ := call(""); status != 403 {
		t.Fatal("board permission required", status)
	}
	allowed, internal = true, false
	if status, _, _ := call(""); status != 403 {
		t.Fatal("supplier must not access receipt diagnostics", status)
	}
}
