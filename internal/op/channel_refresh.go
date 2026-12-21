package op

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
)

// 渠道模型刷新完成后通知外部刷新依赖授权与分组的数据, 由服务层注册具体回调。
var channelModelsRefreshedHook func()

var errStaleChannelRefresh = errors.New("channel configuration revision changed during refresh")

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

// ApplyChannelModelRefresh 把一次定时拉取的模型结果合并进渠道: 新增缺失模型与未排除的授权。
// 拉取发生在锁外, 应用前校验渠道配置版本号、配置快照与凭据值, 避免把过期结果写入刚编辑过的渠道。
// 协议优先级: 渠道显式声明 > 模型已有协议配置 > 新增模型自动探测结果。
// 与界面手动探测一致只合并不删除, 手动撤销的授权通过 channel_grant_exclusions 跳过。
func ApplyChannelModelRefresh(ctx context.Context, channelID int, expectedRevision uint64, config model.ChannelConfig, updates []ChannelKeyModelUpdate) ([]string, bool, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()

	channel, ok := channelCache.Get(channelID)
	if !ok || channel.Revision != expectedRevision || !reflect.DeepEqual(channel.ChannelConfig, config) {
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
	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Channel
		if err := tx.Select("id, revision, protocols").First(&current, channelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errStaleChannelRefresh
			}
			return fmt.Errorf("failed to load channel revision: %w", err)
		}
		if current.Revision != expectedRevision {
			return errStaleChannelRefresh
		}

		var err error
		newModels, changed, err = mergeChannelModels(tx, channelID, current.Protocols, validUpdates)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		bump := tx.Model(&model.Channel{}).
			Where("id = ? AND revision = ?", channelID, expectedRevision).
			UpdateColumn("revision", gorm.Expr("revision + 1"))
		if bump.Error != nil {
			return fmt.Errorf("failed to update channel revision: %w", bump.Error)
		}
		if bump.RowsAffected == 0 {
			return errStaleChannelRefresh
		}
		return syncAutomaticGroups(tx)
	})
	if errors.Is(err, errStaleChannelRefresh) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return nil, false, nil
	}

	channelStatsNeedUpdateLock.Lock()
	if cached, ok := channelCache.Get(channelID); ok {
		cached.Revision = expectedRevision + 1
		channelCache.Set(channelID, cached)
	}
	channelStatsNeedUpdateLock.Unlock()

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
	declared &= definedProtocols

	var existingModels []model.ChannelModel
	if err := tx.Where("channel_id = ?", channelID).Find(&existingModels).Error; err != nil {
		return nil, false, fmt.Errorf("failed to load channel models: %w", err)
	}
	modelByName := make(map[string]model.ChannelModel, len(existingModels))
	for _, channelModel := range existingModels {
		modelByName[channelModel.Name] = channelModel
	}

	type exclusionKey struct {
		keyID     int
		modelName string
	}
	var exclusions []model.ChannelGrantExclusion
	if err := tx.Where("channel_id = ?", channelID).Find(&exclusions).Error; err != nil {
		return nil, false, fmt.Errorf("failed to load channel grant exclusions: %w", err)
	}
	excluded := make(map[exclusionKey]struct{}, len(exclusions))
	for _, item := range exclusions {
		excluded[exclusionKey{keyID: item.ChannelKeyID, modelName: item.ModelName}] = struct{}{}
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

		// 先在凭据维度规范化模型名、过滤空白项并去重, 同名项合并本次探测到的协议位。
		dedupOrder := make([]string, 0, len(update.Models))
		dedupProtocols := make(map[string]model.Protocol, len(update.Models))
		for _, fetched := range update.Models {
			name := strings.TrimSpace(fetched.Name)
			protocols := fetched.Protocols & definedProtocols
			if name == "" || protocols == 0 {
				continue
			}
			if _, ok := dedupProtocols[name]; !ok {
				dedupOrder = append(dedupOrder, name)
			}
			dedupProtocols[name] |= protocols
		}

		for _, name := range dedupOrder {
			fetchedProtocols := dedupProtocols[name]
			_, isExcluded := excluded[exclusionKey{keyID: update.KeyID, modelName: name}]

			channelModel, exists := modelByName[name]
			if !exists {
				// 已被该凭据人工排除且渠道内尚不存在该模型时, 不为此创建无授权的孤立模型。
				if isExcluded {
					continue
				}
				protocols := fetchedProtocols
				if declared != 0 {
					protocols = declared
				}
				channelModel = model.ChannelModel{
					ChannelID: channelID,
					Name:      name,
					Protocols: protocols,
				}
				if err := tx.Create(&channelModel).Error; err != nil {
					return nil, false, fmt.Errorf("failed to create channel model: %w", err)
				}
				modelByName[name] = channelModel
				newModels = append(newModels, name)
				changed = true
			} else if declared != 0 && channelModel.Protocols != declared {
				// 协议优先级: 渠道显式声明 > 模型已有协议配置 > 新增模型自动探测结果。
				// 自动模式(declared == 0)下保留已有模型协议, 不再做无条件并集。
				if err := tx.Model(&model.ChannelModel{}).Where("id = ?", channelModel.ID).
					Update("protocols", declared).Error; err != nil {
					return nil, false, fmt.Errorf("failed to update channel model: %w", err)
				}
				channelModel.Protocols = declared
				modelByName[name] = channelModel
				changed = true
			}

			if isExcluded {
				continue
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
