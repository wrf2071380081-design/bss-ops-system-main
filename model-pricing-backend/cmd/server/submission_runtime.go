package main

import (
	"time"

	"gorm.io/gorm"

	"model_bss/internal/api"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/supplypg"
)

// newSupplierSubmissionService 装配供应商申报（B-1）服务。
//
// 独立成文件：避免改动 A 的 supply_runtime.go，减少共享文件冲突。
// 凭据策略为路线 A：Key 原样入库（A 侧重构后加密层已移除），因此这里不再注入 sealer。
func newSupplierSubmissionService(db *gorm.DB, cfg *config.Config, starter api.TestJobStarter) (*api.SupplierSubmissionService, error) {
	if db == nil {
		return nil, nil
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	store, err := supplypg.NewSubmissionStore(raw, "public")
	if err != nil {
		return nil, err
	}
	// 000052：申报发单/门槛/失效判定都按「行所属配置组」取凭据。
	groups, err := supplypg.NewTestConfigGroupStore(raw, "public")
	if err != nil {
		return nil, err
	}
	// UAT-001 兜底通道：test_platform.simulate（默认关闭，Demo 用）。
	// 开启后，供应商门户在平台未接入时产出一条 source=SIMULATED 的 PASS 证据，
	// 写同一张 test_report、过同一套提交门禁；内部直连/运营测试仍走真实平台（规则 11）。
	simulate := cfg != nil && cfg.TestPlatform.Simulate
	var manual *supplypg.ManualTestStore
	if simulate {
		if manual, err = supplypg.NewManualTestStore(raw, "public"); err != nil {
			return nil, err
		}
	}
	return api.NewSupplierSubmissionService(store, groups, starter, manual, simulate, time.Now), nil
}

// newSupplierModelService 装配供应商门户「模型管理」列表（2026-10-28）。
//
// 单独一条窄查询：只读 resource + standard_model + 最近一次 test_report，
// 不依赖 A 线的 ResourceReadStore（那套要求 buyer_id 非空且 facts 对齐，
// 采购人没分配就会让供应商整页 500）。
func newSupplierModelService(db *gorm.DB) (*api.SupplierModelService, error) {
	if db == nil {
		return nil, nil
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	store, err := supplypg.NewSupplierModelStore(raw, "public")
	if err != nil {
		return nil, err
	}
	return api.NewSupplierModelService(store), nil
}

// newSupplierCredentialService 装配供应商**主体级**测试凭据（000046，原型对齐）。
//
// 与申报服务分开构造：凭据的生命周期比单张申报长，且「改凭据 → 刷新未提交申报快照」
// 这个副作用只归它管，混进申报服务会让依赖方向变乱。
func newSupplierCredentialService(db *gorm.DB) (*api.SupplierCredentialService, error) {
	if db == nil {
		return nil, nil
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	store, err := supplypg.NewSupplierCredentialStore(raw, "public")
	if err != nil {
		return nil, err
	}
	return api.NewSupplierCredentialService(store), nil
}

// newSupplierTestConfigGroupService 装配供应商准入测试配置组（000052）。
//
// 独立成函数：装配失败只让 /supplier/test-config-groups 不注册（同一条纪律：
// 没接仓储就不暴露能力），不影响申报与其它门户能力。
func newSupplierTestConfigGroupService(db *gorm.DB, catalog api.ProtocolCatalogPort) (*api.SupplierTestConfigGroupService, error) {
	if db == nil {
		return nil, nil
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	store, err := supplypg.NewTestConfigGroupStore(raw, "public")
	if err != nil {
		return nil, err
	}
	// catalog 用于校验协议 id 是否在平台目录内（000087）。
	// 为 nil 时服务层退回内置 12 项：配置组仍可读写，只是跟不上平台新增协议。
	return api.NewSupplierTestConfigGroupService(store, catalog), nil
}

// newSupplierPlatformService 装配「供应商生产平台服务商」关联（000069）。
// 装配失败只让 /suppliers/:id/platform-services 不注册，不影响其它供应商能力。
func newSupplierPlatformService(db *gorm.DB) (*api.SupplierPlatformService, error) {
	if db == nil {
		return nil, nil
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	store, err := supplypg.NewPlatformServiceStore(raw, "public")
	if err != nil {
		return nil, err
	}
	return api.NewSupplierPlatformService(store), nil
}
