package api

import "testing"

// 销售计费明细里两处纯格式化：计量基数的拼装与「取第一个非空」。
// 这两条决定了价格表里「计量/计价基数」与「计费项目名」的显示，出错会让整列变成空白。
func TestSaleBasisFormatting(t *testing.T) {
	if got := measureText("1000000", "TOKEN"); got != "1000000 TOKEN" {
		t.Fatalf("quantity+unit：got %q", got)
	}
	if got := measureText("", "TOKEN"); got != "TOKEN" {
		t.Fatalf("只有单位：got %q", got)
	}
	if got := measureText("1000", ""); got != "1000" {
		t.Fatalf("只有数量：got %q", got)
	}
	if got := measureText(" ", " "); got != "" {
		t.Fatalf("都为空：got %q", got)
	}
	if got := firstNonEmpty("", "  ", "官方计费"); got != "官方计费" {
		t.Fatalf("firstNonEmpty 取第一个非空：got %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("全空应返回空串：got %q", got)
	}
}
