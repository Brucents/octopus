package model

// 分组选择上游成员的模式。
type GroupMode string

const (
	GroupModeManual   GroupMode = "manual"   // 只使用人工选中的成员。
	GroupModeFailover GroupMode = "failover" // 按成员排序选择并在失败时切换。
)

// 同节点内多个凭据的调度策略。
type GroupKeyStrategy string

const (
	GroupKeyStrategyPriority   GroupKeyStrategy = "priority"    // 顺序优先，兼容已有主备行为。
	GroupKeyStrategyRoundRobin GroupKeyStrategy = "round_robin" // 按成员顺序轮询凭据。
)

// 分组 Relay 的持久化配置，数据库中以 JSON 存储。
type GroupRelayConfig struct {
	MemberMaxAttempts                     int `json:"member_max_attempts" binding:"omitempty,min=1"`                        // 每轮调度在同一渠道模型节点内允许的最大尝试次数，包含首次请求及池内换 Key 重试。
	MemberRetryIntervalSeconds            int `json:"member_retry_interval_seconds" binding:"omitempty,min=1"`              // 同一成员相邻两次尝试之间，或一轮全部候选耗尽后的等待秒数。
	MemberNonStreamResponseTimeoutSeconds int `json:"member_non_stream_response_timeout_seconds" binding:"omitempty,min=1"` // 单个成员返回完整非流式响应的超时秒数。
	MemberStreamFirstEventTimeoutSeconds  int `json:"member_stream_first_event_timeout_seconds" binding:"omitempty,min=1"`  // 单个成员返回首个有效流事件的超时秒数。
	MemberCooldownSeconds                 int `json:"member_cooldown_seconds" binding:"omitempty,min=1"`                    // 渠道模型节点熔断后的冷却秒数。
	MemberAffinitySeconds                 int `json:"member_affinity_seconds" binding:"omitempty,min=0"`                    // 故障切换后保持备用节点的秒数，0 表示不保持。
	KeyCooldownSeconds                    int `json:"key_cooldown_seconds" binding:"omitempty,min=1"`                       // 凭据限流、余额不足或模型授权异常的默认冷却秒数。
}

// DefaultGroupRelayConfig 返回新分组使用的 Relay 默认配置。
func DefaultGroupRelayConfig() GroupRelayConfig {
	return GroupRelayConfig{
		MemberMaxAttempts:                     2,
		MemberRetryIntervalSeconds:            3,
		MemberNonStreamResponseTimeoutSeconds: 120,
		MemberStreamFirstEventTimeoutSeconds:  30,
		MemberCooldownSeconds:                 60,
		MemberAffinitySeconds:                 300,
		KeyCooldownSeconds:                    60,
	}
}

// NormalizeGroupRelayConfig 补齐分组 Relay 配置中的空值。
func NormalizeGroupRelayConfig(config *GroupRelayConfig) {
	defaults := DefaultGroupRelayConfig()
	if *config == (GroupRelayConfig{}) {
		*config = defaults
		return
	}
	if config.MemberMaxAttempts < 1 {
		config.MemberMaxAttempts = defaults.MemberMaxAttempts
	}
	if config.MemberRetryIntervalSeconds < 1 {
		config.MemberRetryIntervalSeconds = defaults.MemberRetryIntervalSeconds
	}
	if config.MemberNonStreamResponseTimeoutSeconds < 1 {
		config.MemberNonStreamResponseTimeoutSeconds = defaults.MemberNonStreamResponseTimeoutSeconds
	}
	if config.MemberStreamFirstEventTimeoutSeconds < 1 {
		config.MemberStreamFirstEventTimeoutSeconds = defaults.MemberStreamFirstEventTimeoutSeconds
	}
	if config.MemberCooldownSeconds < 1 {
		config.MemberCooldownSeconds = defaults.MemberCooldownSeconds
	}
	if config.MemberAffinitySeconds < 0 {
		config.MemberAffinitySeconds = defaults.MemberAffinitySeconds
	}
	if config.KeyCooldownSeconds < 1 {
		config.KeyCooldownSeconds = defaults.KeyCooldownSeconds
	}
}

// GroupMatchRule 匹配已授权的上游模型。整渠道包含未来新增的凭据，单选凭据只认其主键。
type GroupMatchRule struct {
	MatchRegex string `json:"match_regex"`
	Scope      string `json:"scope"` // all、include、exclude。后两者以渠道和凭据的并集为范围。
	ChannelIDs []int  `json:"channel_ids"`
	KeyIDs     []int  `json:"key_ids"`
}

// 客户端模型名称及其可手动选择或故障转移的上游分组。
type Group struct {
	ID               int              `json:"id" gorm:"primaryKey"`                               // 分组主键。
	Name             string           `json:"name" gorm:"unique;not null"`                        // 客户端请求使用的模型名称。
	MatchRegex       string           `json:"match_regex,omitempty" gorm:"column:auto_add_regex"` // 兼容旧版单条正则，首次同步时转入 MatchRules。
	MatchRules       []GroupMatchRule `json:"match_rules" gorm:"serializer:json"`
	ExcludedGrantIDs []int            `json:"excluded_grant_ids" gorm:"serializer:json"`                                     // 人工排除的授权，优先于所有自动规则。
	Mode             GroupMode        `json:"mode" gorm:"not null;default:manual" binding:"omitempty,oneof=manual failover"` // 选择成员的模式。
	KeyStrategy      GroupKeyStrategy `json:"key_strategy" gorm:"not null;default:priority" binding:"omitempty,oneof=priority round_robin"`
	ActiveItemID     int              `json:"active_item_id" gorm:"not null;default:0"`                    // 手动模式指定的成员, 故障转移模式忽略该值, 0 表示未指定; 写入侧字段, 读取一律用响应中的 runtime.current_item_id, 出 JSON 仅为让备份转储带上它。
	RelayConfig      GroupRelayConfig `json:"relay_config" gorm:"serializer:json"`                         // 该分组的 Relay 路由配置。
	Items            []GroupItem      `json:"items" gorm:"foreignKey:GroupID;constraint:OnDelete:CASCADE"` // 该分组可手动选择或故障转移的分组项; 读取时恒为数组, 空集合也给出以免各消费方各自兜底。
	ConfigVersion    uint64           `json:"-" gorm:"-"`                                                  // 进程内配置版本号, 用于阻止过期分组快照清理新节点的运行状态。
}

// 分组内一个可选择的渠道授权分组项。
// 读取时补齐授权两侧的名称, 所属渠道与可用性: 界面只需展示与排序, 由此无需再按主键回查渠道, 模型与凭据。
// 补齐的字段不含上游凭据本身, 转发所需的完整授权由 Relay 另行按主键取。
type GroupItem struct {
	ID             int           `json:"id" gorm:"primaryKey"`                                                         // 分组项主键。
	GroupID        int           `json:"group_id" gorm:"not null;index:idx_group_grant,unique"`                        // 所属分组 ID。
	ChannelGrantID int           `json:"channel_grant_id" gorm:"not null;index:idx_group_grant,unique"`                // 引用的渠道授权 ID。
	ChannelGrant   *ChannelGrant `json:"-" gorm:"foreignKey:ChannelGrantID;references:ID;constraint:OnDelete:CASCADE"` // 仅用于声明级联外键, 授权被删除时成员随之删除; 读取时不填充, 展示所需字段见下方。
	Priority       int           `json:"priority" gorm:"not null"`                                                     // Priority 决定界面展示和故障转移模式下的成员切换顺序。
	Automatic      bool          `json:"automatic" gorm:"not null;default:false"`                                      // 仅自动成员在规则失配时移除，旧成员默认手动。

	ChannelID      int      `json:"channel_id" gorm:"-"`       // 授权所属渠道 ID。
	ChannelModelID int      `json:"channel_model_id" gorm:"-"` // 渠道模型节点主键。
	ChannelKeyID   int      `json:"channel_key_id" gorm:"-"`   // 凭据主键。
	ChannelName    string   `json:"channel_name" gorm:"-"`     // 授权所属渠道名称。
	ModelName      string   `json:"model_name" gorm:"-"`       // 授权引用的上游模型名称。
	KeyName        string   `json:"key_name" gorm:"-"`         // 授权引用的凭据名称。
	Protocols      Protocol `json:"protocols" gorm:"-"`        // 模型支持的协议位掩码, 由所属渠道模型带出。
	Available      bool     `json:"available" gorm:"-"`        // 渠道与凭据均启用、模型与凭据均存在且模型已配置有效协议时为真; 为假表示该成员当前无法转发, 但仍需列出以便移除。
}

// 创建分组请求; 成员顺序即优先级顺序。
// 不收主键与当前成员: 分组主键由数据库分配, 当前成员在创建后另行指定。
type GroupCreateRequest struct {
	Name             string           `json:"name" binding:"required"` // 客户端请求使用的模型名称。
	MatchRegex       string           `json:"match_regex"`             // 兼容旧版创建请求。
	MatchRules       []GroupMatchRule `json:"match_rules"`
	ExcludedGrantIDs []int            `json:"excluded_grant_ids"`
	Mode             GroupMode        `json:"mode" binding:"omitempty,oneof=manual failover"` // 选择成员的模式, 留空按手动。
	KeyStrategy      GroupKeyStrategy `json:"key_strategy" binding:"omitempty,oneof=priority round_robin"`
	RelayConfig      GroupRelayConfig `json:"relay_config"` // Relay 路由配置, 零值由后端补默认。
	Items            []GroupItemInput `json:"items"`        // 初始成员集合。
}

// 分组普通配置, 成员和当前成员的变更请求; 分组主键走路径, 不进请求体。
// 当前成员是分组的一个普通可选字段, 与其余字段共用本请求: 它不需要独立的权限, 审计或并发粒度。
type GroupUpdateRequest struct {
	Name             *string           `json:"name,omitempty"`        // Name 仅在名称变更时发送。
	MatchRegex       *string           `json:"match_regex,omitempty"` // 兼容旧版更新请求。
	MatchRules       *[]GroupMatchRule `json:"match_rules,omitempty"` // 省略保留，空数组关闭自动同步。
	ExcludedGrantIDs *[]int            `json:"excluded_grant_ids,omitempty"`
	Mode             *GroupMode        `json:"mode,omitempty" binding:"omitempty,oneof=manual failover"` // Mode 仅在选择模式变更时发送。
	KeyStrategy      *GroupKeyStrategy `json:"key_strategy,omitempty" binding:"omitempty,oneof=priority round_robin"`
	RelayConfig      *GroupRelayConfig `json:"relay_config,omitempty"`                                  // RelayConfig 仅在 Relay 配置变更时发送完整配置。
	Items            *[]GroupItemInput `json:"items,omitempty"`                                         // 新的成员集合, 整体替换; 提交顺序即优先级顺序。
	RemoveItemID     *int              `json:"remove_item_id,omitempty" binding:"omitempty,gt=0"`       // 移除单项时按成员主键定位，保留同期新增的成员。
	RemoveItemIDs    []int             `json:"remove_item_ids,omitempty" binding:"omitempty,dive,gt=0"` // 原子移除同一节点的多把凭据。
	ActiveItemID     *int              `json:"active_item_id,omitempty"`                                // 手动模式指定的当前成员, 0 表示取消选择; 用指针以便与"未提交该字段"区分。
}

// 提交分组成员时按渠道授权主键引用。
// 授权在提交前已由渠道页面创建, 主键必然存在, 故成员无需按名称引用;
// 成员自身的主键不参与提交: 整体替换按授权主键匹配, 已有成员的主键与统计由后端保留。
type GroupItemInput struct {
	ChannelGrantID int   `json:"channel_grant_id" binding:"required"` // 待引用的渠道授权 ID。
	Automatic      *bool `json:"automatic,omitempty"`                 // 仅排序时可省略，已有成员沿用原来源。
}
