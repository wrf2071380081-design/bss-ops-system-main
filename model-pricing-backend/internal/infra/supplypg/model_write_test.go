package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"model_bss/internal/domain/supply"
	"testing"
)

func TestModelUnitOfWorkRequiresSafeSchemaAndCallerTransaction(t *testing.T) {
	for _, schema := range []string{"", "public; drop table x", "public.standard_model", `public"`, "UPPER"} {
		if w, err := NewModelUnitOfWork(schema, nil, nil); err == nil || w != nil {
			t.Fatalf("unsafe schema accepted %q", schema)
		}
	}
	w, err := NewModelUnitOfWork("public", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Within(context.Background(), func(supply.ModelTransaction) error { return nil }); !errors.Is(err, supply.ErrDependencyUnavailable) {
		t.Fatal(err)
	}
	calls := 0
	w, err = NewModelUnitOfWork("public", func(context.Context) (*sql.Tx, error) { calls++; return nil, nil }, func(context.Context, *sql.Tx, supply.ModelOperation) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Within(ctx, func(supply.ModelTransaction) error { return nil }); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("canceled request reached resolver")
	}
	if err := w.Within(context.Background(), func(supply.ModelTransaction) error { return nil }); !errors.Is(err, supply.ErrDependencyUnavailable) || calls != 1 {
		t.Fatal("nil transaction accepted")
	}
}

// diffModelDataKeys 只报字段名（不报元素级差异）：漂移日志要让人一眼看出
// 「是上下文变了还是来源变了」，而不是刷一屏 JSON 路径。
func TestDiffModelDataKeys(t *testing.T) {
	base := supply.ModelData{
		Company: "QA", Name: "模型甲", OfficialID: "qa-1", ModelType: "TEXT",
		Capacity: []supply.OfficialFact{{Key: "context_window", Value: "128000"}},
		Sources:  []supply.Source{{Label: "官方", URL: "https://vendor.example/pricing", Kind: "OFFICIAL_PRICING"}},
	}

	if keys := diffModelDataKeys(base, base); len(keys) != 0 {
		t.Fatalf("完全相同不该报差异，got %v", keys)
	}

	changed := base
	changed.Name = "模型乙"
	keys := diffModelDataKeys(base, changed)
	if len(keys) != 1 || keys[0] != "Name" {
		t.Fatalf("应只报 Name，got %v", keys)
	}

	multi := base
	multi.Capacity = []supply.OfficialFact{{Key: "context_window", Value: "200000"}}
	multi.Sources = nil
	keys = diffModelDataKeys(base, multi)
	if len(keys) != 2 {
		t.Fatalf("应报两个字段，got %v", keys)
	}
	seen := map[string]bool{keys[0]: true, keys[1]: true}
	if !seen["Capacity"] || !seen["Sources"] {
		t.Fatalf("应包含 Capacity 与 Sources，got %v", keys)
	}
}
