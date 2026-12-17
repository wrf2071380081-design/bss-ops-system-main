package supplypg

import (
	"strings"
	"testing"

	"model_bss/internal/domain/supply"
)

// 任务 14 §2.2：商务前置判定的单测（规则 14）。
// 上一版的坑是「SQL 列名写错 + 错误被吞成按无授信处理」，所以这里同时钉两件事：
//  1. 判定逻辑本身（四种组合）
//  2. 授信 SQL 的口径（不能出现 credit_line 里不存在的 supplier_id / status 列）
func TestRequireBusinessBasis(t *testing.T) {
	cases := []struct {
		name     string
		contract int
		credit   int
		wantErr  bool
	}{
		{"无合同无授信 → 拒绝", 0, 0, true},
		{"仅有效授信 → 放行", 0, 1, false},
		{"仅 ACTIVE 合同 → 放行", 1, 0, false},
		{"合同与授信都有 → 放行", 2, 3, false},
	}
	for _, c := range cases {
		err := requireBusinessBasis(c.contract, c.credit)
		if c.wantErr {
			if err != supply.ErrBusinessPreconditionRequired {
				t.Fatalf("%s：期望 ErrBusinessPreconditionRequired，实际 %v", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s：期望放行，实际 %v", c.name, err)
		}
	}
}

// 授信口径钉子：credit_line 没有 supplier_id 列；status 列是 000113 才加的（需求 10）。
func TestValidCreditCountSQLUsesRealColumns(t *testing.T) {
	sql := validCreditCountSQL("credit_line")
	for _, forbidden := range []string{"c.supplier_id"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("授信 SQL 不能引用不存在的列 %q：%s", forbidden, sql)
		}
	}
	// 必须按主体 + 方向 + 平台分链取 max(version)，否则历史版本会被当成有效授信。
	for _, required := range []string{"c.subject_type='SUPPLIER'", "c.subject_id=$1", "SUPPLIER_TO_US", "max(c2.version)", "c2.platform IS NOT DISTINCT FROM c.platform"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("授信 SQL 缺少口径要素 %q：%s", required, sql)
		}
	}
	// 需求 10：加 status 之后必须判「最新版是 ACTIVE」，否则已作废的授信仍被当有授信。
	// 而且 status 只能出现在外层（先取 max(version) 再判状态），不能在子查询里筛。
	if !strings.Contains(sql, "c.status='ACTIVE'") {
		t.Fatalf("授信 SQL 必须判当前版本状态：%s", sql)
	}
	inner := sql[strings.Index(sql, "SELECT max(c2.version)"):]
	if strings.Contains(inner, "status") {
		t.Fatalf("status 不能进 max(version) 子查询（先筛状态会让已作废链的旧版本复活）：%s", inner)
	}
}

func TestActiveContractCountSQL(t *testing.T) {
	sql := activeContractCountSQL("contract")
	for _, required := range []string{"subject_type='SUPPLIER'", "subject_id=$1", "status='ACTIVE'"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("合同 SQL 缺少 %q：%s", required, sql)
		}
	}
}
