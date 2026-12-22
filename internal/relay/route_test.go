package relay

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

func routeTestGroup(keyCount int) model.Group {
	group := model.Group{ID: 1, Mode: model.GroupModeFailover, KeyStrategy: model.GroupKeyStrategyPriority, RelayConfig: model.DefaultGroupRelayConfig()}
	for i := 1; i <= keyCount; i++ {
		group.Items = append(group.Items, model.GroupItem{ID: i, GroupID: group.ID, ChannelGrantID: i, ChannelID: 1, ChannelModelID: 10, ChannelKeyID: i, KeyName: fmt.Sprintf("key-%d", i), Available: true})
	}
	return group
}

func appendBackupNode(group *model.Group) model.GroupItem {
	item := model.GroupItem{ID: 1001, GroupID: group.ID, ChannelGrantID: 1001, ChannelID: 2, ChannelModelID: 20, ChannelKeyID: 1001, Available: true}
	group.Items = append(group.Items, item)
	return item
}

func TestSingleKeyNodeFailureBudget(t *testing.T) {
	for _, strategy := range []model.GroupKeyStrategy{model.GroupKeyStrategyPriority, model.GroupKeyStrategyRoundRobin} {
		for _, status := range []int{502, 401, 429} {
			t.Run(fmt.Sprintf("%s/%d", strategy, status), func(t *testing.T) {
				resetRelayRuntime(t)
				group := routeTestGroup(1)
				group.KeyStrategy = strategy
				backup := appendBackupNode(&group)
				tried, nodes := map[int]bool{}, map[int]bool{}
				attempts := 1
				if status == 502 {
					attempts = 2
				}
				for attempt := 1; attempt <= attempts; attempt++ {
					item := pickGroupItem(group, tried, nil, nodes)
					if item.ID != 1 {
						t.Fatalf("attempt %d selected %+v", attempt, item)
					}
					tried[item.ID] = true
					exhausted := recordRouteFailure(group, item.ID, attempt, testUpstreamError(status, "upstream failure"))
					if exhausted != (attempt == attempts) {
						t.Fatalf("attempt %d exhausted=%v", attempt, exhausted)
					}
					if exhausted {
						nodes[item.ChannelModelID] = true
					} else if len(RouteStateOf(group).NodeCooldowns) != 0 {
						t.Fatal("node circuit opened before attempt budget was exhausted")
					}
				}
				if got := pickGroupItem(group, tried, nil, nodes); got.ID != backup.ID {
					t.Fatalf("exhausted node did not fail over: %+v", got)
				}
				if RouteStateOf(group).NodeCooldowns[10] <= time.Now().UnixMilli() {
					t.Fatal("exhausted node circuit was not opened")
				}
			})
		}
	}
}

func TestNodeKeyRetrySkipsBrokenMembers(t *testing.T) {
	for _, mode := range []model.GroupMode{model.GroupModeFailover, model.GroupModeManual} {
		for _, strategy := range []model.GroupKeyStrategy{model.GroupKeyStrategyPriority, model.GroupKeyStrategyRoundRobin} {
			t.Run(string(mode)+"/"+string(strategy), func(t *testing.T) {
				resetRelayRuntime(t)
				group := routeTestGroup(2)
				group.Mode, group.KeyStrategy, group.ActiveItemID = mode, strategy, 1
				backup := appendBackupNode(&group)
				tried, broken := map[int]bool{}, map[int]bool{1: true}
				for attempt := 0; attempt < 2; attempt++ {
					item := pickGroupItem(group, tried, broken, nil)
					if item.ID != 2 {
						t.Fatalf("healthy retry selected broken grant: %+v", item)
					}
					tried[item.ID] = true
				}
				broken[2] = true
				want := backup.ID
				if mode == model.GroupModeManual {
					want = 0
				}
				if got := pickGroupItem(group, tried, broken, nil); got.ID != want {
					t.Fatalf("broken node remained selectable: %+v", got)
				}
				// 所有候选耗尽后清空轮次排除，可重新检查已恢复的授权。
				clear(tried)
				clear(broken)
				ResetGroupCursors(group.ID)
				if got := pickGroupItem(group, tried, broken, nil); got.ID != 1 {
					t.Fatalf("cleared broken grant was not reconsidered: %+v", got)
				}
			})
		}
	}
}

func TestNodeBudgetFastFailoverWith100Keys(t *testing.T) {
	for _, failure := range []error{testUpstreamError(502, "bad gateway"), errNonStreamResponseTimeout, errStreamFirstEventTimeout} {
		t.Run(failure.Error(), func(t *testing.T) {
			resetRelayRuntime(t)
			group := routeTestGroup(100)
			backup := appendBackupNode(&group)
			items, nodes := map[int]bool{}, map[int]bool{}
			for attempt := 1; attempt <= 2; attempt++ {
				item := pickGroupItem(group, items, nil, nodes)
				if item.ChannelModelID != 10 || item.ChannelKeyID != attempt {
					t.Fatalf("attempt %d picked %+v", attempt, item)
				}
				items[item.ID] = true
				exhausted := recordRouteFailure(group, item.ID, attempt, failure)
				if exhausted != (attempt == 2) {
					t.Fatalf("attempt %d exhausted=%v", attempt, exhausted)
				}
				if exhausted {
					nodes[item.ChannelModelID] = true
				}
			}
			item := pickGroupItem(group, items, nil, nodes)
			if item.ID != backup.ID {
				t.Fatalf("did not immediately fail over: %+v", item)
			}
			recordRouteSuccess(group, item.ID)
			state := RouteStateOf(group)
			if state.NodeCooldowns[10] <= time.Now().UnixMilli() || state.AffinityUntil <= time.Now().UnixMilli() || state.CurrentModelID != 20 {
				t.Fatalf("missing node circuit/affinity: %+v", state)
			}
			if got := pickGroupItem(group, nil, nil, nil); got.ID != backup.ID {
				t.Fatalf("next request revisited failed node: %+v", got)
			}
			if !IsKeySelectable(1, time.Now().UnixMilli()) || !IsKeySelectable(2, time.Now().UnixMilli()) {
				t.Fatal("node error invalidated individual keys")
			}
		})
	}
}

func TestClientError400FailsOverWithoutOpeningSharedCircuit(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(100)
	backup := appendBackupNode(&group)
	items, nodes := map[int]bool{}, map[int]bool{}
	failure := testUpstreamError(400, "invalid request")
	for attempt := 1; attempt <= 2; attempt++ {
		item := pickGroupItem(group, items, nil, nodes)
		if item.ChannelModelID != 10 || item.ChannelKeyID != attempt {
			t.Fatalf("attempt %d picked %+v", attempt, item)
		}
		items[item.ID] = true
		exhausted := recordRouteFailure(group, item.ID, attempt, failure)
		if exhausted != (attempt == 2) {
			t.Fatalf("attempt %d exhausted=%v", attempt, exhausted)
		}
		if exhausted {
			nodes[item.ChannelModelID] = true
		}
	}
	// 本请求仍会立即切换到备用节点，避免单节点不兼容某参数导致卡死。
	item := pickGroupItem(group, items, nil, nodes)
	if item.ID != backup.ID {
		t.Fatalf("400 did not fail over current request to backup: %+v", item)
	}
	recordRouteSuccess(group, item.ID)
	state := RouteStateOf(group)
	if len(state.NodeCooldowns) != 0 {
		t.Fatalf("400 client error unexpectedly opened shared node circuit: %+v", state)
	}
	if state.AffinityUntil != 0 {
		t.Fatalf("400 client error unexpectedly armed backup affinity: %+v", state)
	}
	// 后续其他正常请求仍然可以正常命中主节点。
	if got := pickGroupItem(group, nil, nil, nil); got.ChannelModelID != 10 {
		t.Fatalf("next healthy request was blocked from primary node: %+v", got)
	}
}

func TestKeyStrategies(t *testing.T) {
	for _, mode := range []model.GroupMode{model.GroupModeFailover, model.GroupModeManual} {
		for _, strategy := range []model.GroupKeyStrategy{model.GroupKeyStrategyRoundRobin, model.GroupKeyStrategyPriority} {
			t.Run(string(mode)+"/"+string(strategy), func(t *testing.T) {
				resetRelayRuntime(t)
				group := routeTestGroup(3)
				group.Mode, group.KeyStrategy, group.ActiveItemID = mode, strategy, 2
				for i := 0; i < 7; i++ {
					want := 1
					if strategy == model.GroupKeyStrategyRoundRobin {
						want = i%3 + 1
					}
					item := pickGroupItem(group, nil, nil, nil)
					if item.ChannelKeyID != want {
						t.Fatalf("request %d key=%d, want %d", i, item.ChannelKeyID, want)
					}
					recordRouteSuccess(group, item.ID)
				}
				MarkKeyInvalid(1, 1, "invalid_api_key")
				MarkKeyCooling(3, 1, time.Hour, "limited")
				if item := pickGroupItem(group, nil, nil, nil); item.ChannelKeyID != 2 {
					t.Fatalf("healthy fallback key = %+v", item)
				}
				MarkKeyInvalid(2, 1, "invalid_api_key")
				if item := pickGroupItem(group, nil, nil, nil); item.ID != 0 {
					t.Fatalf("unhealthy pool remained selectable: %+v", item)
				}
				ResetKeyHealth(1)
				if item := pickGroupItem(group, nil, nil, nil); item.ChannelKeyID != 1 {
					t.Fatalf("reset key not selectable: %+v", item)
				}
			})
		}
	}
}

func TestRoundRobin100KeysAndCursorReset(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(100)
	group.KeyStrategy = model.GroupKeyStrategyRoundRobin
	for i := 0; i < 301; i++ {
		item := pickGroupItem(group, nil, nil, nil)
		if item.ChannelKeyID != i%100+1 {
			t.Fatalf("request %d key=%d, want %d", i, item.ChannelKeyID, i%100+1)
		}
		recordRouteSuccess(group, item.ID)
	}
	if got := RouteStateOf(group).RRCursor[10]; got != 1 {
		t.Fatalf("round robin cursor=%d, want 1", got)
	}
	ResetGroupCursors(group.ID)
	if got := RouteStateOf(group).RRCursor[10]; got != 0 {
		t.Fatalf("round robin cursor not reset: %d", got)
	}
	if item := pickGroupItem(group, nil, nil, nil); item.ChannelKeyID != 1 {
		t.Fatalf("cursor not reset: %+v", item)
	}
}

func TestKeyInvalidSharedAcrossGroupsWithoutNodeCircuit(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(3)
	second := group
	second.ID = 2
	item := pickGroupItem(group, nil, nil, nil)
	tried := map[int]bool{item.ID: true}
	if recordRouteFailure(group, item.ID, 1, testUpstreamError(401, "invalid_api_key")) {
		t.Fatal("one invalid key exhausted a healthy multi-key node")
	}
	if state := RouteStateOf(group); len(state.NodeCooldowns) != 0 || state.KeyHealth[1].Status != KeyHealthInvalid {
		t.Fatalf("invalid key affected entire node or missing view: %+v", state)
	}
	if got := pickGroupItem(second, nil, nil, nil); got.ChannelKeyID != 2 {
		t.Fatalf("other group selected invalid key: %+v", got)
	}
	if got := pickGroupItem(group, tried, nil, nil); got.ChannelKeyID != 2 {
		t.Fatalf("same group did not switch keys: %+v", got)
	}
	recordRouteSuccess(group, 2)
	ResetKeyHealth(1)
	if got := pickGroupItem(second, nil, nil, nil); got.ChannelKeyID != 1 {
		t.Fatalf("reset not visible across groups: %+v", got)
	}
}

func TestRepeatedKeyFailuresEventuallyCircuitAndSuccessResetsCount(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(100)
	appendBackupNode(&group)
	for attempt := 1; attempt <= 4; attempt++ {
		item := pickGroupItem(group, nil, nil, nil)
		if item.ChannelKeyID != attempt {
			t.Fatalf("attempt %d selected %+v", attempt, item)
		}
		recordRouteFailure(group, item.ID, 2, testUpstreamError(401, "invalid_api_key"))
		if attempt < 3 && len(RouteStateOf(group).NodeCooldowns) != 0 {
			t.Fatal("single-key errors opened circuit before threshold")
		}
		if attempt == 2 {
			recordRouteSuccess(group, 3)
		}
	}
	if len(RouteStateOf(group).NodeCooldowns) != 0 {
		t.Fatal("success failed to reset consecutive node failures")
	}
	item := pickGroupItem(group, nil, nil, nil)
	recordRouteFailure(group, item.ID, 2, testUpstreamError(401, "invalid_api_key"))
	if RouteStateOf(group).NodeCooldowns[10] <= time.Now().UnixMilli() {
		t.Fatal("repeated key failures never opened node circuit")
	}
}

func TestRateLimitOnlyCoolsKeyAndExpires(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(2)
	item := pickGroupItem(group, nil, nil, nil)
	failure := &upstreamError{StatusCode: 429, RetryAfter: 90 * time.Second, Err: fmt.Errorf("rate limited")}
	before := time.Now().UnixMilli()
	recordRouteFailure(group, item.ID, 1, failure)
	state := KeyHealthOf(1, before)
	if state.Status != KeyHealthCooling || state.CooldownUntil < before+90000 || len(RouteStateOf(group).NodeCooldowns) != 0 {
		t.Fatalf("rate limit scope or duration wrong: %+v", state)
	}
	if got := pickGroupItem(group, nil, nil, nil); got.ChannelKeyID != 2 {
		t.Fatalf("cooling key selected: %+v", got)
	}
	if !IsKeySelectable(1, state.CooldownUntil) {
		t.Fatal("expired rate limit not selectable")
	}
	if got := pickGroupItem(group, nil, nil, nil); got.ChannelKeyID != 1 {
		t.Fatalf("expired key did not recover: %+v", got)
	}
}

func TestModelGrantCooldownDoesNotAffectOtherModel(t *testing.T) {
	for _, status := range []int{403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			resetRelayRuntime(t)
			group := routeTestGroup(1)
			secondModel := group.Items[0]
			secondModel.ID, secondModel.ChannelModelID, secondModel.ChannelGrantID = 2, 11, 2
			group.Items = append(group.Items, secondModel)
			first := pickGroupItem(group, nil, nil, nil)
			recordRouteFailure(group, first.ID, 1, testUpstreamError(status, "model_not_found"))
			state := RouteStateOf(group)
			if state.Cooldowns[first.ID] <= time.Now().UnixMilli() || !IsKeySelectable(1, time.Now().UnixMilli()) {
				t.Fatalf("grant cooldown invalidated key: %+v", state)
			}
			if got := pickGroupItem(group, nil, nil, nil); got.ID != secondModel.ID {
				t.Fatalf("another model using same key was affected: %+v", got)
			}
		})
	}
}

func TestSameChannelModelsStayIndependentAndKeepNodeOrder(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(3)
	for i := range group.Items {
		group.Items[i].ModelName = "gpt-5"
	}
	otherModel := group.Items[2]
	otherModel.ID, otherModel.ChannelModelID, otherModel.ModelName = 4, 11, "gpt-5-2025-08-07"
	// 节点成员无需在持久化顺序中相邻，首次出现的节点顺序仍须稳定。
	group.Items = []model.GroupItem{group.Items[0], otherModel, group.Items[1], group.Items[2]}
	first := pickGroupItem(group, nil, nil, nil)
	tried := map[int]bool{first.ID: true}
	recordRouteFailure(group, first.ID, 1, testUpstreamError(502, "bad gateway"))
	second := pickGroupItem(group, tried, nil, nil)
	if second.ID != 2 {
		t.Fatalf("node keys mixed with another model: %+v", second)
	}
	tried[second.ID] = true
	recordRouteFailure(group, second.ID, 2, testUpstreamError(502, "bad gateway"))
	if got := pickGroupItem(group, tried, nil, map[int]bool{10: true}); got.ID != otherModel.ID {
		t.Fatalf("model circuit affected another upstream model: %+v", got)
	}
	if state := RouteStateOf(group); state.NodeCooldowns[10] == 0 || state.NodeCooldowns[11] != 0 {
		t.Fatalf("model circuits mixed: %+v", state)
	}
}

func TestManualModeStaysInSelectedNode(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(2)
	appendBackupNode(&group)
	group.Mode, group.ActiveItemID = model.GroupModeManual, 1
	group.Items[0].Available = false
	if got := pickGroupItem(group, nil, nil, nil); got.ID != 2 {
		t.Fatalf("disabled active key hid healthy sibling: %+v", got)
	}
	MarkKeyInvalid(2, 1, "invalid")
	if got := pickGroupItem(group, nil, nil, nil); got.ID != 0 {
		t.Fatalf("manual mode left selected node: %+v", got)
	}
	state := RouteStateOf(group)
	if state.CurrentItemID != 2 || state.CurrentModelID != 10 || state.Cooldowns == nil || state.NodeCooldowns == nil || state.KeyHealth == nil {
		t.Fatalf("manual runtime incomplete: %+v", state)
	}
}

func TestManualNodeAttemptBudgetAndRuntime(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(3)
	group.Mode, group.ActiveItemID = model.GroupModeManual, 1
	items, nodes := map[int]bool{}, map[int]bool{}
	for attempt := 1; attempt <= 2; attempt++ {
		item := pickGroupItem(group, items, nil, nodes)
		if item.ChannelKeyID != attempt {
			t.Fatalf("manual attempt %d picked %+v", attempt, item)
		}
		items[item.ID] = true
		if recordRouteFailure(group, item.ID, attempt, testUpstreamError(502, "bad gateway")) {
			nodes[item.ChannelModelID] = true
		}
	}
	if got := pickGroupItem(group, items, nil, nodes); got.ID != 0 {
		t.Fatalf("manual request exceeded node budget: %+v", got)
	}
	if state := RouteStateOf(group); state.NodeCooldowns == nil || len(state.NodeCooldowns) != 0 || state.CurrentModelID != 10 || state.CurrentItemID != 2 {
		t.Fatalf("manual runtime exposed node circuit or wrong dispatched item: %+v", state)
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	if route := routes[group.ID]; len(route.NodeCooldowns) != 0 || route.affinityArmed {
		t.Fatalf("manual failure armed node circuit/affinity: %+v", route)
	}
}

func TestManualSnapshotHidesPreviousNodeCooldowns(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(1)
	item := pickGroupItem(group, nil, nil, nil)
	recordRouteFailure(group, item.ID, 2, testUpstreamError(502, "bad gateway"))
	if len(RouteStateOf(group).NodeCooldowns) != 1 {
		t.Fatal("failover node circuit missing")
	}
	group.Mode, group.ActiveItemID = model.GroupModeManual, item.ID
	state := RouteStateOf(group)
	if state.NodeCooldowns == nil || len(state.NodeCooldowns) != 0 {
		t.Fatalf("manual snapshot exposed prior failover cooldowns: %+v", state)
	}
	group.Mode = model.GroupModeFailover
	if len(RouteStateOf(group).NodeCooldowns) != 1 {
		t.Fatal("reading manual snapshot mutated stored failover cooldowns")
	}
}

func TestManualRoundRobinSnapshotMatchesSSEAndDistinguishesNodeFromDispatchedKey(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(3)
	backup := appendBackupNode(&group)
	group.Mode = model.GroupModeManual
	group.KeyStrategy = model.GroupKeyStrategyRoundRobin
	group.ActiveItemID = 1

	// 尚未发生实际调度时：仅展示已选中的节点（CurrentModelID=10），省略当前凭据（CurrentItemID=0）。
	initial := RouteStateOf(group)
	if initial.CurrentModelID != 10 || initial.CurrentItemID != 0 {
		t.Fatalf("initial manual snapshot = %+v, want CurrentModelID=10 CurrentItemID=0", initial)
	}

	stream := OpenRouteStream()
	defer CloseRouteStream(stream)

	first := pickGroupItem(group, nil, nil, nil)
	if first.ID != 1 {
		t.Fatalf("first round-robin pick = %+v, want item 1", first)
	}
	sseFirst := <-stream
	snapFirst := RouteStateOf(group)
	if sseFirst.CurrentModelID != 10 || sseFirst.CurrentItemID != 1 || sseFirst.RRCursor[10] != 1 {
		t.Fatalf("first SSE state = %+v", sseFirst)
	}
	if snapFirst.CurrentModelID != sseFirst.CurrentModelID || snapFirst.CurrentItemID != sseFirst.CurrentItemID || snapFirst.RRCursor[10] != sseFirst.RRCursor[10] {
		t.Fatalf("first snapshot %+v != SSE %+v", snapFirst, sseFirst)
	}

	// 第二次轮询调度到 item 2：快照与 SSE 必须一致展示实际调度的 item 2，绝不回退为 active_item_id=1。
	second := pickGroupItem(group, nil, nil, nil)
	if second.ID != 2 {
		t.Fatalf("second round-robin pick = %+v, want item 2", second)
	}
	sseSecond := <-stream
	snapSecond := RouteStateOf(group)
	if sseSecond.CurrentModelID != 10 || sseSecond.CurrentItemID != 2 || sseSecond.RRCursor[10] != 2 {
		t.Fatalf("second SSE state = %+v", sseSecond)
	}
	if snapSecond.CurrentModelID != sseSecond.CurrentModelID || snapSecond.CurrentItemID != sseSecond.CurrentItemID || snapSecond.RRCursor[10] != sseSecond.RRCursor[10] {
		t.Fatalf("second snapshot %+v != SSE %+v", snapSecond, sseSecond)
	}

	// 人工切换到节点 20 后，CurrentModelID 更新为 20，旧节点的 CurrentItemID 清零。
	group.ActiveItemID = backup.ID
	SyncRouteMembers(group)
	switched := RouteStateOf(group)
	if switched.CurrentModelID != 20 || switched.CurrentItemID != 0 {
		t.Fatalf("switched manual snapshot = %+v, want CurrentModelID=20 CurrentItemID=0", switched)
	}

	// 取消手动选择后，两者均归零。
	group.ActiveItemID = 0
	SyncRouteMembers(group)
	cleared := RouteStateOf(group)
	if cleared.CurrentModelID != 0 || cleared.CurrentItemID != 0 {
		t.Fatalf("cleared manual snapshot = %+v, want both 0", cleared)
	}
}

func TestNodeProbeSingleOwnerAndRecovery(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(3)
	backup := appendBackupNode(&group)
	group.RelayConfig.MemberAffinitySeconds = 0
	pickGroupItem(group, nil, nil, nil)
	routeMu.Lock()
	routes[group.ID].NodeCooldowns[10] = time.Now().UnixMilli() - 1
	routes[group.ID].CurrentModelID, routes[group.ID].CurrentItemID = 20, backup.ID
	routeMu.Unlock()
	var probes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := pickGroupItem(group, nil, nil, nil); got.ChannelModelID == 10 {
				probes.Add(1)
			}
		}()
	}
	wg.Wait()
	if probes.Load() != 1 {
		t.Fatalf("probe owners=%d", probes.Load())
	}
	probe := RouteStateOf(group)
	if probe.ProbeModelID != 10 || probe.ProbeItemID == 0 {
		t.Fatalf("probe state missing: %+v", probe)
	}
	releaseRouteProbe(group, probe.ProbeItemID)
	item := pickGroupItem(group, nil, nil, nil)
	if item.ChannelModelID != 10 {
		t.Fatalf("released probe not available: %+v", item)
	}
	if !recordRouteFailure(group, item.ID, 1, testUpstreamError(401, "invalid_api_key")) {
		t.Fatal("failed probe had multiple attempts")
	}
	if state := RouteStateOf(group); state.ProbeModelID != 0 || state.NodeCooldowns[10] <= time.Now().UnixMilli() {
		t.Fatalf("failed probe did not rearm circuit: %+v", state)
	}
	routeMu.Lock()
	routes[group.ID].NodeCooldowns[10] = time.Now().UnixMilli() - 1
	routeMu.Unlock()
	item = pickGroupItem(group, nil, nil, nil)
	recordRouteSuccess(group, item.ID)
	if state := RouteStateOf(group); state.ProbeModelID != 0 || state.NodeCooldowns[10] != 0 || state.CurrentModelID != 10 {
		t.Fatalf("successful probe did not restore node: %+v", state)
	}
}

func TestRouteSnapshotsIndependentAndConcurrentOperations(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(8)
	group.KeyStrategy = model.GroupKeyStrategyRoundRobin
	appendBackupNode(&group)
	pickGroupItem(group, nil, nil, nil)
	snapshot := RouteStateOf(group)
	snapshot.NodeCooldowns[10] = time.Now().UnixMilli() + 100000
	snapshot.Cooldowns[1] = snapshot.NodeCooldowns[10]
	snapshot.KeyHealth[1] = KeyHealthState{Status: KeyHealthInvalid}
	if state := RouteStateOf(group); len(state.NodeCooldowns) != 0 || len(state.Cooldowns) != 0 || len(state.KeyHealth) != 0 {
		t.Fatal("snapshot mutation changed shared route")
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				stream := OpenRouteStream()
				item := pickGroupItem(group, nil, nil, nil)
				if item.ID != 0 {
					if (worker+i)%2 == 0 {
						recordRouteSuccess(group, item.ID)
					} else {
						recordRouteFailure(group, item.ID, 1, testUpstreamError(429, "limited"))
					}
					ResetKeyHealth(item.ChannelKeyID)
					releaseRouteProbe(group, item.ID)
				}
				state := RouteStateOf(group)
				state.NodeCooldowns[999] = 1
				ResetGroupCursors(group.ID)
				CloseRouteStream(stream)
			}
		}(worker)
	}
	wg.Wait()
}

func TestConcurrentSameKey401DoesNotCircuitHealthyNode(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(2)
	group.RelayConfig.MemberMaxAttempts = 1
	appendBackupNode(&group)

	// 主备策略下 20 个并发请求全部命中 Key1 且都返回 401，仅算 1 把异常凭据，不得熔断含健康 Key2 的节点。
	attempts := make([]KeyAttempt, 20)
	for i := range attempts {
		attempts[i] = BeginKeyAttempt(1, 1)
	}
	for _, att := range attempts {
		recordRouteFailureForAttempt(group, 1, att, 1, testUpstreamError(401, "invalid_api_key"))
	}
	if state := RouteStateOf(group); len(state.NodeCooldowns) != 0 {
		t.Fatalf("same-key concurrent 401 circuit-broke healthy node: %+v", state)
	}
	if got := pickGroupItem(group, nil, nil, nil); got.ChannelKeyID != 2 {
		t.Fatalf("healthy backup key in same node was skipped: %+v", got)
	}
}

func TestStaleGroupSnapshotDoesNotClearNewNodeState(t *testing.T) {
	resetRelayRuntime(t)
	staleGroup := routeTestGroup(1)
	staleGroup.ConfigVersion = 1

	updatedGroup := staleGroup
	updatedGroup.ConfigVersion = 2
	updatedGroup.Items = append([]model.GroupItem{}, staleGroup.Items...)
	backup := appendBackupNode(&updatedGroup)
	updatedGroup.KeyStrategy = model.GroupKeyStrategyRoundRobin

	// 先用新配置触发节点 B 的冷却与游标状态。
	pickGroupItem(updatedGroup, nil, nil, map[int]bool{10: true})
	recordRouteFailure(updatedGroup, backup.ID, 2, testUpstreamError(502, "bad gateway"))
	before := RouteStateOf(updatedGroup)
	if before.NodeCooldowns[backup.ChannelModelID] <= time.Now().UnixMilli() {
		t.Fatalf("expected node B to be cooling before stale failure: %+v", before)
	}

	// 节点 A 的在途请求持有旧快照（仅含节点 A）迟到失败，不得清除节点 B 的冷却与游标。
	recordRouteFailure(staleGroup, staleGroup.Items[0].ID, 1, testUpstreamError(502, "bad gateway"))
	after := RouteStateOf(updatedGroup)
	if after.NodeCooldowns[backup.ChannelModelID] != before.NodeCooldowns[backup.ChannelModelID] {
		t.Fatalf("stale snapshot cleared node B cooldown: before=%+v after=%+v", before, after)
	}
	if after.RRCursor[backup.ChannelModelID] != before.RRCursor[backup.ChannelModelID] {
		t.Fatalf("stale snapshot cleared node B cursor: before=%+v after=%+v", before, after)
	}
}

func TestManualModeFailureDecisionUsesManualRetryBackoff(t *testing.T) {
	resetRelayRuntime(t)
	group := routeTestGroup(1)
	appendBackupNode(&group)
	group.Mode, group.ActiveItemID = model.GroupModeManual, 1
	group.RelayConfig.MemberMaxAttempts = 1

	decision := recordRouteFailureWithDecision(group, 1, KeyAttempt{KeyID: 1}, 1, 1, testUpstreamError(502, "bad gateway"), healthEventMeta{})
	if !decision.Exhausted || decision.RouteAction != "manual_retry_backoff" || decision.DecisionReason != "manual_attempts_exhausted" {
		t.Fatalf("unexpected manual failure decision: %+v", decision)
	}
}

func TestManualModeNoHealthyCredentialsDecisionReason(t *testing.T) {
	for _, status := range []int{429, 401} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			resetRelayRuntime(t)
			group := routeTestGroup(1)
			appendBackupNode(&group)
			group.Mode, group.ActiveItemID = model.GroupModeManual, 1
			group.RelayConfig.MemberMaxAttempts = 2

			decision := recordRouteFailureWithDecision(group, 1, BeginKeyAttempt(1, 1), 1, 1, testUpstreamError(status, "credential failure"), healthEventMeta{})
			if !decision.Exhausted || decision.RouteAction != "manual_retry_backoff" || decision.DecisionReason != "no_healthy_credentials" {
				t.Fatalf("unexpected manual no-healthy decision: %+v", decision)
			}
		})
	}

	t.Run("healthy_sibling_exhausted_by_budget", func(t *testing.T) {
		resetRelayRuntime(t)
		group := routeTestGroup(2)
		group.Mode, group.ActiveItemID = model.GroupModeManual, 1
		group.RelayConfig.MemberMaxAttempts = 1

		decision := recordRouteFailureWithDecision(group, 1, BeginKeyAttempt(1, 1), 1, 1, testUpstreamError(429, "rate limited"), healthEventMeta{})
		if !decision.Exhausted || decision.RouteAction != "manual_retry_backoff" || decision.DecisionReason != "manual_attempts_exhausted" {
			t.Fatalf("unexpected manual budget-exhausted decision: %+v", decision)
		}
	})
}
