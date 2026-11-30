package supply

import (
	"context"
	"errors"
	"testing"
)

type supplierAliasCapabilityBase struct{}

func (supplierAliasCapabilityBase) Get(context.Context, string) (*Supplier, error) {
	return nil, ErrNotFound
}
func (supplierAliasCapabilityBase) List(context.Context, SupplierListQuery) (*SupplierPage, error) {
	return &SupplierPage{}, nil
}

// BuyerNames 是 v2 任务 06 给读接口加的能力：这个桩只测曾用名能力，
// 归属采购人姓名给空表即可。
func (supplierAliasCapabilityBase) BuyerNames(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

type supplierAliasCapabilityStore struct {
	supplierAliasCapabilityBase
	supported bool
	err       error
}

func (s supplierAliasCapabilityStore) SupplierAliasesSupported(context.Context) (bool, error) {
	return s.supported, s.err
}

func TestSupplierAliasCapabilityFailsClosedForLegacyReadStore(t *testing.T) {
	reader := NewSupplierReader(supplierAliasCapabilityBase{})
	supported, err := reader.AliasesSupported(context.Background())
	if err != nil || supported {
		t.Fatalf("legacy store must report optional aliases unsupported, got %t, %v", supported, err)
	}
}

func TestSupplierAliasCapabilityUsesProviderAndPropagatesErrors(t *testing.T) {
	reader := NewSupplierReader(supplierAliasCapabilityStore{supported: true})
	supported, err := reader.AliasesSupported(context.Background())
	if err != nil || !supported {
		t.Fatalf("provided alias capability was lost, got %t, %v", supported, err)
	}

	want := errors.New("schema probe failed")
	reader = NewSupplierReader(supplierAliasCapabilityStore{err: want})
	if _, err := reader.AliasesSupported(context.Background()); !errors.Is(err, want) {
		t.Fatalf("schema probe error must not be presented as unsupported, got %v", err)
	}
}
