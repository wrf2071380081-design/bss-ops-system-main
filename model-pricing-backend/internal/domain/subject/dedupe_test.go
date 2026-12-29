package subject

import "testing"

// TestNormalizeFoldsWidthAndCase 是全半角/大小写归一化的护栏。
//
// 产品口径：名称「去除首尾空格、忽略全半角差异」后比较；编号同理并统一大写。
// 这条规则只在这里实现一次，SQL 侧通过 translate() 用同一份映射串粗筛。
func TestNormalizeFoldsWidthAndCase(t *testing.T) {
	cases := []struct{ raw, wantName, wantReg string }{
		{"  云桥算力  ", "云桥算力", "云桥算力"},
		{"ＡＢＣ 科技", "abc 科技", "ABC 科技"},
		{"\u3000ACME\u3000", "acme", "ACME"},
		{"Acme-01", "acme-01", "ACME-01"},
	}
	for _, c := range cases {
		if got := NormalizeName(c.raw); got != c.wantName {
			t.Fatalf("NormalizeName(%q) = %q, want %q", c.raw, got, c.wantName)
		}
		if got := NormalizeRegistrationNo(c.raw); got != c.wantReg {
			t.Fatalf("NormalizeRegistrationNo(%q) = %q, want %q", c.raw, got, c.wantReg)
		}
	}
}

// TestClassifySeparatesNameAndRegistration 客户池沿用「名称 + 编号」查重，冲突类型必须能区分名称/编号/两者。
func TestClassifySeparatesNameAndRegistration(t *testing.T) {
	existing := []Conflict{{ID: "1", Name: "云桥算力", RegistrationNo: "91310000MA1K000001"}}
	cases := []struct {
		name, reg, wantBy string
		wantHits          int
	}{
		{"云桥算力", "999999999999999999", ByName, 1},
		{"另一家", "91310000MA1K000001", ByRegistrationNo, 1},
		{"云桥算力", "91310000MA1K000001", ByBoth, 1},
		{"另一家", "999999999999999999", ByNone, 0},
		{"  云桥算力 ", "", ByName, 1}, // 首尾空格不影响
		{"", "", ByNone, 0},        // 空值不参与
	}
	for _, c := range cases {
		by, hits := Classify(PoolCustomer, c.name, c.reg, existing)
		if by != c.wantBy || len(hits) != c.wantHits {
			t.Fatalf("Classify(customer,%q,%q) = %q/%d, want %q/%d", c.name, c.reg, by, len(hits), c.wantBy, c.wantHits)
		}
	}
}

// TestClassifySupplierDeduplicatesByRegistrationNoOnly 0.4.5 需求 2.1：
// 供应商池全域仅按企业注册编号查重：同码异名拒绝、同名不同码放行。
func TestClassifySupplierDeduplicatesByRegistrationNoOnly(t *testing.T) {
	existing := []Conflict{{ID: "1", Name: "云桥算力", RegistrationNo: "91310000MA1K000001"}}
	cases := []struct {
		name, reg, wantBy string
		wantHits          int
	}{
		{"云桥算力", "999999999999999999", ByNone, 0},             // 同名不同码放行
		{"另一家", "91310000MA1K000001", ByRegistrationNo, 1},    // 同码异名拒绝
		{"云桥算力", "91310000MA1K000001", ByRegistrationNo, 1},   // 同码同名拒绝
		{"另一家", "  91310000ma1k000001 ", ByRegistrationNo, 1}, // 大小写/首尾空格归一后同码拒绝
		{"另一家", "９１３１００００ＭＡ１Ｋ０００００１", ByRegistrationNo, 1},    // 全角同码拒绝
		{"云桥算力", "", ByNone, 0},                               // 不因同名拒绝
		{"另一家", "999999999999999999", ByNone, 0},
	}
	for _, c := range cases {
		by, hits := Classify(PoolSupplier, c.name, c.reg, existing)
		if by != c.wantBy || len(hits) != c.wantHits {
			t.Fatalf("Classify(supplier,%q,%q) = %q/%d, want %q/%d", c.name, c.reg, by, len(hits), c.wantBy, c.wantHits)
		}
	}
}

// TestDedupErrorMessagesAreUserFacing 错误文案要能直接给用户看，且区分冲突原因。
func TestDedupErrorMessagesAreUserFacing(t *testing.T) {
	for _, c := range []struct{ by, want string }{
		{ByName, "该客户名称已存在，请选择已有档案或改名后重试"},
		{ByRegistrationNo, "该企业注册编号已被其他客户占用，请核对后重试"},
		{ByBoth, "该客户的名称与企业注册编号都已存在，请选择已有档案或核对后重试"},
	} {
		err := &DedupError{Pool: PoolCustomer, By: c.by}
		if err.Error() != c.want {
			t.Fatalf("by=%s message=%q, want %q", c.by, err.Error(), c.want)
		}
	}
}
