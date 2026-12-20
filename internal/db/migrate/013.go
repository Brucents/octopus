package migrate

import (
	"fmt"

	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
)

func init() {
	RegisterAfterAutoMigration(Migration{
		Version: 13,
		Up:      migrateGrantProtocolsToModels,
	})
}

// migrateGrantProtocolsToModels 把渠道授权上的协议位归并到所属渠道模型。
// 旧库每条授权各存一份协议; 协议是渠道与模型的属性, 迁移后授权不再保留该列。
// 新库的 channel_grants 没有 protocols 列, 直接跳过; 旧库按模型取并集回填, 无协议记录的模型补默认 Responses 协议。
func migrateGrantProtocolsToModels(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("db is nil")
	}
	if !db.Migrator().HasTable("channel_models") || !db.Migrator().HasTable("channel_grants") {
		return nil
	}
	if !hasPhysicalColumn(db, "channel_grants", "protocols") {
		return nil
	}

	type grantRow struct {
		ChannelModelID int
		Protocols      int
	}
	grants := make([]grantRow, 0)
	if err := db.Table("channel_grants").Select("channel_model_id, protocols").Find(&grants).Error; err != nil {
		return fmt.Errorf("failed to read channel_grants protocols: %w", err)
	}
	protocolsByModel := make(map[int]int)
	for _, grant := range grants {
		protocolsByModel[grant.ChannelModelID] |= grant.Protocols
	}

	type modelRow struct {
		ID int
	}
	models := make([]modelRow, 0)
	if err := db.Table("channel_models").Select("id").Find(&models).Error; err != nil {
		return fmt.Errorf("failed to read channel_models: %w", err)
	}
	for _, channelModel := range models {
		protocols := protocolsByModel[channelModel.ID]
		if protocols == 0 {
			protocols = int(model.ProtocolOpenAIResponse)
		}
		if err := db.Table("channel_models").Where("id = ?", channelModel.ID).
			Update("protocols", protocols).Error; err != nil {
			return fmt.Errorf("failed to update channel model %d protocols: %w", channelModel.ID, err)
		}
	}
	return dropColumnIfExists(db, &model.ChannelGrant{}, "channel_grants", "protocols")
}
