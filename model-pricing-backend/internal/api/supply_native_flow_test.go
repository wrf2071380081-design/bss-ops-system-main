package api

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	infra "model_bss/internal/infra/middleware"
)

func TestNativeFlowRoutesFailClosedAndKeepLegacySimulationAbsent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(infra.RequestID())
	r.Use(func(c *gin.Context) {
		op := supplyHTTPStaff()
		if c.GetHeader("X-Test-Admin") == "true" {
			op.Roles = []string{"LEADER"}
		} else {
			op.Roles = nil
		}
		c.Set("auth.operator", op)
		c.Next()
	})
	RegisterNativeSupplyFlowRoutes(r.Group("/api/internal"), nil, nil)
	for _, path := range []string{"/api/internal/flows/submissions/1", "/api/internal/flows/nodes/1", "/api/internal/flows/suppliers/1/progress", "/api/internal/flows/suppliers/1/submissions"} {
		rec := supplyHTTPCall(r, "GET", path, "", "", "trace")
		if rec.Code != 503 {
			t.Fatalf("%s got %d", path, rec.Code)
		}
	}
	rec := supplyHTTPCall(r, "POST", "/api/internal/flows/submissions/1/approve", `{}`, "native-approve", "trace")
	if rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	for _, tc := range []struct {
		path  string
		admin bool
		want  int
	}{
		{"/api/internal/flows/submissions/1/approve", true, 503},
		{"/api/internal/flows/submissions/1/reject", false, 403},
		{"/api/internal/flows/submissions/1/reject", true, 503},
		{"/api/internal/flows/nodes/1/complete-contract", false, 503},
		{"/api/internal/flows/nodes/1/complete-contract", true, 403},
	} {
		req := httptest.NewRequest("POST", tc.path, nil)
		if tc.admin {
			req.Header.Set("X-Test-Admin", "true")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s admin=%t got %d want %d", tc.path, tc.admin, rec.Code, tc.want)
		}
	}
	for _, path := range []string{"/api/internal/approvals/submissions/1/approve", "/api/internal/approvals/submissions/1/simulate"} {
		rec := supplyHTTPCall(r, "POST", path, `{}`, "legacy-absent", "trace")
		if rec.Code != 404 {
			t.Fatalf("legacy write unexpectedly restored: %s %d", path, rec.Code)
		}
	}
}
