package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

func employeeSessionSnapshot(c *gin.Context) {
	snapshot := middleware.SnapshotFrom(c)
	if snapshot == nil || snapshot.PortalType != "INTERNAL" || snapshot.OperatorType != "STAFF" {
		response.Error(c, apperr.ErrForbidden)
		return
	}
	c.Header("Cache-Control", "no-store")
	view := *snapshot
	if view.Perms == nil {
		view.Perms = []string{}
	}
	response.Success(c, gin.H{"snapshot": view})
}

var agentEmployeeToken = regexp.MustCompile("^[a-f0-9]{64}$")

// Forward only the catalog routes, using the authenticated employee's own token.
func registerAgentCatalog(internal *gin.RouterGroup, origin string) {
	upstream, err := url.Parse(origin)
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") ||
		upstream.Host == "" || upstream.User != nil || (upstream.Path != "" && upstream.Path != "/") ||
		upstream.RawQuery != "" || upstream.Fragment != "" {
		return
	}
	client := &http.Client{
		Timeout:       55 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	group := internal.Group("/agent-catalog")
	// Shared decisions only record review outcomes. Do not grant employees access
	// to the legacy review endpoint, which accepts full model overrides.
	forwardTo := func(name, path string, shared bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			if c.Request.Method == http.MethodPost && captureFlag("MODEL_BSS_MODEL_CAPTURE_ENABLED") {
				captureError(c, errCaptureUnavailable, false)
				return
			}
			token := bearerFromHeader(c)
			op := middleware.OperatorFrom(c)
			if op == nil || op.PortalType != "INTERNAL" || op.OperatorType != "STAFF" || !agentEmployeeToken.MatchString(token) {
				response.Error(c, apperr.ErrForbidden)
				return
			}
			target := *upstream
			target.Path = path
			target.RawQuery = c.Request.URL.RawQuery
			if name == "/schedules" {
				target.RawQuery = "view=catalog"
			}
			var body io.Reader
			if shared {
				var valid bool
				body, valid = catalogQueueRequest(c, name)
				if !valid {
					response.Error(c, apperr.ErrInvalidParams)
					return
				}
			} else if c.Request.Method == http.MethodPost {
				input, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
				if err != nil {
					response.Error(c, apperr.ErrInvalidParams)
					return
				}
				body = strings.NewReader(string(input))
			}
			ctx := c.Request.Context()
			if shared {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
			}
			request, err := http.NewRequestWithContext(ctx, c.Request.Method, target.String(), body)
			if err != nil {
				c.Status(http.StatusBadGateway)
				return
			}
			request.AddCookie(&http.Cookie{Name: "bss_employee_session", Value: token})
			request.Header.Set("Origin", upstream.Scheme+"://"+upstream.Host)
			request.Header.Set("Content-Type", c.GetHeader("Content-Type"))
			result, err := client.Do(request)
			if err != nil {
				c.Status(http.StatusBadGateway)
				return
			}
			defer result.Body.Close()
			c.Header("Cache-Control", "no-store")
			// BSS has already authenticated the employee. A rejected upstream
			// session must not sign the employee out of unrelated BSS screens.
			if shared && (result.StatusCode == http.StatusUnauthorized || result.StatusCode == http.StatusNoContent) {
				c.Status(http.StatusBadGateway)
				return
			}
			if result.StatusCode == http.StatusNoContent {
				response.Success(c, gin.H{})
				return
			}
			if result.StatusCode >= 300 {
				status := result.StatusCode
				if status < 400 {
					status = http.StatusBadGateway
				}
				c.Status(status)
				return
			}
			const limit = 4 << 20
			payload, err := io.ReadAll(io.LimitReader(result.Body, limit+1))
			if err != nil || len(payload) > limit || !json.Valid(payload) {
				c.Status(http.StatusBadGateway)
				return
			}
			response.Success(c, json.RawMessage(payload))
		}
	}
	group.GET("/queue", requireSupplyInternalStaff, forwardTo("/queue", "/employee/api/catalog-queue", true))
	group.POST("/decisions", requireSupplyInternalStaff, forwardTo("/decisions", "/employee/api/catalog-decisions", true))
	group.POST("/sync", requireSupplyInternalStaff, middleware.RequirePerm(perm.M1Edit), forwardTo("/sync", "/employee/api/catalog-sync", true))
	for name, path := range map[string]string{
		"/tasks": "/employee/api/workbench", "/review": "/employee/api/catalog-review", "/schedules": "/employee/schedules",
	} {
		forward := forwardTo(name, path, false)
		group.GET(name, middleware.RequirePerm(perm.M1View), forward)
		if name == "/schedules" {
			// The authenticated DSH gateway checks AGENT_SCHEDULE_ADMIN; editing a plan is separate from editing a model.
			group.POST(name, forward)
		} else {
			group.POST(name, middleware.RequirePerm(perm.M1Edit), forward)
		}
	}
}
