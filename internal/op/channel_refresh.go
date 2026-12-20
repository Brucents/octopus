package op

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
)

// 渠道模型刷新完成后通知外部刷新依赖授权与分组的数据, 由服务层注册具体回调。
var channelModelsRefreshedHook func()

// SetChannelModelsRefreshedHook 设置定时刷新模型后触发的通知回调。
func SetChannelModelsRefreshedHook(hook func()) {
	channelModelsRefreshedHook = hook
}

func notifyChannelModelsRefreshed() {
	if channelModelsRefreshedHook != nil {
		channelModelsRefreshedHook()
	}
}

// 定时刷新时单个凭据拉取到的模型结果。
type ChannelKeyModelUpdate struct {
	KeyID  int                       // 拉取时使用的凭据主键。
	Key    string                    // 拉取时使用的凭据值, 应用前据此确认凭据未被修改。
	Models []model.ChannelFetchModel // 上游返回且通过过滤的模型及协议位。
}

// ApplyChannelModelRefresh 把一次定时拉取的模型结果合并进渠道: 新增缺失模型与授权, 更新已有模型协议位。
// 拉取发生在锁外, 应用前重新核对渠道配置与凭据仍与快照一致, 避免把过期结果写入刚编辑过的渠道。
// 与界面手动探测一致只合并不删除, 手动保留的模型与授权不会被上游列表变动抹掉。
func ApplyChannelModelRefresh(ctx context.Context, channelID int, config model.ChannelConfig, updates []ChannelKeyModelUpdate) ([]string, bool, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()

	channel, ok := channelCache.Get(channelID)
	if !ok || !reflect.DeepEqual(channel.ChannelConfig, config) {
		return nil, false, nil
	}

	validUpdates := make([]ChannelKeyModelUpdate, 0, len(updates))
	for _, update := range updates {
		if len(update.Models) == 0 {
			continue
		}
		key, ok := channelKeyCache.Get(update.KeyID)
		if !ok || key.ChannelID != channelID || !key.Enabled || key.Key != update.Key {
			continue
		}
		validUpdates = append(validUpdates, update)
	}
	if len(validUpdates) == 0 {
		return nil, false, nil
	}

	var newModels []string
	changed := false
	if err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		newModels, changed, err = mergeChannelModels(tx, channelID, channel.Protocols, validUpdates)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return syncAutomaticGroups(tx)
	}); err != nil {
		return nil, false, err
	}
	if !changed {
		return nil, false, nil
	}

	// 事务已提交, 缓存刷新使用独立上下文, 避免调用方取消导致内存与库内不一致。
	refreshCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := reloadChannelChildren(refreshCtx, channelID); err != nil {
		return newModels, true, err
	}
	if err := groupRefreshCache(refreshCtx); err != nil {
		return newModels, true, fmt.Errorf("failed to refresh groups: %w", err)
	}
	notifyChannelModelsRefreshed()
	return newModels, true, nil
}

func mergeChannelModels(tx *gorm.DB, channelID int, declared model.Protocol, updates []ChannelKeyModelUpdate) ([]string, bool, error) {
	var existingModels []model.ChannelModel
	if err := tx.Where("channel_id = ?", channelID).Find(&existingModels).Error; err != nil {
		return nil, false, fmt.Errorf("failed to load channel models: %w", err)
	}
	modelByName := make(map[string]model.ChannelModel, len(existingModels))
	for _, channelModel := range existingModels {
		modelByName[channelModel.Name] = channelModel
	}

	var newModels []string
	changed := false
	for _, update := range updates {
		var existingGrants []model.ChannelGrant
		if err := tx.Where("channel_key_id = ?", update.KeyID).Find(&existingGrants).Error; err != nil {
			return nil, false, fmt.Errorf("failed to load channel grants: %w", err)
		}
		grantByModelID := make(map[int]model.ChannelGrant, len(existingGrants))
		for _, grant := range existingGrants {
			grantByModelID[grant.ChannelModelID] = grant
		}

		for _, fetched := range update.Models {
			if fetched.Protocols == 0 {
				continue
			}
			// 渠道声明了上游协议时以声明为准, 已有模型也统一改回声明值; 未声明时只做并集, 保留用户手动勾选的位。
			protocols := fetched.Protocols
			if declared != 0 {
				protocols = declared
			}
			channelModel, ok := modelByName[fetched.Name]
			if !ok {
				channelModel = model.ChannelModel{
					ChannelID: channelID,
					Name:      fetched.Name,
					Protocols: protocols,
				}
				if err := tx.Create(&channelModel).Error; err != nil {
					return nil, false, fmt.Errorf("failed to create channel model: %w", err)
				}
				modelByName[fetched.Name] = channelModel
				newModels = append(newModels, fetched.Name)
				changed = true
			} else {
				merged := channelModel.Protocols | protocols
				if declared != 0 {
					merged = declared
				}
				if merged != channelModel.Protocols {
					if err := tx.Model(&model.ChannelModel{}).Where("id = ?", channelModel.ID).
						Update("protocols", merged).Error; err != nil {
						return nil, false, fmt.Errorf("failed to update channel model: %w", err)
					}
					channelModel.Protocols = merged
					modelByName[fetched.Name] = channelModel
					changed = true
				}
			}

			if _, ok := grantByModelID[channelModel.ID]; ok {
				continue
			}
			grant := model.ChannelGrant{
				ChannelModelID: channelModel.ID,
				ChannelKeyID:   update.KeyID,
			}
			if err := tx.Create(&grant).Error; err != nil {
				return nil, false, fmt.Errorf("failed to create channel grant: %w", err)
			}
			grantByModelID[channelModel.ID] = grant
			changed = true
		}
	}
	return newModels, changed, nil
}
