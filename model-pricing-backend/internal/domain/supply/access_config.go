package supply

// AccessProtocol 是一条已记录的接口协议与调用路径（原型「接口协议与路径」）。
type AccessProtocol struct {
	ID   string
	Path string
}

// SupplierAccessConfig 是「供应商申报配置」的只读视图。
//
// 依据 22-resource-lifecycle §64 / 12-page §121：内部详情只**展示**供方准入来源
// （接口模型 ID、Base URL、API Key 是否已设置、协议及路径），不授予修改权限。
//
// 数据来源只有一个：资源最新申报行 → 准入配置组。resource.test_base_url 是改造前的
// 历史列（任务 23 起 URL/Key 由配置组回填），不再读取，也不做兜底——
// 旧数据就该显示「未记录」，而不是把两套口径混起来。
type SupplierAccessConfig struct {
	// InterfaceModelID 是供应商申报的接口模型 ID（来自 resource.supplier_model_name）。
	InterfaceModelID string
	// BaseURL 是配置组当前地址；空表示未记录。
	BaseURL string
	// KeySet 表示配置组里是否已保存凭据。Key 明文永不返回。
	KeySet bool
	// Protocols 是配置组记录的协议与路径。
	Protocols []AccessProtocol
}
