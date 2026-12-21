package relay

import (
	"maps"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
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

	configVersion       uint64
	affinityArmed       bool
	nodeConsecutiveFail map[int]int          // 节点自身错误（5xx、网络异常、超时等）的连续失败次数。
	nodeFailingKeys     map[int]map[int]bool // 节点连续出现凭据异常（401、429、402）的不同凭据主键集合。
}

// routeSelection 是单次选路与配置校验的原子结果。
type routeSelection struct {
	item      model.GroupItem
	grant     model.ChannelGrant
	channel   model.Channel
	attempt   KeyAttempt
	waitFor   time.Duration // > 0 表示命中节点仅有已尝试凭据且尚未到达重试间隔，需等待后重新选路。
	exhausted bool          // true 表示本轮全部候选耗尽，需等待下一轮。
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
	return normalizeRouteSnapshot(group, state)
}

// normalizeRouteSnapshot 对手动模式快照区分“已选中节点（CurrentModelID）”与“实际调度凭据（CurrentItemID）”：
// 1. CurrentModelID 始终反映人工锁定的渠道模型节点；
// 2. CurrentItemID 保留该节点下最近一次实际调度的成员，尚未调度或已切换节点时为 0，不再被 active_item_id 覆盖；
// 3. 手动模式不暴露故障转移的探测、亲和与节点熔断状态。
func normalizeRouteSnapshot(group model.Group, state RouteState) RouteState {
	if group.Mode == model.GroupModeManual {
		activeModelID := itemOf(group, group.ActiveItemID).ChannelModelID
		state.CurrentModelID = activeModelID
		if activeModelID == 0 || itemOf(group, state.CurrentItemID).ChannelModelID != activeModelID {
			state.CurrentItemID = 0
		}
		state.ProbeItemID, state.ProbeModelID, state.AffinityUntil = 0, 0, 0
		state.NodeCooldowns = make(map[int]int64)
	}
	return state
}

// SyncRouteMembers 按最新分组配置裁剪已移除成员的共享运行状态，禁止旧版本快照反向清理。
func SyncRouteMembers(group model.Group) {
	routeMu.Lock()
	defer routeMu.Unlock()
	route := routes[group.ID]
	if route == nil {
		return
	}
	if group.ConfigVersion != 0 && group.ConfigVersion < route.configVersion {
		return
	}
	if group.ConfigVersion > route.configVersion {
		route.configVersion = group.ConfigVersion
	}
	route.retainMembers(group.Items)
	if group.Mode == model.GroupModeManual {
		activeModelID := itemOf(group, group.ActiveItemID).ChannelModelID
		if route.CurrentModelID != activeModelID {
			route.CurrentModelID = activeModelID
			route.CurrentItemID = 0
		} else if activeModelID == 0 || itemOf(group, route.CurrentItemID).ChannelModelID != activeModelID {
			route.CurrentItemID = 0
		}
	}
	route.KeyHealth = groupKeyHealth(group.Items, time.Now().UnixMilli())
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
				publishRouteLocked(group, route)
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
				publishRouteLocked(group, route)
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
		publishRouteLocked(group, route)
		return item
	}
	return model.GroupItem{}
}

// selectGroupTarget 结合重试间隔与授权/渠道实时校验选出本次实际发起请求的目标。
// 若目标节点只剩尚未到达重试间隔的健康凭据，则返回 waitFor 且不推进轮询游标、不占用恢复探测槽，
// 让调用方在等待结束后重新读取最新分组配置并再次选路。
func selectGroupTarget(group model.Group, triedItems, brokenItems, excludeNodes map[int]bool, nextRetryAt map[int]time.Time) routeSelection {
	model.NormalizeGroupRelayConfig(&group.RelayConfig)
	routeMu.Lock()
	defer routeMu.Unlock()
	route := groupRouteLocked(group)
	nowTime := time.Now()
	now := nowTime.UnixMilli()
	nodes := orderedNodes(group.Items)
	retryCap := time.Duration(group.RelayConfig.MemberRetryIntervalSeconds) * time.Second

	tryNode := func(node routeNode, cooling bool) (routeSelection, bool) {
		if len(node.items) == 0 {
			return routeSelection{}, false
		}
		start := 0
		if group.KeyStrategy == model.GroupKeyStrategyRoundRobin {
			start = route.RRCursor[node.id] % len(node.items)
		}
		var earliestWait time.Duration
		for _, untriedOnly := range []bool{true, false} {
			for i := range node.items {
				index := (start + i) % len(node.items)
				item := node.items[index]
				if (untriedOnly && triedItems[item.ID]) || !selectableItem(route, item, brokenItems, now) {
					continue
				}
				grant, err := op.ChannelGrantGet(item.ChannelGrantID)
				if err != nil {
					brokenItems[item.ID] = true
					continue
				}
				channel, err := op.ChannelGet(grant.ChannelModel.ChannelID)
				if err != nil || !channel.Enabled {
					excludeNodes[node.id] = true
					return routeSelection{}, false
				}
				if !untriedOnly {
					if retryAt, ok := nextRetryAt[item.ID]; ok && retryAt.After(nowTime) {
						remaining := retryAt.Sub(nowTime)
						if earliestWait == 0 || remaining < earliestWait {
							earliestWait = remaining
						}
						continue
					}
				}
				if group.KeyStrategy == model.GroupKeyStrategyRoundRobin {
					route.RRCursor[node.id] = (index + 1) % len(node.items)
				}
				if cooling {
					route.ProbeModelID, route.ProbeItemID = node.id, item.ID
				} else {
					route.CurrentModelID, route.CurrentItemID = node.id, item.ID
				}
				attempt := BeginKeyAttempt(grant.ChannelKey.ID, grant.ChannelModel.ChannelID)
				publishRouteLocked(group, route)
				return routeSelection{
					item:    item,
					grant:   grant,
					channel: channel,
					attempt: attempt,
				}, true
			}
			if !untriedOnly && earliestWait > 0 {
				if earliestWait > retryCap {
					earliestWait = retryCap
				}
				return routeSelection{waitFor: earliestWait}, true
			}
		}
		return routeSelection{}, false
	}

	if group.Mode == model.GroupModeManual {
		active := itemOf(group, group.ActiveItemID)
		if active.ChannelModelID == 0 || excludeNodes[active.ChannelModelID] {
			return routeSelection{exhausted: true}
		}
		for _, node := range nodes {
			if node.id != active.ChannelModelID {
				continue
			}
			if selection, ok := tryNode(node, false); ok {
				return selection
			}
			return routeSelection{exhausted: true}
		}
		return routeSelection{exhausted: true}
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
			if selection, ok := tryNode(node, false); ok {
				return selection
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
		if selection, ok := tryNode(node, cooling); ok {
			return selection
		}
	}
	return routeSelection{exhausted: true}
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

// recordRouteFailure 返回本请求是否已耗尽该节点的本轮额度，Key 异常与节点熔断分别处理。
func recordRouteFailure(group model.Group, itemID, failures int, err error) bool {
	item := itemOf(group, itemID)
	return recordRouteFailureForAttempt(group, itemID, KeyAttempt{KeyID: item.ChannelKeyID}, failures, err)
}

// recordRouteFailureForAttempt 按请求发起时的凭据版本与序号记录失败：
// 1. 旧版本凭据返回的错误不污染新凭据健康状态，也不贡献节点熔断计数；
// 2. 凭据异常按不同异常凭据数统计，同一把坏 Key 并发失败不会误熔断健康节点；
// 3. 永不使用请求持有的旧分组快照裁剪共享路由状态，避免清除并发新增节点的冷却、游标与探测状态。
func recordRouteFailureForAttempt(group model.Group, itemID int, attempt KeyAttempt, failures int, err error) bool {
	item := itemOf(group, itemID)
	if item.ID == 0 {
		return true
	}
	if attempt.KeyID == 0 {
		attempt.KeyID = item.ChannelKeyID
	}
	latest := resolveLatestGroup(group)
	model.NormalizeGroupRelayConfig(&latest.RelayConfig)

	class := classifyUpstreamError(err)
	staleKeyResult := false
	switch class {
	case failureKeyInvalid:
		staleKeyResult = !MarkKeyInvalidForAttempt(attempt, item.ChannelID, err.Error())
	case failureKeyCooldown:
		staleKeyResult = !MarkKeyCoolingForAttempt(attempt, item.ChannelID, keyCooldownDuration(err, latest.RelayConfig), err.Error())
	}

	routeMu.Lock()
	defer routeMu.Unlock()
	route := ensureRouteLocked(latest.ID)
	now := time.Now().UnixMilli()
	nodeID := item.ChannelModelID
	probe := route.ProbeModelID == nodeID && route.ProbeItemID == itemID

	// 若该成员已在最新配置中被移除，仅释放探测占用并刷新健康视图，不修改其他节点状态。
	if itemOf(latest, itemID).ID == 0 {
		if probe {
			route.ProbeModelID, route.ProbeItemID = 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		return true
	}

	// 已被替换或人工恢复的旧凭据版本迟到失败，不计入节点失败或熔断。
	if staleKeyResult {
		if probe {
			route.ProbeModelID, route.ProbeItemID = 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		return failures >= latest.RelayConfig.MemberMaxAttempts || probe
	}

	switch class {
	case failureGrantCooldown:
		route.Cooldowns[itemID] = now + int64(latest.RelayConfig.KeyCooldownSeconds)*1000
	case failureKeyInvalid, failureKeyCooldown:
		// 凭据级错误按不同异常凭据去重计数，同一把坏 Key 并发失败只计 1 次。
		if route.nodeFailingKeys[nodeID] == nil {
			route.nodeFailingKeys[nodeID] = make(map[int]bool)
		}
		route.nodeFailingKeys[nodeID][item.ChannelKeyID] = true
	default:
		// 节点级异常（5xx、网络错误、超时等）独立累计。
		route.nodeConsecutiveFail[nodeID]++
	}

	healthy := false
	for _, member := range latest.Items {
		if member.ChannelModelID != nodeID || !selectableItem(route, member, nil, now) {
			continue
		}
		healthy = true
		break
	}
	exhausted := failures >= latest.RelayConfig.MemberMaxAttempts || !healthy || probe
	// 多把不同坏 Key 持续异常时让出节点；单把异常凭据并发失败不会误熔断存在健康备用 Key 的节点。
	distinctKeyFailures := (class == failureKeyInvalid || class == failureKeyCooldown) &&
		len(route.nodeFailingKeys[nodeID]) >= max(latest.RelayConfig.MemberMaxAttempts+1, 3)
	if latest.Mode != model.GroupModeManual && exhausted && (class == failureNode || class == failureOther || probe || !healthy || distinctKeyFailures) {
		route.NodeCooldowns[nodeID] = now + int64(latest.RelayConfig.MemberCooldownSeconds)*1000
		if route.CurrentModelID == nodeID || route.CurrentModelID == 0 {
			route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = 0, 0, 0
			route.affinityArmed = true
		}
	}
	if probe {
		route.ProbeModelID, route.ProbeItemID = 0, 0
	}
	route.KeyHealth = groupKeyHealth(latest.Items, now)
	publishRouteLocked(latest, route)
	return exhausted
}

// recordRouteSuccess 清理节点连续失败及探测状态，故障切换后的首次成功建立节点亲和。
func recordRouteSuccess(group model.Group, itemID int) {
	item := itemOf(group, itemID)
	recordRouteSuccessForAttempt(group, itemID, KeyAttempt{KeyID: item.ChannelKeyID})
}

// recordRouteSuccessForAttempt 按凭据版本与请求序号应用成功结果，并重置节点错误与异常凭据统计。
func recordRouteSuccessForAttempt(group model.Group, itemID int, attempt KeyAttempt) {
	item := itemOf(group, itemID)
	if item.ID == 0 {
		return
	}
	if attempt.KeyID == 0 {
		attempt.KeyID = item.ChannelKeyID
	}
	MarkKeyHealthyForAttempt(attempt)

	latest := resolveLatestGroup(group)
	routeMu.Lock()
	defer routeMu.Unlock()
	route := routes[latest.ID]
	if route == nil {
		return
	}
	now := time.Now().UnixMilli()
	if itemOf(latest, itemID).ID == 0 {
		if route.ProbeModelID == item.ChannelModelID && route.ProbeItemID == itemID {
			route.ProbeModelID, route.ProbeItemID = 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		return
	}
	route.nodeConsecutiveFail[item.ChannelModelID] = 0
	delete(route.nodeFailingKeys, item.ChannelModelID)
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
		if latest.Mode != model.GroupModeManual && latest.RelayConfig.MemberAffinitySeconds > 0 {
			route.AffinityUntil = now + int64(latest.RelayConfig.MemberAffinitySeconds)*1000
		}
	}
	route.KeyHealth = groupKeyHealth(latest.Items, now)
	publishRouteLocked(latest, route)
}

// releaseRouteProbe 归还被客户端取消或人工中止的探测占用。
func releaseRouteProbe(group model.Group, itemID int) {
	latest := resolveLatestGroup(group)
	routeMu.Lock()
	defer routeMu.Unlock()
	if route := routes[latest.ID]; route != nil && route.ProbeItemID == itemID {
		route.ProbeModelID, route.ProbeItemID = 0, 0
		publishRouteLocked(latest, route)
	}
}

func resolveLatestGroup(group model.Group) model.Group {
	if group.ConfigVersion > 0 {
		if latest, err := op.GroupGet(group.ID); err == nil && latest.ConfigVersion >= group.ConfigVersion {
			return latest
		}
	}
	return group
}

func newRouteState(groupID int) RouteState {
	return RouteState{
		GroupID:             groupID,
		Cooldowns:           make(map[int]int64),
		NodeCooldowns:       make(map[int]int64),
		KeyHealth:           make(map[int]KeyHealthState),
		RRCursor:            make(map[int]int),
		nodeConsecutiveFail: make(map[int]int),
		nodeFailingKeys:     make(map[int]map[int]bool),
	}
}

func ensureRouteLocked(groupID int) *RouteState {
	route := routes[groupID]
	if route == nil {
		state := newRouteState(groupID)
		route = &state
		routes[groupID] = route
	}
	return route
}

func groupRouteLocked(group model.Group) *RouteState {
	route := ensureRouteLocked(group.ID)
	if group.ConfigVersion == 0 || group.ConfigVersion >= route.configVersion {
		if group.ConfigVersion > route.configVersion {
			route.configVersion = group.ConfigVersion
		}
		route.retainMembers(group.Items)
	}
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
	for id := range route.nodeFailingKeys {
		if !nodes[id] {
			delete(route.nodeFailingKeys, id)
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
	if route.nodeFailingKeys != nil {
		cloned := make(map[int]map[int]bool, len(route.nodeFailingKeys))
		for nodeID, keys := range route.nodeFailingKeys {
			cloned[nodeID] = maps.Clone(keys)
		}
		route.nodeFailingKeys = cloned
	}
	return route
}

func publishRouteLocked(group model.Group, route *RouteState) {
	message := normalizeRouteSnapshot(group, cloneRouteState(*route))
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
