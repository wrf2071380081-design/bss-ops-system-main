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

// 授信口径钉子：credit_line 没有 supplier_id / status 两列，写错会静默失效。
func TestValidCreditCountSQLUsesRealColumns(t *testing.T) {
	sql := validCreditCountSQL("credit_line")
	for _, forbidden := range []string{"c.supplier_id", "status='ACTIVE'", "c.status"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("授信 SQL 不能引用不存在的列/条件 %q：%s", forbidden, sql)
		}
	}
	// 必须按主体 + 方向 + 平台分链取 max(version)，否则历史版本会被当成有效授信。
	for _, required := range []string{"c.subject_type='SUPPLIER'", "c.subject_id=$1", "SUPPLIER_TO_US", "max(c2.version)", "c2.platform IS NOT DISTINCT FROM c.platform"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("授信 SQL 缺少口径要素 %q：%s", required, sql)
		}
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
