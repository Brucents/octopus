package op

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 渠道拆分为渠道, 凭据, 模型与渠道授权后导出结构变化, 版本随之递增;
// 版本 5 起 api_keys.supported_models 由逗号分隔字符串改为 JSON 数组;
// 版本 6 起协议位由渠道模型持有, 渠道授权只保留模型与凭据的可用关系;
// 版本 7 起包含人工授权排除记录 channel_grant_exclusions, 同时兼容导入版本 6 备份。
const (
	minSupportedDumpVersion = 6
	dbDumpVersion           = 7
)

// DBExportAll 导出完整数据库内容，包括所有统计数据。
func DBExportAll(ctx context.Context) (*model.DBDump, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	conn := db.GetDB().WithContext(ctx)

	d := &model.DBDump{
		Version:    dbDumpVersion,
		ExportedAt: time.Now().UTC(),
	}

	if err := conn.Find(&d.Channels).Error; err != nil {
		return nil, fmt.Errorf("export channels: %w", err)
	}
	if err := conn.Find(&d.Groups).Error; err != nil {
		return nil, fmt.Errorf("export groups: %w", err)
	}
	if err := conn.Find(&d.ChannelKeys).Error; err != nil {
		return nil, fmt.Errorf("export channel_keys: %w", err)
	}
	if err := conn.Find(&d.ChannelModels).Error; err != nil {
		return nil, fmt.Errorf("export channel_models: %w", err)
	}
	if err := conn.Find(&d.ChannelGrants).Error; err != nil {
		return nil, fmt.Errorf("export channel_grants: %w", err)
	}
	if err := conn.Find(&d.ChannelGrantExclusions).Error; err != nil {
		return nil, fmt.Errorf("export channel_grant_exclusions: %w", err)
	}
	if err := conn.Find(&d.GroupItems).Error; err != nil {
		return nil, fmt.Errorf("export group_items: %w", err)
	}
	if err := conn.Find(&d.LLMInfos).Error; err != nil {
		return nil, fmt.Errorf("export llm_infos: %w", err)
	}
	if err := conn.Find(&d.APIKeys).Error; err != nil {
		return nil, fmt.Errorf("export api_keys: %w", err)
	}
	if err := conn.Find(&d.Settings).Error; err != nil {
		return nil, fmt.Errorf("export settings: %w", err)
	}

	if err := conn.Find(&d.StatsTotal).Error; err != nil {
		return nil, fmt.Errorf("export stats_total: %w", err)
	}
	if err := conn.Find(&d.StatsDaily).Error; err != nil {
		return nil, fmt.Errorf("export stats_daily: %w", err)
	}
	if err := conn.Find(&d.StatsHourly).Error; err != nil {
		return nil, fmt.Errorf("export stats_hourly: %w", err)
	}
	if err := conn.Find(&d.StatsAPIKey).Error; err != nil {
		return nil, fmt.Errorf("export stats_api_key: %w", err)
	}

	return d, nil
}

func DBImportIncremental(ctx context.Context, dump *model.DBDump) (*model.DBImportResult, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	if dump == nil {
		return nil, fmt.Errorf("empty dump")
	}

	if dump.Version != 0 && (dump.Version < minSupportedDumpVersion || dump.Version > dbDumpVersion) {
		return nil, fmt.Errorf("unsupported dump version: %d", dump.Version)
	}

	// 导入也是写入边界, 渠道配置、凭据、模型、分组规则与系统设置须与接口提交走同一套规范化与校验。
	channels := slices.Clone(dump.Channels)
	for i := range channels {
		config, err := normalizeChannelConfig(channels[i].ChannelConfig)
		if err != nil {
			return nil, fmt.Errorf("import channel %d: %w", channels[i].ID, err)
		}
		channels[i].ChannelConfig = config
		if channels[i].Revision == 0 {
			channels[i].Revision = 1
		}
	}

	channelKeys := slices.Clone(dump.ChannelKeys)
	for i := range channelKeys {
		channelKeys[i].Name = strings.TrimSpace(channelKeys[i].Name)
		if channelKeys[i].Name == "" {
			return nil, fmt.Errorf("import channel key %d: name is required", channelKeys[i].ID)
		}
		channelKeys[i].Key = strings.TrimSpace(channelKeys[i].Key)
	}

	channelModels := slices.Clone(dump.ChannelModels)
	for i := range channelModels {
		channelModels[i].Name = strings.TrimSpace(channelModels[i].Name)
		if channelModels[i].Name == "" {
			return nil, fmt.Errorf("import channel model %d: name is required", channelModels[i].ID)
		}
		if channelModels[i].Protocols&^definedProtocols != 0 {
			return nil, fmt.Errorf("import channel model %d: protocols %d contains undefined bits", channelModels[i].ID, channelModels[i].Protocols)
		}
	}

	exclusions := make([]model.ChannelGrantExclusion, 0, len(dump.ChannelGrantExclusions))
	for _, exclusion := range dump.ChannelGrantExclusions {
		exclusion.ModelName = strings.TrimSpace(exclusion.ModelName)
		if exclusion.ChannelID <= 0 || exclusion.ChannelKeyID <= 0 || exclusion.ModelName == "" {
			continue
		}
		// 清除源库自增主键, 统一按 (channel_id, channel_key_id, model_name) 唯一索引增量合并。
		exclusion.ID = 0
		exclusions = append(exclusions, exclusion)
	}

	groups := slices.Clone(dump.Groups)
	for i := range groups {
		group := &groups[i]
		group.MatchRules = groupMatchRules(group.MatchRules, group.MatchRegex)
		group.MatchRegex = ""
		model.NormalizeGroupRelayConfig(&group.RelayConfig)
		for index, rule := range group.MatchRules {
			if _, err := compileGroupRule(rule); err != nil {
				return nil, fmt.Errorf("import group %d rule %d: %w", group.ID, index+1, err)
			}
		}
	}

	settings := slices.Clone(dump.Settings)
	for i := range settings {
		if err := settings[i].Validate(); err != nil {
			return nil, fmt.Errorf("import setting %q: %w", settings[i].Key, err)
		}
	}

	conn := db.GetDB().WithContext(ctx)
	res := &model.DBImportResult{RowsAffected: map[string]int64{}}
	err := conn.Transaction(func(tx *gorm.DB) error {
		// 先记录导入前已存在的渠道 ID, 用于后续按目标库最终生效配置规范化模型并推进版本号。
		var existingChannelIDs []int
		if err := tx.Model(&model.Channel{}).Pluck("id", &existingChannelIDs).Error; err != nil {
			return fmt.Errorf("load existing channels: %w", err)
		}
		existingChannelSet := make(map[int]bool, len(existingChannelIDs))
		for _, id := range existingChannelIDs {
			existingChannelSet[id] = true
		}

		// GORM 创建时会用默认值 true 覆盖 false，保留备份中的原值用于恢复禁用状态。
		if n, err := createDoNothing(tx, slices.Clone(channels)); err != nil {
			return fmt.Errorf("import channels: %w", err)
		} else {
			res.RowsAffected["channels"] = n
		}
		// 渠道按主键冲突跳过, 仅覆盖统计与新建渠道的禁用状态; 绝不回退目标库已有的 revision。
		for _, channel := range channels {
			fields := []string{"input_token", "output_token", "input_cost", "output_cost", "wait_time", "request_success", "request_failed"}
			if !existingChannelSet[channel.ID] && !channel.Enabled {
				fields = append(fields, "enabled")
			}
			if err := tx.Model(&model.Channel{}).
				Where("id = ?", channel.ID).
				Select(fields).
				Updates(&channel).Error; err != nil {
				return fmt.Errorf("import channel stats: %w", err)
			}
		}

		// 读取目标库最终生效的渠道协议声明, 按最终生效配置规范化导入的模型协议,
		// 避免主键冲突保留目标库渠道声明而模型被旧备份协议覆盖导致声明与转发冲突。
		var effectiveChannels []model.Channel
		if err := tx.Select("id, protocols").Find(&effectiveChannels).Error; err != nil {
			return fmt.Errorf("load effective channels: %w", err)
		}
		effectiveDeclared := make(map[int]model.Protocol, len(effectiveChannels))
		for _, channel := range effectiveChannels {
			if channel.Protocols != 0 {
				effectiveDeclared[channel.ID] = channel.Protocols
			}
		}
		for i := range channelModels {
			if declared := effectiveDeclared[channelModels[i].ChannelID]; declared != 0 {
				channelModels[i].Protocols = declared
			}
		}

		if n, err := createDoNothing(tx, groups); err != nil {
			return fmt.Errorf("import groups: %w", err)
		} else {
			res.RowsAffected["groups"] = n
		}
		if n, err := createUpsertAll(tx, slices.Clone(channelKeys), []clause.Column{{Name: "id"}}); err != nil {
			return fmt.Errorf("import channel_keys: %w", err)
		} else {
			res.RowsAffected["channel_keys"] = n
		}
		var disabledKeys []int
		for _, key := range channelKeys {
			if !key.Enabled {
				disabledKeys = append(disabledKeys, key.ID)
			}
		}
		for ids := range slices.Chunk(disabledKeys, batchSize) {
			if err := tx.Model(&model.ChannelKey{}).Where("id IN ?", ids).Update("enabled", false).Error; err != nil {
				return fmt.Errorf("restore disabled channel keys: %w", err)
			}
		}
		if n, err := createUpsertAll(tx, channelModels, []clause.Column{{Name: "id"}}); err != nil {
			return fmt.Errorf("import channel_models: %w", err)
		} else {
			res.RowsAffected["channel_models"] = n
		}

		type exclusionKey struct {
			channelID int
			keyID     int
			modelName string
		}
		var effectiveModels []model.ChannelModel
		if err := tx.Select("id, channel_id, name").Find(&effectiveModels).Error; err != nil {
			return fmt.Errorf("load effective channel models: %w", err)
		}
		modelMetaByID := make(map[int]model.ChannelModel, len(effectiveModels))
		for _, channelModel := range effectiveModels {
			modelMetaByID[channelModel.ID] = channelModel
		}

		// 增量导入保留目标库已生效的授权, 避免旧备份中的排除记录覆盖本地已恢复的授权且破坏互斥约束。
		var existingGrants []model.ChannelGrant
		if len(exclusions) > 0 {
			if err := tx.Select("channel_model_id, channel_key_id").Find(&existingGrants).Error; err != nil {
				return fmt.Errorf("load existing channel grants: %w", err)
			}
		}
		existingGrantSet := make(map[exclusionKey]struct{}, len(existingGrants))
		for _, grant := range existingGrants {
			if meta, ok := modelMetaByID[grant.ChannelModelID]; ok {
				existingGrantSet[exclusionKey{channelID: meta.ChannelID, keyID: grant.ChannelKeyID, modelName: meta.Name}] = struct{}{}
			}
		}
		filteredExclusions := make([]model.ChannelGrantExclusion, 0, len(exclusions))
		for _, exclusion := range exclusions {
			if _, granted := existingGrantSet[exclusionKey{
				channelID: exclusion.ChannelID,
				keyID:     exclusion.ChannelKeyID,
				modelName: exclusion.ModelName,
			}]; granted {
				continue
			}
			filteredExclusions = append(filteredExclusions, exclusion)
		}

		// 先合并人工授权排除记录, 再过滤待导入的历史授权, 确保本地及备份中的人工排除优先于历史授权。
		if n, err := createDoNothing(tx, filteredExclusions); err != nil {
			return fmt.Errorf("import channel_grant_exclusions: %w", err)
		} else if len(filteredExclusions) > 0 {
			res.RowsAffected["channel_grant_exclusions"] = n
		}

		var effectiveExclusions []model.ChannelGrantExclusion
		if err := tx.Find(&effectiveExclusions).Error; err != nil {
			return fmt.Errorf("load effective channel grant exclusions: %w", err)
		}
		excludedSet := make(map[exclusionKey]struct{}, len(effectiveExclusions))
		for _, item := range effectiveExclusions {
			excludedSet[exclusionKey{channelID: item.ChannelID, keyID: item.ChannelKeyID, modelName: item.ModelName}] = struct{}{}
		}

		filteredGrants := make([]model.ChannelGrant, 0, len(dump.ChannelGrants))
		touchedExistingChannels := make(map[int]bool)
		for _, key := range channelKeys {
			if existingChannelSet[key.ChannelID] {
				touchedExistingChannels[key.ChannelID] = true
			}
		}
		for _, channelModel := range channelModels {
			if existingChannelSet[channelModel.ChannelID] {
				touchedExistingChannels[channelModel.ChannelID] = true
			}
		}
		for _, exclusion := range filteredExclusions {
			if existingChannelSet[exclusion.ChannelID] {
				touchedExistingChannels[exclusion.ChannelID] = true
			}
		}
		for _, grant := range dump.ChannelGrants {
			meta, ok := modelMetaByID[grant.ChannelModelID]
			if ok {
				if existingChannelSet[meta.ChannelID] {
					touchedExistingChannels[meta.ChannelID] = true
				}
				if _, excluded := excludedSet[exclusionKey{channelID: meta.ChannelID, keyID: grant.ChannelKeyID, modelName: meta.Name}]; excluded {
					continue
				}
			}
			filteredGrants = append(filteredGrants, grant)
		}

		if n, err := createUpsertAll(tx, filteredGrants, []clause.Column{{Name: "id"}}); err != nil {
			return fmt.Errorf("import channel_grants: %w", err)
		} else {
			res.RowsAffected["channel_grants"] = n
		}

		// 若增量导入修改了已有渠道的凭据、模型、授权或排除记录, 推进其 revision 防止过期表单覆写。
		if len(touchedExistingChannels) > 0 {
			touchedIDs := make([]int, 0, len(touchedExistingChannels))
			for id := range touchedExistingChannels {
				touchedIDs = append(touchedIDs, id)
			}
			for ids := range slices.Chunk(touchedIDs, batchSize) {
				if err := tx.Model(&model.Channel{}).Where("id IN ?", ids).
					UpdateColumn("revision", gorm.Expr("revision + 1")).Error; err != nil {
					return fmt.Errorf("bump imported channel revisions: %w", err)
				}
			}
		}

		// 过滤指向已被人工排除而跳过导入的授权的 group_items, 避免外键失败。
		var validGrantIDs []int
		if len(dump.GroupItems) > 0 {
			if err := tx.Model(&model.ChannelGrant{}).Pluck("id", &validGrantIDs).Error; err != nil {
				return fmt.Errorf("load effective channel grants: %w", err)
			}
		}
		validGrantSet := make(map[int]bool, len(validGrantIDs))
		for _, id := range validGrantIDs {
			validGrantSet[id] = true
		}
		filteredGroupItems := make([]model.GroupItem, 0, len(dump.GroupItems))
		for _, item := range dump.GroupItems {
			if validGrantSet[item.ChannelGrantID] {
				filteredGroupItems = append(filteredGroupItems, item)
			}
		}
		if n, err := createDoNothing(tx, filteredGroupItems); err != nil {
			return fmt.Errorf("import group_items: %w", err)
		} else {
			res.RowsAffected["group_items"] = n
		}
		if n, err := createUpsertAll(tx, dump.LLMInfos, []clause.Column{{Name: "name"}}); err != nil {
			return fmt.Errorf("import llm_infos: %w", err)
		} else {
			res.RowsAffected["llm_infos"] = n
		}
		if n, err := createDoNothing(tx, dump.APIKeys); err != nil {
			return fmt.Errorf("import api_keys: %w", err)
		} else {
			res.RowsAffected["api_keys"] = n
		}
		if n, err := createUpsertSettings(tx, settings); err != nil {
			return fmt.Errorf("import settings: %w", err)
		} else {
			res.RowsAffected["settings"] = n
		}

		if n, err := createUpsertAll(tx, dump.StatsTotal, []clause.Column{{Name: "id"}}); err != nil {
			return fmt.Errorf("import stats_total: %w", err)
		} else {
			res.RowsAffected["stats_total"] = n
		}
		if n, err := createUpsertAll(tx, dump.StatsDaily, []clause.Column{{Name: "date"}}); err != nil {
			return fmt.Errorf("import stats_daily: %w", err)
		} else {
			res.RowsAffected["stats_daily"] = n
		}
		if n, err := createUpsertAll(tx, dump.StatsHourly, []clause.Column{{Name: "hour"}}); err != nil {
			return fmt.Errorf("import stats_hourly: %w", err)
		} else {
			res.RowsAffected["stats_hourly"] = n
		}
		if n, err := createUpsertAll(tx, dump.StatsAPIKey, []clause.Column{{Name: "api_key_id"}}); err != nil {
			return fmt.Errorf("import stats_api_key: %w", err)
		} else {
			res.RowsAffected["stats_api_key"] = n
		}

		return syncAutomaticGroups(tx)
	})
	if err != nil {
		return nil, err
	}
	refreshCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return res, refreshCaches(refreshCtx)
}

// batchSize 控制每次 INSERT 的最大行数。
// 单行字段数较多（如 stats_hourly 含 9 个字段），若一次插入过多行会超过数据库绑定参数上限（SQLite/PostgreSQL 为 65535），按行数分批写入可规避该限制。
const batchSize = 2000

func createDoNothing[T any](tx *gorm.DB, rows []T) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, batchSize)
	return result.RowsAffected, result.Error
}

func createUpsertAll[T any](tx *gorm.DB, rows []T, columns []clause.Column) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	result := tx.Clauses(clause.OnConflict{
		Columns:   columns,
		UpdateAll: true,
	}).CreateInBatches(&rows, batchSize)
	return result.RowsAffected, result.Error
}

func createUpsertSettings(tx *gorm.DB, rows []model.Setting) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&rows)
	return result.RowsAffected, result.Error
}
