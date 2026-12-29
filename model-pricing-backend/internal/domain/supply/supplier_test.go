package supply

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

func supplierProfileData() SupplierData {
	return SupplierData{Name: "示例供应商", Region: "CN", SubjectAttribute: SubjectAttributeDomestic, TaxRate: supplierTaxRate("0.06"), SettlementCurrency: "CNY"}
}

func supplierTaxRate(value string) *string { return &value }

func TestSupplierTaxRateUsesExactRatioAndExplicitCurrency(t *testing.T) {
	// 迁移 000086 起税率统一 4 位小数（库 numeric(6,4)）；8 位的 0.00000001 已不再接受。
	for _, tc := range []struct{ input, want string }{{"0", "0.0000"}, {"0.06", "0.0600"}, {"1", "1.0000"}, {"0.0625", "0.0625"}, {"1.0000", "1.0000"}} {
		t.Run(tc.input, func(t *testing.T) {
			data := supplierProfileData()
			data.TaxRate = supplierTaxRate(tc.input)
			profile, err := NewSupplier("11", "7", data, modelNow)
			if err != nil || profile.Data.TaxRate == nil || *profile.Data.TaxRate != tc.want || profile.Data.SettlementCurrency != "CNY" || profile.Established || profile.Revision != 1 || profile.BuyerID != "7" {
				t.Fatalf("lost explicit profile facts: %+v %v", profile, err)
			}
		})
	}
}

func TestSupplierTaxRateMayBeMissingWithoutBecomingZero(t *testing.T) {
	data := supplierProfileData()
	data.TaxRate = nil
	profile, err := NewSupplier("11", "7", data, modelNow)
	if err != nil || profile.Data.TaxRate != nil {
		t.Fatalf("missing tax rate must remain missing: %+v %v", profile, err)
	}
}

func TestSupplierCreateBindsAuthenticatedCreatorAndAuditsAtomically(t *testing.T) {
	db := newSupplierMemory()
	created, err := supplierService(db).Create(context.Background(), writeMeta("7"), supplierProfileData())
	if err != nil {
		t.Fatalf("create supplier: %v", err)
	}
	if created.ID != "101" || created.BuyerID != "7" || created.Established || created.Status != "ACTIVE" || created.Revision != 1 || created.Data.TaxRate == nil || *created.Data.TaxRate != "0.0600" {
		t.Fatalf("unexpected initial supplier: %+v", created)
	}
	if len(db.assignments) != 1 || db.assignments[0] != "101:7:7" {
		t.Fatalf("creator was not recorded as initial buyer: %v", db.assignments)
	}
	if len(db.operations) != 1 || db.operations[0].Action != "CREATE" || db.operations[0].EntityID != "101" || db.operations[0].ActorID != "7" || db.operations[0].Before != nil || db.operations[0].After.BuyerID != "7" {
		t.Fatalf("creation audit missing or incorrect: %+v", db.operations)
	}
}

func TestSupplierCreateRollsBackIfInitialBuyerAssignmentFails(t *testing.T) {
	db := newSupplierMemory()
	db.failAssign = true
	created, err := supplierService(db).Create(context.Background(), writeMeta("7"), supplierProfileData())
	if created != nil || !errors.Is(err, ErrDependencyUnavailable) || len(db.profiles) != 0 || len(db.assignments) != 0 || len(db.operations) != 0 {
		t.Fatalf("failed initial assignment partially created supplier: %+v %v", created, err)
	}
}

func TestSupplierRejectsInvalidSuppliedDataWithoutRounding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*SupplierData)
	}{
		{"percent instead of ratio", func(d *SupplierData) { d.TaxRate = supplierTaxRate("6") }},
		{"negative", func(d *SupplierData) { d.TaxRate = supplierTaxRate("-0.06") }},
		{"exponent", func(d *SupplierData) { d.TaxRate = supplierTaxRate("6e-2") }},
		{"over precision", func(d *SupplierData) { d.TaxRate = supplierTaxRate("0.060000001") }},
		{"over one", func(d *SupplierData) { d.TaxRate = supplierTaxRate("1.00000001") }},
		{"empty name", func(d *SupplierData) { d.Name = " " }},
		{"invalid subject attribute", func(d *SupplierData) { d.SubjectAttribute = "MARS" }},
		{"missing currency", func(d *SupplierData) { d.SubjectAttribute = ""; d.SettlementCurrency = "" }},
		{"currency case", func(d *SupplierData) { d.SettlementCurrency = "cny" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := supplierProfileData()
			tc.change(&data)
			profile, err := NewSupplier("11", "7", data, modelNow)
			if err == nil || profile != nil {
				t.Fatalf("invalid data accepted: %+v %v", profile, err)
			}
		})
	}
	data := supplierProfileData()
	data.SubjectAttribute = "OVERSEAS"
	data.SettlementCurrency = "USD"
	data.Phone = "+44 20 1234 5678"
	if _, err := NewSupplier("11", "7", data, modelNow); err != nil {
		t.Fatalf("international profile incorrectly restricted: %v", err)
	}
}

type supplierMemory struct {
	profiles    map[string]*Supplier
	usage       SupplierUsage
	usageErr    error
	currencies  map[string]bool
	staff       map[string]bool
	operations  []SupplierOperation
	assignments []string
	failAssign  bool
	failLog     bool
	next        int
}

func newSupplierMemory() *supplierMemory {
	return &supplierMemory{profiles: map[string]*Supplier{}, currencies: map[string]bool{"CNY": true, "USD": true}, staff: map[string]bool{"7": true, "8": true}}
}
func (db *supplierMemory) Within(ctx context.Context, run func(SupplierTransaction) error) error {
	work := *db
	work.profiles = map[string]*Supplier{}
	for id, profile := range db.profiles {
		work.profiles[id] = profile.Clone()
	}
	work.operations = append([]SupplierOperation(nil), db.operations...)
	work.assignments = append([]string(nil), db.assignments...)
	if err := run(&work); err != nil {
		return err
	}
	*db = work
	return nil
}
func (db *supplierMemory) NextID(context.Context) (string, error) {
	db.next++
	return strconv.Itoa(100 + db.next), nil
}
func (db *supplierMemory) SupplierForUpdate(_ context.Context, id string) (*Supplier, error) {
	if db.profiles[id] == nil {
		return nil, ErrNotFound
	}
	return db.profiles[id].Clone(), nil
}
func (db *supplierMemory) CreateSupplier(_ context.Context, profile *Supplier) error {
	if db.profiles[profile.ID] != nil {
		return ErrIdentityConflict
	}
	db.profiles[profile.ID] = profile.Clone()
	return nil
}

// CurrentBuyer / AppendBuyerAssignment / AdvanceSupplierRevision 是 v2 任务 06 加的
// 归属变更通道，内存桩按最小行为实现，够 ChangeBuyer 的用例跑通。
func (db *supplierMemory) CurrentBuyer(_ context.Context, supplierID string) (string, error) {
	if profile, ok := db.profiles[supplierID]; ok {
		return profile.BuyerID, nil
	}
	return "", nil
}

func (db *supplierMemory) AppendBuyerAssignment(_ context.Context, supplierID, oldBuyer, newBuyer, changedBy string, _ time.Time) error {
	db.assignments = append(db.assignments, supplierID+":"+oldBuyer+"->"+newBuyer+":"+changedBy)
	return nil
}

func (db *supplierMemory) AdvanceSupplierRevision(_ context.Context, input *Supplier, _ uint64, _ string) error {
	if input == nil {
		return ErrRevisionConflict
	}
	db.profiles[input.ID] = input.Clone()
	return nil
}

func (db *supplierMemory) CreateSupplierAssignment(_ context.Context, supplierID, buyerID, changedBy string, _ time.Time) error {
	if db.failAssign {
		return ErrDependencyUnavailable
	}
	db.assignments = append(db.assignments, supplierID+":"+buyerID+":"+changedBy)
	return nil
}
func (db *supplierMemory) UpdateSupplier(_ context.Context, profile *Supplier, expected uint64) error {
	old := db.profiles[profile.ID]
	if old == nil {
		return ErrNotFound
	}
	if old.Revision != expected {
		return ErrRevisionConflict
	}
	db.profiles[profile.ID] = profile.Clone()
	return nil
}
func (db *supplierMemory) SupplierUsage(context.Context, string) (SupplierUsage, error) {
	return db.usage, db.usageErr
}
func (db *supplierMemory) CurrencyEnabled(_ context.Context, code string) (bool, error) {
	return db.currencies[code], nil
}
func (db *supplierMemory) StaffActive(_ context.Context, id string) (bool, error) {
	return db.staff[id], nil
}
func (db *supplierMemory) AppendSupplierOperation(_ context.Context, op SupplierOperation) error {
	if db.failLog {
		return errOperationLog
	}
	db.operations = append(db.operations, op)
	return nil
}

// LastOperationActor 与 store 同口径：读最近一条指定动作的留痕（内存桩里就是刚追加的那条）。
func (db *supplierMemory) LastOperationActor(_ context.Context, supplierID, action string) (string, time.Time, error) {
	for index := len(db.operations) - 1; index >= 0; index-- {
		op := db.operations[index]
		if op.EntityID == supplierID && op.Action == action {
			return "测试维护人", op.OccurredAt, nil
		}
	}
	return "", time.Time{}, nil
}
func supplierService(db *supplierMemory) *SupplierService {
	return NewSupplierService(db, func() time.Time { return modelNow.Add(time.Hour) })
}
func existingSupplier(t *testing.T, db *supplierMemory) *Supplier {
	t.Helper()
	profile, err := NewSupplier("11", "7", supplierProfileData(), modelNow)
	if err != nil {
		t.Fatal(err)
	}
	profile.Established = true
	db.profiles[profile.ID] = profile.Clone()
	return profile
}

func TestSupplierUpdatePreservesBindingAndDerivedFacts(t *testing.T) {
	db := newSupplierMemory()
	old := existingSupplier(t, db)
	svc := supplierService(db)
	data := old.Data
	data.Name = "新主体名称"
	data.Contact = "新联系人"
	data.SubjectAttribute = "OVERSEAS"
	data.SettlementCurrency = "USD"
	updated, err := svc.Update(context.Background(), writeMeta("7"), "11", 1, data)
	if err != nil || updated.Revision != 2 || updated.BuyerID != "7" || !updated.Established || updated.Data.TaxRate == nil || *updated.Data.TaxRate != "0.0600" || updated.Data.SettlementCurrency != "USD" || !updated.UpdatedAt.Equal(modelNow.Add(time.Hour)) {
		t.Fatalf("profile update changed binding or derived facts: %+v %v", updated, err)
	}
	if len(db.operations) != 1 || db.operations[0].Action != "UPDATE" || db.operations[0].Before.Data.Name != "示例供应商" || db.operations[0].After.Data.Name != "新主体名称" || db.operations[0].RequestID != "request-test" || db.operations[0].ActorID != "7" {
		t.Fatal("profile lost trace")
	}
	updated.Data.Name = "caller mutation"
	if db.profiles["11"].Data.Name != "新主体名称" || db.operations[0].After.Data.Name != "新主体名称" {
		t.Fatal("profile aliases returned result")
	}
}

func TestSupplierRenameDoesNotAccumulateFormerNamesAndKeepsAudit(t *testing.T) {
	db := newSupplierMemory()
	old := existingSupplier(t, db)
	data := old.Data
	data.Name = "供应商新名"
	first, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", old.Revision, data)
	if err != nil {
		t.Fatalf("rename supplier: %v", err)
	}
	if len(first.Aliases) != 0 {
		t.Fatalf("0.4.5 3.2: rename must not accumulate former names: %#v", first.Aliases)
	}
	if len(db.operations) != 1 || db.operations[0].Before.Data.Name != "示例供应商" || db.operations[0].After.Data.Name != "供应商新名" {
		t.Fatalf("rename must still be captured in audit before/after: %+v", db.operations)
	}

	data.Name = "供应商第三名"
	second, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", first.Revision, data)
	if err != nil {
		t.Fatalf("rename supplier a second time: %v", err)
	}
	if len(second.Aliases) != 0 {
		t.Fatalf("0.4.5 3.2: former names must remain empty after repeated renames: %#v", second.Aliases)
	}
}

func TestSupplierRegionLocksOnAnyHistoricalUse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage SupplierUsage
	}{{"submission", SupplierUsage{HasSubmissions: true}}, {"resource", SupplierUsage{HasResources: true}}, {"contract", SupplierUsage{HasContracts: true}}} {
		t.Run(tc.name, func(t *testing.T) {
			db := newSupplierMemory()
			old := existingSupplier(t, db)
			db.usage = tc.usage
			data := old.Data
			data.SubjectAttribute = "OVERSEAS"
			data.SettlementCurrency = "USD"
			result, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", 1, data)
			if result != nil || !errors.Is(err, ErrSupplierRegionLocked) || db.profiles["11"].Data.Region != "CN" || len(db.operations) != 0 {
				t.Fatalf("used supplier region changed: %+v %v", result, err)
			}
		})
	}
	db := newSupplierMemory()
	old := existingSupplier(t, db)
	data := old.Data
	data.SubjectAttribute = "OVERSEAS"
	data.SettlementCurrency = "USD"
	updated, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", 1, data)
	if err != nil || updated.Data.Region != "OVERSEAS" || updated.Revision != 2 {
		t.Fatalf("unused supplier region change rejected: %+v %v", updated, err)
	}
}

func TestSupplierRejectsUnboundStaleAndUnknownCurrency(t *testing.T) {
	for _, tc := range []struct {
		name, actor, currency string
		revision              uint64
		want                  error
	}{{"unbound", "8", "CNY", 1, ErrForbidden}, {"stale", "7", "CNY", 2, ErrRevisionConflict}, {"zero", "7", "CNY", 0, ErrRevisionConflict}, {"unknown currency", "7", "ZZZ", 1, nil}} {
		t.Run(tc.name, func(t *testing.T) {
			db := newSupplierMemory()
			old := existingSupplier(t, db)
			data := old.Data
			data.SettlementCurrency = tc.currency
			result, err := supplierService(db).Update(context.Background(), writeMeta(tc.actor), "11", tc.revision, data)
			if err == nil || result != nil || (tc.want != nil && !errors.Is(err, tc.want)) || len(db.operations) != 0 || db.profiles["11"].Revision != 1 {
				t.Fatalf("invalid write accepted: %+v %v", result, err)
			}
		})
	}
}

func TestSupplierNoOpPreservesRevisionAndWritesAudit(t *testing.T) {
	db := newSupplierMemory()
	old := existingSupplier(t, db)
	data := old.Data
	data.TaxRate = supplierTaxRate("0.06")
	same, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", 1, data)
	if err != nil || same.Revision != 1 || !same.UpdatedAt.Equal(old.UpdatedAt) || len(db.operations) != 1 || db.operations[0].Action != "UPDATE_NOOP" || !db.operations[0].OccurredAt.Equal(modelNow.Add(time.Hour)) {
		t.Fatalf("no-op changed version or lost intent: %+v %v", same, err)
	}
}

func TestSupplierWriteFailuresLeaveNoPartialState(t *testing.T) {
	for _, mode := range []string{"log", "noop log", "usage unavailable", "currency unavailable", "inactive staff"} {
		t.Run(mode, func(t *testing.T) {
			db := newSupplierMemory()
			old := existingSupplier(t, db)
			data := old.Data
			data.Name = "changed"
			want := errOperationLog
			switch mode {
			case "log":
				db.failLog = true
			case "noop log":
				db.failLog = true
				data = old.Data
			case "usage unavailable":
				db.usageErr = ErrDependencyUnavailable
				data.SubjectAttribute = "OVERSEAS"
				data.SettlementCurrency = "USD"
				want = ErrDependencyUnavailable
			case "currency unavailable":
				db.currencies = nil
				want = nil
			case "inactive staff":
				db.staff["7"] = false
				want = ErrForbidden
			}
			result, err := supplierService(db).Update(context.Background(), writeMeta("7"), "11", 1, data)
			if result != nil || err == nil || (want != nil && !errors.Is(err, want)) {
				t.Fatalf("failure returned success: %+v %v", result, err)
			}
			if db.profiles["11"].Data.Name != "示例供应商" || db.profiles["11"].Revision != 1 || len(db.operations) != 0 {
				t.Fatal("failed update partly committed")
			}
		})
	}
}

// TestSupplierUpdateTaxRateKeepsNullAndZeroApart 覆盖需求 10 供应商侧税率维护：
// 留空落 NULL（未登记）、明确 0 落 0.0000、说明/修订号/授权都要过闸。
func TestSupplierUpdateTaxRateKeepsNullAndZeroApart(t *testing.T) {
	db := newSupplierMemory()
	svc := supplierService(db)
	current := existingSupplier(t, db)
	meta := WriteMeta{ActorID: current.BuyerID, Reason: "确认零税率", RequestID: "tax-1"}

	zero := "0"
	result, err := svc.UpdateTaxRate(context.Background(), meta, current.ID, current.Revision, &zero)
	if err != nil {
		t.Fatalf("UpdateTaxRate() error = %v", err)
	}
	if result.TaxRate == nil || *result.TaxRate != "0.0000" {
		t.Fatalf("明确 0 应存 0.0000，got %v", result.TaxRate)
	}
	if result.Meta.By == "" || result.Meta.At.IsZero() {
		t.Fatalf("必须带维护留痕，got %+v", result.Meta)
	}

	// 留空（nil）= 清空为未登记，与 0 严格区分。
	cleared, err := svc.UpdateTaxRate(context.Background(), WriteMeta{ActorID: current.BuyerID, Reason: "未确认", RequestID: "tax-2"}, current.ID, current.Revision+1, nil)
	if err != nil {
		t.Fatalf("清空税率应允许：%v", err)
	}
	if cleared.TaxRate != nil {
		t.Fatalf("nil 入参必须落 NULL，got %v", *cleared.TaxRate)
	}

	// 乐观锁过期 → 409 语义（ErrRevisionConflict）。
	one := "0.0600"
	if _, err := svc.UpdateTaxRate(context.Background(), WriteMeta{ActorID: current.BuyerID, Reason: "过期", RequestID: "tax-3"}, current.ID, current.Revision, &one); err != ErrRevisionConflict {
		t.Fatalf("修订号过期应被拒，got %v", err)
	}
	// 越界税率 → 字段错误，不进库。
	over := "1.5"
	if _, err := svc.UpdateTaxRate(context.Background(), WriteMeta{ActorID: current.BuyerID, Reason: "越界", RequestID: "tax-4"}, current.ID, current.Revision+2, &over); err == nil {
		t.Fatal("税率越界应被拒")
	}
}

// TestSupplierCreateDoesNotInventTaxRate 覆盖 2026-12-17 的口径：
// 建档不再由后端补默认税率（6%/0%），不传就落 NULL（未登记）——
// 否则库里会出现「没人确认过、系统自己写的 6%」，运营分不清"确认过"和"猜的"。
// 「按地区预填 6%」是前端建档表单的职责。
func TestSupplierCreateDoesNotInventTaxRate(t *testing.T) {
	db := newSupplierMemory()
	svc := supplierService(db)
	data := supplierProfileData()
	data.TaxRate = nil
	created, err := svc.Create(context.Background(), writeMeta("7"), data)
	if err != nil {
		t.Fatalf("create supplier: %v", err)
	}
	if created.Data.TaxRate != nil {
		t.Fatalf("未传税率必须落 NULL，got %v", *created.Data.TaxRate)
	}

	// 明确传 0 仍然是「确认零税率」，与未传严格区分。
	zero := supplierProfileData()
	zero.Name = "零税率供应商"
	zero.TaxRate = supplierTaxRate("0")
	confirmed, err := svc.Create(context.Background(), writeMeta("7"), zero)
	if err != nil {
		t.Fatalf("create zero-tax supplier: %v", err)
	}
	if confirmed.Data.TaxRate == nil || *confirmed.Data.TaxRate != "0.0000" {
		t.Fatalf("明确 0 必须保留 0.0000，got %v", confirmed.Data.TaxRate)
	}
}

func TestSupplierProfileRegistrationDoesNotChangeBusinessRegion(t *testing.T) {
	db := newSupplierMemory()
	old := existingSupplier(t, db)
	old.DeploymentNode = "OVERSEAS"
	db.profiles[old.ID] = old
	data := old.Data
	data.Phone = "should not overwrite supplier contact"
	service := supplierService(db)

	foreign := " us "
	updated, err := service.UpdateProfile(context.Background(), writeMeta("7"), old.ID, old.Revision, data, &foreign)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Data.RegistrationCountry != "US" || updated.Data.Region != old.Data.Region ||
		updated.DeploymentNode != old.DeploymentNode || updated.Data.Phone != old.Data.Phone {
		t.Fatalf("country update changed unrelated fields: %+v", updated)
	}
	if db.operations[0].After.Data.RegistrationCountry != "US" {
		t.Fatal("country update was not audited")
	}
	invalid := "ZZ"
	if _, err := service.UpdateProfile(context.Background(), writeMeta("7"), old.ID, updated.Revision, updated.Data, &invalid); err == nil {
		t.Fatal("invalid registration country accepted")
	}
}
