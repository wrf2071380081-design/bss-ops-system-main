package supply

import (
	"errors"
	"math"
	"strings"
	"time"
)

var ErrF12ContractArchived = errors.New("F12 contract is archived")

// ErrCreditArchived：该链的最新版本已作废，不能再重复作废（需求 10 §4.1，409）。
var ErrCreditArchived = errors.New("该授信已作废")

// v2 任务 02 的三条约束错误（中文可直接给用户看）。
var (
	// ErrContractActiveExists：供应商按主体、客户按适用平台检查有效合同。
	ErrContractActiveExists = errors.New("已有适用的未归档合同，请核对原合同")
	// ErrCreditPlatformExists：同一主体同一业务平台只能有一条授信。
	ErrCreditPlatformExists = errors.New("该主体在该业务平台已有授信，请走续版而不是新建")
	// ErrSubjectOwnerMissing：主体没有采购人/责任人分配链，合同授信的写入口无法判定归属。
	// 单独成型是为了给出可操作的文案——此前落到 ErrReadContract 再被 default 吞成
	// 「系统错误」，用户既不知道为什么也修不了（与 2026-11-26 那次事故同类）。
	ErrSubjectOwnerMissing = errors.New("该供应商尚未分配归属采购人，请在「供应商主体」列表用「变更归属采购人」指定后再维护合同/授信")
)

type F12ContractVersion struct {
	Amount             string    `json:"amount,omitempty"`
	ID                 string    `json:"id"`
	ContractKey        string    `json:"contract_key"`
	SubjectType        string    `json:"subject_type"`
	SubjectID          string    `json:"subject_id"`
	Status             string    `json:"status"`
	DocumentName       string    `json:"document_name"`
	DocumentNo         string    `json:"document_no"`
	FileID             string    `json:"file_id"`
	SourceFlowID       string    `json:"source_flow_id,omitempty"`
	SourceModuleKey    string    `json:"source_module_key,omitempty"`
	SourceFlowRevision uint64    `json:"source_flow_revision,string,omitempty"`
	Reason             string    `json:"reason"`
	CreatedBy          string    `json:"created_by"`
	Version            uint64    `json:"version,string"`
	CreatedAt          time.Time `json:"created_at"`
	// AppliesToPlatforms 是适用业务平台（CN / OVERSEAS），v2 任务 02。
	// 空切片 = 未登记适用范围（历史数据），不补造。
	AppliesToPlatforms []string `json:"applies_to_platforms"`
	// SettlementCurrency 合同结算币种（需求 10）；空 = 币种未记录，不从主体币种推断。
	SettlementCurrency string `json:"settlement_currency,omitempty"`
}

type F12ContractArchiveCommand struct {
	SourceFlowID         string
	SourceModuleKey      string
	ExpectedFlowRevision uint64
	// SourceFlowRevision is populated only from the trusted transaction-bound
	// authorization provider. It is never accepted from the HTTP request.
	SourceFlowRevision uint64
}

func ArchiveF12ContractVersion(existing []*F12ContractVersion, expectedLatest uint64, id, actorID, reason string, command F12ContractArchiveCommand, createdAt time.Time) (*F12ContractVersion, error) {
	if !validID(id) {
		return nil, invalid("id", "expected a positive bigint string")
	}
	if !validID(actorID) {
		return nil, invalid("actor_id", "expected an authenticated staff bigint string")
	}
	reason = strings.TrimSpace(reason)
	if !validF12Text(reason) {
		return nil, invalid("reason", "field is required and must be valid text")
	}
	if createdAt.IsZero() {
		return nil, invalid("created_at", "expected a valid timestamp")
	}
	if !validF12SourceContext(command.SourceFlowID, command.SourceModuleKey, command.SourceFlowRevision, true) {
		return nil, invalid("source_flow_revision", "flow archives require a trusted positive flow revision")
	}
	if len(existing) == 0 || existing[0] == nil {
		return nil, ErrNotFound
	}
	first := existing[0]
	maxVersion, versions, err := f12ContractHistory(existing, first.ContractKey, first.SubjectType, first.SubjectID, id)
	if err != nil {
		return nil, err
	}
	if expectedLatest != maxVersion || maxVersion == 0 || maxVersion == math.MaxInt32 {
		return nil, ErrRevisionConflict
	}
	latest := versions[maxVersion]
	if latest.Status == "ARCHIVED" {
		return nil, ErrF12ContractArchived
	}
	archived := *latest
	archived.ID = id
	archived.Status = "ARCHIVED"
	archived.Reason = reason
	archived.CreatedBy = actorID
	// The archived version records the actual archive context. Ordinary archive
	// clears old onboarding provenance, while a flow-authorized archive records
	// the new revision returned by the trusted provider. The prior version stays
	// immutable in either case.
	archived.SourceFlowID = command.SourceFlowID
	archived.SourceModuleKey = command.SourceModuleKey
	archived.SourceFlowRevision = command.SourceFlowRevision
	archived.Version = maxVersion + 1
	archived.CreatedAt = createdAt.UTC().Truncate(time.Microsecond)
	return &archived, nil
}

func AppendF12ContractVersion(existing []*F12ContractVersion, expectedLatest uint64, id, contractKey, actorID string, input F12ContractWriteCommand, createdAt time.Time) (*F12ContractVersion, error) {
	if !validID(id) {
		return nil, invalid("id", "expected a positive bigint string")
	}
	if !validID(contractKey) {
		return nil, invalid("contract_key", "expected a positive bigint string")
	}
	if !validID(actorID) {
		return nil, invalid("actor_id", "expected an authenticated staff bigint string")
	}
	if createdAt.IsZero() {
		return nil, invalid("created_at", "expected a valid timestamp")
	}
	canonical, err := ValidateF12ContractWriteCommand(input)
	if err != nil {
		return nil, err
	}
	if !validF12SourceContext(canonical.SourceFlowID, canonical.SourceModuleKey, canonical.SourceFlowRevision, true) {
		return nil, invalid("source_flow_revision", "flow records require a trusted positive flow revision")
	}

	maxVersion, seenVersions, err := f12ContractHistory(existing, contractKey, canonical.SubjectType, canonical.SubjectID, id)
	if err != nil {
		return nil, err
	}
	if expectedLatest != maxVersion || maxVersion == math.MaxInt32 {
		return nil, ErrRevisionConflict
	}
	if maxVersion > 0 && seenVersions[maxVersion].Status == "ARCHIVED" {
		return nil, ErrF12ContractArchived
	}

	status := "PROCESSING"
	amount := ""
	if maxVersion > 0 {
		status = seenVersions[maxVersion].Status
		amount = seenVersions[maxVersion].Amount
	}
	if canonical.Amount != nil {
		amount = *canonical.Amount
	}
	return &F12ContractVersion{
		Amount: amount,
		ID:     id, ContractKey: contractKey, SubjectType: canonical.SubjectType, SubjectID: canonical.SubjectID,
		Status: status, DocumentName: canonical.DocumentName, DocumentNo: canonical.DocumentNo, FileID: canonical.FileID,
		SourceFlowID: canonical.SourceFlowID, SourceModuleKey: canonical.SourceModuleKey, SourceFlowRevision: canonical.SourceFlowRevision, Reason: canonical.Reason,
		CreatedBy: actorID, Version: maxVersion + 1,
		CreatedAt:          createdAt.UTC().Truncate(time.Microsecond),
		AppliesToPlatforms: canonical.AppliesToPlatforms,
		SettlementCurrency: canonical.SettlementCurrency,
	}, nil
}

func f12ContractHistory(existing []*F12ContractVersion, contractKey, subjectType, subjectID, newID string) (uint64, map[uint64]*F12ContractVersion, error) {
	maxVersion := uint64(0)
	versions := make(map[uint64]*F12ContractVersion, len(existing))
	seenIDs := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		if row == nil || !validID(row.ID) || !validID(row.ContractKey) || !validID(row.SubjectID) || !validF12SourceContext(row.SourceFlowID, row.SourceModuleKey, row.SourceFlowRevision, true) ||
			(row.SubjectType != "SUPPLIER" && row.SubjectType != "CUSTOMER") ||
			(row.Status != "PROCESSING" && row.Status != "ARCHIVED") || row.Version == 0 || row.Version > math.MaxInt32 || row.CreatedAt.IsZero() {
			return 0, nil, ErrReadContract
		}
		if row.ContractKey != contractKey || row.SubjectType != subjectType || row.SubjectID != subjectID {
			return 0, nil, ErrReadContract
		}
		if _, exists := seenIDs[row.ID]; exists {
			return 0, nil, ErrReadContract
		}
		seenIDs[row.ID] = struct{}{}
		if row.ID == newID {
			return 0, nil, ErrRevisionConflict
		}
		if _, exists := versions[row.Version]; exists {
			return 0, nil, ErrRevisionConflict
		}
		versions[row.Version] = row
		if row.Version > maxVersion {
			maxVersion = row.Version
		}
	}
	if maxVersion != uint64(len(versions)) {
		return 0, nil, ErrReadContract
	}
	for version, row := range versions {
		if row.Status == "ARCHIVED" && version != maxVersion {
			return 0, nil, ErrReadContract
		}
	}
	return maxVersion, versions, nil
}

type F12CreditVersion struct {
	Status             string    `json:"status"`
	ID                 string    `json:"id"`
	SubjectType        string    `json:"subject_type"`
	SubjectID          string    `json:"subject_id"`
	Direction          string    `json:"direction"`
	Amount             string    `json:"amount"`
	Currency           string    `json:"currency"`
	DocumentName       string    `json:"document_name"`
	DocumentNo         string    `json:"document_no"`
	FileID             string    `json:"file_id"`
	SourceFlowID       string    `json:"source_flow_id,omitempty"`
	SourceModuleKey    string    `json:"source_module_key,omitempty"`
	SourceFlowRevision uint64    `json:"source_flow_revision,string,omitempty"`
	Reason             string    `json:"reason"`
	CreatedBy          string    `json:"created_by"`
	Version            uint64    `json:"version,string"`
	CreatedAt          time.Time `json:"created_at"`
	// Platform 是适用业务平台（CN / OVERSEAS），v2 任务 02。空串 = 历史未登记。
	Platform string `json:"platform,omitempty"`
}

func AppendF12CreditVersion(existing []*F12CreditVersion, expectedLatest uint64, id, actorID string, input F12CreditWriteCommand, createdAt time.Time) (*F12CreditVersion, error) {
	if !validID(id) {
		return nil, invalid("id", "expected a positive bigint string")
	}
	if !validID(actorID) {
		return nil, invalid("actor_id", "expected an authenticated staff bigint string")
	}
	if createdAt.IsZero() {
		return nil, invalid("created_at", "expected a valid timestamp")
	}
	canonical, err := ValidateF12CreditWriteCommand(input)
	if err != nil {
		return nil, err
	}
	if !validF12SourceContext(canonical.SourceFlowID, canonical.SourceModuleKey, canonical.SourceFlowRevision, true) {
		return nil, invalid("source_flow_revision", "flow records require a trusted positive flow revision")
	}

	maxVersion := uint64(0)
	seenIDs := make(map[string]struct{}, len(existing))
	seenVersions := make(map[uint64]struct{}, len(existing))
	for _, row := range existing {
		if row == nil || !validID(row.ID) || !validID(row.SubjectID) || !validF12SourceContext(row.SourceFlowID, row.SourceModuleKey, row.SourceFlowRevision, true) ||
			(row.SubjectType != "SUPPLIER" && row.SubjectType != "CUSTOMER") ||
			row.Direction != f12CreditDirection(row.SubjectType) ||
			!currencyCode.MatchString(row.Currency) || row.Version == 0 || row.Version > math.MaxInt32 || row.CreatedAt.IsZero() {
			return nil, ErrReadContract
		}
		if row.SubjectType != canonical.SubjectType || row.SubjectID != canonical.SubjectID ||
			row.Direction != canonical.Direction || row.Currency != canonical.Currency {
			return nil, ErrReadContract
		}
		if _, exists := seenIDs[row.ID]; exists {
			return nil, ErrReadContract
		}
		seenIDs[row.ID] = struct{}{}
		if row.ID == id {
			return nil, ErrRevisionConflict
		}
		if _, exists := seenVersions[row.Version]; exists {
			return nil, ErrRevisionConflict
		}
		seenVersions[row.Version] = struct{}{}
		if row.Version > maxVersion {
			maxVersion = row.Version
		}
	}

	if maxVersion != uint64(len(seenVersions)) {
		return nil, ErrReadContract
	}
	if expectedLatest != maxVersion || maxVersion == math.MaxInt32 {
		return nil, ErrRevisionConflict
	}
	return &F12CreditVersion{
		Status: "ACTIVE",
		ID:     id, SubjectType: canonical.SubjectType, SubjectID: canonical.SubjectID,
		Direction: canonical.Direction, Amount: canonical.Amount, Currency: canonical.Currency,
		DocumentName: canonical.DocumentName, DocumentNo: canonical.DocumentNo, FileID: canonical.FileID,
		SourceFlowID: canonical.SourceFlowID, SourceModuleKey: canonical.SourceModuleKey, SourceFlowRevision: canonical.SourceFlowRevision, Reason: canonical.Reason,
		CreatedBy: actorID, Version: maxVersion + 1,
		CreatedAt: createdAt.UTC().Truncate(time.Microsecond),
		Platform:  canonical.Platform,
	}, nil
}

// f12CreditChainHistory 校验「同一条版本链」的全部版本并返回 max(version)。
//
// 与合同的 f12ContractHistory 相比少一条：**不校验「最新版已归档」**。
// 授信允许在归档后沿原链续版（验收 008b），一旦在这里加"拒绝已归档"，
// 归档过的链就永远续不上（设计 §9.1「续版校验不要照抄合同」）。
func f12CreditChainHistory(existing []*F12CreditVersion) (uint64, map[uint64]*F12CreditVersion, error) {
	maxVersion := uint64(0)
	versions := make(map[uint64]*F12CreditVersion, len(existing))
	seenIDs := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		if row == nil || !validID(row.ID) || !validID(row.SubjectID) ||
			(row.SubjectType != "SUPPLIER" && row.SubjectType != "CUSTOMER") ||
			row.Direction != f12CreditDirection(row.SubjectType) ||
			!currencyCode.MatchString(row.Currency) ||
			(row.Status != "ACTIVE" && row.Status != "ARCHIVED") ||
			row.Version == 0 || row.Version > math.MaxInt32 || row.CreatedAt.IsZero() {
			return 0, nil, ErrReadContract
		}
		if _, exists := seenIDs[row.ID]; exists {
			return 0, nil, ErrReadContract
		}
		seenIDs[row.ID] = struct{}{}
		if _, exists := versions[row.Version]; exists {
			return 0, nil, ErrRevisionConflict
		}
		versions[row.Version] = row
		if row.Version > maxVersion {
			maxVersion = row.Version
		}
	}
	if maxVersion != uint64(len(versions)) {
		return 0, nil, ErrReadContract
	}
	return maxVersion, versions, nil
}

// F12CreditArchiveCommand 是「作废一份授信凭证」的入参，形状与 F12ContractArchiveCommand 一致。
//
// 两者只在**落地动作**上不同：合同归档插一条 status=ARCHIVED 的新版本；
// 授信归档把「该链当前最新版」那一行改成 ARCHIVED（不新增行、不改 version）。
type F12CreditArchiveCommand struct {
	SourceFlowID         string
	SourceModuleKey      string
	ExpectedFlowRevision uint64
	// SourceFlowRevision 只由事务内的可信流程提供方赋值，HTTP 请求不可传入。
	SourceFlowRevision uint64
}

// ArchiveF12CreditVersion 把 id 指向的那一行标记为 ARCHIVED。
//
// existing 必须是**同一条版本链**的全部版本（(主体, 方向, 币种, 平台) 一致，且在事务内已加行锁）。
// 校验顺序不能反（设计 §4.1）：
//  1. expectedLatest 必须等于该链 max(version) —— 乐观锁，防止「我看着 v2 点作废，别人已追加 v3」；
//  2. id 必须就是 max(version) 那一行 —— 只允许作废当前版本，不允许翻旧账；
//  3. 该行 status 必须是 ACTIVE —— 已作废的再作废回 409，而不是幂等成功。
//
// 只改 Status：登记人 / 登记时间 / 凭证号 / 金额都保留原值。
// 作废的「谁、什么时候、为什么」由同事务的 operation_log 承载（before/after 都带 status）。
func ArchiveF12CreditVersion(existing []*F12CreditVersion, expectedLatest uint64, id, actorID, reason string, command F12CreditArchiveCommand) (*F12CreditVersion, error) {
	if !validID(id) {
		return nil, invalid("id", "expected a positive bigint string")
	}
	if !validID(actorID) {
		return nil, invalid("actor_id", "expected an authenticated staff bigint string")
	}
	reason = strings.TrimSpace(reason)
	if !validF12Text(reason) {
		return nil, invalid("reason", "field is required and must be valid text")
	}
	if !validF12SourceContext(command.SourceFlowID, command.SourceModuleKey, command.SourceFlowRevision, true) {
		return nil, invalid("source_flow_revision", "flow archives require a trusted positive flow revision")
	}
	if len(existing) == 0 {
		return nil, ErrNotFound
	}
	maxVersion, versions, err := f12CreditChainHistory(existing)
	if err != nil {
		return nil, err
	}
	if expectedLatest != maxVersion || maxVersion == 0 || maxVersion == math.MaxInt32 {
		return nil, ErrRevisionConflict
	}
	latest := versions[maxVersion]
	if latest.ID != id {
		return nil, ErrRevisionConflict
	}
	if latest.Status == "ARCHIVED" {
		return nil, ErrCreditArchived
	}
	archived := *latest
	archived.Status = "ARCHIVED"
	return &archived, nil
}
