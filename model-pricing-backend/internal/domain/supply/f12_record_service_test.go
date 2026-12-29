package supply

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type f12RecordServiceFixture struct {
	subject                *F12RecordSubject
	authorized             bool
	fileOwned              bool
	nextID                 string
	contracts              []*F12ContractVersion
	credits                []*F12CreditVersion
	operations             []F12RecordOperation
	logErr                 error
	events                 []string
	verifiedUploaders      []string
	verifiedChains         []F12AttachmentChain
	authorizedFlowRevision uint64
	flowExpectedRevision   uint64
	flowID                 string
	flowModule             string
}

type f12RecordServiceUOW struct{ fixture *f12RecordServiceFixture }

func (u f12RecordServiceUOW) Within(ctx context.Context, fn func(F12RecordTransaction) error) error {
	tx := &f12RecordServiceTx{fixture: u.fixture}
	if err := fn(tx); err != nil {
		return err
	}
	u.fixture.contracts = append(u.fixture.contracts, tx.pendingContracts...)
	u.fixture.credits = append(u.fixture.credits, tx.pendingCredits...)
	u.fixture.operations = append(u.fixture.operations, tx.pendingOps...)
	return nil
}

type f12RecordServiceTx struct {
	fixture          *f12RecordServiceFixture
	pendingContracts []*F12ContractVersion
	pendingCredits   []*F12CreditVersion
	pendingOps       []F12RecordOperation
}

// ActiveContractExists 与 store 同口径：只看「每个 contract_key 的最新版本」是否未归档。
// 归档是插新行（version+1、ARCHIVED），旧行仍是 PROCESSING，扫全表会把已归档当成有效。
func (tx *f12RecordServiceTx) ActiveContractExists(_ context.Context, subjectType, subjectID string, platforms []string, exceptKey string) (bool, error) {
	latest := map[string]*F12ContractVersion{}
	for _, row := range append(append([]*F12ContractVersion{}, tx.fixture.contracts...), tx.pendingContracts...) {
		if row == nil || row.SubjectType != subjectType || row.SubjectID != subjectID {
			continue
		}
		current := latest[row.ContractKey]
		if current == nil || row.Version >= current.Version {
			latest[row.ContractKey] = row
		}
	}
	for _, row := range latest {
		if row.Status != "ARCHIVED" && (exceptKey == "" || row.ContractKey != exceptKey) {
			if subjectType == "CUSTOMER" && len(platforms) > 0 {
				for _, platform := range platforms {
					for _, old := range row.AppliesToPlatforms {
						if old == platform {
							return true, nil
						}
					}
				}
				continue
			}
			return true, nil
		}
	}
	return false, nil
}

// CreditPlatformTaken 用 fixture 里的授信快照模拟「同主体同平台是否已有 version=1」。
func (tx *f12RecordServiceTx) CreditPlatformTaken(_ context.Context, subjectType, subjectID, platform string) (bool, error) {
	for _, row := range append(append([]*F12CreditVersion{}, tx.fixture.credits...), tx.pendingCredits...) {
		if row != nil && row.SubjectType == subjectType && row.SubjectID == subjectID && row.Platform == platform && row.Version == 1 {
			return true, nil
		}
	}
	return false, nil
}

func (tx *f12RecordServiceTx) ContractSubject(_ context.Context, contractKey string) (*F12RecordSubject, error) {
	tx.fixture.events = append(tx.fixture.events, "contract-subject")
	for _, row := range tx.fixture.contracts {
		if row.ContractKey == contractKey {
			return &F12RecordSubject{Type: row.SubjectType, ID: row.SubjectID}, nil
		}
	}
	return nil, ErrNotFound
}

func (tx *f12RecordServiceTx) SubjectForUpdate(_ context.Context, subjectType, subjectID string) (*F12RecordSubject, error) {
	tx.fixture.events = append(tx.fixture.events, "subject")
	if tx.fixture.subject == nil || tx.fixture.subject.Type != subjectType || tx.fixture.subject.ID != subjectID {
		return nil, ErrNotFound
	}
	copy := *tx.fixture.subject
	return &copy, nil
}

func (tx *f12RecordServiceTx) AuthorizeF12Write(_ context.Context, _, _, _, flowID, moduleKey string, expected uint64) (uint64, error) {
	tx.fixture.events = append(tx.fixture.events, "authorize")
	tx.fixture.flowID, tx.fixture.flowModule, tx.fixture.flowExpectedRevision = flowID, moduleKey, expected
	if !tx.fixture.authorized {
		return 0, ErrForbidden
	}
	if flowID != "" && expected != tx.fixture.authorizedFlowRevision {
		return 0, ErrRevisionConflict
	}
	return tx.fixture.authorizedFlowRevision, nil
}

func (tx *f12RecordServiceTx) AuthorizeF12Read(_ context.Context, _, _, _, _, _ string) error {
	tx.fixture.events = append(tx.fixture.events, "authorize-read")
	if !tx.fixture.authorized {
		return ErrForbidden
	}
	return nil
}

func (tx *f12RecordServiceTx) VerifyF12Attachment(_ context.Context, uploadedBy, _, _, _, _ string, chain F12AttachmentChain) error {
	tx.fixture.events = append(tx.fixture.events, "file")
	tx.fixture.verifiedUploaders = append(tx.fixture.verifiedUploaders, uploadedBy)
	tx.fixture.verifiedChains = append(tx.fixture.verifiedChains, chain)
	if !tx.fixture.fileOwned {
		return ErrForbidden
	}
	return nil
}

func (tx *f12RecordServiceTx) NextID(context.Context, F12RecordIDKind) (string, error) {
	tx.fixture.events = append(tx.fixture.events, "id")
	return tx.fixture.nextID, nil
}

func (tx *f12RecordServiceTx) ContractVersionsForUpdate(_ context.Context, contractKey string) ([]*F12ContractVersion, error) {
	tx.fixture.events = append(tx.fixture.events, "contract-history")
	rows := make([]*F12ContractVersion, 0, len(tx.fixture.contracts))
	for _, row := range tx.fixture.contracts {
		if row.ContractKey == contractKey {
			copy := *row
			rows = append(rows, &copy)
		}
	}
	return rows, nil
}

func (tx *f12RecordServiceTx) CreditVersionsForUpdate(_ context.Context, subjectType, subjectID, direction, currency, platform string) ([]*F12CreditVersion, error) {
	tx.fixture.events = append(tx.fixture.events, "credit-history")
	rows := make([]*F12CreditVersion, 0, len(tx.fixture.credits))
	for _, row := range tx.fixture.credits {
		// 与 store 同口径：platform 也参与分组（v2 任务 02），否则不同平台会被当成同一份授信的续版。
		if row.SubjectType == subjectType && row.SubjectID == subjectID && row.Direction == direction && row.Currency == currency && row.Platform == platform {
			copy := *row
			rows = append(rows, &copy)
		}
	}
	return rows, nil
}

func (tx *f12RecordServiceTx) AppendF12ContractVersion(_ context.Context, record *F12ContractVersion) error {
	tx.fixture.events = append(tx.fixture.events, "append")
	copy := *record
	tx.pendingContracts = append(tx.pendingContracts, &copy)
	return nil
}

func (tx *f12RecordServiceTx) AppendF12CreditVersion(_ context.Context, record *F12CreditVersion) error {
	tx.fixture.events = append(tx.fixture.events, "append-credit")
	copy := *record
	tx.pendingCredits = append(tx.pendingCredits, &copy)
	return nil
}

// CreditVersionByID 与 store 同口径：按主键读一行（不锁）。
func (tx *f12RecordServiceTx) CreditVersionByID(_ context.Context, id string) (*F12CreditVersion, error) {
	tx.fixture.events = append(tx.fixture.events, "credit-by-id")
	for _, row := range append(append([]*F12CreditVersion{}, tx.fixture.credits...), tx.pendingCredits...) {
		if row != nil && row.ID == id {
			copy := *row
			return &copy, nil
		}
	}
	return nil, ErrNotFound
}

// ArchiveF12CreditVersion 与 store 同口径：就地改 status，不新增行（需求 10）。
func (tx *f12RecordServiceTx) ArchiveF12CreditVersion(_ context.Context, record *F12CreditVersion) error {
	tx.fixture.events = append(tx.fixture.events, "archive-credit")
	for index, row := range tx.fixture.credits {
		if row != nil && row.ID == record.ID {
			archived := *row
			archived.Status = record.Status
			tx.fixture.credits[index] = &archived
			return nil
		}
	}
	return ErrRevisionConflict
}

func (tx *f12RecordServiceTx) AppendF12Operation(_ context.Context, operation F12RecordOperation) error {
	tx.fixture.events = append(tx.fixture.events, "operation")
	if tx.fixture.logErr != nil {
		return tx.fixture.logErr
	}
	tx.pendingOps = append(tx.pendingOps, operation)
	return nil
}

// TestF12ContractAllowsRenewAfterArchive 是 2026-11-30 验收 P0 的回归测试。
//
// 归档语义是「插新行」：同一 contract_key 下 v1=PROCESSING、v2=ARCHIVED。
// 若按「存在任意 status<>'ARCHIVED' 的行」判断，这个主体永远被当成有有效合同，
// 归档后重新签约会被 400 永久挡住。正确口径是只看每个 contract_key 的最新版本。
func TestF12ContractAllowsRenewAfterArchive(t *testing.T) {
	archivedV1 := &F12ContractVersion{
		ID: "801", ContractKey: "800", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "旧合同", DocumentNo: "S-10", FileID: "file-801", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	archivedV2 := &F12ContractVersion{
		ID: "802", ContractKey: "800", SubjectType: "SUPPLIER", SubjectID: "10", Status: "ARCHIVED",
		DocumentName: "旧合同", DocumentNo: "S-10", FileID: "file-801", CreatedBy: "7", Version: 2,
		CreatedAt: time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC),
	}
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "新合同", DocumentNo: "S-10-NEW",
		FileID: "file-900", Reason: "归档后重签",
	}
	meta := WriteMeta{ActorID: "7", Reason: "合同登记", RequestID: "f12-contract-renew"}

	// 最新版本已归档 → 允许新签。
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "900",
		contracts: []*F12ContractVersion{archivedV1, archivedV2},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	if _, err := service.CreateContract(context.Background(), meta, command); err != nil {
		t.Fatalf("归档后重新签约应允许，got %v", err)
	}

	// 最新版本仍在办理中 → 拒绝。
	activeFixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "900",
		contracts: []*F12ContractVersion{archivedV1},
	}
	activeService := NewF12RecordService(f12RecordServiceUOW{fixture: activeFixture}, nil)
	if _, err := activeService.CreateContract(context.Background(), meta, command); err != ErrContractActiveExists {
		t.Fatalf("已有未归档合同应拒绝，got %v", err)
	}
}

func TestF12RecordServiceCreatesContractWithAuthorizedSubjectAndFile(t *testing.T) {
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "700",
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, func() time.Time {
		return time.Date(2026, 10, 24, 8, 30, 0, 123456789, time.FixedZone("UTC+8", 8*60*60))
	})
	meta := WriteMeta{ActorID: "7", Reason: "供应商合同登记", RequestID: "f12-contract-create"}
	amount := "39600"
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "采购合同", DocumentNo: "S-10",
		FileID: "file-700", Reason: "首次登记", Amount: &amount,
	}

	got, err := service.CreateContract(context.Background(), meta, command)
	if err != nil {
		t.Fatalf("CreateContract() error = %v", err)
	}
	if got.ContractKey != "700" || got.ID != "700" || got.Version != 1 || got.Status != "PROCESSING" || got.CreatedBy != "7" || got.SettlementCurrency != "USD" || got.Amount != "39600.00" {
		t.Fatalf("created contract = %#v", got)
	}
	if len(fixture.contracts) != 1 || len(fixture.operations) != 1 {
		t.Fatalf("persisted contract/log counts = %d/%d, want 1/1", len(fixture.contracts), len(fixture.operations))
	}
	if !reflect.DeepEqual(fixture.verifiedUploaders, []string{"7"}) {
		t.Fatalf("new contract attachment uploader checks = %v, want current actor", fixture.verifiedUploaders)
	}
	if !reflect.DeepEqual(fixture.verifiedChains, []F12AttachmentChain{{Kind: "CONTRACT"}}) {
		t.Fatalf("new contract attachment chain = %+v, want a new contract chain", fixture.verifiedChains)
	}
	// The first subject read takes the lock before authorization and creation.
	if want := []string{"subject", "authorize", "file", "id", "append", "operation"}; !reflect.DeepEqual(fixture.events, want) {
		t.Fatalf("transaction call order = %v, want %v", fixture.events, want)
	}
}

func TestF12RecordServiceRejectsUnauthorizedAndRollsBackWhenAuditFails(t *testing.T) {
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "采购合同", DocumentNo: "S-10",
		FileID: "file-700", Reason: "首次登记",
	}
	meta := WriteMeta{ActorID: "7", Reason: "供应商合同登记", RequestID: "f12-contract-create"}
	newFixture := func() *f12RecordServiceFixture {
		return &f12RecordServiceFixture{subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "700"}
	}

	unauthorized := newFixture()
	unauthorized.authorized = false
	service := NewF12RecordService(f12RecordServiceUOW{fixture: unauthorized}, nil)
	if _, err := service.CreateContract(context.Background(), meta, command); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unauthorized CreateContract() error = %v, want ErrForbidden", err)
	}
	if len(unauthorized.contracts) != 0 || !reflect.DeepEqual(unauthorized.events, []string{"subject", "authorize"}) {
		t.Fatalf("unauthorized request reached writes: contracts=%d events=%v", len(unauthorized.contracts), unauthorized.events)
	}

	auditFailure := newFixture()
	auditFailure.logErr = errors.New("audit unavailable")
	service = NewF12RecordService(f12RecordServiceUOW{fixture: auditFailure}, nil)
	if _, err := service.CreateContract(context.Background(), meta, command); err == nil {
		t.Fatal("CreateContract() error = nil, want audit failure")
	}
	if len(auditFailure.contracts) != 0 || len(auditFailure.operations) != 0 {
		t.Fatalf("audit failure left partial writes: contracts=%d operations=%d", len(auditFailure.contracts), len(auditFailure.operations))
	}
}

func TestF12RecordServiceRevisesContractWithoutChangingPriorVersion(t *testing.T) {
	first := &F12ContractVersion{
		ID: "701", ContractKey: "700", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "采购合同", DocumentNo: "S-10", FileID: "file-701", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "702",
		contracts: []*F12ContractVersion{first},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "7", Reason: "合同换版", RequestID: "f12-contract-v2"}
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "采购合同", DocumentNo: "S-10-v2",
		FileID: "file-702", Reason: "更新签署版",
	}

	got, err := service.ReviseContract(context.Background(), meta, "700", 1, command)
	if err != nil {
		t.Fatalf("ReviseContract() error = %v", err)
	}
	if got.Version != 2 || got.DocumentNo != "S-10-v2" || got.FileID != "file-702" || first.Version != 1 || first.DocumentNo != "S-10" {
		t.Fatalf("revised/prior versions = %#v / %#v", got, first)
	}
	if len(fixture.contracts) != 2 || len(fixture.operations) != 1 {
		t.Fatalf("persisted contract/log counts = %d/%d, want 2/1", len(fixture.contracts), len(fixture.operations))
	}
	if !reflect.DeepEqual(fixture.verifiedUploaders, []string{"7"}) {
		t.Fatalf("new revision attachment uploader checks = %v, want current actor", fixture.verifiedUploaders)
	}
	if !reflect.DeepEqual(fixture.verifiedChains, []F12AttachmentChain{{Kind: "CONTRACT", ContractKey: "700"}}) {
		t.Fatalf("new revision attachment chain = %+v, want contract 700", fixture.verifiedChains)
	}
}

func TestF12RecordServiceAllowsReusingAttachmentFromSameContractChain(t *testing.T) {
	first := &F12ContractVersion{
		ID: "701", ContractKey: "700", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "采购合同", DocumentNo: "S-10", FileID: "file-701", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "702",
		contracts: []*F12ContractVersion{first},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "8", Reason: "合同换版", RequestID: "f12-contract-reuse"}
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "采购合同", DocumentNo: "S-10-v2",
		FileID: "file-701", Reason: "沿用同一合同附件",
	}
	if _, err := service.ReviseContract(context.Background(), meta, "700", 1, command); err != nil {
		t.Fatalf("ReviseContract() with same-chain attachment error = %v", err)
	}
	if !reflect.DeepEqual(fixture.verifiedUploaders, []string{""}) {
		t.Fatalf("same-chain attachment uploader checks = %v, want no uploader restriction", fixture.verifiedUploaders)
	}
	if !reflect.DeepEqual(fixture.verifiedChains, []F12AttachmentChain{{Kind: "CONTRACT", ContractKey: "700"}}) {
		t.Fatalf("same-chain attachment scope = %+v, want contract 700", fixture.verifiedChains)
	}
}

// TestF12CreditAllowsForeignCurrencyButOneFirstRegistrationPerPlatform 覆盖需求 10 之后的授信硬约束：
//  1. **授信币种不再受主体结算币种约束**（需求 10 删掉了 ErrCreditCurrencyMismatch）：
//     同一主体登记 USD 授信必须成功，否则「多币种授信」无从谈起；
//  2. 同主体同平台只允许一条首次登记（version=1），换平台允许（v2 任务 02 保留）。
func TestF12CreditAllowsForeignCurrencyButOneFirstRegistrationPerPlatform(t *testing.T) {
	base := F12CreditVersion{
		ID: "901", SubjectType: "SUPPLIER", SubjectID: "10", Direction: "SUPPLIER_TO_US", Amount: "100.00", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "S-10-L1", FileID: "file-901", CreatedBy: "7", Version: 1, Platform: "CN",
		Status: "ACTIVE", CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		// 主体历史结算币种是 CNY：USD 授信**不再**因此被拒（需求 10）。
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "902",
		credits: []*F12CreditVersion{&base},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "7", Reason: "授信登记", RequestID: "f12-credit-guard"}

	foreign := F12CreditWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", Direction: "SUPPLIER_TO_US", Amount: "80", Currency: "USD",
		DocumentName: "授信协议", DocumentNo: "S-10-L2", FileID: "file-902", Reason: "海外授信",
	}
	if _, err := service.AddCreditVersion(context.Background(), meta, 0, foreign); err != nil {
		t.Fatalf("不同币种授信应允许，got %v", err)
	}

	// 同平台（CN）第二条首次登记：已有同平台授信，拒绝。
	samePlatform := foreign
	samePlatform.Currency = "CNY"
	samePlatform.Platform = "CN"
	samePlatform.DocumentNo = "S-10-L3"
	if _, err := service.AddCreditVersion(context.Background(), meta, 0, samePlatform); err != ErrCreditPlatformExists {
		t.Fatalf("同平台第二条应被拒，got %v", err)
	}

	// 换平台（OVERSEAS）：允许新建。
	otherPlatform := samePlatform
	otherPlatform.Platform = "OVERSEAS"
	otherPlatform.DocumentNo = "S-10-L4"
	if _, err := service.AddCreditVersion(context.Background(), meta, 0, otherPlatform); err != nil {
		t.Fatalf("不同平台应允许，got %v", err)
	}
}

// TestF12CreditArchiveOnlyUpdatesCurrentVersion 覆盖需求 10 的作废口径：
//   - 只允许作废「链上当前最新版」，且必须是 ACTIVE；
//   - 落地是 UPDATE（不新增版本），版本号保持不变；
//   - 归档后沿原链续版仍然允许（验收 008b）。
func TestF12CreditArchiveOnlyUpdatesCurrentVersion(t *testing.T) {
	v1 := &F12CreditVersion{
		ID: "911", SubjectType: "SUPPLIER", SubjectID: "10", Direction: "SUPPLIER_TO_US", Amount: "100.00", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "S-10-L1", FileID: "file-911", CreatedBy: "7", Version: 1, Platform: "CN",
		Status: "ACTIVE", CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	v2 := &F12CreditVersion{
		ID: "912", SubjectType: "SUPPLIER", SubjectID: "10", Direction: "SUPPLIER_TO_US", Amount: "120.00", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "S-10-L2", FileID: "file-912", CreatedBy: "7", Version: 2, Platform: "CN",
		Status: "ACTIVE", CreatedAt: time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC),
	}
	newFixture := func() *f12RecordServiceFixture {
		return &f12RecordServiceFixture{
			subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, fileOwned: true, nextID: "913",
			credits: []*F12CreditVersion{v1, v2},
		}
	}
	meta := WriteMeta{ActorID: "7", Reason: "换新凭证", RequestID: "f12-credit-archive"}

	// ① 目标不是当前最新版（想作废 v1，但链上已是 v2）→ 409。
	stale := newFixture()
	if _, err := NewF12RecordService(f12RecordServiceUOW{fixture: stale}, nil).ArchiveCreditVersion(context.Background(), meta, "911", 2, F12CreditArchiveCommand{}); err != ErrRevisionConflict {
		t.Fatalf("作废非当前版本应被拒，got %v", err)
	}

	// ② 乐观锁过期（前端以为最新是 v1）→ 409，且什么都没改。
	conflict := newFixture()
	if _, err := NewF12RecordService(f12RecordServiceUOW{fixture: conflict}, nil).ArchiveCreditVersion(context.Background(), meta, "912", 1, F12CreditArchiveCommand{}); err != ErrRevisionConflict {
		t.Fatalf("乐观锁过期应被拒，got %v", err)
	}

	// ③ 正常作废：只改 status，不新增行、版本号不变。
	ok := newFixture()
	got, err := NewF12RecordService(f12RecordServiceUOW{fixture: ok}, nil).ArchiveCreditVersion(context.Background(), meta, "912", 2, F12CreditArchiveCommand{})
	if err != nil {
		t.Fatalf("ArchiveCreditVersion() error = %v", err)
	}
	if got.Status != "ARCHIVED" || got.Version != 2 || got.ID != "912" {
		t.Fatalf("归档结果 = %#v，want id=912 version=2 ARCHIVED", got)
	}
	if len(ok.credits) != 2 {
		t.Fatalf("授信归档不得新增行，got %d 行", len(ok.credits))
	}
	if _, err := NewF12RecordService(f12RecordServiceUOW{fixture: ok}, nil).ArchiveCreditVersion(context.Background(), meta, "912", 2, F12CreditArchiveCommand{}); err != ErrCreditArchived {
		t.Fatalf("重复作废应回「已作废」，got %v", err)
	}

	// ④ 归档后沿原链续版（验收 008b）：version=max+1，链重新有当前授信。
	renew := newFixture()
	renewService := NewF12RecordService(f12RecordServiceUOW{fixture: renew}, nil)
	if _, err := renewService.ArchiveCreditVersion(context.Background(), meta, "912", 2, F12CreditArchiveCommand{}); err != nil {
		t.Fatalf("ArchiveCreditVersion() error = %v", err)
	}
	renewed, err := renewService.AddCreditVersion(context.Background(), WriteMeta{ActorID: "7", Reason: "重新登记", RequestID: "f12-credit-renew"}, 2, F12CreditWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", Direction: "SUPPLIER_TO_US", Amount: "150", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "S-10-L3", FileID: "file-913", Reason: "归档后重新登记",
		// 平台必须带：链键是 (主体,方向,币种,平台)，漏了就会去查一条不存在的链。
		Platform: "CN",
	})
	if err != nil {
		t.Fatalf("归档后续版应允许，got %v", err)
	}
	if renewed.Version != 3 || renewed.Status != "ACTIVE" {
		t.Fatalf("续版结果 = version %d status %q，want 3/ACTIVE", renewed.Version, renewed.Status)
	}
}

func TestF12RecordServiceArchivesContractAndAddsCreditVersion(t *testing.T) {
	contract := &F12ContractVersion{
		ID: "801", ContractKey: "800", SubjectType: "CUSTOMER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "客户合同", DocumentNo: "C-10", FileID: "file-801", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	credit := &F12CreditVersion{
		ID: "901", SubjectType: "CUSTOMER", SubjectID: "10", Direction: "US_TO_CUSTOMER", Amount: "100.00", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "C-10-L1", FileID: "file-901", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "CUSTOMER", ID: "10"}, authorized: true, fileOwned: true, nextID: "902",
		contracts: []*F12ContractVersion{contract}, credits: []*F12CreditVersion{credit},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "7", Reason: "资料更新", RequestID: "f12-record-write"}

	archived, err := service.ArchiveContract(context.Background(), meta, "800", 1, F12ContractArchiveCommand{})
	if err != nil {
		t.Fatalf("ArchiveContract() error = %v", err)
	}
	if archived.Version != 2 || archived.Status != "ARCHIVED" || archived.FileID != contract.FileID || contract.Status != "PROCESSING" {
		t.Fatalf("archive result/prior = %#v / %#v", archived, contract)
	}

	fixture.nextID = "902"
	creditCommand := F12CreditWriteCommand{
		SubjectType: "CUSTOMER", SubjectID: "10", Direction: "US_TO_CUSTOMER", Amount: "80", Currency: "CNY",
		DocumentName: "授信协议", DocumentNo: "C-10-L2", FileID: "file-902", Reason: "调整额度",
	}
	updated, err := service.AddCreditVersion(context.Background(), meta, 1, creditCommand)
	if err != nil {
		t.Fatalf("AddCreditVersion() error = %v", err)
	}
	if updated.Version != 2 || updated.Amount != "80.00" || credit.Amount != "100.00" {
		t.Fatalf("credit current/prior versions = %#v / %#v", updated, credit)
	}
	if got := fixture.verifiedChains[len(fixture.verifiedChains)-1]; got != (F12AttachmentChain{Kind: "CREDIT", Direction: "US_TO_CUSTOMER", Currency: "CNY"}) {
		t.Fatalf("credit attachment chain = %+v", got)
	}
	if len(fixture.contracts) != 2 || len(fixture.credits) != 2 || len(fixture.operations) != 2 {
		t.Fatalf("persisted contract/credit/log counts = %d/%d/%d, want 2/2/2", len(fixture.contracts), len(fixture.credits), len(fixture.operations))
	}
}

func TestF12RecordServiceArchivesContractWithTrustedFlowRevision(t *testing.T) {
	contract := &F12ContractVersion{
		ID: "811", ContractKey: "810", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "供应商合同", DocumentNo: "S-10", FileID: "file-811", SourceFlowID: "900", SourceModuleKey: "CONTRACT", SourceFlowRevision: 7,
		CreatedBy: "7", Version: 1, CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, authorizedFlowRevision: 9, nextID: "812",
		contracts: []*F12ContractVersion{contract},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "8", Reason: "流程完成归档", RequestID: "f12-flow-archive"}
	archived, err := service.ArchiveContract(context.Background(), meta, "810", 1, F12ContractArchiveCommand{
		SourceFlowID: "901", SourceModuleKey: "CONTRACT", ExpectedFlowRevision: 9,
	})
	if err != nil {
		t.Fatalf("flow ArchiveContract() error = %v", err)
	}
	if archived.SourceFlowID != "901" || archived.SourceModuleKey != "CONTRACT" || archived.SourceFlowRevision != 9 || archived.CreatedBy != "8" {
		t.Fatalf("archived flow provenance = %#v", archived)
	}
	if fixture.flowID != "901" || fixture.flowModule != "CONTRACT" || fixture.flowExpectedRevision != 9 {
		t.Fatalf("trusted authorization context = %q/%q/revision %d", fixture.flowID, fixture.flowModule, fixture.flowExpectedRevision)
	}
}

func TestF12RecordServiceRejectsStaleFlowArchiveBeforeAppendingVersionOrLog(t *testing.T) {
	contract := &F12ContractVersion{
		ID: "821", ContractKey: "820", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "供应商合同", DocumentNo: "S-10", FileID: "file-821", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
	}
	fixture := &f12RecordServiceFixture{
		subject: &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"}, authorized: true, authorizedFlowRevision: 9, nextID: "822",
		contracts: []*F12ContractVersion{contract},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	meta := WriteMeta{ActorID: "8", Reason: "流程内归档", RequestID: "f12-stale-flow-archive"}
	_, err := service.ArchiveContract(context.Background(), meta, "820", 1, F12ContractArchiveCommand{
		SourceFlowID: "901", SourceModuleKey: "CONTRACT", ExpectedFlowRevision: 8,
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale flow archive error = %v, want ErrRevisionConflict", err)
	}
	if len(fixture.contracts) != 1 || len(fixture.operations) != 0 {
		t.Fatalf("stale flow archive changed contract/log state: contracts=%d operations=%d", len(fixture.contracts), len(fixture.operations))
	}
}

func TestNewF12ContractCurrencyUsesDeploymentOrExplicitAgreement(t *testing.T) {
	for _, tt := range []struct {
		subjectType, node, requested, want string
	}{
		{"SUPPLIER", "CN", "", "CNY"},
		{"SUPPLIER", "OVERSEAS", "", "USD"},
		{"SUPPLIER", "OVERSEAS", "CNY", ""},
		{"SUPPLIER", "", "", ""},
		{"CUSTOMER", "", "", ""},
		{"CUSTOMER", "", "USD", "USD"},
	} {
		subject := &F12RecordSubject{Type: tt.subjectType, DeploymentNode: tt.node}
		got, err := newF12ContractCurrency(subject, tt.requested)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%+v: currency=%q err=%v", tt, got, err)
		}
	}
}

func TestSupplierContractRevisionRetainsHistoricalAmountAndCurrency(t *testing.T) {
	previous := &F12ContractVersion{
		ID: "800", ContractKey: "800", SubjectType: "SUPPLIER", SubjectID: "10", Status: "PROCESSING",
		DocumentName: "old", DocumentNo: "S-10", FileID: "file-800", CreatedBy: "7", Version: 1,
		CreatedAt: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), Amount: "39600.00", SettlementCurrency: "CNY",
	}
	fixture := &f12RecordServiceFixture{
		subject:    &F12RecordSubject{Type: "SUPPLIER", ID: "10", DeploymentNode: "OVERSEAS"},
		authorized: true, fileOwned: true, nextID: "900", contracts: []*F12ContractVersion{previous},
	}
	service := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
	command := F12ContractWriteCommand{
		SubjectType: "SUPPLIER", SubjectID: "10", DocumentName: "revised", DocumentNo: "S-10",
		FileID: previous.FileID, Reason: "update name",
	}
	meta := WriteMeta{ActorID: "7", Reason: "update name", RequestID: "contract-revise-amount"}
	got, err := service.ReviseContract(t.Context(), meta, previous.ContractKey, 1, command)
	if err != nil || got.Amount != previous.Amount || got.SettlementCurrency != "CNY" ||
		previous.DocumentName != "old" || previous.Version != 1 {
		t.Fatalf("revision changed historical amount/currency: got=%+v previous=%+v err=%v", got, previous, err)
	}
}

func TestCustomerContractsSeparatePlatforms(t *testing.T) {
	current := &F12ContractVersion{ID: "800", ContractKey: "800", SubjectType: "CUSTOMER", SubjectID: "10", Status: "PROCESSING", Version: 1, AppliesToPlatforms: []string{"OVERSEAS"}}
	for _, tc := range []struct {
		scope    []string
		conflict bool
	}{{[]string{"CN"}, false}, {[]string{"OVERSEAS"}, true}, {[]string{"CN", "OVERSEAS"}, true}} {
		fixture := &f12RecordServiceFixture{subject: &F12RecordSubject{Type: "CUSTOMER", ID: "10"}, authorized: true, fileOwned: true, nextID: "901", contracts: []*F12ContractVersion{current}}
		svc := NewF12RecordService(f12RecordServiceUOW{fixture: fixture}, nil)
		_, err := svc.CreateContract(context.Background(), WriteMeta{ActorID: "7", Reason: "登记", RequestID: "contract-qa"}, F12ContractWriteCommand{SubjectType: "CUSTOMER", SubjectID: "10", DocumentName: "合同", DocumentNo: "QA-1", FileID: "file-901", Reason: "登记", SettlementCurrency: "CNY", AppliesToPlatforms: tc.scope})
		if tc.conflict && err != ErrContractActiveExists || !tc.conflict && err != nil {
			t.Fatalf("scope %v: %v", tc.scope, err)
		}
	}
}
