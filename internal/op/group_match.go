package op

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/xstrings"
	"github.com/dlclark/regexp2"
	"gorm.io/gorm"
)

// GroupMatchSources 列出可选择的渠道与凭据，包括尚未授权任何模型的凭据。
func GroupMatchSources() []model.GroupMatchSource {
	keys := make(map[int][]model.GroupMatchKey)
	for _, key := range channelKeyCache.GetAll() {
		keys[key.ChannelID] = append(keys[key.ChannelID], model.GroupMatchKey{ID: key.ID, Name: key.Name})
	}
	sources := make([]model.GroupMatchSource, 0, channelCache.Len())
	for _, channel := range channelCache.GetAll() {
		list := keys[channel.ID]
		if list == nil {
			list = []model.GroupMatchKey{}
		}
		sort.Slice(list, func(i, j int) bool { return xstrings.CompareNatural(list[i].Name, list[j].Name) < 0 })
		sources = append(sources, model.GroupMatchSource{ID: channel.ID, Name: channel.Name, Keys: list})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
	return sources
}

// GroupMatchError 指明出错的规则序号，供编辑器定位。
type GroupMatchError struct {
	Rule    int
	Err     error
	Timeout bool
}

func (e *GroupMatchError) Error() string {
	return fmt.Sprintf("rule %d: %v", e.Rule, e.Err)
}

type GroupMatches struct {
	GrantIDs []int `json:"grant_ids"`
	Counts   []int `json:"counts"`
}

// 旧版只有一个针对全部渠道的表达式。空白规则不参与同步。
func groupMatchRules(rules []model.GroupMatchRule, legacy string) []model.GroupMatchRule {
	if rules == nil && legacy != "" {
		rules = []model.GroupMatchRule{{Scope: "all", MatchRegex: legacy}}
	}
	var normalized []model.GroupMatchRule
	for _, rule := range rules {
		rule.MatchRegex = strings.TrimSpace(rule.MatchRegex)
		if rule.MatchRegex == "" {
			continue
		}
		rule.ChannelIDs = append([]int{}, rule.ChannelIDs...)
		rule.KeyIDs = append([]int{}, rule.KeyIDs...)
		normalized = append(normalized, rule)
	}
	return normalized
}

// 授权写入与分组同步在同一事务，须读到尚未提交的新授权。只取匹配和排序需要的列。
func groupGrantCandidates(tx *gorm.DB) ([]model.ChannelGrantCandidate, error) {
	candidates := []model.ChannelGrantCandidate{}
	err := tx.Table("channel_grants AS g").
		Select("g.id, g.channel_model_id, g.channel_key_id, m.channel_id, m.name AS model_name, k.name AS key_name").
		Joins("JOIN channel_models AS m ON m.id = g.channel_model_id").
		Joins("JOIN channel_keys AS k ON k.id = g.channel_key_id AND k.channel_id = m.channel_id").
		Scan(&candidates).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load group grants: %w", err)
	}
	sortGrantCandidates(candidates)
	return candidates, nil
}

func PreviewGroupMatches(ctx context.Context, rules []model.GroupMatchRule) (GroupMatches, error) {
	return matchGroupRules(ctx, groupMatchRules(rules, ""), ChannelGrantCandidates())
}

func compileGroupRule(rule model.GroupMatchRule) (*regexp2.Regexp, error) {
	selected := len(rule.ChannelIDs) + len(rule.KeyIDs)
	switch rule.Scope {
	case "all":
		if selected != 0 {
			return nil, fmt.Errorf("all scope cannot specify channels or keys")
		}
	case "include", "exclude":
		if selected == 0 {
			return nil, fmt.Errorf("select at least one channel or key")
		}
		if (len(rule.ChannelIDs) > 0 && slices.Min(rule.ChannelIDs) <= 0) || (len(rule.KeyIDs) > 0 && slices.Min(rule.KeyIDs) <= 0) {
			return nil, fmt.Errorf("channel and key IDs must be positive")
		}
	default:
		return nil, fmt.Errorf("invalid scope %q", rule.Scope)
	}
	return regexp2.Compile(rule.MatchRegex, regexp2.ECMAScript)
}

// 同一模型的多个凭据只执行一次正则。各条规则独立计数，最终取并集并保持候选顺序。
func matchGroupRules(ctx context.Context, rules []model.GroupMatchRule, grants []model.ChannelGrantCandidate) (GroupMatches, error) {
	result := GroupMatches{GrantIDs: []int{}, Counts: make([]int, len(rules))}
	matched := make([]bool, len(grants))
	for i, rule := range rules {
		re, err := compileGroupRule(rule)
		if err != nil {
			return GroupMatches{}, &GroupMatchError{Rule: i + 1, Err: err}
		}
		re.MatchTimeout = 100 * time.Millisecond
		byName := make(map[string]bool)
		for j, grant := range grants {
			if err := ctx.Err(); err != nil {
				return GroupMatches{}, err
			}
			selected := slices.Contains(rule.ChannelIDs, grant.ChannelID) || slices.Contains(rule.KeyIDs, grant.ChannelKeyID)
			if (rule.Scope == "include" && !selected) || (rule.Scope == "exclude" && selected) {
				continue
			}
			ok, seen := byName[grant.ModelName]
			if !seen {
				ok, err = re.MatchString(grant.ModelName)
				if err != nil {
					return GroupMatches{}, &GroupMatchError{Rule: i + 1, Err: err, Timeout: true}
				}
				byName[grant.ModelName] = ok
			}
			if ok {
				result.Counts[i]++
				matched[j] = true
			}
		}
	}
	for j, ok := range matched {
		if ok {
			result.GrantIDs = append(result.GrantIDs, grants[j].ID)
		}
	}
	return result, nil
}

// resolveGroupMembers 以已有顺序或用户提交的顺序为起点，保留手动成员，再补入新命中的授权。
// 渠道同步时传入同一事务中已加载的候选，单个分组的编辑则按需查询。
func resolveGroupMembers(tx *gorm.DB, group *model.Group, requested *[]model.GroupItemInput, inferExclusions bool, grants []model.ChannelGrantCandidate) error {
	if grants == nil && len(group.MatchRules) > 0 {
		var err error
		grants, err = groupGrantCandidates(tx)
		if err != nil {
			return err
		}
	}
	matches, err := matchGroupRules(tx.Statement.Context, group.MatchRules, grants)
	if err != nil {
		return err
	}
	matched := make(map[int]bool, len(matches.GrantIDs))
	for _, id := range matches.GrantIDs {
		matched[id] = true
	}
	excluded := make(map[int]bool, len(group.ExcludedGrantIDs))
	for _, id := range group.ExcludedGrantIDs {
		excluded[id] = true
	}
	base := group.Items
	if requested != nil {
		automatic := make(map[int]bool, len(group.Items))
		for _, item := range group.Items {
			automatic[item.ChannelGrantID] = item.Automatic
		}
		base = make([]model.GroupItem, 0, len(*requested))
		for _, input := range *requested {
			id := input.ChannelGrantID
			auto := automatic[id]
			if input.Automatic != nil {
				auto = *input.Automatic
			}
			base = append(base, model.GroupItem{ChannelGrantID: id, Automatic: auto})
			delete(automatic, id)
		}
		// 兼容仅提交成员列表的请求。规则失配不算用户排除；新授权也不在旧列表中。
		if inferExclusions {
			for id := range automatic {
				if matched[id] {
					excluded[id] = true
				}
			}
		}
	}
	items := make([]model.GroupItem, 0, len(base))
	byGrant := make(map[int]model.ChannelGrantCandidate, len(grants))
	for _, grant := range grants {
		byGrant[grant.ID] = grant
	}
	for _, item := range base {
		id := item.ChannelGrantID
		if item.Automatic && (!matched[id] || excluded[id]) {
			continue
		}
		delete(excluded, id)
		delete(matched, id)
		if grant, ok := byGrant[id]; ok {
			item.ChannelModelID = grant.ChannelModelID
			item.ChannelKeyID = grant.ChannelKeyID
		}
		items = append(items, item)
	}
	for _, id := range matches.GrantIDs {
		if matched[id] && !excluded[id] {
			grant := byGrant[id]
			item := model.GroupItem{ChannelGrantID: id, ChannelModelID: grant.ChannelModelID, ChannelKeyID: grant.ChannelKeyID, Automatic: true}
			// 新凭据紧跟已有节点，避免自动匹配改变节点之间的优先级。
			index := len(items)
			for i, member := range items {
				if member.ChannelModelID == item.ChannelModelID {
					index = i + 1
					for index < len(items) && items[index].ChannelModelID == item.ChannelModelID {
						index++
					}
					break
				}
			}
			items = slices.Insert(items, index, item)
		}
	}
	for i := range items {
		items[i].GroupID = group.ID
		items[i].Priority = i + 1
	}
	group.Items = items
	// 排除跨规则编辑保留，授权被撤销或全部规则被清空时一并清理。
	group.ExcludedGrantIDs = nil
	if len(excluded) > 0 && len(group.MatchRules) > 0 {
		for _, grant := range grants {
			if excluded[grant.ID] {
				group.ExcludedGrantIDs = append(group.ExcludedGrantIDs, grant.ID)
			}
		}
	}
	return nil
}

// syncAutomaticGroups 在渠道变更和导入的事务内执行。所有分组共用同一份最新授权。
func syncAutomaticGroups(tx *gorm.DB) error {
	var groups []model.Group
	if err := tx.Where("match_rules IS NOT NULL OR auto_add_regex <> ?", "").Preload("Items").Find(&groups).Error; err != nil {
		return err
	}
	if len(groups) == 0 {
		return nil
	}
	grants, err := groupGrantCandidates(tx)
	if err != nil {
		return err
	}
	for i := range groups {
		group := &groups[i]
		var fields []string
		if group.MatchRegex != "" {
			group.MatchRules = groupMatchRules(group.MatchRules, group.MatchRegex)
			group.MatchRegex = ""
			fields = append(fields, "match_rules", "auto_add_regex")
		}
		sortGroupItems(group.Items)
		previous := group.Items
		active := group.ActiveItemID
		excluded := group.ExcludedGrantIDs
		if err := resolveGroupMembers(tx, group, nil, false, grants); err != nil {
			return fmt.Errorf("group %q: %w", group.Name, err)
		}
		if err := syncGroupItems(tx, group, previous); err != nil {
			return err
		}
		if group.ActiveItemID != active {
			fields = append(fields, "active_item_id")
		}
		if !slices.Equal(excluded, group.ExcludedGrantIDs) {
			fields = append(fields, "excluded_grant_ids")
		}
		if len(fields) > 0 {
			if err := tx.Model(group).Select(fields).Updates(group).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
