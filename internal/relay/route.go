package relay

import (
	"maps"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

// CooldownDetail 描述节点熔断或授权冷却的触发依据，供分组页悬浮/点击溯源。
type CooldownDetail struct {
	Until            int64  `json:"until"`
	EventID          string `json:"event_id,omitempty"`
	DecisionReason   string `json:"decision_reason,omitempty"`
	FailureClass     string `json:"failure_class,omitempty"`
	HTTPStatus       int    `json:"http_status,omitempty"`
	ErrorSummary     string `json:"error_summary,omitempty"`
	TriggerRequestID string `json:"trigger_request_id,omitempty"`
	TriggerAttemptNo int    `json:"trigger_attempt_no,omitempty"`
	UpdatedAt        int64  `json:"updated_at,omitempty"`
}

// RouteState 按分组保存节点路由，凭据健康状态由全局注册表补齐。
// 渠道模型主键唯一标识一个节点，不同上游模型不会混用凭据池或熔断状态。
type RouteState struct {
	GroupID             int                    `json:"group_id"`
	Revision            uint64                 `json:"revision"`
	CurrentItemID       int                    `json:"current_item_id"`
	CurrentModelID      int                    `json:"current_model_id"`
	ProbeItemID         int                    `json:"probe_item_id"`
	ProbeModelID        int                    `json:"probe_model_id"`
	AffinityUntil       int64                  `json:"affinity_until"`
	Cooldowns           map[int]int64          `json:"cooldowns"`
	NodeCooldowns       map[int]int64          `json:"node_cooldowns"`
	CooldownDetails     map[int]CooldownDetail `json:"cooldown_details,omitempty"`
	NodeCooldownDetails map[int]CooldownDetail `json:"node_cooldown_details,omitempty"`
	KeyHealth           map[int]KeyHealthState `json:"key_health"`
	RRCursor            map[int]int            `json:"rr_cursor"` // 各渠道模型节点下一次轮询的起始下标。

	configVersion       uint64
	affinityArmed       bool
	probeSequence       uint64               // 当前占用恢复探测槽的请求序号，防止较早请求迟到误清探测。
	grantCooldownSeq    map[int]uint64       // 成员授权冷却对应的请求序号。
	nodeCooldownSeq     map[int]uint64       // 节点熔断对应的请求序号。
	nodeConsecutiveFail map[int]int          // 节点自身错误（5xx、网络异常、超时等）的连续失败次数。
	nodeFailingKeys     map[int]map[int]bool // 节点连续出现凭据异常（401、429、402）的不同凭据主键集合。
}

// RouteFailureDecision 描述一次上游失败在路由与健康层产生的实际决策，供尝试轨迹直接消费。
type RouteFailureDecision struct {
	Exhausted          bool
	FailureClass       failureClass
	HTTPStatus         int
	Applied            bool
	IgnoredReason      string
	KeyAction          string // "" | "invalid" | "cooling"
	GrantAction        string // "" | "cooldown"
	NodeAction         string // "" | "circuit_open" | "probe_failed"
	RouteAction        string // "retry_same_node" | "failover_next_node" | "manual_retry_backoff" | "circuit_open" | "probe_failed" | "ignored"
	DecisionReason     string
	CooldownUntil      int64
	IsProbe            bool
	AttemptsUsed       int
	AttemptLimit       int
	DistinctFailedKeys int
	AvailableKeys      int
	HealthEventIDs     []string
}

const (
	routeSourceManual   = "manual"
	routeSourcePrimary  = "primary"
	routeSourceFailover = "failover"
	routeSourceAffinity = "affinity"
	routeSourceProbe    = "probe"
)

// routeSelection 是单次选路与配置校验的原子结果。
type routeSelection struct {
	item        model.GroupItem
	grant       model.ChannelGrant
	channel     model.Channel
	attempt     KeyAttempt
	routeSeq    uint64        // 选路单调序号，绑定探测所有权与授权/节点冷却顺序保护。
	isProbe     bool          // true 表示本次选路占用了该节点的熔断恢复探测槽。
	routeSource string        // 本次实际选路来源：manual | primary | failover | affinity | probe。
	waitFor     time.Duration // > 0 表示命中节点仅有已尝试凭据且尚未到达重试间隔，需等待后重新选路。
	waitReason  string        // 当 waitFor > 0 或 exhausted == true 时给出可读等待原因码。
	exhausted   bool          // true 表示本轮全部候选耗尽，需等待下一轮。
}

const routeStreamBuffer = 32

var (
	routeMu       sync.Mutex
	routeSeq      uint64
	routeRev      uint64
	routes        = make(map[int]*RouteState)
	routeStreams  = make(map[chan RouteState]struct{})
)

func nextRouteSeqLocked() uint64 {
	routeSeq++
	return routeSeq
}

func nextRouteRevLocked() uint64 {
	routeRev++
	return routeRev
}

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
		state.NodeCooldownDetails = make(map[int]CooldownDetail)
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
	route.Revision = nextRouteRevLocked()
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
		seq := nextRouteSeqLocked()
		if cooling {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = node.id, item.ID, seq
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
func selectGroupTarget(group model.Group, triedItems, brokenItems, excludeNodes map[int]bool, nextRetryAt map[int]time.Time, requestID string, nextAttemptNo int) routeSelection {
	model.NormalizeGroupRelayConfig(&group.RelayConfig)
	var probeStartedEvent *model.RelayHealthEvent

	routeMu.Lock()
	route := groupRouteLocked(group)
	nowTime := time.Now()
	now := nowTime.UnixMilli()
	nodes := orderedNodes(group.Items)
	retryCap := time.Duration(group.RelayConfig.MemberRetryIntervalSeconds) * time.Second
	disabledNodes := make(map[int]bool)

	tryNode := func(node routeNode, cooling bool, source string) (routeSelection, bool) {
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
					disabledNodes[node.id] = true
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
				seq := nextRouteSeqLocked()
				if cooling {
					route.ProbeModelID, route.ProbeItemID, route.probeSequence = node.id, item.ID, seq
					evt := model.RelayHealthEvent{
						EventID:          op.NewHealthEventID(),
						OccurredAt:       now,
						Scope:            "node",
						EventType:        "probe_started",
						PreviousState:    "circuit_open",
						NewState:         "probing",
						GroupID:          group.ID,
						GroupName:        group.Name,
						ChannelID:        channel.ID,
						ChannelName:      channel.Name,
						ChannelModelID:   node.id,
						TargetModel:      grant.ChannelModel.Name,
						ChannelKeyID:     grant.ChannelKey.ID,
						KeyName:          grant.ChannelKey.Name,
						GroupItemID:      item.ID,
						TriggerRequestID: requestID,
						TriggerAttemptNo: nextAttemptNo,
						DecisionReason:   "cooldown_elapsed_probe",
					}
					probeStartedEvent = &evt
				} else {
					route.CurrentModelID, route.CurrentItemID = node.id, item.ID
				}
				attempt := BeginKeyAttempt(grant.ChannelKey.ID, grant.ChannelModel.ChannelID)
				publishRouteLocked(group, route)
				return routeSelection{
					item:        item,
					grant:       grant,
					channel:     channel,
					attempt:     attempt,
					routeSeq:    seq,
					isProbe:     cooling,
					routeSource: source,
				}, true
			}
			if !untriedOnly && earliestWait > 0 {
				if earliestWait > retryCap {
					earliestWait = retryCap
				}
				return routeSelection{waitFor: earliestWait, waitReason: "retry_backoff"}, true
			}
		}
		return routeSelection{}, false
	}

	var result routeSelection
	if group.Mode == model.GroupModeManual {
		active := itemOf(group, group.ActiveItemID)
		if active.ChannelModelID == 0 {
			result = routeSelection{exhausted: true, waitReason: "manual_unselected"}
		} else if excludeNodes[active.ChannelModelID] {
			result = routeSelection{exhausted: true, waitReason: "retry_backoff"}
		} else {
			found := false
			for _, node := range nodes {
				if node.id != active.ChannelModelID {
					continue
				}
				if selection, ok := tryNode(node, false, routeSourceManual); ok {
					result = selection
					found = true
				}
				break
			}
			if !found {
				result = routeSelection{exhausted: true, waitReason: "no_available_member"}
			}
		}
		routeMu.Unlock()
		return result
	}

	// 找到当前配置中首个拥有可用成员的节点作为首选节点，避免静态禁用渠道排首位时误报为故障转移。
	findPrimaryNodeID := func(skipDisabled bool) int {
		for _, node := range nodes {
			if skipDisabled && disabledNodes[node.id] {
				continue
			}
			for _, item := range node.items {
				if item.Available {
					return node.id
				}
			}
		}
		return 0
	}
	primaryNodeID := findPrimaryNodeID(false)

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
			source := routeSourceAffinity
			if node.id == primaryNodeID {
				source = routeSourcePrimary
			}
			if selection, ok := tryNode(node, false, source); ok {
				routeMu.Unlock()
				if probeStartedEvent != nil {
					op.RecordHealthEvent(*probeStartedEvent)
				}
				return selection
			}
		}
		route.AffinityUntil = 0
	}
	hasNodes := len(nodes) > 0
	allCircuitOpen := hasNodes
	for _, node := range nodes {
		if excludeNodes[node.id] {
			allCircuitOpen = false
			continue
		}
		deadline, cooling := route.NodeCooldowns[node.id]
		if cooling && (deadline > now || route.ProbeModelID != 0) {
			continue
		}
		allCircuitOpen = false
		source := routeSourceFailover
		if cooling {
			source = routeSourceProbe
		} else if primaryNodeID == 0 || node.id == primaryNodeID {
			source = routeSourcePrimary
		}
		if selection, ok := tryNode(node, cooling, source); ok {
			routeMu.Unlock()
			if probeStartedEvent != nil {
				op.RecordHealthEvent(*probeStartedEvent)
			}
			return selection
		}
		// 若首选节点在实时校验中发现渠道已停用，仅跳过实时停用节点顺延首选资格，不跳过此前失败的候选节点。
		if node.id == primaryNodeID && disabledNodes[node.id] {
			primaryNodeID = findPrimaryNodeID(true)
		}
	}
	waitReason := "no_available_member"
	if len(excludeNodes) > 0 || len(triedItems) > 0 {
		waitReason = "retry_backoff"
	} else if allCircuitOpen {
		waitReason = "all_nodes_circuit_open"
	}
	routeMu.Unlock()
	return routeSelection{exhausted: true, waitReason: waitReason}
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

// recordRouteFailureForAttempt 兼容现有调用方与测试，返回本请求是否应放弃当前节点。
func recordRouteFailureForAttempt(group model.Group, itemID int, attempt KeyAttempt, failures int, err error) bool {
	return recordRouteFailureWithDecision(group, itemID, attempt, 0, failures, err, healthEventMeta{}).Exhausted
}

// recordRouteFailureWithDecision 按请求发起时的凭据版本与选路序号记录失败，并返回结构化决策结果：
// 1. 旧版本凭据返回的错误不污染新凭据健康状态，也不贡献节点熔断计数；
// 2. 凭据异常按不同异常凭据数统计，同一把坏 Key 并发失败不会误熔断健康节点；
// 3. 普通客户端/未知错误（failureOther，如 HTTP 400）允许本请求换节点重试，但不熔断共享节点；
// 4. 已删除的分组禁止由迟到失败重建路由状态；
// 5. 所有实际发生的熔断与冷却同步记录到独立健康事件并返回事件 ID。
func recordRouteFailureWithDecision(group model.Group, itemID int, attempt KeyAttempt, attemptSeq uint64, failures int, err error, meta healthEventMeta) RouteFailureDecision {
	item := itemOf(group, itemID)
	class := classifyUpstreamError(err)
	httpStatus, _, _ := upstreamErrorDetails(err)
	meta.HTTPStatus = httpStatus
	if item.ID == 0 {
		return RouteFailureDecision{
			Exhausted:     true,
			FailureClass:  class,
			HTTPStatus:    httpStatus,
			Applied:       false,
			IgnoredReason: "item_not_found",
			RouteAction:   "ignored",
		}
	}
	if attempt.KeyID == 0 {
		attempt.KeyID = item.ChannelKeyID
	}
	if meta.GroupID == 0 {
		meta.GroupID = group.ID
	}
	if meta.GroupName == "" {
		meta.GroupName = group.Name
	}
	if meta.ChannelID == 0 {
		meta.ChannelID = item.ChannelID
	}
	if meta.ChannelName == "" {
		meta.ChannelName = item.ChannelName
	}
	if meta.ChannelModelID == 0 {
		meta.ChannelModelID = item.ChannelModelID
	}
	if meta.TargetModel == "" {
		meta.TargetModel = item.ModelName
	}
	if meta.ChannelKeyID == 0 {
		meta.ChannelKeyID = item.ChannelKeyID
	}
	if meta.KeyName == "" {
		meta.KeyName = item.KeyName
	}
	if meta.GroupItemID == 0 {
		meta.GroupItemID = item.ID
	}

	latest, groupDeleted := resolveLatestGroup(group)
	model.NormalizeGroupRelayConfig(&latest.RelayConfig)

	decision := RouteFailureDecision{
		FailureClass: class,
		HTTPStatus:   httpStatus,
		AttemptsUsed: failures,
		AttemptLimit: latest.RelayConfig.MemberMaxAttempts,
	}
	sanitizedSummary := sanitizeErrorSummary(err.Error(), meta.Secret)

	staleKeyResult := false
	switch class {
	case failureKeyInvalid:
		mut := markKeyInvalidForAttemptDetailed(attempt, item.ChannelID, err.Error(), meta)
		staleKeyResult = !mut.Applied
		if mut.Applied {
			decision.KeyAction = "invalid"
			if mut.EventID != "" {
				decision.HealthEventIDs = append(decision.HealthEventIDs, mut.EventID)
			}
		}
	case failureKeyCooldown:
		mut := markKeyCoolingForAttemptDetailed(attempt, item.ChannelID, keyCooldownDuration(err, latest.RelayConfig), err.Error(), meta)
		staleKeyResult = !mut.Applied
		if mut.Applied {
			decision.KeyAction = "cooling"
			decision.CooldownUntil = mut.Until
			if mut.EventID != "" {
				decision.HealthEventIDs = append(decision.HealthEventIDs, mut.EventID)
			}
		}
	}

	var pendingEvents []model.RelayHealthEvent

	routeMu.Lock()
	// 已被删除的分组禁止重建路由状态；若残留内存中仅释放当前请求占用的探测槽。
	if groupDeleted {
		if route := routes[group.ID]; route != nil && isProbeOwnerLocked(route, item.ChannelModelID, itemID, attemptSeq) {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		}
		routeMu.Unlock()
		decision.Exhausted = true
		decision.Applied = false
		decision.IgnoredReason = "group_deleted"
		decision.RouteAction = "ignored"
		return decision
	}

	route := ensureRouteLocked(latest.ID)
	now := time.Now().UnixMilli()
	nodeID := item.ChannelModelID
	probe := isProbeOwnerLocked(route, nodeID, itemID, attemptSeq)
	decision.IsProbe = probe

	// 若该成员已在最新配置中被移除，仅释放探测占用并刷新健康视图，不修改其他节点状态。
	if itemOf(latest, itemID).ID == 0 {
		if probe {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		routeMu.Unlock()
		decision.Exhausted = true
		decision.Applied = false
		decision.IgnoredReason = "member_removed"
		decision.RouteAction = "ignored"
		return decision
	}

	// 已被替换或人工恢复的旧凭据版本迟到失败，不计入节点失败或熔断。
	if staleKeyResult {
		if probe {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		routeMu.Unlock()
		decision.Exhausted = failures >= latest.RelayConfig.MemberMaxAttempts || probe
		decision.Applied = false
		decision.IgnoredReason = "stale_key_generation"
		decision.RouteAction = "ignored"
		return decision
	}

	decision.Applied = true
	seq := attemptSeq
	if seq == 0 {
		seq = nextRouteSeqLocked()
	}

	switch class {
	case failureGrantCooldown:
		until := now + int64(latest.RelayConfig.KeyCooldownSeconds)*1000
		if seq >= route.grantCooldownSeq[itemID] {
			eventID := op.NewHealthEventID()
			route.Cooldowns[itemID] = until
			route.grantCooldownSeq[itemID] = seq
			route.CooldownDetails[itemID] = CooldownDetail{
				Until:            until,
				EventID:          eventID,
				DecisionReason:   "grant_access_error",
				FailureClass:     class.String(),
				HTTPStatus:       httpStatus,
				ErrorSummary:     sanitizedSummary,
				TriggerRequestID: meta.RequestID,
				TriggerAttemptNo: meta.AttemptNo,
				UpdatedAt:        now,
			}
			decision.GrantAction = "cooldown"
			decision.CooldownUntil = until
			decision.DecisionReason = "grant_access_error"
			decision.HealthEventIDs = append(decision.HealthEventIDs, eventID)
			pendingEvents = append(pendingEvents, model.RelayHealthEvent{
				EventID:          eventID,
				OccurredAt:       now,
				Scope:            "grant",
				EventType:        "grant_cooldown",
				PreviousState:    "ok",
				NewState:         "cooling",
				GroupID:          latest.ID,
				GroupName:        latest.Name,
				ChannelID:        meta.ChannelID,
				ChannelName:      meta.ChannelName,
				ChannelModelID:   nodeID,
				TargetModel:      meta.TargetModel,
				ChannelKeyID:     meta.ChannelKeyID,
				KeyName:          meta.KeyName,
				GroupItemID:      itemID,
				TriggerRequestID: meta.RequestID,
				TriggerAttemptNo: meta.AttemptNo,
				FailureClass:     class.String(),
				DecisionReason:   "grant_access_error",
				HTTPStatus:       httpStatus,
				ErrorSummary:     sanitizedSummary,
				CooldownUntil:    until,
			})
		}
	case failureKeyInvalid, failureKeyCooldown:
		// 凭据级错误按不同异常凭据去重计数，同一把坏 Key 并发失败只计 1 次。
		if route.nodeFailingKeys[nodeID] == nil {
			route.nodeFailingKeys[nodeID] = make(map[int]bool)
		}
		route.nodeFailingKeys[nodeID][item.ChannelKeyID] = true
	case failureNode:
		// 节点级异常（5xx、网络错误、超时等）独立累计。
		route.nodeConsecutiveFail[nodeID]++
	}

	availableKeys := 0
	for _, member := range latest.Items {
		if member.ChannelModelID != nodeID || !selectableItem(route, member, nil, now) {
			continue
		}
		availableKeys++
	}
	healthy := availableKeys > 0
	exhausted := failures >= latest.RelayConfig.MemberMaxAttempts || !healthy || probe
	distinctCount := len(route.nodeFailingKeys[nodeID])
	distinctKeyFailures := (class == failureKeyInvalid || class == failureKeyCooldown) &&
		distinctCount >= max(latest.RelayConfig.MemberMaxAttempts+1, 3)

	decision.Exhausted = exhausted
	decision.AvailableKeys = availableKeys
	decision.DistinctFailedKeys = distinctCount

	// 普通客户端/参数错误（failureOther，如 HTTP 400）允许本请求放弃该节点并切换到下一个节点，
	// 但不再直接打开共享节点熔断，避免单个坏请求连累所有正常流量。
	shouldCircuit := latest.Mode != model.GroupModeManual && exhausted &&
		(class == failureNode || probe || !healthy || distinctKeyFailures)

	if shouldCircuit {
		until := now + int64(latest.RelayConfig.MemberCooldownSeconds)*1000
		reason := "node_attempts_exhausted"
		eventType := "circuit_open"
		prevState := "ok"
		if probe {
			reason = "probe_failed"
			eventType = "probe_failed"
			prevState = "probing"
		} else if !healthy {
			reason = "no_healthy_credentials"
		} else if distinctKeyFailures {
			reason = "distinct_key_failures"
		}
		eventID := op.NewHealthEventID()
		route.NodeCooldowns[nodeID] = until
		route.nodeCooldownSeq[nodeID] = seq
		route.NodeCooldownDetails[nodeID] = CooldownDetail{
			Until:            until,
			EventID:          eventID,
			DecisionReason:   reason,
			FailureClass:     class.String(),
			HTTPStatus:       httpStatus,
			ErrorSummary:     sanitizedSummary,
			TriggerRequestID: meta.RequestID,
			TriggerAttemptNo: meta.AttemptNo,
			UpdatedAt:        now,
		}
		if route.CurrentModelID == nodeID || route.CurrentModelID == 0 {
			route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = 0, 0, 0
			route.affinityArmed = true
		}
		decision.NodeAction = eventType
		decision.RouteAction = eventType
		decision.DecisionReason = reason
		decision.CooldownUntil = until
		decision.HealthEventIDs = append(decision.HealthEventIDs, eventID)
		pendingEvents = append(pendingEvents, model.RelayHealthEvent{
			EventID:            eventID,
			OccurredAt:         now,
			Scope:              "node",
			EventType:          eventType,
			PreviousState:      prevState,
			NewState:           "circuit_open",
			GroupID:            latest.ID,
			GroupName:          latest.Name,
			ChannelID:          meta.ChannelID,
			ChannelName:        meta.ChannelName,
			ChannelModelID:     nodeID,
			TargetModel:        meta.TargetModel,
			ChannelKeyID:       meta.ChannelKeyID,
			KeyName:            meta.KeyName,
			GroupItemID:        itemID,
			TriggerRequestID:   meta.RequestID,
			TriggerAttemptNo:   meta.AttemptNo,
			FailureClass:       class.String(),
			DecisionReason:     reason,
			HTTPStatus:         httpStatus,
			ErrorSummary:       sanitizedSummary,
			AttemptsUsed:       failures,
			AttemptLimit:       latest.RelayConfig.MemberMaxAttempts,
			DistinctFailedKeys: distinctCount,
			AvailableKeys:      availableKeys,
			CooldownUntil:      until,
		})
	} else if exhausted {
		if latest.Mode == model.GroupModeManual {
			decision.RouteAction = "manual_retry_backoff"
			if decision.DecisionReason == "" {
				if !healthy {
					decision.DecisionReason = "no_healthy_credentials"
				} else {
					decision.DecisionReason = "manual_attempts_exhausted"
				}
			}
		} else {
			decision.RouteAction = "failover_next_node"
			if decision.DecisionReason == "" {
				if class == failureOther {
					decision.DecisionReason = "non_node_error_failover"
				} else {
					decision.DecisionReason = "node_attempts_exhausted"
				}
			}
		}
	} else {
		decision.RouteAction = "retry_same_node"
		if decision.DecisionReason == "" {
			if decision.KeyAction != "" {
				decision.DecisionReason = "key_" + decision.KeyAction + "_switch_key"
			} else {
				decision.DecisionReason = "retry_within_budget"
			}
		}
	}

	if probe {
		route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
	}
	route.KeyHealth = groupKeyHealth(latest.Items, now)
	publishRouteLocked(latest, route)
	routeMu.Unlock()

	for _, evt := range pendingEvents {
		op.RecordHealthEvent(evt)
	}
	return decision
}

// recordRouteSuccess 清理节点连续失败及探测状态，故障切换后的首次成功建立节点亲和。
func recordRouteSuccess(group model.Group, itemID int) {
	item := itemOf(group, itemID)
	recordRouteSuccessWithContext(group, itemID, KeyAttempt{KeyID: item.ChannelKeyID}, 0, healthEventMeta{})
}

// recordRouteSuccessForAttempt 按凭据版本与请求序号应用成功结果，并重置节点错误与异常凭据统计。
func recordRouteSuccessForAttempt(group model.Group, itemID int, attempt KeyAttempt) {
	recordRouteSuccessWithContext(group, itemID, attempt, 0, healthEventMeta{})
}

func recordRouteSuccessWithContext(group model.Group, itemID int, attempt KeyAttempt, attemptSeq uint64, meta healthEventMeta) []string {
	item := itemOf(group, itemID)
	if item.ID == 0 {
		return nil
	}
	if attempt.KeyID == 0 {
		attempt.KeyID = item.ChannelKeyID
	}
	if meta.GroupID == 0 {
		meta.GroupID = group.ID
	}
	if meta.GroupName == "" {
		meta.GroupName = group.Name
	}
	if meta.ChannelID == 0 {
		meta.ChannelID = item.ChannelID
	}
	if meta.ChannelName == "" {
		meta.ChannelName = item.ChannelName
	}
	if meta.ChannelModelID == 0 {
		meta.ChannelModelID = item.ChannelModelID
	}
	if meta.TargetModel == "" {
		meta.TargetModel = item.ModelName
	}
	if meta.ChannelKeyID == 0 {
		meta.ChannelKeyID = item.ChannelKeyID
	}
	if meta.KeyName == "" {
		meta.KeyName = item.KeyName
	}
	if meta.GroupItemID == 0 {
		meta.GroupItemID = item.ID
	}

	keyMut := markKeyHealthyForAttemptDetailed(attempt, meta)
	// 若本次成功来自已过期凭据版本、早于最新 Key 异常的迟到请求，或已确认 invalid 的凭据，不得清除较新的节点/授权状态。
	if attempt.Generation != 0 && !keyMut.Applied {
		return nil
	}

	var eventIDs []string
	if keyMut.EventID != "" {
		eventIDs = append(eventIDs, keyMut.EventID)
	}
	var pendingEvents []model.RelayHealthEvent

	latest, groupDeleted := resolveLatestGroup(group)
	routeMu.Lock()
	route := routes[latest.ID]
	if route == nil || groupDeleted {
		if route != nil && isProbeOwnerLocked(route, item.ChannelModelID, itemID, attemptSeq) {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		}
		routeMu.Unlock()
		return eventIDs
	}

	now := time.Now().UnixMilli()
	nodeID := item.ChannelModelID
	isProbeOwner := isProbeOwnerLocked(route, nodeID, itemID, attemptSeq)

	if itemOf(latest, itemID).ID == 0 {
		if isProbeOwner {
			route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		}
		route.KeyHealth = groupKeyHealth(latest.Items, now)
		publishRouteLocked(latest, route)
		routeMu.Unlock()
		return eventIDs
	}

	// 仅当本请求不早于节点当前熔断序号时，才清零节点累计失败，避免较早请求迟到覆盖较新熔断。
	if attemptSeq == 0 || route.nodeCooldownSeq[nodeID] <= attemptSeq {
		route.nodeConsecutiveFail[nodeID] = 0
		delete(route.nodeFailingKeys, nodeID)
	}
	// 仅当本请求不早于当前授权冷却序号时才解除授权冷却。
	if _, hadGrantCooldown := route.Cooldowns[itemID]; hadGrantCooldown && (attemptSeq == 0 || route.grantCooldownSeq[itemID] <= attemptSeq) {
		delete(route.Cooldowns, itemID)
		delete(route.CooldownDetails, itemID)
		delete(route.grantCooldownSeq, itemID)
		eventID := op.NewHealthEventID()
		eventIDs = append(eventIDs, eventID)
		pendingEvents = append(pendingEvents, model.RelayHealthEvent{
			EventID:          eventID,
			OccurredAt:       now,
			Scope:            "grant",
			EventType:        "grant_recovered",
			PreviousState:    "cooling",
			NewState:         "ok",
			GroupID:          latest.ID,
			GroupName:        latest.Name,
			ChannelID:        meta.ChannelID,
			ChannelName:      meta.ChannelName,
			ChannelModelID:   nodeID,
			TargetModel:      meta.TargetModel,
			ChannelKeyID:     meta.ChannelKeyID,
			KeyName:          meta.KeyName,
			GroupItemID:      itemID,
			TriggerRequestID: meta.RequestID,
			TriggerAttemptNo: meta.AttemptNo,
			DecisionReason:   "request_succeeded",
		})
	}
	if isProbeOwner {
		route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		delete(route.NodeCooldowns, nodeID)
		delete(route.NodeCooldownDetails, nodeID)
		delete(route.nodeCooldownSeq, nodeID)
		route.nodeConsecutiveFail[nodeID] = 0
		delete(route.nodeFailingKeys, nodeID)
		if route.CurrentModelID == 0 || route.AffinityUntil <= now {
			route.CurrentModelID, route.CurrentItemID, route.AffinityUntil = nodeID, itemID, 0
		}
		eventID := op.NewHealthEventID()
		eventIDs = append(eventIDs, eventID)
		pendingEvents = append(pendingEvents, model.RelayHealthEvent{
			EventID:          eventID,
			OccurredAt:       now,
			Scope:            "node",
			EventType:        "probe_recovered",
			PreviousState:    "probing",
			NewState:         "ok",
			GroupID:          latest.ID,
			GroupName:        latest.Name,
			ChannelID:        meta.ChannelID,
			ChannelName:      meta.ChannelName,
			ChannelModelID:   nodeID,
			TargetModel:      meta.TargetModel,
			ChannelKeyID:     meta.ChannelKeyID,
			KeyName:          meta.KeyName,
			GroupItemID:      itemID,
			TriggerRequestID: meta.RequestID,
			TriggerAttemptNo: meta.AttemptNo,
			DecisionReason:   "probe_succeeded",
		})
	}
	if route.CurrentModelID == nodeID && route.affinityArmed {
		route.affinityArmed = false
		if latest.Mode != model.GroupModeManual && latest.RelayConfig.MemberAffinitySeconds > 0 {
			route.AffinityUntil = now + int64(latest.RelayConfig.MemberAffinitySeconds)*1000
		}
	}
	route.KeyHealth = groupKeyHealth(latest.Items, now)
	publishRouteLocked(latest, route)
	routeMu.Unlock()

	for _, evt := range pendingEvents {
		op.RecordHealthEvent(evt)
	}
	return eventIDs
}

// releaseRouteProbe 归还被客户端取消或人工中止的探测占用（兼容旧签名）。
func releaseRouteProbe(group model.Group, itemID int) {
	releaseRouteProbeForAttempt(group, itemID, 0)
}

// releaseRouteProbeForAttempt 严格校验探测所有者序号后归还探测占用。
func releaseRouteProbeForAttempt(group model.Group, itemID int, attemptSeq uint64) {
	latest, _ := resolveLatestGroup(group)
	item := itemOf(group, itemID)
	routeMu.Lock()
	defer routeMu.Unlock()
	route := routes[latest.ID]
	if route == nil {
		return
	}
	nodeID := item.ChannelModelID
	if nodeID == 0 {
		nodeID = route.ProbeModelID
	}
	if isProbeOwnerLocked(route, nodeID, itemID, attemptSeq) {
		route.ProbeModelID, route.ProbeItemID, route.probeSequence = 0, 0, 0
		publishRouteLocked(latest, route)
	}
}

func isProbeOwnerLocked(route *RouteState, nodeID, itemID int, attemptSeq uint64) bool {
	if route == nil || route.ProbeItemID == 0 || route.ProbeItemID != itemID {
		return false
	}
	if nodeID != 0 && route.ProbeModelID != nodeID {
		return false
	}
	if attemptSeq != 0 && route.probeSequence != 0 && route.probeSequence != attemptSeq {
		return false
	}
	return true
}

func resolveLatestGroup(group model.Group) (model.Group, bool) {
	if group.ConfigVersion > 0 && db.GetDB() != nil {
		latest, err := op.GroupGet(group.ID)
		if err != nil {
			return group, true
		}
		if latest.ConfigVersion >= group.ConfigVersion {
			return latest, false
		}
	}
	return group, false
}

func newRouteState(groupID int) RouteState {
	return RouteState{
		GroupID:             groupID,
		Cooldowns:           make(map[int]int64),
		NodeCooldowns:       make(map[int]int64),
		CooldownDetails:     make(map[int]CooldownDetail),
		NodeCooldownDetails: make(map[int]CooldownDetail),
		KeyHealth:           make(map[int]KeyHealthState),
		RRCursor:            make(map[int]int),
		grantCooldownSeq:    make(map[int]uint64),
		nodeCooldownSeq:     make(map[int]uint64),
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
			delete(route.CooldownDetails, id)
			delete(route.grantCooldownSeq, id)
		}
	}
	for id := range route.NodeCooldowns {
		if !nodes[id] {
			delete(route.NodeCooldowns, id)
			delete(route.NodeCooldownDetails, id)
			delete(route.nodeCooldownSeq, id)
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
		route.ProbeItemID, route.ProbeModelID, route.probeSequence = 0, 0, 0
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
	route.CooldownDetails = maps.Clone(route.CooldownDetails)
	route.NodeCooldownDetails = maps.Clone(route.NodeCooldownDetails)
	route.KeyHealth = maps.Clone(route.KeyHealth)
	route.RRCursor = maps.Clone(route.RRCursor)
	route.grantCooldownSeq = maps.Clone(route.grantCooldownSeq)
	route.nodeCooldownSeq = maps.Clone(route.nodeCooldownSeq)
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
	route.Revision = nextRouteRevLocked()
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
