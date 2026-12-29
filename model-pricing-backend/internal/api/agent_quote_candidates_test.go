package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/perm"
	"net/http/httptest"
	"strconv"
	"testing"
)

type candidateCustomer struct {
	customer.Store
	allowed bool
	region  string
}

func (s *candidateCustomer) CheckCustomerScope(_ context.Context, id int64, scope customer.OwnerScope) (bool, bool, error) {
	return id == 9, s.allowed && scope.StaffID > 0, nil
}
func (s *candidateCustomer) LoadCustomerRegion(context.Context, int64) (string, error) {
	return s.region, nil
}

type candidateResources struct {
	supply.ResourceReadStore
	calls int
	query supply.ResourceListQuery
	err   error
}

func (s *candidateResources) AgentQuoteResources(ctx context.Context, q supply.ResourceListQuery) ([]*supply.ResourceSnapshot, error) {
	s.calls++
	s.query = q
	var rows []*supply.ResourceSnapshot
	for i := 1; i <= 130; i++ {
		rows = append(rows, &supply.ResourceSnapshot{ID: strconv.Itoa(i), Region: "CN", SupplierID: "4", SupplierName: "supplier", Coefficient: "0.5", OfficialPriceItems: []supply.PriceItem{{ItemKey: "input", Amount: "10", Currency: "CNY"}}, QuoteReadiness: supply.ResourceQuoteReadiness{Eligible: i > 100 && i <= 112}})
	}
	return rows, s.err
}

func TestAgentCandidateCoverage(t *testing.T) {
	cs := &candidateCustomer{allowed: true, region: "CN"}
	rs := &candidateResources{}
	op := &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 7, AccountID: 8, Perms: []string{perm.M9View, perm.M3View, perm.M1View, perm.M5View}}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("auth.operator", op); c.Set("auth.perms", op.Perms) })
	router.GET("/customers/:id", middleware.RequirePerm(perm.M9View), newAgentCandidates(customer.NewService(cs, nil), &SupplyDeps{Resources: supply.NewResourceReader(rs)}))
	request := func(path string, status int) map[string]any {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/customers/"+path, nil))
		require.Equal(t, status, w.Code, w.Body.String())
		if status != 200 {
			return nil
		}
		var body struct{ Data map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body.Data
	}
	request("9?size=201", 400)
	request("99", 404)
	cs.allowed = false
	request("9", 403)
	cs.allowed = true
	require.Zero(t, rs.calls)
	d := request("9?size=10&keyword=model&region=OVERSEAS", 200)
	require.Equal(t, "CN", rs.query.Region)
	require.Equal(t, "model", rs.query.Keyword)
	require.Equal(t, true, d["complete"])
	require.Equal(t, float64(12), d["total"])
	rows := d["list"].([]any)
	require.Len(t, rows, 10)
	row := rows[0].(map[string]any)
	require.Equal(t, float64(101), row["resource_id"])
	require.Equal(t, "5.00000000", row["price_items"].([]any)[0].(map[string]any)["unit_cost"])
	token := d["snapshot"].(string)
	path := "9?size=10&keyword=model&page=2&snapshot=" + token
	op.Perms = []string{perm.M9View}
	d = request(path, 200)
	rows = d["list"].([]any)
	require.Len(t, rows, 2)
	row = rows[0].(map[string]any)
	require.Equal(t, float64(111), row["resource_id"])
	require.NotContains(t, row, "coefficient")
	require.NotContains(t, row, "supplier_name")
	require.NotContains(t, row["price_items"].([]any)[0].(map[string]any), "unit_cost")
	op.StaffID = 17
	require.Equal(t, false, request(path, 200)["complete"])
	op.StaffID = 7
	cs.allowed = false
	request(path, 403)
	cs.allowed = true
	require.Equal(t, 1, rs.calls)
	rs.err = supply.ErrAgentQuoteRange
	require.Equal(t, false, request("9", 200)["complete"])
	rs.err = supply.ErrDependencyUnavailable
	request("9", 503)
	op.Perms = nil
	request("9", 403)
}

func TestResourceQuoteCandidateKeepsOnlyPlatformCurrency(t *testing.T) {
	resource := &supply.ResourceSnapshot{
		ID: "1", SupplierID: "2", Coefficient: "0.5",
		OfficialPriceItems: []supply.PriceItem{
			{ItemKey: "cn_input", Currency: "CNY", Amount: "14.00"},
			{ItemKey: "overseas_input", Currency: "USD", Amount: "2.00"},
		},
	}
	for _, platform := range []struct{ region, currency, amount string }{
		{"CN", "CNY", "14.00"}, {"OVERSEAS", "USD", "2.00"},
	} {
		resource.Region = platform.region
		got, err := resourceQuoteCandidate(resource)
		if err != nil || len(got.PriceItems) != 1 || got.PriceItems[0].Currency != platform.currency ||
			got.PriceItems[0].Amount != platform.amount {
			t.Fatalf("platform %s quote items = %+v, err=%v", platform.region, got.PriceItems, err)
		}
	}
	resource.OfficialPriceItems = resource.OfficialPriceItems[:1]
	if _, err := resourceQuoteCandidate(resource); !errors.Is(err, customer.ErrResourceNotQuotable) {
		t.Fatalf("overseas quote accepted domestic price evidence: %v", err)
	}
}
