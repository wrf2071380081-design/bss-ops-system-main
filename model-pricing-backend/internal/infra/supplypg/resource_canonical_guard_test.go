package supplypg

import (
	"errors"
	"testing"
	"time"

	"model_bss/internal/domain/supply"
)

// canonicalStoredResource 是资源写路径上唯一的关卡（ResourceStateStore.Insert/Update 都走它）。
// 2026-12-07 复核：上一轮把「Insert 一律 ErrReadContract」归因到标准模型快照不一致，是错的——
// 这个函数只校验 Resource 自身字段，**完全不读 standard_model / 快照**；
// 真正的原因是调用方的夹具没给 OriginRowID（模型新增的资源必须能溯源到申报行）。
func TestCanonicalStoredResourceRequiresOriginRow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	base := func() *supply.Resource {
		return &supply.Resource{
			ID: "174", SupplierID: "4", StandardModelID: "1", BuyerID: "1", OriginRowID: "6",
			Region: "CN", SupplierModelID: "qa-e2e-model", Coefficient: "0.6000",
			State: "ADMITTED", EverAdmitted: true,
			Revision: 1, OriginRowVersion: 1, TargetVersion: 1,
			CreatedAt: now, UpdatedAt: now,
		}
	}

	t.Run("完整字段通过（不读标准模型快照）", func(t *testing.T) {
		if _, err := canonicalStoredResource(base()); err != nil {
			t.Fatalf("完整资源应通过，got %v", err)
		}
	})

	cases := []struct {
		name   string
		mutate func(r *supply.Resource)
	}{
		{"缺 OriginRowID", func(r *supply.Resource) { r.OriginRowID = "" }},
		{"缺 BuyerID", func(r *supply.Resource) { r.BuyerID = "" }},
		{"缺 SupplierID", func(r *supply.Resource) { r.SupplierID = "" }},
		{"系数超过 1", func(r *supply.Resource) { r.Coefficient = "1.2" }},
		{"系数非数字", func(r *supply.Resource) { r.Coefficient = "abc" }},
		{"系数为 0", func(r *supply.Resource) { r.Coefficient = "0.0000" }},
		{"ever_admitted 与状态不一致", func(r *supply.Resource) { r.State = "PENDING_TEST" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := base()
			c.mutate(r)
			if _, err := canonicalStoredResource(r); !errors.Is(err, supply.ErrReadContract) {
				t.Fatalf("应 ErrReadContract，got %v", err)
			}
		})
	}
}
