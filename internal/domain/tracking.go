package domain

// StateChange 角色/实体状态变化记录。
type StateChange struct {
	Chapter  int    `json:"chapter"`
	Entity   string `json:"entity"`              // 角色名或实体名
	Field    string `json:"field"`               // 变化属性：realm/location/status/power/relation 等
	OldValue string `json:"old_value,omitempty"` // 变化前（首次出现可空）
	NewValue string `json:"new_value"`           // 变化后
	Reason   string `json:"reason,omitempty"`    // 变化原因

	// 可选类型化字段：BookCheck 的账本投影优先使用它；缺失时从 NewValue 解析。
	ValueType    string   `json:"value_type,omitempty"`    // money / age / date / count / text
	Unit         string   `json:"unit,omitempty"`          // 元 / 岁 / 天 / 层 / 次
	NumericValue *float64 `json:"numeric_value,omitempty"` // 规范化后的数值
}
