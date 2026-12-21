package op

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/cache"
	"gorm.io/gorm"
)

var (
	// 渠道和分组共享成员表，串行处理配置写入及提交后的缓存发布，避免相互覆盖。
	groupWriteMu   sync.Mutex
	groupConfigSeq atomic.Uint64                     // 单调递增的分组配置版本，标识最新内存快照。
	groupCache     = cache.New[int, model.Group](16) // 按主键保存完整分组配置。
	groupNameIndex = cache.New[string, int](16)      // 客户端模型名对应的分组主键。
)

func nextGroupConfigVersion() uint64 {
	return groupConfigSeq.Add(1)
}

// GroupList 返回缓存中的全部分组, 成员已补齐界面展示所需的名称与可用性, 按名称定序。
// 不含实时路由状态: 路由状态由 Relay 持有, 而 Relay 依赖本包, 故由处理器在返回前补齐。
// 定序是为 API Key 面板的模型选择器: 那里没有排序开关, 而缓存遍历顺序随机;
// 分组页自带升降序开关, 会按开关重排, 不依赖此顺序。
func GroupList() []model.Group {
	groups := make([]model.Group, 0, groupCache.Len())
	for _, group := range groupCache.GetAll() {
		groups = append(groups, groupSnapshot(group))
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups
}

// GroupGet 返回指定分组的读取副本, 成员已补齐界面展示所需的名称与可用性。
// 不含实时路由状态: 与 GroupList 同理, 由处理器在返回前补齐。
func GroupGet(id int) (model.Group, error) {
	group, ok := groupCache.Get(id)
	if !ok {
		return model.Group{}, fmt.Errorf("group not found")
	}
	return groupSnapshot(group), nil
}

// GroupListModel 返回缓存中的全部分组模型名, 按名称定序。
// 两个消费方都不提供排序开关: /v1/models 由第三方客户端直接展示, API Key 面板按返回顺序列出可用模型,
// 而缓存遍历顺序随机, 故顺序须由此处定稿。
func GroupListModel() []string {
	models := make([]string, 0, groupCache.Len())
	for _, group := range groupCache.GetAll() {
		models = append(models, group.Name)
	}
	sort.Strings(models)
	return models
}

// GroupGetByName 返回客户端模型名称对应的分组配置, 供转发选路使用。
// 不可用成员保留节点位置，由 Relay 过滤，手动模式仍可定位其余存活凭据。
func GroupGetByName(name string) (model.Group, error) {
	groupID, ok := groupNameIndex.Get(name)
	if !ok {
		return model.Group{}, fmt.Errorf("group not found")
	}
	group, ok := groupCache.Get(groupID)
	if !ok {
		return model.Group{}, fmt.Errorf("group not found")
	}
	// 转发只使用已同步的成员，避免每次请求复制规则中的渠道与 Key 列表。
	group.MatchRules = nil
	group.ExcludedGrantIDs = nil
	group = groupSnapshot(group)
	return group, nil
}

// GroupCreate 合并手动成员和保存时仍匹配的授权，再一起落库。
func GroupCreate(req *model.GroupCreateRequest, ctx context.Context) (*model.Group, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("group name is required")
	}
	group := model.Group{
		Name:             name,
		MatchRules:       groupMatchRules(req.MatchRules, req.MatchRegex),
		ExcludedGrantIDs: req.ExcludedGrantIDs,
		Mode:             req.Mode,
		KeyStrategy:      req.KeyStrategy,
		RelayConfig:      req.RelayConfig,
	}
	if group.Mode == "" {
		group.Mode = model.GroupModeManual
	}
	if group.KeyStrategy == "" {
		group.KeyStrategy = model.GroupKeyStrategyPriority
	}
	model.NormalizeGroupRelayConfig(&group.RelayConfig)
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := resolveGroupMembers(tx, &group, &req.Items, false, nil); err != nil {
			return err
		}
		return tx.Session(&gorm.Session{CreateBatchSize: batchSize}).Create(&group).Error
	})
	if err != nil {
		return nil, err
	}
	group.ConfigVersion = nextGroupConfigVersion()
	groupCache.Set(group.ID, group)
	groupNameIndex.Set(group.Name, group.ID)
	snapshot := groupSnapshot(group)
	return &snapshot, nil
}

// GroupUpdate 规则、成员和当前选择在同一事务中更新。
func GroupUpdate(id int, req *model.GroupUpdateRequest, ctx context.Context) (*model.Group, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	oldGroup, ok := groupCache.Get(id)
	if !ok {
		return nil, fmt.Errorf("group not found")
	}
	group := oldGroup
	var fields []string
	if req.Name != nil {
		group.Name = strings.TrimSpace(*req.Name)
		if group.Name == "" {
			return nil, fmt.Errorf("group name is required")
		}
		fields = append(fields, "name")
	}
	if req.Mode != nil {
		group.Mode = *req.Mode
		fields = append(fields, "mode")
	}
	if req.KeyStrategy != nil {
		group.KeyStrategy = *req.KeyStrategy
		if group.KeyStrategy == "" {
			group.KeyStrategy = model.GroupKeyStrategyPriority
		}
		fields = append(fields, "key_strategy")
	}
	if req.RelayConfig != nil {
		group.RelayConfig = *req.RelayConfig
		model.NormalizeGroupRelayConfig(&group.RelayConfig)
		fields = append(fields, "relay_config")
	}
	if req.MatchRules != nil {
		group.MatchRules = groupMatchRules(*req.MatchRules, "")
	} else if req.MatchRegex != nil {
		group.MatchRules = groupMatchRules(nil, *req.MatchRegex)
	}
	if req.ExcludedGrantIDs != nil {
		group.ExcludedGrantIDs = *req.ExcludedGrantIDs
	}
	rulesChanged := req.MatchRules != nil || req.MatchRegex != nil
	if rulesChanged {
		fields = append(fields, "match_rules")
	}
	// 卡片只提交要移除的成员 ID。按锁内的最新成员计算差集，删除重试也不会影响后来重新加入的同名成员。
	requested := req.Items
	if req.RemoveItemID != nil || req.RemoveItemIDs != nil {
		if req.RemoveItemID != nil && req.RemoveItemIDs != nil {
			return nil, fmt.Errorf("remove_item_ids cannot be combined with remove_item_id")
		}
		field := "remove_item_ids"
		removeIDs := req.RemoveItemIDs
		if req.RemoveItemID != nil {
			field, removeIDs = "remove_item_id", []int{*req.RemoveItemID}
		}
		if requested != nil || req.ExcludedGrantIDs != nil {
			return nil, fmt.Errorf("%s cannot be combined with items or excluded_grant_ids", field)
		}
		removed := make(map[int]bool, len(removeIDs))
		for _, itemID := range removeIDs {
			if itemID <= 0 {
				return nil, fmt.Errorf("%s must contain positive item IDs", field)
			}
			removed[itemID] = true
		}
		kept := make([]model.GroupItemInput, 0, len(group.Items))
		for _, item := range group.Items {
			if !removed[item.ID] {
				kept = append(kept, model.GroupItemInput{ChannelGrantID: item.ChannelGrantID})
			}
		}
		requested = &kept
	}
	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if rulesChanged || requested != nil || req.ExcludedGrantIDs != nil {
			if err := resolveGroupMembers(tx, &group, requested, req.ExcludedGrantIDs == nil, nil); err != nil {
				return err
			}
			if err := syncGroupItems(tx, &group, oldGroup.Items); err != nil {
				return err
			}
			if !slices.Equal(group.ExcludedGrantIDs, oldGroup.ExcludedGrantIDs) {
				fields = append(fields, "excluded_grant_ids")
			}
		}
		// 先确定最终成员，才能检验手动指定的当前成员。
		if req.ActiveItemID != nil {
			if *req.ActiveItemID != 0 && !slices.ContainsFunc(group.Items, func(item model.GroupItem) bool { return item.ID == *req.ActiveItemID }) {
				return fmt.Errorf("group item not found")
			}
			group.ActiveItemID = *req.ActiveItemID
		}
		if group.ActiveItemID != oldGroup.ActiveItemID {
			fields = append(fields, "active_item_id")
		}
		if len(fields) > 0 {
			if err := tx.Model(&model.Group{}).Where("id = ?", id).Select(fields).Updates(&group).Error; err != nil {
				return fmt.Errorf("failed to update group: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	group.ConfigVersion = nextGroupConfigVersion()
	groupCache.Set(group.ID, group)
	groupNameIndex.Set(group.Name, group.ID)
	if oldGroup.Name != group.Name {
		groupNameIndex.Del(oldGroup.Name)
	}
	snapshot := groupSnapshot(group)
	return &snapshot, nil
}

// 按授权主键保留已有成员的 ID，重排或切换来源时不会重置路由状态。
func syncGroupItems(tx *gorm.DB, group *model.Group, previous []model.GroupItem) error {
	existing := make(map[int]model.GroupItem, len(previous))
	activeModelID := 0
	for _, item := range previous {
		existing[item.ChannelGrantID] = item
		if item.ID == group.ActiveItemID {
			activeModelID = item.ChannelModelID
			if activeModelID == 0 {
				var modelIDs []int
				if err := tx.Model(&model.ChannelGrant{}).Where("id = ?", item.ChannelGrantID).Pluck("channel_model_id", &modelIDs).Error; err != nil {
					return fmt.Errorf("failed to load active node: %w", err)
				}
				if len(modelIDs) > 0 {
					activeModelID = modelIDs[0]
				}
			}
		}
	}
	var added []*model.GroupItem
	for i := range group.Items {
		item := &group.Items[i]
		current, ok := existing[item.ChannelGrantID]
		if !ok {
			added = append(added, item)
			continue
		}
		delete(existing, item.ChannelGrantID)
		item.ID = current.ID
		if current.Priority != item.Priority || current.Automatic != item.Automatic {
			if err := tx.Model(item).Select("priority", "automatic").Updates(item).Error; err != nil {
				return fmt.Errorf("failed to update group item: %w", err)
			}
		}
	}
	if len(added) > 0 {
		if err := tx.CreateInBatches(added, batchSize).Error; err != nil {
			return fmt.Errorf("failed to add group items: %w", err)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	deleted := make([]int, 0, len(existing))
	for _, item := range existing {
		deleted = append(deleted, item.ID)
		if item.ID == group.ActiveItemID {
			group.ActiveItemID = 0
		}
	}
	if group.ActiveItemID == 0 && activeModelID != 0 && group.Mode != model.GroupModeFailover {
		grantIDs := make([]int, 0, len(group.Items))
		for _, item := range group.Items {
			grantIDs = append(grantIDs, item.ChannelGrantID)
		}
		var grants []model.ChannelGrant
		if len(grantIDs) > 0 {
			if err := tx.Where("id IN ? AND channel_model_id = ?", grantIDs, activeModelID).Find(&grants).Error; err != nil {
				return fmt.Errorf("failed to load active node members: %w", err)
			}
		}
		for _, item := range group.Items {
			if slices.ContainsFunc(grants, func(grant model.ChannelGrant) bool { return grant.ID == item.ChannelGrantID }) {
				group.ActiveItemID = item.ID
				break
			}
		}
	}
	if err := tx.Delete(&model.GroupItem{}, deleted).Error; err != nil {
		return fmt.Errorf("failed to delete group items: %w", err)
	}
	return nil
}

// GroupDel 删除分组及其成员，成员删除不会影响被其他分组引用的渠道授权。
func GroupDel(id int, ctx context.Context) error {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	group, ok := groupCache.Get(id)
	if !ok {
		return fmt.Errorf("group not found")
	}
	if err := db.GetDB().WithContext(ctx).Delete(&model.Group{}, id).Error; err != nil {
		return fmt.Errorf("failed to delete group: %w", err)
	}
	groupCache.Del(id)
	groupNameIndex.Del(group.Name)
	return nil
}

// groupRefreshCache 从数据库刷新完整分组缓存和名称索引。
// 缓存只存库内行, 成员的名称与可用性在读取时由 groupSnapshot 现算: 它们随渠道与凭据变化,
// 存进缓存就得在每次渠道改动后跟着刷新一遍。
func groupRefreshCache(ctx context.Context) error {
	groups := []model.Group{}
	if err := db.GetDB().WithContext(ctx).
		Preload("Items").
		Find(&groups).Error; err != nil {
		return err
	}
	// 渠道更新也会刷新分组，先覆盖仍存在的配置，避免转发期间出现短暂的空索引。
	oldGroups := groupCache.GetAll()
	oldNames := groupNameIndex.GetAll()
	version := nextGroupConfigVersion()
	for _, group := range groups {
		sortGroupItems(group.Items)
		group.ConfigVersion = version
		groupCache.Set(group.ID, group)
		groupNameIndex.Set(group.Name, group.ID)
		delete(oldGroups, group.ID)
		delete(oldNames, group.Name)
	}
	for name := range oldNames {
		groupNameIndex.Del(name)
	}
	for id := range oldGroups {
		groupCache.Del(id)
	}
	return nil
}

// sortGroupItems 按优先级和主键生成稳定的成员顺序。
func sortGroupItems(items []model.GroupItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		return items[i].ID < items[j].ID
	})
}

// groupSnapshot 为成员补齐授权两侧的名称, 所属渠道与可用性。
// 可用性在此一次定稿: 渠道与凭据均启用且模型, 凭据均存在时可转发, 否则仍列出该成员但标记不可用,
// 由此界面无需再按渠道列表回查, 也不会出现前后端各判一套的分歧。
func groupSnapshot(group model.Group) model.Group {
	if group.KeyStrategy == "" {
		group.KeyStrategy = model.GroupKeyStrategyPriority
	}
	model.NormalizeGroupRelayConfig(&group.RelayConfig)
	group.MatchRules = append([]model.GroupMatchRule{}, group.MatchRules...)
	for i := range group.MatchRules {
		rule := &group.MatchRules[i]
		rule.ChannelIDs = append([]int{}, rule.ChannelIDs...)
		rule.KeyIDs = append([]int{}, rule.KeyIDs...)
	}
	group.ExcludedGrantIDs = append([]int{}, group.ExcludedGrantIDs...)
	// 成员恒为数组: 读取侧承诺该字段不为 null, 空分组也要给出空数组。
	group.Items = append(make([]model.GroupItem, 0, len(group.Items)), group.Items...)
	for i := range group.Items {
		group.Items[i].Available = false
		grant, ok := channelGrantCache.Get(group.Items[i].ChannelGrantID)
		if !ok {
			continue
		}
		group.Items[i].ChannelModelID = grant.ChannelModelID
		group.Items[i].ChannelKeyID = grant.ChannelKeyID
		channelModel, modelOK := channelModelCache.Get(grant.ChannelModelID)
		channelKey, keyOK := channelKeyCache.Get(grant.ChannelKeyID)
		if !modelOK || !keyOK || channelModel.ChannelID != channelKey.ChannelID {
			continue
		}
		group.Items[i].Protocols = channelModel.Protocols
		group.Items[i].ChannelID = channelModel.ChannelID
		group.Items[i].ModelName = channelModel.Name
		group.Items[i].KeyName = channelKey.Name
		channel, channelOK := channelCache.Get(channelModel.ChannelID)
		if !channelOK {
			continue
		}
		group.Items[i].ChannelName = channel.Name
		group.Items[i].Available = channel.Enabled && channelKey.Enabled && channelModel.Protocols != 0
	}
	return group
}
