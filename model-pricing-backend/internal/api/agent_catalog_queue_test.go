package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/perm"
)

const (
	queueApproval = `{"requestId":"e645c3c7-e89d-4929-81b2-7851fe21de62","decision":"approve","reason":"","items":[{"id":"a","version":"1","fieldIds":["context"]},{"id":"b","version":"2","fieldIds":["pricing","api"]}]}`
	queueSync     = `{"requestId":"c4a9b66d-fdef-47ec-97c6-b04d67c4d869","id":"a","version":"1"}`
)

func catalogQueueRouter(origin string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		op := &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 7}
		c.Set("auth.perms", []string{})
		switch c.GetHeader("Fixture-User") {
		case "anonymous":
			return
		case "supplier":
			op.PortalType = "SUPPLIER"
		case "customer":
			op.OperatorType = "CUSTOMER"
		case "invalid":
			op.StaffID = 0
		case "editor":
			c.Set("auth.perms", []string{perm.M1Edit, perm.M1View})
		}
		c.Set("auth.operator", op)
	})
	registerAgentCatalog(router.Group("/api/internal"), origin)
	return router
}

func sendCatalogQueueRequest(router *gin.Engine, user, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/internal/agent-catalog"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Fixture-User", user)
	req.Header.Set("Cookie", "bss_employee_session=forged")
	if user != "missing-token" {
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAgentCatalogSharedReview(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("bss_employee_session")
		if err != nil || cookie.Value != strings.Repeat("a", 64) || len(r.Cookies()) != 1 ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Origin") != "http://"+r.Host {
			t.Error("expected only the authenticated BSS employee token and Agent origin")
		}
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"uri":"` + r.URL.RequestURI() + `","method":"` + r.Method + `","body":[` + string(body) + `]}`))
	}))
	defer server.Close()
	router := catalogQueueRouter(server.URL)
	for _, test := range []struct{ user, method, path, body string }{
		{"staff", "GET", "/queue?page=1&size=20&status=pending&source=scheduled&batchId=abc", ""},
		{"staff", "GET", "/queue?id=123", ""},
		{"staff", "POST", "/decisions", queueApproval},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `["context"]`, `["context"],"edits":[{"fieldId":"context","value":"128K"}]`, 1)},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, "context", strings.Repeat("别", 512), 1)},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, "approve", "recollect", 1)},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, "approve", "reject", 1)},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `"approve","reason":""`, `"reject","reason":"来源冲突"`, 1)},
		{"editor", "POST", "/sync", queueSync},
	} {
		rec := sendCatalogQueueRequest(router, test.user, test.method, test.path, test.body)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(rec.Body.String(), `"code":0`) ||
			!strings.Contains(rec.Body.String(), "/employee/api/catalog-"+strings.ReplaceAll(test.path[1:], "&", `\u0026`)) ||
			!strings.Contains(rec.Body.String(), `"method":"`+test.method+`","body":[`+test.body+`]`) {
			t.Errorf("%s returned %d %s", test.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAgentCatalogReviewIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected upstream request %s", r.URL)
	}))
	defer server.Close()
	router := catalogQueueRouter(server.URL)
	for _, test := range []struct {
		user, method, path, body string
		status                   int
	}{
		{"anonymous", "GET", "/queue", "", 401},
		{"missing-token", "GET", "/queue", "", 403},
		{"supplier", "GET", "/queue", "", 403},
		{"customer", "POST", "/decisions", queueApproval, 403},
		{"invalid", "POST", "/decisions", queueApproval, 403},
		{"staff", "POST", "/sync", queueSync, 403},
		{"staff", "POST", "/review", queueApproval, 403},
		{"staff", "GET", "/review", "", 403},
		{"staff", "POST", "/tasks", "{}", 403},
		{"staff", "GET", "/tasks", "", 403},
		{"staff", "GET", "/decisions", "", 404},
		{"staff", "POST", "/queue", "{}", 404},
		{"staff", "GET", "/queue?id=a&id=b", "", 400},
		{"staff", "GET", "/queue?id=a&status=all", "", 400},
		{"staff", "GET", "/queue?size=0", "", 400},
		{"staff", "GET", "/queue?status=private", "", 400},
		{"staff", "GET", "/queue?employee=1", "", 400},
		{"staff", "POST", "/decisions?override=1", queueApproval, 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, "context", strings.Repeat("别", 513), 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `"reason":""`, `"reason":"`+strings.Repeat("字", 501)+`"`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, "approve", "write", 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `["context"]`, `["context"],"edits":[{"fieldId":"other","value":"128K"}]`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `["context"]`, `["context"],"edits":[{"fieldId":"context","value":"128K","path":"official_id"}]`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `["context"]`, `["context"],"edits":[{"fieldId":"context","value":"128K"},{"fieldId":"context","value":"8K"}]`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `["context"]`, `[]`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `"api"`, `"pricing"`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `"b"`, `"a"`, 1), 400},
		{"staff", "POST", "/decisions", strings.Replace(queueApproval, `"id"`, `"overrides":{},"id"`, 1), 400},
		{"staff", "POST", "/decisions", queueApproval + "{}", 400},
		{"staff", "POST", "/decisions", queueApproval + strings.Repeat(" ", 128<<10), 400},
		{"editor", "POST", "/sync", queueApproval, 400},
		{"editor", "POST", "/sync", strings.Replace(queueSync, `"id"`, `"model":{},"id"`, 1), 400},
	} {
		rec := sendCatalogQueueRequest(router, test.user, test.method, test.path, test.body)
		if rec.Code != test.status {
			t.Errorf("%s %s %s returned %d, expected %d", test.user, test.method, test.path, rec.Code, test.status)
		}
	}
}

func TestAgentCatalogQueueFailureDoesNotInvalidateBSSSession(t *testing.T) {
	for _, status := range []int{401, 204, 302, 200} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/login")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("invalid response"))
		}))
		router := catalogQueueRouter(server.URL)
		rec := sendCatalogQueueRequest(router, "staff", "GET", "/queue", "")
		server.Close()
		if rec.Code != http.StatusBadGateway || rec.Body.Len() != 0 {
			t.Errorf("upstream %d returned %d %q", status, rec.Code, rec.Body.String())
		}
	}
}
