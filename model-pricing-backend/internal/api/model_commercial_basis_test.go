package api

import "testing"

// 商业基准的三处纯逻辑：官方变动摘要、基准差异、分类默认值。
// 这三处决定「官方变了没」「这版改了什么」，算错会让人误判要不要换版。
func TestDiffOfficial(t *testing.T) {
	pinned := []officialPriceRow{
		{ItemKey: "in", Amount: "2.00000000"},
		{ItemKey: "out", Amount: "8.00000000"},
		{ItemKey: "gone", Amount: "1.00000000"},
	}
	current := []officialPriceRow{
		{ItemKey: "in", Amount: "2.00000000"},
		{ItemKey: "out", Amount: "9.00000000"},
		{ItemKey: "new", Amount: "0.5"},
	}
	changed, summary := diffOfficial(pinned, current)
	if !changed || len(summary) != 3 {
		t.Fatalf("应报三类变化，got changed=%v summary=%v", changed, summary)
	}
	if changed, summary := diffOfficial(pinned, pinned); changed || len(summary) != 0 {
		t.Fatalf("完全一致不该报变动，got %v %v", changed, summary)
	}
}

func TestBasisDiff(t *testing.T) {
	before := []CommercialBasisItem{
		{UsageKey: "in", UnitPrice: "2.0"},
		{UsageKey: "out", UnitPrice: "8.0"},
		{UsageKey: "old", UnitPrice: "1.0"},
	}
	after := []CommercialBasisItem{
		{UsageKey: "in", UnitPrice: "2.0"},
		{UsageKey: "out", UnitPrice: "7.0", Reason: "合同议价"},
		{UsageKey: "new", UnitPrice: "0.3"},
	}
	change := basisDiff(before, after)
	if len(change.Added) != 1 || change.Added[0] != "new" {
		t.Fatalf("新增应只有 new：%v", change.Added)
	}
	if len(change.Removed) != 1 || change.Removed[0] != "old" {
		t.Fatalf("删除应只有 old：%v", change.Removed)
	}
	if len(change.Repriced) != 1 || change.Repriced[0].From != "8.0" || change.Repriced[0].To != "7.0" || change.Repriced[0].Reason != "合同议价" {
		t.Fatalf("改价行不符：%+v", change.Repriced)
	}
}

func TestCategoryFromTaskType(t *testing.T) {
	cases := map[string]string{
		"TEXT_INPUT": "INPUT", "TEXT_OUTPUT": "OUTPUT", "CACHE_INPUT": "CACHE", "": "OTHER", "EMBEDDING": "EMBEDDING",
	}
	for input, want := range cases {
		if got := categoryFromTaskType(input); got != want {
			t.Fatalf("%q → %q，期望 %q", input, got, want)
		}
	}
}
