package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
)

// 「取消办理」的 HTTP 层测试。
//
// 只验 handler 自己的职责：路径参数解析、reason 必填、领域错误 → HTTP 状态、返回体是刷新后的流程。
// 「PENDING 才能取消 / OPENED 不能取消」这类要靠行锁才能证明的判定在
// internal/infra/supplypg/customer_onboarding_store_integration_test.go 里用真库验。

// cancelHandlerStore 只实现本用例会走到的方法，其余一律 panic：
// handler 要是悄悄多调了什么，测试会立刻炸掉，而不是被一个万能假实现掩盖。
type cancelHandlerStore struct {
	flow          *customer.OnboardingFlow
	cancelErr     error
	calls         int
	gotCustomerID int64
	gotFlowID     int64
	gotModel      int64
	gotReason     string
}

func (s *cancelHandlerStore) CustomerRegion(context.Context, int64) (string, error) {
	panic("unexpected CustomerRegion")
}

func (s *cancelHandlerStore) StartFlow(context.Context, customer.StartFlowRecord) (*customer.OnboardingFlow, error) {
	panic("unexpected StartFlow")
}

func (s *cancelHandlerStore) LoadNodeContext(context.Context, int64) (*customer.OnboardingNodeContext, error) {
	panic("unexpected LoadNodeContext")
}

func (s *cancelHandlerStore) CompleteConfig(context.Context, customer.CompleteConfigRecord) (*customer.OnboardingFlow, error) {
	panic("unexpected CompleteConfig")
}

func (s *cancelHandlerStore) CompleteContract(context.Context, customer.CompleteContractRecord) (*customer.OnboardingFlow, error) {
	panic("unexpected CompleteContract")
}

func (s *cancelHandlerStore) GetFlow(context.Context, int64, int64) (*customer.OnboardingFlow, error) {
	return s.flow, nil
}

func (s *cancelHandlerStore) AddFlowModels(context.Context, int64, []customer.OnboardingModelInput, *customer.OperationRecord, int64, string) error {
	panic("unexpected AddFlowModels")
}

func (s *cancelHandlerStore) CancelFlowModel(_ context.Context, customerProfileID, flowID, standardModelID int64, reason string, operatorID int64, requestID string) error {
	s.calls++
	s.gotCustomerID = customerProfileID
	s.gotFlowID = flowID
	s.gotModel = standardModelID
	s.gotReason = reason
	return s.cancelErr
}

func (s *cancelHandlerStore) AutoConfigReady(context.Context, int64, int64) (bool, error) {
	panic("unexpected AutoConfigReady")
}

func (s *cancelHandlerStore) OpenCustomerTaskAssignees(context.Context, int64) (int64, int64, error) {
	panic("unexpected OpenCustomerTaskAssignees")
}

func (s *cancelHandlerStore) QuoteAppliedModels(context.Context, int64, []int64) ([]customer.OnboardingModelInput, error) {
	panic("unexpected QuoteAppliedModels")
}

// 需求 08 新增的两个方法：本测试只覆盖旧取消接口，这里不需要它们，返回未实现即可。
func (s *cancelHandlerStore) ConfirmOnboardingModel(context.Context, customer.ConfirmModelRecord) (int64, error) {
	panic("unexpected ConfirmOnboardingModel")
}

func (s *cancelHandlerStore) CancelOnboardingModelDetail(context.Context, customer.CancelModelDetailRecord) error {
	panic("unexpected CancelOnboardingModelDetail")
}

func (s *cancelHandlerStore) CustomerBusinessDocsReady(context.Context, int64, int64) (bool, error) {
	panic("unexpected CustomerBusinessDocsReady")
}

// cancelHandlerLinks 是 ResourceLinkStore 的空实现：取消办理不碰绑定，任何调用都算越界。
type cancelHandlerLinks struct{}

// 需求 09 新增的两个方法：本测试不覆盖重新报价，返回未实现即可。
func (cancelHandlerLinks) LoadRepriceFacts(context.Context, int64, int64) (*customer.RepriceFacts, error) {
	panic("unexpected LoadRepriceFacts")
}

func (cancelHandlerLinks) PendingRepriceModelIDs(context.Context, int64) ([]int64, error) {
	panic("unexpected PendingRepriceModelIDs")
}

func (cancelHandlerLinks) CreateLink(context.Context, customer.CreateLinkRecord) (*customer.ResourceLink, error) {
	panic("unexpected CreateLink")
}

func (cancelHandlerLinks) GetLink(context.Context, int64) (*customer.ResourceLink, error) {
	panic("unexpected GetLink")
}

func (cancelHandlerLinks) ApplyTransition(context.Context, customer.TransitionRecord) (*customer.ResourceLink, error) {
	panic("unexpected ApplyTransition")
}

func (cancelHandlerLinks) RebindLink(context.Context, customer.RebindRecord) (*customer.ResourceLink, error) {
	panic("unexpected RebindLink")
}

func (cancelHandlerLinks) LoadResourceFacts(context.Context, int64) (*customer.ResourceFacts, error) {
	panic("unexpected LoadResourceFacts")
}

func (cancelHandlerLinks) ListCustomerModelServices(context.Context, int64) ([]customer.CustomerModelServiceRow, error) {
	panic("unexpected ListCustomerModelServices")
}

func (cancelHandlerLinks) ListCustomerLinkDetails(context.Context, int64) ([]customer.CustomerLinkDetail, error) {
	panic("unexpected ListCustomerLinkDetails")
}

func (cancelHandlerLinks) ListLinksByResource(context.Context, int64) ([]customer.ResourceLink, error) {
	panic("unexpected ListLinksByResource")
}

// postCancel 走一次真实路由（含路径参数解析）。
func postCancel(t *testing.T, store *cancelHandlerStore, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 7, OperatorID: 7})
		c.Next()
	})
	svc := customer.NewOnboardingService(store, cancelHandlerLinks{})
	router.POST("/customers/:id/onboarding/models/:modelId/cancel", NewCustomerOnboardingHandler(svc).CancelOnboardingModel)
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestCancelOnboardingModelHandlerRequiresReason(t *testing.T) {
	for _, body := range []string{`{}`, `{"reason":""}`, `{"reason":"   "}`} {
		store := &cancelHandlerStore{flow: &customer.OnboardingFlow{ID: 7, Status: customer.OnboardingFlowProcessing}}
		rec := postCancel(t, store, "/customers/5/onboarding/models/11/cancel", body)
		require.Equalf(t, 400, rec.Code, "reason 必填，body=%s → %s", body, rec.Body.String())
		require.Contains(t, rec.Body.String(), "请填写取消原因")
		require.Zero(t, store.calls, "校验失败不得触达仓储")
	}
}

func TestCancelOnboardingModelHandlerRejectsBadPathParams(t *testing.T) {
	store := &cancelHandlerStore{}
	for _, path := range []string{"/customers/abc/onboarding/models/11/cancel", "/customers/5/onboarding/models/0/cancel"} {
		rec := postCancel(t, store, path, `{"reason":"客户改主意"}`)
		require.Equalf(t, 400, rec.Code, "%s 应判参数非法，got %s", path, rec.Body.String())
	}
}

func TestCancelOnboardingModelHandlerMapsOpenedConflict(t *testing.T) {
	store := &cancelHandlerStore{
		flow:      &customer.OnboardingFlow{ID: 7, Status: customer.OnboardingFlowProcessing},
		cancelErr: customer.ErrOnboardingModelNotCancelable,
	}
	rec := postCancel(t, store, "/customers/5/onboarding/models/11/cancel", `{"reason":"想撤已开通的"}`)
	require.Equal(t, 409, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "不能再取消办理")
}

func TestCancelOnboardingModelHandlerReturnsRefreshedFlow(t *testing.T) {
	store := &cancelHandlerStore{flow: &customer.OnboardingFlow{ID: 7, Status: customer.OnboardingFlowProcessing}}
	rec := postCancel(t, store, "/customers/5/onboarding/models/11/cancel", `{"reason":"  客户改主意  "}`)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"code":0`)
	// 路径上的两个 id 要分别落到 customer_profile 与 standard_model；原因去空格后再下发。
	require.Equal(t, 1, store.calls)
	require.Equal(t, int64(5), store.gotCustomerID)
	require.Equal(t, int64(11), store.gotModel)
	require.Equal(t, int64(7), store.gotFlowID, "取消要落在当前流程上")
	require.Equal(t, "客户改主意", store.gotReason)
}
