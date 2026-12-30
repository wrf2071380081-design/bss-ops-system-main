package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"model_bss/internal/domain/supply"
)

type embedFake struct {
	PerformanceReportReader
	external string
	err      error
	calls    int
}

func (fake *embedFake) ExternalJobID(_ context.Context, actor, resource, job string) (string, error) {
	if actor != "7" || resource != "11" || job != "21" {
		return "", supply.ErrNotFound
	}
	return fake.external, nil
}

func (fake *embedFake) SubmissionExternalJobID(_ context.Context, actor, submission, row, job string) (string, error) {
	if actor != "7" || submission != "31" || row != "41" || (job != "21" && job != "22") {
		return "", supply.ErrNotFound
	}
	return fake.external, nil
}

func TestSubmissionReportEmbedTicket(t *testing.T) {
	for _, test := range []struct {
		name, path string
		status     int
	}{
		{"connectivity", "31/rows/41/test-jobs/21", 200},
		{"stress", "31/rows/41/test-jobs/22", 200},
		{"anonymous", "31/rows/41/test-jobs/21", 401},
		{"supplier", "31/rows/41/test-jobs/21", 403},
		{"wrong submission", "32/rows/41/test-jobs/21", 404},
		{"wrong row", "31/rows/42/test-jobs/21", 404},
		{"wrong job", "31/rows/41/test-jobs/23", 404},
		{"invalid row", "31/rows/0/test-jobs/21", 400},
		{"external job", "31/rows/41/test-jobs/j_123", 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := &embedFake{external: "j_20261229_demo"}
			router := gin.New()
			if test.name != "anonymous" {
				router.Use(func(ctx *gin.Context) {
					actor := supplyHTTPStaff()
					if test.name == "supplier" {
						actor.PortalType = "SUPPLIER"
					}
					ctx.Set("auth.operator", actor)
				})
			}
			RegisterSupplyRoutes(router.Group("/api/internal"), SupplyDeps{PerformanceReports: fake, ReportEmbedder: fake})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/internal/submissions/"+test.path+"/embed-ticket", nil))
			wantCalls := 0
			if test.status == 200 {
				wantCalls = 1
			}
			if rec.Code != test.status || fake.calls != wantCalls {
				t.Fatalf("status=%d calls=%d", rec.Code, fake.calls)
			}
			if test.status == 200 && (rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), "ticket=demo")) {
				t.Fatal("unexpected ticket response or cache policy")
			}
		})
	}
}

func (fake *embedFake) EmbedTicket(_ context.Context, job string) (string, time.Time, error) {
	fake.calls++
	if job != fake.external {
		return "", time.Time{}, supply.ErrForbidden
	}
	return "https://example.invalid/embed/jobs/" + job + "?ticket=demo", time.Now().Add(time.Minute), fake.err
}

func TestReportEmbedTicket(t *testing.T) {
	const task = "j_20261229_demo"
	for _, test := range []struct {
		name, id, external string
		err                error
		status, calls      int
	}{
		{"ok", "21", task, nil, 200, 1},
		{"anonymous", "21", task, nil, 401, 0},
		{"other task", "22", task, nil, 404, 0},
		{"archive", "21", "", nil, 404, 0},
		{"unavailable", "21", task, supply.ErrDependencyUnavailable, 503, 1},
		{"not owned", "21", task, supply.ErrNotFound, 404, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := &embedFake{external: test.external, err: test.err}
			router := gin.New()
			if test.name != "anonymous" {
				router.Use(func(ctx *gin.Context) { ctx.Set("auth.operator", supplyHTTPStaff()) })
			}
			RegisterSupplyRoutes(router.Group("/api/internal"), SupplyDeps{PerformanceReports: fake, ReportEmbedder: fake})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/internal/resources/11/test-jobs/"+test.id+"/embed-ticket", nil))
			if rec.Code != test.status || fake.calls != test.calls {
				t.Fatalf("status=%d calls=%d", rec.Code, fake.calls)
			}
			if strings.Contains(rec.Body.String(), "ticket=demo") != (rec.Code == 200) ||
				(rec.Code == 200 && rec.Header().Get("Cache-Control") != "no-store") {
				t.Fatal("unexpected ticket response or cache policy")
			}
		})
	}
}
