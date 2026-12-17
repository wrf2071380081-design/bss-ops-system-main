package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supplier"
	"model_bss/pkg/perm"
)

// 未覆盖的写方法保持 nil，预检误调用时测试立即失败。
type agentAssignmentStore struct {
	supplier.ApproveStore
	qualified, found, inScope bool
	version                   int
	kind                      string
	loadErr                   error
	steps                     []string
}

func (s *agentAssignmentStore) CanReadAgentAssignment(_ context.Context, staffID int64) (bool, error) {
	s.steps = append(s.steps, "staff")
	return s.qualified && staffID == 7, nil
}

func (s *agentAssignmentStore) CheckQuoteScope(_ context.Context, quoteID int64, scope supplier.OwnerScope) (bool, bool, error) {
	s.steps = append(s.steps, "scope")
	return s.found && quoteID == 123, s.inScope && scope.StaffID == 7, nil
}

func (s *agentAssignmentStore) LoadAgentAssignment(_ context.Context, quoteID int64) (int, string, error) {
	s.steps = append(s.steps, "read")
	if quoteID != 123 {
		return 0, "", supplier.ErrQuoteNotFound
	}
	return s.version, s.kind, s.loadErr
}

func agentAssignmentRequest(s *agentAssignmentStore, id string, op *middleware.Operator) *httptest.ResponseRecorder {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		if op != nil {
			c.Set("auth.operator", op)
			c.Set("auth.perms", op.Perms)
		}
	})
	h := NewQuoteHandler(supplier.NewApproveService(s))
	router.GET("/agent/quotes/:id/assignment-requirements",
		middleware.RequirePerm(perm.M4View), middleware.RequirePerm(perm.M4Approve), h.AgentAssignmentRequirements)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/quotes/"+id+"/assignment-requirements", nil))
	return rec
}

func TestAgentAssignmentRequirementsCoverage(t *testing.T) {
	op := &middleware.Operator{
		PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 7, Perms: []string{perm.M4View, perm.M4Approve},
	}
	s := &agentAssignmentStore{qualified: true, found: true, inScope: true}
	for i, tc := range []struct {
		raw, want string
		required  bool
	}{
		{"", "NONE", true},
		{"DOCUMENT", "DOCUMENT", false},
		{"CREDIT", "CREDIT", false},
		{"FLOW", "FLOW", false},
	} {
		s.version, s.kind, s.steps = i+1, tc.raw, nil
		rec := agentAssignmentRequest(s, "123", op)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.Equal(t, []string{"staff", "scope", "read"}, s.steps)
		var body struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, map[string]any{
			"quote_id": float64(123), "version_no": float64(i + 1), "tech_required": true,
			"business_required": tc.required, "coverage_kind": tc.want,
		}, body.Data)
	}
}

func TestAgentAssignmentRequirementsRejectsUnsafeReads(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		calls  int
	}{
		{"unauthenticated", 401, 0},
		{"missing view", 403, 0},
		{"missing approve", 403, 0},
		{"supplier portal", 403, 0},
		{"invalid id", 400, 0},
		{"inactive or unqualified", 403, 1},
		{"not found", 404, 2},
		{"outside scope", 403, 2},
		{"not approving", 409, 3},
		{"invalid version", 500, 3},
		{"unexpected coverage", 500, 3},
		{"read failed", 500, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &agentAssignmentStore{qualified: true, found: true, inScope: true, version: 1, kind: "DOCUMENT"}
			op := &middleware.Operator{
				PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 7, Perms: []string{perm.M4View, perm.M4Approve},
			}
			id := "123"
			switch tc.name {
			case "unauthenticated":
				op = nil
			case "missing view":
				op.Perms = []string{perm.M4Approve}
			case "missing approve":
				op.Perms = []string{perm.M4View}
			case "supplier portal":
				op.PortalType = "SUPPLIER"
			case "invalid id":
				id = "0"
			case "inactive or unqualified":
				s.qualified = false
			case "not found":
				s.found = false
			case "outside scope":
				s.inScope = false
			case "not approving":
				s.loadErr = supplier.ErrQuoteNotApprovable
			case "invalid version":
				s.version = 0
			case "unexpected coverage":
				s.kind = "UNVERIFIED"
			case "read failed":
				s.loadErr = errors.New("sensitive database detail")
			}
			rec := agentAssignmentRequest(s, id, op)
			require.Equal(t, tc.status, rec.Code)
			require.Len(t, s.steps, tc.calls)
			require.NotContains(t, rec.Body.String(), "sensitive database detail")
			require.NotContains(t, rec.Body.String(), "coverage_kind")
		})
	}
}
