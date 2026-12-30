package supply

import (
	"context"
	"time"
)

type F12RecordSubject struct {
	DeploymentNode string
	Type           string
	ID             string
}

type F12RecordOperation struct {
	EntityType, EntityID, Action, ActorID, Reason, RequestID string
	BeforeContract, AfterContract                            *F12ContractVersion
	BeforeCredit, AfterCredit                                *F12CreditVersion
	OccurredAt                                               time.Time
}

// F12RecordIDKind selects the identity sequence used for a newly appended row.
// contract and credit_line have independent PostgreSQL identity sequences.
type F12RecordIDKind string

const (
	F12ContractRecordID F12RecordIDKind = "contract"
	F12CreditRecordID   F12RecordIDKind = "credit_line"
)

// F12RecordUnitOfWork joins subject, authorization, attachment, version, and
// operation-log writes to the caller's existing transaction.
type F12RecordUnitOfWork interface {
	Within(context.Context, func(F12RecordTransaction) error) error
}

// F12RecordTransaction is the adapter contract for real subject, B/C flow,
// D07 attachment, persistence, and audit facts. It must not infer authorization
// from HTTP input or perform network file transfer while holding the SQL lock.
type F12RecordTransaction interface {
	// ContractSubject reads the immutable subject identity without locking; the
	// service locks the subject before locking its contract history.
	ContractSubject(context.Context, string) (*F12RecordSubject, error)
	SubjectForUpdate(context.Context, string, string) (*F12RecordSubject, error)
	AuthorizeF12Write(context.Context, string, string, string, string, string, uint64) (uint64, error)
	AuthorizeF12Read(context.Context, string, string, string, string, string) error
	// VerifyF12Attachment checks local, transaction-safe ownership metadata. It
	// must not make a network call to transfer or resolve file content.
	VerifyF12Attachment(context.Context, string, string, string, string, string, F12AttachmentChain) error
	NextID(context.Context, F12RecordIDKind) (string, error)
	ContractVersionsForUpdate(context.Context, string) ([]*F12ContractVersion, error)
	CreditVersionsForUpdate(context.Context, string, string, string, string, string) ([]*F12CreditVersion, error)
	// CreditVersionByID 按主键读一行授信（不锁），只用于作废时定位「这行属于哪条链」。
	// 真正的并发保护靠 SubjectForUpdate + CreditVersionsForUpdate 的行锁。
	CreditVersionByID(context.Context, string) (*F12CreditVersion, error)
	// ActiveContractExists 检查未归档合同。客户按适用平台防重，修订时排除原合同。
	ActiveContractExists(context.Context, string, string, []string, string) (bool, error)
	// CreditPlatformTaken 判断同主体同平台是否已有首次登记（version=1）的授信。
	CreditPlatformTaken(context.Context, string, string, string) (bool, error)
	AppendF12ContractVersion(context.Context, *F12ContractVersion) error
	AppendF12CreditVersion(context.Context, *F12CreditVersion) error
	// ArchiveF12CreditVersion 只改 status（UPDATE 当前行），不新增版本。
	ArchiveF12CreditVersion(context.Context, *F12CreditVersion) error
	AppendF12Operation(context.Context, F12RecordOperation) error
}

type F12RecordService struct {
	work F12RecordUnitOfWork
	now  func() time.Time
}

func NewF12RecordService(work F12RecordUnitOfWork, clock func() time.Time) *F12RecordService {
	if clock == nil {
		clock = time.Now
	}
	return &F12RecordService{work: work, now: clock}
}

func (s *F12RecordService) checkWrite(meta WriteMeta) error {
	if s == nil || s.work == nil {
		return ErrDependencyUnavailable
	}
	if !validID(meta.ActorID) {
		return invalid("actor_id", "expected an authenticated staff bigint string")
	}
	return validateWriteMetaStorage(meta)
}

func f12WriteSubject(ctx context.Context, tx F12RecordTransaction, actorID, subjectType, subjectID, flowID, moduleKey string, expectedFlowRevision uint64) (*F12RecordSubject, uint64, error) {
	subject, err := tx.SubjectForUpdate(ctx, subjectType, subjectID)
	if err != nil {
		return nil, 0, err
	}
	if subject == nil || subject.Type != subjectType || subject.ID != subjectID {
		return nil, 0, ErrReadContract
	}
	revision, err := tx.AuthorizeF12Write(ctx, actorID, subjectType, subjectID, flowID, moduleKey, expectedFlowRevision)
	return subject, revision, err
}

func newF12ContractCurrency(subject *F12RecordSubject, requested string) (string, error) {
	if subject.Type == "CUSTOMER" {
		if requested != "CNY" && requested != "USD" {
			return "", invalid("settlement_currency", "请选择客户合同实际约定的币种（CNY 或 USD）")
		}
		return requested, nil
	}
	var currency string
	switch subject.DeploymentNode {
	case DeploymentNodeCN:
		currency = "CNY"
	case DeploymentNodeOverseas:
		currency = "USD"
	default:
		return "", invalid("deployment_node", "供应商部署节点待核对，无法确定新合同币种")
	}
	if requested != "" && requested != currency {
		return "", invalid("settlement_currency", "供应商新合同币种须与部署节点一致")
	}
	return currency, nil
}

func f12NextRecordID(ctx context.Context, tx F12RecordTransaction, kind F12RecordIDKind) (string, error) {
	if kind != F12ContractRecordID && kind != F12CreditRecordID {
		return "", ErrReadContract
	}
	id, err := tx.NextID(ctx, kind)
	if err != nil {
		return "", err
	}
	if !validID(id) {
		return "", ErrReadContract
	}
	return id, nil
}

func appendF12RecordOperation(ctx context.Context, tx F12RecordTransaction, meta WriteMeta, entityType, entityID, action string, beforeContract, afterContract *F12ContractVersion, beforeCredit, afterCredit *F12CreditVersion, now time.Time) error {
	return tx.AppendF12Operation(ctx, F12RecordOperation{
		EntityType: entityType, EntityID: entityID, Action: action, ActorID: meta.ActorID,
		Reason: meta.Reason, RequestID: meta.RequestID, BeforeContract: beforeContract, AfterContract: afterContract,
		BeforeCredit: beforeCredit, AfterCredit: afterCredit, OccurredAt: now,
	})
}

func (s *F12RecordService) CreateContract(ctx context.Context, meta WriteMeta, input F12ContractWriteCommand) (*F12ContractVersion, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	canonical, err := ValidateF12ContractWriteCommand(input)
	if err != nil {
		return nil, err
	}

	var result *F12ContractVersion
	err = s.work.Within(ctx, func(tx F12RecordTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		subject, flowRevision, err := f12WriteSubject(ctx, tx, meta.ActorID, canonical.SubjectType, canonical.SubjectID, canonical.SourceFlowID, canonical.SourceModuleKey, canonical.ExpectedFlowRevision)
		if err != nil {
			return err
		}
		canonical.SourceFlowRevision = flowRevision
		canonical.SettlementCurrency, err = newF12ContractCurrency(subject, canonical.SettlementCurrency)
		if err != nil {
			return err
		}
		exists, err := tx.ActiveContractExists(ctx, canonical.SubjectType, canonical.SubjectID, canonical.AppliesToPlatforms, "")
		if err != nil {
			return err
		}
		if exists {
			return ErrContractActiveExists
		}
		if err := tx.VerifyF12Attachment(ctx, meta.ActorID, canonical.SubjectType, canonical.SubjectID, canonical.FileID, "CONTRACT", F12AttachmentChain{Kind: "CONTRACT"}); err != nil {
			return err
		}
		id, err := f12NextRecordID(ctx, tx, F12ContractRecordID)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		record, err := AppendF12ContractVersion(nil, 0, id, id, meta.ActorID, canonical, now)
		if err != nil {
			return err
		}
		if err := tx.AppendF12ContractVersion(ctx, record); err != nil {
			return err
		}
		if err := appendF12RecordOperation(ctx, tx, meta, "contract", record.ContractKey, "CREATE", nil, record, nil, nil, now); err != nil {
			return err
		}
		copy := *record
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *F12RecordService) ReviseContract(ctx context.Context, meta WriteMeta, contractKey string, expectedLatest uint64, input F12ContractWriteCommand) (*F12ContractVersion, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(contractKey) {
		return nil, invalid("contract_key", "expected a positive bigint string")
	}
	canonical, err := ValidateF12ContractWriteCommand(input)
	if err != nil {
		return nil, err
	}
	var result *F12ContractVersion
	err = s.work.Within(ctx, func(tx F12RecordTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		_, flowRevision, err := f12WriteSubject(ctx, tx, meta.ActorID, canonical.SubjectType, canonical.SubjectID, canonical.SourceFlowID, canonical.SourceModuleKey, canonical.ExpectedFlowRevision)
		if err != nil {
			return err
		}
		canonical.SourceFlowRevision = flowRevision
		existing, err := tx.ContractVersionsForUpdate(ctx, contractKey)
		if err != nil {
			return err
		}
		if len(existing) == 0 {
			return ErrNotFound
		}
		maxVersion, versions, err := f12ContractHistory(existing, contractKey, canonical.SubjectType, canonical.SubjectID, "")
		if err != nil {
			return err
		}
		if expectedLatest != maxVersion || maxVersion == 0 {
			return ErrRevisionConflict
		}
		if versions[maxVersion].Status == "ARCHIVED" {
			return ErrF12ContractArchived
		}
		previousCurrency := versions[maxVersion].SettlementCurrency
		if canonical.SubjectType == "SUPPLIER" {
			if canonical.SettlementCurrency != "" && canonical.SettlementCurrency != previousCurrency {
				return invalid("settlement_currency", "供应商合同修订沿用原币种")
			}
			canonical.SettlementCurrency = previousCurrency
		} else if canonical.SettlementCurrency == "" {
			canonical.SettlementCurrency = previousCurrency
		} else if canonical.SettlementCurrency != previousCurrency && canonical.SettlementCurrency != "CNY" && canonical.SettlementCurrency != "USD" {
			return invalid("settlement_currency", "请选择客户合同实际约定的币种（CNY 或 USD）")
		}
		// 续版未显式给适用平台时沿用上一版本：续版是「同一份合同的换版」，
		// 不该因为前端没带这个字段就把适用范围清空（v2 任务 02）。
		if len(canonical.AppliesToPlatforms) == 0 {
			canonical.AppliesToPlatforms = append([]string(nil), versions[maxVersion].AppliesToPlatforms...)
		}
		if canonical.SubjectType == "CUSTOMER" && len(canonical.AppliesToPlatforms) > 0 {
			exists, err := tx.ActiveContractExists(ctx, canonical.SubjectType, canonical.SubjectID, canonical.AppliesToPlatforms, contractKey)
			if err != nil {
				return err
			}
			if exists {
				return ErrContractActiveExists
			}
		}
		expectedUploader := meta.ActorID
		for _, version := range versions {
			if version.FileID == canonical.FileID {
				expectedUploader = ""
				break
			}
		}
		if err := tx.VerifyF12Attachment(ctx, expectedUploader, canonical.SubjectType, canonical.SubjectID, canonical.FileID, "CONTRACT", F12AttachmentChain{Kind: "CONTRACT", ContractKey: contractKey}); err != nil {
			return err
		}
		id, err := f12NextRecordID(ctx, tx, F12ContractRecordID)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		record, err := AppendF12ContractVersion(existing, expectedLatest, id, contractKey, meta.ActorID, canonical, now)
		if err != nil {
			return err
		}
		if err := tx.AppendF12ContractVersion(ctx, record); err != nil {
			return err
		}
		before := *versions[maxVersion]
		if err := appendF12RecordOperation(ctx, tx, meta, "contract", contractKey, "UPDATE", &before, record, nil, nil, now); err != nil {
			return err
		}
		copy := *record
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *F12RecordService) ArchiveContract(ctx context.Context, meta WriteMeta, contractKey string, expectedLatest uint64, input F12ContractArchiveCommand) (*F12ContractVersion, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(contractKey) {
		return nil, invalid("contract_key", "expected a positive bigint string")
	}
	canonical, err := ValidateF12ContractArchiveCommand(input)
	if err != nil {
		return nil, err
	}
	var result *F12ContractVersion
	err = s.work.Within(ctx, func(tx F12RecordTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		subject, err := tx.ContractSubject(ctx, contractKey)
		if err != nil {
			return err
		}
		if subject == nil || !validID(subject.ID) || (subject.Type != "SUPPLIER" && subject.Type != "CUSTOMER") {
			return ErrReadContract
		}
		_, flowRevision, err := f12WriteSubject(ctx, tx, meta.ActorID, subject.Type, subject.ID, canonical.SourceFlowID, canonical.SourceModuleKey, canonical.ExpectedFlowRevision)
		if err != nil {
			return err
		}
		canonical.SourceFlowRevision = flowRevision
		existing, err := tx.ContractVersionsForUpdate(ctx, contractKey)
		if err != nil {
			return err
		}
		if len(existing) == 0 || existing[0] == nil {
			return ErrNotFound
		}
		first := existing[0]
		maxVersion, versions, err := f12ContractHistory(existing, contractKey, first.SubjectType, first.SubjectID, "")
		if err != nil {
			return err
		}
		if expectedLatest != maxVersion || maxVersion == 0 {
			return ErrRevisionConflict
		}
		if versions[maxVersion].Status == "ARCHIVED" {
			return ErrF12ContractArchived
		}
		if first.SubjectType != subject.Type || first.SubjectID != subject.ID {
			return ErrReadContract
		}
		id, err := f12NextRecordID(ctx, tx, F12ContractRecordID)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		record, err := ArchiveF12ContractVersion(existing, expectedLatest, id, meta.ActorID, meta.Reason, canonical, now)
		if err != nil {
			return err
		}
		if err := tx.AppendF12ContractVersion(ctx, record); err != nil {
			return err
		}
		before := *versions[maxVersion]
		if err := appendF12RecordOperation(ctx, tx, meta, "contract", contractKey, "ARCHIVE", &before, record, nil, nil, now); err != nil {
			return err
		}
		copy := *record
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *F12RecordService) AddCreditVersion(ctx context.Context, meta WriteMeta, expectedLatest uint64, input F12CreditWriteCommand) (*F12CreditVersion, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	canonical, err := ValidateF12CreditWriteCommand(input)
	if err != nil {
		return nil, err
	}
	if expectedLatest == 0 && canonical.Currency != "CNY" && canonical.Currency != "USD" {
		return nil, invalid("currency", "请选择授信实际约定的币种（CNY 或 USD）")
	}
	var result *F12CreditVersion
	err = s.work.Within(ctx, func(tx F12RecordTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		_, flowRevision, err := f12WriteSubject(ctx, tx, meta.ActorID, canonical.SubjectType, canonical.SubjectID, canonical.SourceFlowID, canonical.SourceModuleKey, canonical.ExpectedFlowRevision)
		if err != nil {
			return err
		}
		canonical.SourceFlowRevision = flowRevision
		// f12WriteSubject 已锁主体并校验授权；授信币种独立于主体历史币种。
		if canonical.Platform != "" {
			taken, err := tx.CreditPlatformTaken(ctx, canonical.SubjectType, canonical.SubjectID, canonical.Platform)
			if err != nil {
				return err
			}
			// expectedLatest==0 表示「首次登记」：该平台已有授信就不能再建。
			// expectedLatest>0 是续版（沿用同一份授信），不受这条限制。
			if taken && expectedLatest == 0 {
				return ErrCreditPlatformExists
			}
		}
		existing, err := tx.CreditVersionsForUpdate(ctx, canonical.SubjectType, canonical.SubjectID, canonical.Direction, canonical.Currency, canonical.Platform)
		if err != nil {
			return err
		}
		id, err := f12NextRecordID(ctx, tx, F12CreditRecordID)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		record, err := AppendF12CreditVersion(existing, expectedLatest, id, meta.ActorID, canonical, now)
		if err != nil {
			return err
		}
		expectedUploader := meta.ActorID
		for _, version := range existing {
			if version.FileID == canonical.FileID {
				expectedUploader = ""
				break
			}
		}
		if err := tx.VerifyF12Attachment(ctx, expectedUploader, canonical.SubjectType, canonical.SubjectID, canonical.FileID, "CREDIT", F12AttachmentChain{Kind: "CREDIT", Direction: canonical.Direction, Currency: canonical.Currency}); err != nil {
			return err
		}
		if err := tx.AppendF12CreditVersion(ctx, record); err != nil {
			return err
		}
		var before *F12CreditVersion
		for _, row := range existing {
			if row.Version == expectedLatest {
				copy := *row
				before = &copy
				break
			}
		}
		if err := appendF12RecordOperation(ctx, tx, meta, "credit_line", record.ID, "UPDATE", nil, nil, before, record, now); err != nil {
			return err
		}
		copy := *record
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ArchiveCreditVersion 作废一份授信凭证（需求 10）。
//
// 事务骨架与 ArchiveContract 一致（锁主体 → 取链 → 乐观锁 → 审计），
// 但落地动作是 **UPDATE 当前行 status='ARCHIVED'**，不是追加版本：
// 授信的语义是「这份凭证失效了」，不是「又新增了一份凭证」；
// 追加一条 ARCHIVED 版本会造出「最新版是 ARCHIVED」的怪状态，还要让累计逻辑额外跳过它。
//
// 版本号不动：链上的历史版本原样保留，归档只让整条链「没有当前授信」
// （累计时先取链 max(version)，再看那一版是不是 ACTIVE，顺序不能反）。
func (s *F12RecordService) ArchiveCreditVersion(ctx context.Context, meta WriteMeta, id string, expectedLatest uint64, input F12CreditArchiveCommand) (*F12CreditVersion, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(id) {
		return nil, invalid("id", "expected a positive bigint string")
	}
	canonical, err := ValidateF12CreditArchiveCommand(input)
	if err != nil {
		return nil, err
	}
	var result *F12CreditVersion
	err = s.work.Within(ctx, func(tx F12RecordTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		// 先按主键读出这一行，才知道它属于哪个主体、哪条链（币种/平台/方向都由库里那行决定）。
		target, err := tx.CreditVersionByID(ctx, id)
		if err != nil {
			return err
		}
		if target == nil || target.ID != id || !validID(target.SubjectID) {
			return ErrReadContract
		}
		_, flowRevision, err := f12WriteSubject(ctx, tx, meta.ActorID, target.SubjectType, target.SubjectID, canonical.SourceFlowID, canonical.SourceModuleKey, canonical.ExpectedFlowRevision)
		if err != nil {
			return err
		}
		canonical.SourceFlowRevision = flowRevision
		// 整条链加行锁：并发作废 / 并发续版都会被这把锁串行化。
		existing, err := tx.CreditVersionsForUpdate(ctx, target.SubjectType, target.SubjectID, target.Direction, target.Currency, target.Platform)
		if err != nil {
			return err
		}
		archived, err := ArchiveF12CreditVersion(existing, expectedLatest, id, meta.ActorID, meta.Reason, canonical)
		if err != nil {
			return err
		}
		if err := tx.ArchiveF12CreditVersion(ctx, archived); err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		before := *archived
		before.Status = "ACTIVE"
		if err := appendF12RecordOperation(ctx, tx, meta, "credit_line", id, "ARCHIVE", nil, nil, &before, archived, now); err != nil {
			return err
		}
		copy := *archived
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
