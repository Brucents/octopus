package migrate

import (
	"fmt"
	"strings"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/charmbracelet/log"
	"gorm.io/gorm"
)

func init() {
	RegisterAfterAutoMigration(Migration{
		Version: 14,
		Up:      migrateRepairMissingModelProtocols,
	})
}

const definedProtocolMask = int(model.ProtocolOpenAIChatCompletion | model.ProtocolOpenAIResponse | model.ProtocolAnthropicMessage)

// migrateRepairMissingModelProtocols 修复已错误升级并丢失协议位的渠道模型记录。
// 已存在有效协议的模型保持不变; 协议为 0 时按“渠道显式声明 > 历史授权协议”顺序尝试恢复;
// 原始协议已不可恢复的模型保持 0 并输出诊断告警, 由管理员在渠道编辑页批量修复。
func migrateRepairMissingModelProtocols(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("db is nil")
	}
	if !db.Migrator().HasTable("channel_models") || !hasPhysicalColumn(db, "channel_models", "protocols") {
		return nil
	}

	hasGrantProtocols := db.Migrator().HasTable("channel_grants") && hasPhysicalColumn(db, "channel_grants", "protocols")
	grantProtocolsByModel := make(map[int]int)
	if hasGrantProtocols {
		type grantRow struct {
			ChannelModelID int
			Protocols      int
		}
		grants := make([]grantRow, 0)
		if err := db.Table("channel_grants").Select("channel_model_id, protocols").Find(&grants).Error; err != nil {
			return fmt.Errorf("failed to read channel_grants protocols: %w", err)
		}
		for _, grant := range grants {
			grantProtocolsByModel[grant.ChannelModelID] |= grant.Protocols & definedProtocolMask
		}
	}

	type channelRow struct {
		ID        int
		Name      string
		Protocols int
	}
	channelInfoByID := make(map[int]channelRow)
	if db.Migrator().HasTable("channels") {
		fields := []string{"id", "name"}
		if hasPhysicalColumn(db, "channels", "protocols") {
			fields = append(fields, "protocols")
		}
		channels := make([]channelRow, 0)
		if err := db.Table("channels").Select(fields).Find(&channels).Error; err != nil {
			return fmt.Errorf("failed to read channels: %w", err)
		}
		for _, ch := range channels {
			channelInfoByID[ch.ID] = ch
		}
	}

	type modelRow struct {
		ID        int
		ChannelID int
		Name      string
		Protocols int
	}
	missingModels := make([]modelRow, 0)
	if err := db.Table("channel_models").
		Select("id, channel_id, name, protocols").
		Where("protocols = 0").
		Order("channel_id ASC, id ASC").
		Find(&missingModels).Error; err != nil {
		return fmt.Errorf("failed to read channel_models with missing protocols: %w", err)
	}

	unresolved := make([]string, 0)
	for _, channelModel := range missingModels {
		channelInfo := channelInfoByID[channelModel.ChannelID]
		recovered := channelInfo.Protocols & definedProtocolMask
		if recovered == 0 {
			recovered = grantProtocolsByModel[channelModel.ID] & definedProtocolMask
		}
		if recovered != 0 {
			if err := db.Table("channel_models").Where("id = ?", channelModel.ID).
				Update("protocols", recovered).Error; err != nil {
				return fmt.Errorf("failed to repair channel model %d protocols: %w", channelModel.ID, err)
			}
			continue
		}
		label := fmt.Sprintf("channel#%d/%s(id=%d)", channelModel.ChannelID, channelModel.Name, channelModel.ID)
		if channelInfo.Name != "" {
			label = fmt.Sprintf("%s(id=%d)/%s(id=%d)", channelInfo.Name, channelModel.ChannelID, channelModel.Name, channelModel.ID)
		}
		unresolved = append(unresolved, label)
	}

	if hasGrantProtocols {
		if err := dropColumnIfExists(db, &model.ChannelGrant{}, "channel_grants", "protocols"); err != nil {
			return err
		}
	}

	if len(unresolved) > 0 {
		log.Warnf("检测到 %d 个渠道模型缺少协议配置且无法自动还原，已在分组中标记为不可用，请前往渠道编辑页批量修复: %s",
			len(unresolved), strings.Join(unresolved, ", "))
	}
	return nil
}
