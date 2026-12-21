package relay

import (
	"maps"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

// RouteState 按分组保存节点路由，凭据健康状态由全局注册表补齐。
// 渠道模型主键唯一标识一个节点，不同上游模型不会混用凭据池或熔断状态。
type RouteState struct {
	GroupID        int                    `json:"group_id"`
	CurrentItemID  int                    `json:"current_item_id"`
	CurrentModelID int                    `json:"current_model_id"`
	ProbeItemID    int                    `json:"probe_item_id"`
	ProbeModelID   int                    `json:"probe_model_id"`
	AffinityUntil  int64                  `json:"affinity_until"`
	Cooldowns      map[int]int64          `json:"cooldowns"`
	NodeCooldowns  map[int]int64          `json:"node_cooldowns"`
	KeyHealth      map[int]KeyHealthState `json:"key_health"`
	RRCursor       map[int]int            `json:"rr_cursor"` // 各渠道模型节点下一次轮询的起始下标。

	affinityArmed       bool
	nodeConsecutiveFail map[int]int
}

const routeStreamBuffer = 16

var (
	routeMu      sync.Mutex
	routes       = make(map[int]*RouteState)
	routeStreams = make(map[chan RouteState]struct{})
)

// RouteStateOf 返回独立快照，不用旧分组配置修改正在使用的路由状态。
func RouteStateOf(group model.Group) RouteState {
	routeMu.Lock()
	state := newRouteState(group.ID)
	if route := routes[group.ID]; route != nil {
		state = cloneRouteState(*route)
	}
	routeMu.Unlock()
	state.retainMembers(group.Items)
	state.KeyHealth = groupKeyHealth(group.Items, time.Now().UnixMilli())
	if group.Mode == model.GroupModeManual {
		state.CurrentItemID = group.ActiveItemID
		state.CurrentModelID = itemOf(group, group.ActiveItemID).ChannelModelID
		state.ProbeItemID, state.ProbeModelID, state.AffinityUntil = 0, 0, 0
		state.NodeCooldowns = make(map[int]int64)
	}
	return state
}

func ResetRouteState(groupID int) {
	routeMu.Lock()
	defer routeMu.Unlock()
	delete(routes, groupID)
}

// ResetGroupCursors 只清理轮询游标，保留节点冷却与亲和。
func ResetGroupCursors(groupID int) {
	routeMu.Lock()
	defer routeMu.Unlock()
	if route := routes[groupID]; route != nil {
		clear(route.RRCursor)
	}
}

type routeNode struct {
	id    int
	items []model.GroupItem
}

// orderedNodes 按节点首次出现的顺序聚合，节点内保持原有成员优先级。
func orderedNodes(items []model.GroupItem) []routeNode {
	nodes := make([]routeNode, 0)
	index := make(map[int]int)
	for _, item := range items {
		if item.ChannelModelID == 0 {
			continue
		}
		i, exists := index[item.ChannelModelID]
		if !exists {
			i = len(nodes)
			index[item.ChannelModelID] = i
			nodes = append(nodes, routeNode{id: item.ChannelModelID})
		}
		nodes[i].items = append(nodes[i].items, item)
	}
	return nodes
}

// pickGroupItem 先选渠道模型节点，再优先选择未尝试的健康凭据，必要时重试健康凭据。
func pickGroupItem(group model.Group, triedItems, brokenItems, excludeNodes map[int]bool) model.GroupItem {
	routeMu.Lock()
	defer routeMu.Unlock()
	route := groupRouteLocked(group)
	now := time.Now().UnixMilli()
	nodes := orderedNodes(group.Items)
	if group.Mode == model.GroupModeManual {
		active := itemOf(group, group.ActiveItemID)
		if active.ChannelModelID == 0 || excludeNodes[active.ChannelModelID] {
			return model.GroupItem{}
		}
		for _, node := range nodes {
			if node.id != active.ChannelModelID {
				continue
			}
			item := pickNodeKey(route, node, group.KeyStrategy, triedItems, brokenItems, now)
			if item.ID != 0 {
				route.CurrentModelID, route.CurrentItemID = node.id, item.ID
				publishRouteLocked(route)
			}
			return item
		}
		return model.GroupItem{}
	}

	if route.AffinityUntil <= now {
		route.AffinityUntil = 0
	}
	if route.CurrentModelID != 0 && route.AffinityUntil > now {
		for _, node := range nodes {
			if node.id != route.CurrentModelID || excludeNodes[node.id] {
				continue
			}
			if _, cooling := route.NodeCooldowns[node.id]; cooling {
				break
			}
			if item := pickNodeKey(route, node, group.KeyStrategy, triedItems, brokenItems, now); item.ID != 0 {
				route.CurrentItemID = item.ID
				publishRouteLocked(route)
				return item
			}
		}
		route.AffinityUntil = 0
	}
	for _, node := range nodes {
		if excludeNodes[node.id] {
			continue
		}
		deadline, cooling := route.NodeCooldowns[node.id]
		if cooling && (deadline > now || route.ProbeModelID != 0) {
			continue
		}
		item := pickNodeKey(route, node, group.KeyStrategy, triedItems, brokenItems, now)
		if item.ID == 0 {
			continue
		}
		if cooling {
			route.ProbeModelID, route.ProbeItemID = node.id, item.ID
		} else {
			route.CurrentModelID, route.CurrentItemID = node.id, item.ID
		}
		publishRouteLocked(route)
		return item
	}
	return model.GroupItem{}
}

func pickNodeKey(route *RouteState, node routeNode, strategy model.GroupKeyStrategy, triedItems, brokenItems map[int]bool, now int64) model.GroupItem {
	start := 0
	if strategy == model.GroupKeyStrategyRoundRobin {
		start = route.RRCursor[node.id] % len(node.items)
	}
	for _, untriedOnly := range []bool{true, false} {
		for i := range node.items {
			index := (start + i) % len(node.items)
			item := node.items[index]
			if (untriedOnly && triedItems[item.ID]) || !selectableItem(route, item, brokenItems, now) {
				continue
			}
			if strategy == model.GroupKeyStrategyRoundRobin {
				route.RRCursor[node.id] = (index + 1) % len(node.items)
			}
			return item
		}
	}
	return model.GroupItem{}
}

func selectableItem(route *RouteState, item model.GroupItem, excludeItems map[int]bool, now int64) bool {
	return item.Available && !excludeItems[item.ID] && route.Cooldowns[item.ID] <= now && IsKeySelectable(item.ChannelKeyID, now)
}

// recordRouteFailure 返回本请求是否已耗尽该节点的额度，Key 异常与节点熔断分别处理。
func recordRouteFailure(group model.Group, itemID, failures int, err error) bool {
	item := itemOf(group, itemID)
	if item.ID == 0 {
		return true
	}
	model.NormalizeGroupRelayConfig(&group.RelayConfig)
	class := classifyUpstreamError(err)
	switch class {
	case failureKeyInvalid:
		MarkKeyInvalid(item.ChannelKeyID, item.ChannelID, err.Error())
	case failureKeyCooldown:
		MarkKeyCooling(item.ChannelKeyID, item.ChannelID, keyCooldownDuration(err, group.RelayConfig), err.Error())
	}

	routeMu.Lock()
	defer routeMu.Unlock()
	route := groupRouteLocked(group)
	now := time.Now().UnixMilli()
	nodeID := item.ChannelModelID
	if class == failureGrantCooldown {
		route.Cooldowns[itemID] = now + int64(group.RelayConfig.KeyCooldownSeconds)*1000
	}
	route.nodeConsecutiveFail[nodeID]++
	healthy := false
	for _, member := range group.Items {
		if member.ChannelModelID != nodeID || !selectableItem(route, member, nil, now) {
			continue
		}
		healthy = true
		break
	}
	probe := route.ProbeModelID == nodeID && route.ProbeItemID == itemID
	exhausted := failures >= group.RelayConfig.MemberMaxAttempts || !healthy || probe
	// 多把坏 Key 在多个请求中持续失败时也应让出节点，单把异常不会误熔断健康池。
	keyFailures := (class == failureKeyInvalid || class == failureKeyCooldown) &&
		route.nodeConsecutiveFail[nodeID] >= max(group.RelayConfig.MemberMaxAttempts+1, 3)
	if group.Mode != model.GroupModeManual && exhausted && (class == failureNode || class == failureOther || probe || !healthy || keyFailures) {
		route.NodeCooldowns[nodeID] = now + int64(group.RelayConfig.MemberCooldownSeconds)*1000
		if route.CurrentModelID == nodeID || route.CurrentModelID == 0 {
			route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = 0, 0, 0
			route.affinityArmed = true
		}
	}
	if probe {
		route.ProbeModelID, route.ProbeItemID = 0, 0
	}
	publishRouteLocked(route)
	return exhausted
}

// recordRouteSuccess 清理节点连续失败及探测状态，故障切换后的首次成功建立节点亲和。
func recordRouteSuccess(group model.Group, itemID int) {
	item := itemOf(group, itemID)
	if item.ID == 0 {
		return
	}
	MarkKeyHealthy(item.ChannelKeyID)
	routeMu.Lock()
	defer routeMu.Unlock()
	route := routes[group.ID]
	if route == nil {
		return
	}
	now := time.Now().UnixMilli()
	route.nodeConsecutiveFail[item.ChannelModelID] = 0
	delete(route.Cooldowns, itemID)
	if route.ProbeModelID == item.ChannelModelID && route.ProbeItemID == itemID {
		route.ProbeModelID, route.ProbeItemID = 0, 0
		delete(route.NodeCooldowns, item.ChannelModelID)
		if route.CurrentModelID == 0 || route.AffinityUntil <= now {
			route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = item.ChannelModelID, itemID, 0
		}
	}
	if route.CurrentModelID == item.ChannelModelID && route.affinityArmed {
		route.affinityArmed = false
		if group.Mode != model.GroupModeManual && group.RelayConfig.MemberAffinitySeconds > 0 {
			route.AffinityUntil = now + int64(group.RelayConfig.MemberAffinitySeconds)*1000
		}
	}
	route.KeyHealth = groupKeyHealth(group.Items, now)
	publishRouteLocked(route)
}

// releaseRouteProbe 归还被客户端取消或人工中止的探测占用。
func releaseRouteProbe(group model.Group, itemID int) {
	routeMu.Lock()
	defer routeMu.Unlock()
	if route := routes[group.ID]; route != nil && route.ProbeItemID == itemID {
		route.ProbeModelID, route.ProbeItemID = 0, 0
		publishRouteLocked(route)
	}
}

func newRouteState(groupID int) RouteState {
	return RouteState{
		GroupID: groupID, Cooldowns: make(map[int]int64), NodeCooldowns: make(map[int]int64), KeyHealth: make(map[int]KeyHealthState),
		RRCursor: make(map[int]int), nodeConsecutiveFail: make(map[int]int),
	}
}

func groupRouteLocked(group model.Group) *RouteState {
	route := routes[group.ID]
	if route == nil {
		state := newRouteState(group.ID)
		route = &state
		routes[group.ID] = route
	}
	route.retainMembers(group.Items)
	route.KeyHealth = groupKeyHealth(group.Items, time.Now().UnixMilli())
	return route
}

func groupKeyHealth(items []model.GroupItem, now int64) map[int]KeyHealthState {
	states := make(map[int]KeyHealthState)
	seen := make(map[int]bool)
	for _, item := range items {
		if item.ChannelKeyID == 0 || seen[item.ChannelKeyID] {
			continue
		}
		seen[item.ChannelKeyID] = true
		if state := KeyHealthOf(item.ChannelKeyID, now); state.Status != KeyHealthOK {
			states[item.ChannelKeyID] = state
		}
	}
	return states
}

func (route *RouteState) retainMembers(members []model.GroupItem) {
	items, nodes := make(map[int]bool, len(members)), make(map[int]bool)
	for _, item := range members {
		items[item.ID], nodes[item.ChannelModelID] = true, true
	}
	for id := range route.Cooldowns {
		if !items[id] {
			delete(route.Cooldowns, id)
		}
	}
	for id := range route.NodeCooldowns {
		if !nodes[id] {
			delete(route.NodeCooldowns, id)
		}
	}
	for id := range route.RRCursor {
		if !nodes[id] {
			delete(route.RRCursor, id)
		}
	}
	for id := range route.nodeConsecutiveFail {
		if !nodes[id] {
			delete(route.nodeConsecutiveFail, id)
		}
	}
	if !items[route.ProbeItemID] || !nodes[route.ProbeModelID] {
		route.ProbeItemID, route.ProbeModelID = 0, 0
	}
	if !items[route.CurrentItemID] {
		route.CurrentItemID = 0
	}
	if route.CurrentModelID != 0 && !nodes[route.CurrentModelID] {
		route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = 0, 0, 0
		route.affinityArmed = false
	}
}

func itemOf(group model.Group, itemID int) model.GroupItem {
	for _, item := range group.Items {
		if item.ID == itemID {
			return item
		}
	}
	return model.GroupItem{}
}

func cloneRouteState(route RouteState) RouteState {
	route.Cooldowns = maps.Clone(route.Cooldowns)
	route.NodeCooldowns = maps.Clone(route.NodeCooldowns)
	route.KeyHealth = maps.Clone(route.KeyHealth)
	route.RRCursor = maps.Clone(route.RRCursor)
	route.nodeConsecutiveFail = maps.Clone(route.nodeConsecutiveFail)
	return route
}

func publishRouteLocked(route *RouteState) {
	message := cloneRouteState(*route)
	for stream := range routeStreams {
		select {
		case stream <- message:
		default:
			delete(routeStreams, stream)
			close(stream)
		}
	}
}

func OpenRouteStream() chan RouteState {
	routeMu.Lock()
	defer routeMu.Unlock()
	stream := make(chan RouteState, routeStreamBuffer)
	routeStreams[stream] = struct{}{}
	return stream
}

func CloseRouteStream(stream chan RouteState) {
	routeMu.Lock()
	defer routeMu.Unlock()
	if _, exists := routeStreams[stream]; exists {
		delete(routeStreams, stream)
		close(stream)
	}
}
