package repo

import (
	"strings"
	"testing"

	"model_bss/internal/domain/workbench"
)

func TestWorkbenchInboxSourceUsesNativePlanID(t *testing.T) {
	source := strings.ToLower(strings.Join(strings.Fields(workbenchInboxSource), " "))
	for _, fragment := range []string{
		"from v_work_item where biz_type <> 'plan'",
		"from plan p",
		"p.resource_id as biz_id",
		"p.id as plan_id",
	} {
		if !strings.Contains(source, fragment) {
			t.Fatalf("workbench inbox source is missing %q", fragment)
		}
	}
	if strings.Contains(source, "p.created_at = v_work_item.occurred_at") || strings.Contains(source, "p.created_at=v_work_item.occurred_at") {
		t.Fatal("plan IDs must not be inferred from a timestamp match")
	}
}

func TestWorkbenchInboxSourceProjectsPendingQuoteApprovalToEligibleStaff(t *testing.T) {
	source := strings.ToLower(strings.Join(strings.Fields(workbenchInboxSource), " "))
	for _, fragment := range []string{
		"union all",
		"from quote_sheet qs",
		"join internal_staff st",
		"st.can_approve_supplier = true",
		"qs.status = 'approving'",
		"'quote_approval'::varchar(32)",
		"not exists (",
		"from todo_task t",
	} {
		if !strings.Contains(source, fragment) {
			t.Fatalf("workbench inbox source is missing approval projection rule %q", fragment)
		}
	}
}

// TestDedupeInboxCollapsesCrossSourceDuplicates 固定「去重口径」——ListInbox 现在
// 先按这份规则去重、再用去重后的条数当 total（v2 任务 05 §3.3）。
// 规则：同一件事（归一标题 + 状态相同、业务对象互为前缀）只留业务对象更具体的一行。
func TestDedupeInboxCollapsesCrossSourceDuplicates(t *testing.T) {
	list := []workbench.InboxItem{
		{BizType: "ONBOARDING_NODE", Title: "CONFIG", State: "TODO", BizObject: "企业10", BizID: 1},
		{BizType: "SUBMISSION_HANDLING", Title: "供应资源接入", State: "TODO", BizObject: "企业10 · S00000056", BizID: 2},
		{BizType: "ONBOARDING_NODE", Title: "CONFIG", State: "DONE", BizObject: "企业11", BizID: 3},
		{BizType: "PLAN", Title: "PRICE_CHANGE", State: "TODO", BizObject: "模型A · 供应商B", BizID: 4},
	}
	got := dedupeInbox(list)
	if len(got) != 3 {
		t.Fatalf("dedupe 后应剩 3 条（两行合并成 1 + 两条不相干），got %d: %+v", len(got), got)
	}
	if got[0].BizID != 2 || got[0].BizObject != "企业10 · S00000056" {
		t.Fatalf("应保留业务对象更具体的那行，got %+v", got[0])
	}
	if got[1].BizID != 3 || got[2].BizID != 4 {
		t.Fatalf("不相干的行不能被吞掉，got %+v", got)
	}
}
