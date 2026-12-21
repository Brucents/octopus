package migrate

import "github.com/bestruirui/octopus/internal/model"

// 历史迁移使用的表结构快照。
// 已发布的迁移必须按当时的表结构执行, 不能随 internal/model 的后续演进而改变语义,
// 因此凡是历史迁移需要读写的旧结构一律在此定义, 不再引用 model 包。
// 各迁移函数内另有只读取特定旧列的局部结构, 与此处的快照互不影响。

// channels 表快照, 供历史迁移定位表名并读写版本 8 的内嵌统计列。
type channelsTable struct {
	ID int `gorm:"primaryKey"` // 渠道主键。
	snapshotStatsMetrics
}

func (channelsTable) TableName() string { return "channels" }

// channel_models 表在版本 8 时的结构, 含此后已删除的 source 与统计列。
type channelModelsV8 struct {
	ID        int    `gorm:"primaryKey"`                                   // 渠道模型主键。
	ChannelID int    `gorm:"not null;index:idx_channel_model_name,unique"` // 所属渠道 ID。
	Name      string `gorm:"not null;index:idx_channel_model_name,unique"` // 上游模型名称。
	Source    string `gorm:"not null;default:auto"`                        // 模型来源: auto 或 manual。
	snapshotStatsMetrics
}

func (channelModelsV8) TableName() string { return "channel_models" }

// group_items 表在版本 8 时的结构, 引用的是渠道模型而非渠道授权。
type groupItemsV8 struct {
	ID             int `gorm:"primaryKey"`                                    // 分组项主键。
	GroupID        int `gorm:"not null;index:idx_group_channel_model,unique"` // 所属分组 ID。
	ChannelModelID int `gorm:"not null;index:idx_group_channel_model,unique"` // 引用的渠道模型 ID。
	Priority       int `gorm:"not null"`                                      // 展示与故障转移顺序。
}

func (groupItemsV8) TableName() string { return "group_items" }

// groups 表快照, 供历史迁移定位表名并读写 active_item_id。
type groupsTable struct {
	ID           int `gorm:"primaryKey"`         // 分组主键。
	ActiveItemID int `gorm:"not null;default:0"` // 手动模式下选中的成员主键。
}

func (groupsTable) TableName() string { return "groups" }

// 历史迁移涉及的内嵌统计列。
type snapshotStatsMetrics struct {
	InputToken     int64   `gorm:"bigint"`    // 累计输入 token。
	OutputToken    int64   `gorm:"bigint"`    // 累计输出 token。
	InputCost      float64 `gorm:"type:real"` // 累计输入费用。
	OutputCost     float64 `gorm:"type:real"` // 累计输出费用。
	WaitTime       int64   `gorm:"bigint"`    // 累计等待耗时。
	RequestSuccess int64   `gorm:"bigint"`    // 累计成功请求数。
	RequestFailed  int64   `gorm:"bigint"`    // 累计失败请求数。
}

// 版本 8 引入的渠道模型来源取值。
const (
	snapshotModelSourceAuto   = "auto"   // 通过上游接口自动获取。
	snapshotModelSourceManual = "manual" // 管理员手动配置。
)

// channelKeysV11 是版本 11 创建 channel_keys 时的表结构快照。
type channelKeysV11 struct {
	ID             int     `gorm:"primaryKey"`                            // 凭据主键。
	ChannelID      int     `gorm:"not null;index:idx_channel_key,unique"` // 所属渠道 ID。
	Name           string  `gorm:"not null;index:idx_channel_key,unique"` // 凭据名称。
	Key            string  `gorm:"not null"`                              // 上游访问凭据。
	Enabled        bool    `gorm:"default:true"`                          // 是否可用。
	InputToken     int64   `gorm:"bigint"`                                // 累计输入 token。
	OutputToken    int64   `gorm:"bigint"`                                // 累计输出 token。
	InputCost      float64 `gorm:"type:real"`                             // 累计输入费用。
	OutputCost     float64 `gorm:"type:real"`                             // 累计输出费用。
	WaitTime       int64   `gorm:"bigint"`                                // 累计等待耗时。
	RequestSuccess int64   `gorm:"bigint"`                                // 累计成功请求数。
	RequestFailed  int64   `gorm:"bigint"`                                // 累计失败请求数。
}

func (channelKeysV11) TableName() string { return "channel_keys" }

// channelGrantsV11 是版本 11 创建 channel_grants 时的表结构快照。
// 显式保留 protocols 列以及与 channel_models / channel_keys 的唯一索引与外键定义,
// 供迁移 013 归并到 channel_models.protocols, 不受当前业务模型移除该列的影响。
type channelGrantsV11 struct {
	ID             int              `gorm:"primaryKey"`                                                                               // 授权主键。
	ChannelModelID int              `gorm:"not null;index:idx_channel_grant,unique"`                                                  // 渠道模型 ID。
	ChannelModel   *channelModelsV8 `gorm:"foreignKey:ChannelModelID;references:ID;constraint:OnDelete:CASCADE"`                      // 授权引用的渠道模型。
	ChannelKeyID   int              `gorm:"not null;index:idx_channel_grant,unique"`                                                  // 凭据 ID。
	ChannelKey     *channelKeysV11  `gorm:"foreignKey:ChannelKeyID;references:ID;constraint:OnDelete:CASCADE"`                        // 授权引用的凭据。
	Protocols      model.Protocol   `gorm:"not null;default:0"`                                                                       // 版本 11 写入的协议位掩码。
}

func (channelGrantsV11) TableName() string { return "channel_grants" }
