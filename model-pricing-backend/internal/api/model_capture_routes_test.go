package api

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
	"model_bss/internal/infra/config"
)

func TestModelCaptureRoutesUseOnlyBSSWorkflow(t *testing.T) {
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", "http://agent.invalid")
	t.Setenv("MODEL_BSS_AGENT_CATALOG_TOKEN", strings.Repeat("s", 40))
	router := New(Deps{Config: &config.Config{}, Log: zap.NewNop(), SessionReader: catalogTestSessions{}, CatalogBusiness: NewCatalogBusinessStore(&sql.DB{})})
	required := map[string]bool{
		"GET /api/internal/auth/session":               true,
		"GET /api/internal/agent-catalog/model-status": true,
		"GET /api/internal/model-capture/queue":        true,
		"POST /api/internal/model-capture/tasks":       true,
		"POST /api/internal/model-capture/prefill":     true,
		"POST /api/internal/model-capture/decisions":   true,
		"POST /api/internal/model-capture/sync":        true,
		"POST /api/agent/model-capture/start":          true,
		"POST /api/agent/model-capture/claim":          true,
		"POST /api/agent/model-capture/result":         true,
	}
	for _, route := range router.Routes() {
		key := route.Method + " " + route.Path
		if strings.HasPrefix(route.Path, "/api/internal/agent-catalog/") && key != "GET /api/internal/agent-catalog/model-status" {
			t.Errorf("unexpected Agent proxy route: %s", key)
		}
		delete(required, key)
	}
	if len(required) > 0 {
		t.Errorf("missing capture routes %v", required)
	}
	for _, path := range []string{"start", "claim", "result"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/api/agent/model-capture/"+path, nil))
		if w.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", path, w.Code)
		}
	}
}
