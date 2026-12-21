package op

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/cache"
	"github.com/bestruirui/octopus/internal/utils/xstrings"
	"github.com/charmbracelet/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	channelCache      = cache.New[int, model.Channel](16)      // 渠道配置的进程内副本。
	channelKeyCache   = cache.New[int, model.ChannelKey](16)   // 渠道凭据的进程内副本。
	channelModelCache = cache.New[int, model.ChannelModel](16) // 渠道模型的进程内副本。
	channelGrantCache = cache.New[int, model.ChannelGrant](16) // 渠道授权的进程内副本。
)

// 已定义的全部协议位, 用于校验提交的协议掩码。
const definedProtocols = model.ProtocolOpenAIChatCompletion | model.ProtocolOpenAIResponse | model.ProtocolAnthropicMessage

var (
	// ErrChannelNotFound 表示目标渠道不存在或已被删除。
	ErrChannelNotFound = errors.New("channel not found")
	// ErrChannelRevisionConflict 表示提交的配置版本号已过期, 需重新加载最新配置。
	ErrChannelRevisionConflict = errors.New("channel configuration has changed, please reload and save again")
)

// ChannelDetailGet 返回指定渠道的完整配置, 供编辑表单读取。
func ChannelDetailGet(id int) (model.ChannelDetail, error) {
	channel, ok := channelCache.Get(id)
	if !ok {
		return model.ChannelDetail{}, ErrChannelNotFound
	}
	return channelDetail(channel), nil
}

// ChannelStatsList 返回全部渠道及其模型的累计统计, 自带名称与启停状态, 同时充当列表页的渠道列表。
// 不带整份配置: 路径, 代理与凭据明文只在编辑时用得上, 由 ChannelDetailGet 按主键单独给出。
func ChannelStatsList() []model.ChannelStats {
	modelsByChannel := make(map[int][]model.ChannelModelStats, channelCache.Len())
	for _, channelModel := range channelModelCache.GetAll() {
		modelsByChannel[channelModel.ChannelID] = append(modelsByChannel[channelModel.ChannelID], model.ChannelModelStats{
			ModelID:      channelModel.ID,
			ModelName:    channelModel.Name,
			StatsMetrics: channelModel.StatsMetrics,
		})
	}
	stats := make([]model.ChannelStats, 0, channelCache.Len())
	for _, channel := range channelCache.GetAll() {
		models := modelsByChannel[channel.ID]
		if models == nil {
			models = []model.ChannelModelStats{}
		}
		stats = append(stats, model.ChannelStats{
			ChannelID:    channel.ID,
			ChannelName:  channel.Name,
			Enabled:      channel.Enabled,
			Models:       models,
			StatsMetrics: channel.StatsMetrics,
		})
	}
	return stats
}

// ChannelCreate 创建渠道及其凭据, 模型与授权, 返回创建后的完整配置。
// 三者在同一事务内落库: 授权按名称引用两侧, 待凭据与模型拿到主键后由 syncChannelGrants 解析,
// 由此建一个带授权的渠道只需一趟请求。
func ChannelCreate(detail *model.ChannelDetail, ctx context.Context) (*model.ChannelDetail, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	if err := normalizeChannelDetail(detail); err != nil {
		return nil, err
	}

	channel := model.Channel{Revision: 1, ChannelConfig: detail.ChannelConfig}
	if err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&channel).Error; err != nil {
			return fmt.Errorf("failed to create channel: %w", err)
		}
		// GORM 在 Create 时会把 false 替换成列默认值 true，须在同步前写回显式的禁用状态。
		if !detail.Enabled {
			if err := tx.Model(&channel).Update("enabled", false).Error; err != nil {
				return err
			}
		}
		return syncChannelChildren(tx, channel.ID, detail)
	}); err != nil {
		return nil, err
	}

	channelCache.Set(channel.ID, channel)
	return refreshChannelRoutes(channel)
}

// ChannelUpdate 按提交的完整配置整体替换渠道及其凭据, 模型与授权, 返回刷新后的配置。
// 提交即全量而非按字段比对增量: 渠道是人工编辑的十几个字段, 表单本就一次给出完整配置,
// 未列出的凭据与模型会被删除并级联删除其授权。
// 通过 channels.revision 乐观锁阻止过期表单静默覆盖后台刷新或其他会话的配置变更。
func ChannelUpdate(detail *model.ChannelDetail, ctx context.Context) (*model.ChannelDetail, error) {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	if _, ok := channelCache.Get(detail.ID); !ok {
		return nil, ErrChannelNotFound
	}
	if err := normalizeChannelDetail(detail); err != nil {
		return nil, err
	}

	var nextRevision uint64
	if err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		bump := tx.Model(&model.Channel{}).
			Where("id = ? AND revision = ?", detail.ID, detail.Revision).
			UpdateColumn("revision", gorm.Expr("revision + 1"))
		if bump.Error != nil {
			return fmt.Errorf("failed to update channel revision: %w", bump.Error)
		}
		if bump.RowsAffected == 0 {
			var count int64
			if err := tx.Model(&model.Channel{}).Where("id = ?", detail.ID).Count(&count).Error; err != nil {
				return fmt.Errorf("failed to check channel existence: %w", err)
			}
			if count == 0 {
				return ErrChannelNotFound
			}
			return ErrChannelRevisionConflict
		}
		nextRevision = detail.Revision + 1

		// 逐列点名而不整行覆盖: 全量提交下 enabled 置假与被清空的可选字段都必须落库, 按零值跳过会写不进去;
		// 而统计列由转发累加, 不在提交范围内, 整行覆盖会把它抹回提交时的旧值。
		if err := tx.Model(&model.Channel{}).Where("id = ?", detail.ID).
			Select("name", "dialect", "protocols", "enabled", "base_url",
				"openai_chat_completion_path", "openai_response_path", "anthropic_message_path",
				"proxy", "channel_proxy", "custom_header", "param_override", "match_regex").
			Updates(&model.Channel{ChannelConfig: detail.ChannelConfig}).Error; err != nil {
			return fmt.Errorf("failed to update channel: %w", err)
		}
		return syncChannelChildren(tx, detail.ID, detail)
	}); err != nil {
		return nil, err
	}

	// 缓存条目由提交的配置重建, 统计从原条目搬过来: 它含本轮尚未落库的累加, 比库内的行更新。
	channelStatsNeedUpdateLock.Lock()
	channel := model.Channel{ID: detail.ID, Revision: nextRevision, ChannelConfig: detail.ChannelConfig}
	if cached, ok := channelCache.Get(detail.ID); ok {
		channel.StatsMetrics = cached.StatsMetrics
	}
	channelCache.Set(detail.ID, channel)
	channelStatsNeedUpdateLock.Unlock()

	return refreshChannelRoutes(channel)
}

// 渠道事务已提交，即使请求断开也要把授权和同步后的分组一起刷新。
func refreshChannelRoutes(channel model.Channel) (*model.ChannelDetail, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := reloadChannelChildren(ctx, channel.ID); err != nil {
		return nil, err
	}
	if err := groupRefreshCache(ctx); err != nil {
		return nil, fmt.Errorf("failed to refresh groups: %w", err)
	}
	updated := channelDetail(channel)
	return &updated, nil
}

// normalizeChannelConfig 补齐提交配置中的默认值并校验协议路径。
// 路径留空会与地址拼成错误的上游地址, 故一律回退到协议默认路径; Header 恒为数组, 免得落库后读出 null。
// 全部字段在此去空白: 落库后的配置被读侧无条件信任, 空白与空串都不会再传到转发链路。
func normalizeChannelConfig(config model.ChannelConfig) (model.ChannelConfig, error) {
	config.Name = strings.TrimSpace(config.Name)
	if config.Name == "" {
		return config, fmt.Errorf("channel name is required")
	}
	config.BaseURL = strings.TrimSpace(config.BaseURL)
	if config.BaseURL == "" {
		return config, fmt.Errorf("channel base url is required")
	}
	if config.Dialect == "" {
		config.Dialect = model.DialectGeneric
	}
	if config.Protocols&^definedProtocols != 0 {
		return config, fmt.Errorf("channel protocols %d contains undefined bits", config.Protocols)
	}
	if err := model.NormalizeChannelProtocolPaths(&config); err != nil {
		return config, err
	}
	if config.CustomHeader == nil {
		config.CustomHeader = []model.CustomHeader{}
	}

	config.ChannelProxy = strings.TrimSpace(config.ChannelProxy)
	config.ParamOverride = strings.TrimSpace(config.ParamOverride)
	config.MatchRegex = strings.TrimSpace(config.MatchRegex)
	return config, nil
}

// normalizeChannelDetail 规范化整份提交配置; 渠道自身的字段交由 normalizeChannelConfig 处理。
// 凭据, 模型与授权的名称在此去空白并校验非空: 名称是三者的匹配与引用依据, 集中在入口清理后,
// 下游三个同步函数拿到的即是干净数据, 无需各自再 trim 一遍。
func normalizeChannelDetail(detail *model.ChannelDetail) error {
	config, err := normalizeChannelConfig(detail.ChannelConfig)
	if err != nil {
		return err
	}
	detail.ChannelConfig = config

	// 渠道声明的上游协议优先于单模型勾选: 声明非 0 时渠道内所有模型统一采用声明值。
	if detail.Protocols != 0 {
		for i := range detail.Models {
			detail.Models[i].Protocols = detail.Protocols
		}
	}

	for i := range detail.Keys {
		detail.Keys[i].Name = strings.TrimSpace(detail.Keys[i].Name)
		if detail.Keys[i].Name == "" {
			return fmt.Errorf("channel key name is required")
		}
		// 凭据两端的空白会被原样拼进认证 Header, 一并去掉。
		detail.Keys[i].Key = strings.TrimSpace(detail.Keys[i].Key)
	}
	for i := range detail.Models {
		detail.Models[i].Name = strings.TrimSpace(detail.Models[i].Name)
		if detail.Models[i].Name == "" {
			return fmt.Errorf("channel model name is required")
		}
		if detail.Models[i].Protocols == 0 || detail.Models[i].Protocols&^definedProtocols != 0 {
			return fmt.Errorf("channel model %q protocols %d is empty or contains undefined bits", detail.Models[i].Name, detail.Models[i].Protocols)
		}
	}
	for i := range detail.Grants {
		detail.Grants[i].ModelName = strings.TrimSpace(detail.Grants[i].ModelName)
		detail.Grants[i].KeyName = strings.TrimSpace(detail.Grants[i].KeyName)
	}
	return nil
}

// syncChannelChildren 按提交的完整配置整体替换渠道下的凭据, 模型与授权。
// 凭据与模型必须先落库: 授权引用两者的主键, 新增的两者在同一事务内才拿得到。
func syncChannelChildren(tx *gorm.DB, channelID int, detail *model.ChannelDetail) error {
	if err := syncChannelKeys(tx, channelID, detail.Keys); err != nil {
		return err
	}
	if err := syncChannelModels(tx, channelID, detail.Models); err != nil {
		return err
	}
	if err := syncChannelGrants(tx, channelID, detail.Grants); err != nil {
		return err
	}
	return syncAutomaticGroups(tx)
}

// ChannelEnabled 更新渠道启用状态并推进配置版本。
func ChannelEnabled(id int, enabled bool, ctx context.Context) error {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	if _, ok := channelCache.Get(id); !ok {
		return ErrChannelNotFound
	}
	result := db.GetDB().WithContext(ctx).Model(&model.Channel{}).Where("id = ?", id).
		Updates(map[string]any{
			"enabled":  enabled,
			"revision": gorm.Expr("revision + 1"),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrChannelNotFound
	}
	channelStatsNeedUpdateLock.Lock()
	if channel, ok := channelCache.Get(id); ok {
		channel.Enabled = enabled
		channel.Revision++
		channelCache.Set(id, channel)
	}
	channelStatsNeedUpdateLock.Unlock()
	return nil
}

// ChannelDel 删除渠道及其凭据, 模型与渠道授权, 关联分组项由数据库外键级联删除。
func ChannelDel(id int, ctx context.Context) error {
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	if _, ok := channelCache.Get(id); !ok {
		return ErrChannelNotFound
	}
	grantIDs := channelGrantIDs(id)
	if err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(grantIDs) > 0 {
			if err := clearActiveItems(tx, grantIDs); err != nil {
				return err
			}
		}
		if err := tx.Where("channel_id = ?", id).Delete(&model.ChannelGrantExclusion{}).Error; err != nil {
			return fmt.Errorf("failed to delete channel grant exclusions: %w", err)
		}
		if err := tx.Delete(&model.Channel{}, id).Error; err != nil {
			return fmt.Errorf("failed to delete channel: %w", err)
		}
		return syncAutomaticGroups(tx)
	}); err != nil {
		return err
	}

	channelStatsNeedUpdateLock.Lock()
	channelCache.Del(id)
	delete(channelStatsNeedUpdate, id)
	channelStatsNeedUpdateLock.Unlock()

	channelKeyStatsNeedUpdateLock.Lock()
	for _, channelKey := range channelKeyCache.GetAll() {
		if channelKey.ChannelID == id {
			channelKeyCache.Del(channelKey.ID)
			delete(channelKeyStatsNeedUpdate, channelKey.ID)
		}
	}
	channelKeyStatsNeedUpdateLock.Unlock()

	channelModelStatsNeedUpdateLock.Lock()
	for _, channelModel := range channelModelCache.GetAll() {
		if channelModel.ChannelID == id {
			channelModelCache.Del(channelModel.ID)
			delete(channelModelStatsNeedUpdate, channelModel.ID)
		}
	}
	channelModelStatsNeedUpdateLock.Unlock()

	channelGrantCache.Del(grantIDs...)
	refreshCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := groupRefreshCache(refreshCtx); err != nil {
		return fmt.Errorf("failed to refresh groups: %w", err)
	}
	return nil
}

// ChannelGet 返回指定渠道的缓存副本, 供转发按地址, 路径与代理构造上游请求。
// 不补齐凭据, 模型与授权: 转发所需的授权由 ChannelGrantGet 按主键单独取, 那里已连带给出两侧。
func ChannelGet(id int) (model.Channel, error) {
	channel, ok := channelCache.Get(id)
	if !ok {
		return model.Channel{}, fmt.Errorf("channel not found")
	}
	return channel, nil
}

// ChannelKeysByChannel 按名称返回渠道凭据的独立副本。
func ChannelKeysByChannel(channelID int) []model.ChannelKey {
	keys := make([]model.ChannelKey, 0)
	for _, key := range ChannelKeysAll() {
		if key.ChannelID == channelID {
			keys = append(keys, key)
		}
	}
	return keys
}

// ChannelKeyGet 返回指定凭据的读取副本。
func ChannelKeyGet(id int) (model.ChannelKey, bool) {
	key, ok := channelKeyCache.Get(id)
	return channelKeySnapshot(key), ok
}

// ChannelKeysAll 返回全部凭据的读取副本，供运行态统计使用。
func ChannelKeysAll() []model.ChannelKey {
	keys := make([]model.ChannelKey, 0, channelKeyCache.Len())
	for _, key := range channelKeyCache.GetAll() {
		keys = append(keys, channelKeySnapshot(key))
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Name != keys[j].Name {
			return xstrings.CompareNatural(keys[i].Name, keys[j].Name) < 0
		}
		return keys[i].ID < keys[j].ID
	})
	return keys
}

func channelKeySnapshot(key model.ChannelKey) model.ChannelKey {
	if key.KeyID != nil {
		id := *key.KeyID
		key.KeyID = &id
	}
	return key
}

// ChannelGrantGet 返回可用于转发的渠道授权, 并补齐其模型与凭据。
// 凭据被停用, 以及模型, 凭据缺失时一律返回错误, 使调用方拿到的授权必然可直接转发, 无需再逐项检查。
// 授权本身没有停用状态: 不再授权就删掉该组合, 无需保留一行停用记录。
func ChannelGrantGet(id int) (model.ChannelGrant, error) {
	grant, ok := channelGrantCache.Get(id)
	if !ok {
		return model.ChannelGrant{}, fmt.Errorf("channel grant not found")
	}
	channelModel, ok := channelModelCache.Get(grant.ChannelModelID)
	if !ok {
		return model.ChannelGrant{}, fmt.Errorf("channel model %d not found", grant.ChannelModelID)
	}
	channelKey, ok := channelKeyCache.Get(grant.ChannelKeyID)
	if !ok {
		return model.ChannelGrant{}, fmt.Errorf("channel key %d not found", grant.ChannelKeyID)
	}
	if channelKey.ChannelID != channelModel.ChannelID {
		return model.ChannelGrant{}, fmt.Errorf("channel grant %d references a key from another channel", id)
	}
	if !channelKey.Enabled {
		return model.ChannelGrant{}, fmt.Errorf("channel key %d is disabled", channelKey.ID)
	}
	if channelModel.Protocols == 0 {
		return model.ChannelGrant{}, fmt.Errorf("channel model %d supports no protocol", channelModel.ID)
	}
	grant.ChannelModel = &channelModel
	grant.ChannelKey = &channelKey
	grant.Protocols = channelModel.Protocols
	return grant, nil
}

// ChannelGrantCandidates 返回全部渠道授权及其展示字段, 供分组页选取成员。
// 可用性与 GroupList 补齐成员时同一口径: 渠道与凭据均启用且模型已配置有效协议即可用, 由此候选与已选成员不会各判一套。
// 两侧任一缺失的授权直接跳过: 它无法转发, 也无从展示名称。
func ChannelGrantCandidates() []model.ChannelGrantCandidate {
	candidates := make([]model.ChannelGrantCandidate, 0, channelGrantCache.Len())
	for _, grant := range channelGrantCache.GetAll() {
		channelModel, modelOK := channelModelCache.Get(grant.ChannelModelID)
		channelKey, keyOK := channelKeyCache.Get(grant.ChannelKeyID)
		if !modelOK || !keyOK || channelModel.ChannelID != channelKey.ChannelID {
			continue
		}
		channel, channelOK := channelCache.Get(channelModel.ChannelID)
		if !channelOK {
			continue
		}
		candidates = append(candidates, model.ChannelGrantCandidate{
			ID:             grant.ID,
			ChannelModelID: channelModel.ID,
			ChannelKeyID:   channelKey.ID,
			ChannelID:      channel.ID,
			ChannelName:    channel.Name,
			ModelName:      channelModel.Name,
			KeyName:        channelKey.Name,
			Protocols:      channelModel.Protocols,
			Available:      channel.Enabled && channelKey.Enabled && channelModel.Protocols != 0,
		})
	}
	sortGrantCandidates(candidates)
	return candidates
}

// 候选预览与入组使用同一顺序，避免数据库排序规则不同导致优先级变化。
func sortGrantCandidates(candidates []model.ChannelGrantCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ChannelID != candidates[j].ChannelID {
			return candidates[i].ChannelID < candidates[j].ChannelID
		}
		if candidates[i].ModelName != candidates[j].ModelName {
			return candidates[i].ModelName < candidates[j].ModelName
		}
		return xstrings.CompareNatural(candidates[i].KeyName, candidates[j].KeyName) < 0
	})
}

// channelRefreshCache 从数据库刷新渠道, 凭据, 模型与渠道授权缓存。
func channelRefreshCache(ctx context.Context) error {
	conn := db.GetDB().WithContext(ctx)
	channels := []model.Channel{}
	if err := conn.Find(&channels).Error; err != nil {
		log.Warnf("failed to get channels: %v", err)
		return err
	}
	channelKeys := []model.ChannelKey{}
	if err := conn.Find(&channelKeys).Error; err != nil {
		return err
	}
	channelModels := []model.ChannelModel{}
	if err := conn.Find(&channelModels).Error; err != nil {
		return err
	}
	channelGrants := []model.ChannelGrant{}
	if err := conn.Find(&channelGrants).Error; err != nil {
		return err
	}

	channelCache.Clear()
	channelKeyCache.Clear()
	channelModelCache.Clear()
	channelGrantCache.Clear()
	for _, channel := range channels {
		channelCache.Set(channel.ID, channel)
	}
	for _, channelKey := range channelKeys {
		channelKeyCache.Set(channelKey.ID, channelKey)
	}
	for _, channelModel := range channelModels {
		channelModelCache.Set(channelModel.ID, channelModel)
	}
	for _, grant := range channelGrants {
		channelGrantCache.Set(grant.ID, grant)
	}
	return nil
}

// reloadChannelChildren 重新加载单个渠道的凭据, 模型与渠道授权缓存。
// 存活目标保留缓存中尚未落库的统计, 避免刷新丢失本轮累加。
func reloadChannelChildren(ctx context.Context, channelID int) error {
	conn := db.GetDB().WithContext(ctx)
	channelKeys := []model.ChannelKey{}
	if err := conn.Where("channel_id = ?", channelID).Find(&channelKeys).Error; err != nil {
		return fmt.Errorf("failed to load channel keys: %w", err)
	}
	channelModels := []model.ChannelModel{}
	if err := conn.Where("channel_id = ?", channelID).Find(&channelModels).Error; err != nil {
		return fmt.Errorf("failed to load channel models: %w", err)
	}
	modelIDs := make([]int, 0, len(channelModels))
	for _, channelModel := range channelModels {
		modelIDs = append(modelIDs, channelModel.ID)
	}
	grants := []model.ChannelGrant{}
	if len(modelIDs) > 0 {
		if err := conn.Where("channel_model_id IN ?", modelIDs).Find(&grants).Error; err != nil {
			return fmt.Errorf("failed to load channel grants: %w", err)
		}
	}

	// 删除模型前记录旧授权，否则清理模型缓存后无法反查到已撤销授权的渠道。
	previousGrants := channelGrantIDs(channelID)
	// 先按库内行覆盖再清理消失的行: 配置以库内为准, 统计以缓存为准。
	// 存活行的缓存值含尚未落库的累加, 比库内的行更新, 不能被库内的统计覆盖。
	channelKeyStatsNeedUpdateLock.Lock()
	liveKeys := make(map[int]struct{}, len(channelKeys))
	for _, channelKey := range channelKeys {
		liveKeys[channelKey.ID] = struct{}{}
		if cached, ok := channelKeyCache.Get(channelKey.ID); ok {
			channelKey.StatsMetrics = cached.StatsMetrics
		}
		channelKeyCache.Set(channelKey.ID, channelKey)
	}
	for _, cached := range channelKeyCache.GetAll() {
		if _, live := liveKeys[cached.ID]; cached.ChannelID == channelID && !live {
			channelKeyCache.Del(cached.ID)
		}
	}
	channelKeyStatsNeedUpdateLock.Unlock()

	channelModelStatsNeedUpdateLock.Lock()
	liveModels := make(map[int]struct{}, len(channelModels))
	for _, channelModel := range channelModels {
		liveModels[channelModel.ID] = struct{}{}
		if cached, ok := channelModelCache.Get(channelModel.ID); ok {
			channelModel.StatsMetrics = cached.StatsMetrics
		}
		channelModelCache.Set(channelModel.ID, channelModel)
	}
	for _, cached := range channelModelCache.GetAll() {
		if _, live := liveModels[cached.ID]; cached.ChannelID == channelID && !live {
			channelModelCache.Del(cached.ID)
		}
	}
	channelModelStatsNeedUpdateLock.Unlock()

	// 存活授权直接覆盖，避免其他请求在刷新期间读到空列表。
	liveGrants := make(map[int]bool, len(grants))
	for _, grant := range grants {
		liveGrants[grant.ID] = true
		channelGrantCache.Set(grant.ID, grant)
	}
	for _, id := range previousGrants {
		if !liveGrants[id] {
			channelGrantCache.Del(id)
		}
	}
	return nil
}

// channelDetail 把渠道缓存与其凭据, 模型和授权合并为编辑表单所需的完整配置。
// 授权按名称给出，凭据另带主键，以便编辑时区分改名与删除后重建。
// 三个集合字段恒为数组, 空集合也给出, 免得各消费方各自兜底 null; Header 由写入侧保证已是数组。
// 三者均按名称定序: 缓存遍历顺序随机, 而编辑表单不提供排序开关, 顺序须由此处定稿。
func channelDetail(channel model.Channel) model.ChannelDetail {
	detail := model.ChannelDetail{ID: channel.ID, Revision: channel.Revision, ChannelConfig: channel.ChannelConfig}

	detail.Keys = make([]model.ChannelKeyConfig, 0)
	keyNameByID := make(map[int]string)
	for _, channelKey := range channelKeyCache.GetAll() {
		if channelKey.ChannelID == channel.ID {
			config := channelKey.ChannelKeyConfig
			config.KeyID = &channelKey.ID
			detail.Keys = append(detail.Keys, config)
			keyNameByID[channelKey.ID] = channelKey.Name
		}
	}
	sort.Slice(detail.Keys, func(i, j int) bool { return xstrings.CompareNatural(detail.Keys[i].Name, detail.Keys[j].Name) < 0 })

	detail.Models = make([]model.ChannelModelConfig, 0)
	modelNameByID := make(map[int]string)
	for _, channelModel := range channelModelCache.GetAll() {
		if channelModel.ChannelID == channel.ID {
			detail.Models = append(detail.Models, model.ChannelModelConfig{Name: channelModel.Name, Protocols: channelModel.Protocols})
			modelNameByID[channelModel.ID] = channelModel.Name
		}
	}
	sort.Slice(detail.Models, func(i, j int) bool { return detail.Models[i].Name < detail.Models[j].Name })

	// 授权按模型主键归属本渠道, 两侧主键在此翻译成名称。
	grants := make([]model.ChannelGrantConfig, 0)
	for _, grant := range channelGrantCache.GetAll() {
		modelName, ok := modelNameByID[grant.ChannelModelID]
		if !ok {
			continue
		}
		keyName, ok := keyNameByID[grant.ChannelKeyID]
		if !ok {
			continue
		}
		grants = append(grants, model.ChannelGrantConfig{ModelName: modelName, KeyName: keyName})
	}
	sort.Slice(grants, func(i, j int) bool {
		if grants[i].ModelName != grants[j].ModelName {
			return grants[i].ModelName < grants[j].ModelName
		}
		return grants[i].KeyName < grants[j].KeyName
	})
	detail.Grants = grants
	return detail
}

// channelGrantIDs 返回指定渠道下全部渠道授权的主键。
func channelGrantIDs(channelID int) []int {
	grantIDs := make([]int, 0)
	for _, grant := range channelGrantCache.GetAll() {
		if channelModel, ok := channelModelCache.Get(grant.ChannelModelID); ok && channelModel.ChannelID == channelID {
			grantIDs = append(grantIDs, grant.ID)
		}
	}
	return grantIDs
}

// syncChannelKeys 按提交的凭据集合新增, 更新与删除渠道凭据。
// 已有凭据按主键匹配，旧客户端未传主键时仍按名称匹配。
func syncChannelKeys(tx *gorm.DB, channelID int, requested []model.ChannelKeyConfig) error {
	var existing []model.ChannelKey
	if err := tx.Where("channel_id = ?", channelID).Find(&existing).Error; err != nil {
		return fmt.Errorf("failed to load channel keys: %w", err)
	}
	remaining := make(map[int]model.ChannelKey, len(existing))
	byName := make(map[string]int, len(existing))
	for _, key := range existing {
		remaining[key.ID] = key
		byName[key.Name] = key.ID
	}
	var changes []model.ChannelKey
	for _, config := range requested {
		id := byName[config.Name]
		if config.KeyID != nil {
			id = *config.KeyID
			config.KeyID = nil
		}
		if id != 0 {
			current, ok := remaining[id]
			if !ok {
				return fmt.Errorf("unknown or duplicate key %d for channel %d", id, channelID)
			}
			delete(remaining, id)
			if current.Name != config.Name {
				// 同一渠道内名称唯一。先在事务内腾出旧名，允许多把 Key 互换名称。
				if err := tx.Model(&current).Update("name", rand.Text()).Error; err != nil {
					return fmt.Errorf("failed to rename channel key: %w", err)
				}
			} else if current.Key == config.Key && current.Enabled == config.Enabled {
				continue
			}
		}
		changes = append(changes, model.ChannelKey{ID: id, ChannelID: channelID, ChannelKeyConfig: config})
	}
	if len(remaining) > 0 {
		deleted := make([]int, 0, len(remaining))
		for id := range remaining {
			deleted = append(deleted, id)
		}
		if err := clearActiveItems(tx, grantsOf(tx, "channel_key_id", deleted)); err != nil {
			return err
		}
		if err := tx.Where("channel_key_id IN ?", deleted).Delete(&model.ChannelGrantExclusion{}).Error; err != nil {
			return fmt.Errorf("failed to delete channel grant exclusions: %w", err)
		}
		if err := tx.Delete(&model.ChannelKey{}, deleted).Error; err != nil {
			return fmt.Errorf("failed to delete channel keys: %w", err)
		}
	}
	for _, key := range changes {
		if key.ID == 0 {
			enabled := key.Enabled
			if err := tx.Create(&key).Error; err != nil {
				return fmt.Errorf("failed to create channel key: %w", err)
			}
			if enabled {
				continue
			}
			// 与新建渠道相同，覆盖 GORM 写入的默认值。
			key.Enabled = false
		}
		if err := tx.Model(&key).Select("name", "key", "enabled").Updates(&key).Error; err != nil {
			return fmt.Errorf("failed to update channel key: %w", err)
		}
	}
	return nil
}

// syncChannelModels 按提交的模型集合新增, 更新协议与删除渠道模型。
// 模型在渠道内按名称唯一, 可更新字段仅有协议位; 删除模型会级联删除其渠道授权。
func syncChannelModels(tx *gorm.DB, channelID int, requested []model.ChannelModelConfig) error {
	var existing []model.ChannelModel
	if err := tx.Where("channel_id = ?", channelID).Find(&existing).Error; err != nil {
		return fmt.Errorf("failed to load channel models: %w", err)
	}
	existingByName := make(map[string]model.ChannelModel, len(existing))
	for _, channelModel := range existing {
		existingByName[channelModel.Name] = channelModel
	}
	for _, requestedModel := range requested {
		if current, ok := existingByName[requestedModel.Name]; ok {
			if current.Protocols != requestedModel.Protocols {
				if err := tx.Model(&model.ChannelModel{}).Where("id = ?", current.ID).
					Update("protocols", requestedModel.Protocols).Error; err != nil {
					return fmt.Errorf("failed to update channel model: %w", err)
				}
			}
			delete(existingByName, requestedModel.Name)
			continue
		}
		if err := tx.Create(&model.ChannelModel{
			ChannelID: channelID,
			Name:      requestedModel.Name,
			Protocols: requestedModel.Protocols,
		}).Error; err != nil {
			return fmt.Errorf("failed to create channel model: %w", err)
		}
	}
	deletedModelIDs := make([]int, 0, len(existingByName))
	for _, channelModel := range existingByName {
		deletedModelIDs = append(deletedModelIDs, channelModel.ID)
	}
	if len(deletedModelIDs) == 0 {
		return nil
	}
	if err := clearActiveItems(tx, grantsOf(tx, "channel_model_id", deletedModelIDs)); err != nil {
		return err
	}
	if err := tx.Delete(&model.ChannelModel{}, deletedModelIDs).Error; err != nil {
		return fmt.Errorf("failed to delete channel models: %w", err)
	}
	return nil
}

// syncChannelGrants 按提交的授权集合新增与删除渠道授权, 并同步维护人工授权排除记录。
// 授权只表达模型与凭据的可用关系, 以 (模型, 凭据) 组合唯一; 提交方按名称引用, 名称在此解析为本渠道的主键。
// 凭据与模型已在本事务内先行同步, 故新增的两者在此都能查到, 一次提交即可完成建模型与授权。
// 手动取消已有授权时写入排除记录防止定时刷新恢复; 手动重新勾选授权时删除对应排除记录。
func syncChannelGrants(tx *gorm.DB, channelID int, requested []model.ChannelGrantConfig) error {
	var channelModels []model.ChannelModel
	if err := tx.Where("channel_id = ?", channelID).Find(&channelModels).Error; err != nil {
		return fmt.Errorf("failed to load channel models: %w", err)
	}
	modelIDByName := make(map[string]int, len(channelModels))
	modelNameByID := make(map[int]string, len(channelModels))
	modelIDList := make([]int, 0, len(channelModels))
	for _, channelModel := range channelModels {
		modelIDByName[channelModel.Name] = channelModel.ID
		modelNameByID[channelModel.ID] = channelModel.Name
		modelIDList = append(modelIDList, channelModel.ID)
	}
	var channelKeys []model.ChannelKey
	if err := tx.Where("channel_id = ?", channelID).Find(&channelKeys).Error; err != nil {
		return fmt.Errorf("failed to load channel keys: %w", err)
	}
	keyIDByName := make(map[string]int, len(channelKeys))
	for _, channelKey := range channelKeys {
		keyIDByName[channelKey.Name] = channelKey.ID
	}

	var existing []model.ChannelGrant
	if len(modelIDList) > 0 {
		if err := tx.Where("channel_model_id IN ?", modelIDList).Find(&existing).Error; err != nil {
			return fmt.Errorf("failed to load channel grants: %w", err)
		}
	}
	type grantKey struct {
		modelID int // 渠道模型主键。
		keyID   int // 渠道凭据主键。
	}
	existingByKey := make(map[grantKey]model.ChannelGrant, len(existing))
	for _, grant := range existing {
		existingByKey[grantKey{grant.ChannelModelID, grant.ChannelKeyID}] = grant
	}

	type exclusionKey struct {
		keyID     int
		modelName string
	}
	var exclusions []model.ChannelGrantExclusion
	if err := tx.Where("channel_id = ?", channelID).Find(&exclusions).Error; err != nil {
		return fmt.Errorf("failed to load channel grant exclusions: %w", err)
	}
	exclusionIDByKey := make(map[exclusionKey]int, len(exclusions))
	for _, exclusion := range exclusions {
		exclusionIDByKey[exclusionKey{keyID: exclusion.ChannelKeyID, modelName: exclusion.ModelName}] = exclusion.ID
	}

	seenRequested := make(map[grantKey]struct{}, len(requested))
	var deleteExclusionIDs []int
	for _, requestedGrant := range requested {
		modelID, ok := modelIDByName[requestedGrant.ModelName]
		if !ok {
			return fmt.Errorf("channel model %q does not belong to channel %d", requestedGrant.ModelName, channelID)
		}
		keyID, ok := keyIDByName[requestedGrant.KeyName]
		if !ok {
			return fmt.Errorf("channel key %q does not belong to channel %d", requestedGrant.KeyName, channelID)
		}
		key := grantKey{modelID, keyID}
		if _, dup := seenRequested[key]; dup {
			continue
		}
		seenRequested[key] = struct{}{}

		exclKey := exclusionKey{keyID: keyID, modelName: requestedGrant.ModelName}
		if exclusionID, excluded := exclusionIDByKey[exclKey]; excluded {
			deleteExclusionIDs = append(deleteExclusionIDs, exclusionID)
			delete(exclusionIDByKey, exclKey)
		}
		if _, ok := existingByKey[key]; ok {
			delete(existingByKey, key)
			continue
		}
		newGrant := model.ChannelGrant{
			ChannelModelID: modelID,
			ChannelKeyID:   keyID,
		}
		if err := tx.Create(&newGrant).Error; err != nil {
			return fmt.Errorf("failed to create channel grant: %w", err)
		}
	}

	if len(deleteExclusionIDs) > 0 {
		if err := tx.Delete(&model.ChannelGrantExclusion{}, deleteExclusionIDs).Error; err != nil {
			return fmt.Errorf("failed to delete channel grant exclusions: %w", err)
		}
	}

	deletedGrantIDs := make([]int, 0, len(existingByKey))
	addExclusions := make([]model.ChannelGrantExclusion, 0, len(existingByKey))
	for _, grant := range existingByKey {
		deletedGrantIDs = append(deletedGrantIDs, grant.ID)
		modelName := modelNameByID[grant.ChannelModelID]
		if modelName == "" {
			continue
		}
		exclKey := exclusionKey{keyID: grant.ChannelKeyID, modelName: modelName}
		if _, exists := exclusionIDByKey[exclKey]; !exists {
			exclusionIDByKey[exclKey] = -1
			addExclusions = append(addExclusions, model.ChannelGrantExclusion{
				ChannelID:    channelID,
				ChannelKeyID: grant.ChannelKeyID,
				ModelName:    modelName,
			})
		}
	}
	if len(addExclusions) > 0 {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&addExclusions, batchSize).Error; err != nil {
			return fmt.Errorf("failed to record channel grant exclusions: %w", err)
		}
	}
	if len(deletedGrantIDs) == 0 {
		return nil
	}
	if err := clearActiveItems(tx, deletedGrantIDs); err != nil {
		return err
	}
	if err := tx.Delete(&model.ChannelGrant{}, deletedGrantIDs).Error; err != nil {
		return fmt.Errorf("failed to delete channel grants: %w", err)
	}
	return nil
}

// clearActiveItems 将待删除的手动当前项顺延到同节点的首个存活成员。
// grants 既可以是授权主键切片, 也可以是筛选授权主键的子查询, 由调用方按删除的是授权, 模型还是凭据给出。
func clearActiveItems(tx *gorm.DB, grants any) error {
	var active []struct {
		GroupID        int
		ChannelModelID int
		Mode           model.GroupMode
	}
	if err := tx.Table("? AS gr", clause.Table{Name: "groups"}).
		Select("gr.id AS group_id, g.channel_model_id, gr.mode").
		Joins("JOIN group_items AS i ON i.id = gr.active_item_id").
		Joins("JOIN channel_grants AS g ON g.id = i.channel_grant_id").
		Where("i.channel_grant_id IN (?)", grants).Scan(&active).Error; err != nil {
		return fmt.Errorf("failed to load active items: %w", err)
	}
	for _, current := range active {
		var replacement []int
		if current.Mode != model.GroupModeFailover {
			if err := tx.Table("group_items AS i").Select("i.id").
				Joins("JOIN channel_grants AS g ON g.id = i.channel_grant_id").
				Where("i.group_id = ? AND g.channel_model_id = ?", current.GroupID, current.ChannelModelID).
				Where("i.channel_grant_id NOT IN (?)", grants).
				Order("i.priority ASC, i.id ASC").Limit(1).Scan(&replacement).Error; err != nil {
				return fmt.Errorf("failed to load surviving active item: %w", err)
			}
		}
		itemID := 0
		if len(replacement) > 0 {
			itemID = replacement[0]
		}
		if err := tx.Model(&model.Group{}).Where("id = ?", current.GroupID).Update("active_item_id", itemID).Error; err != nil {
			return fmt.Errorf("failed to clear active items: %w", err)
		}
	}
	return nil
}

// grantsOf 返回筛选指定列命中某组主键的授权主键子查询, 供 clearActiveItems 级联定位。
func grantsOf(tx *gorm.DB, column string, ids []int) *gorm.DB {
	return tx.Model(&model.ChannelGrant{}).Select("id").Where(column+" IN ?", ids)
}
