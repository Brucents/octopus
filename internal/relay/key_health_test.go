package relay

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"gorm.io/gorm"
)

func resetRelayRuntime(t *testing.T) {
	t.Helper()
	reset := func() {
		routeMu.Lock()
		clear(routes)
		routeSeq = 0
		routeRev = 0
		for stream := range routeStreams {
			delete(routeStreams, stream)
			close(stream)
		}
		routeMu.Unlock()
		keyHealthMu.Lock()
		clear(keyHealth)
		clear(keyRuntimes)
		keyAttemptSeq = 0
		keyHealthRev = 0
		for stream := range keyHealthStreams {
			delete(keyHealthStreams, stream)
			close(stream)
		}
		keyHealthMu.Unlock()
		mu.Lock()
		clear(requestsByID)
		clear(requestsBySeq)
		finishedOrder = nil
		totalPayloadSize = 0
		streamRevision = 0
		for stream := range watchers {
			delete(watchers, stream)
			close(stream)
		}
		mu.Unlock()
		op.ResetHealthEventsInMemory()
	}
	reset()
	t.Cleanup(reset)
}

func receiveKeyHealth(t *testing.T, stream chan KeyHealthState) KeyHealthState {
	t.Helper()
	select {
	case state, ok := <-stream:
		if !ok {
			t.Fatal("health stream unexpectedly closed")
		}
		return state
	case <-time.After(2 * time.Second):
		t.Fatal("missing health event")
		return KeyHealthState{}
	}
}

func TestKeyHealthOfUsesMemoryOnly(t *testing.T) {
	setupForwardDB(t)
	channel := createForwardChannel(t, "healthy", "https://upstream.invalid", 100)
	keys := op.ChannelKeysByChannel(channel.ID)
	queries := 0
	const callback = "test:key_health_queries"
	if err := db.GetDB().Callback().Query().Before("gorm:query").Register(callback, func(*gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.GetDB().Callback().Query().Remove(callback) })
	now := time.Now().UnixMilli()
	for _, key := range append(keys, model.ChannelKey{ID: 999999}) {
		want := KeyHealthState{ChannelKeyID: key.ID, Status: KeyHealthOK}
		if state := KeyHealthOf(key.ID, now); state != want || !IsKeySelectable(key.ID, now) {
			t.Fatalf("healthy lookup must return the in-memory default: %+v, want %+v", state, want)
		}
	}
	ChannelKeyRuntimesOf(keys)
	if summary := ChannelKeyHealthSummaryOf(keys); summary.Available != 100 {
		t.Fatalf("healthy key summary: %+v", summary)
	}
	pickGroupItem(routeTestGroup(100), nil, nil, nil)
	if queries != 0 {
		t.Fatalf("healthy routing/runtime lookups executed %d database queries", queries)
	}
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	if len(keyHealth) != 0 {
		t.Fatalf("healthy lookups retained %d registry entries", len(keyHealth))
	}
}

func TestKeyRecoveryRemovesRegistryEntries(t *testing.T) {
	for _, recovery := range []string{"success", "reset", "expiry"} {
		t.Run(recovery, func(t *testing.T) {
			resetRelayRuntime(t)
			stream := OpenKeyHealthStream()
			defer CloseKeyHealthStream(stream)
			MarkKeyCooling(1, 7, time.Minute, "temporary")
			cooling := receiveKeyHealth(t, stream)
			var restored KeyHealthState
			switch recovery {
			case "success":
				MarkKeyHealthy(1)
			case "reset":
				restored = ResetKeyHealth(1)
			case "expiry":
				restored = KeyHealthOf(1, cooling.CooldownUntil)
			}
			event := receiveKeyHealth(t, stream)
			if event.Status != KeyHealthOK || event.ChannelKeyID != 1 || event.ChannelID != 7 || event.UpdatedAt < cooling.UpdatedAt || event.CooldownUntil != 0 || event.Reason != "" {
				t.Fatalf("invalid recovery event: %+v", event)
			}
			if recovery != "success" && restored != event {
				t.Fatalf("recovery result %+v differs from event %+v", restored, event)
			}
			keyHealthMu.Lock()
			count := len(keyHealth)
			keyHealthMu.Unlock()
			if count != 0 {
				t.Fatalf("recovery retained %d registry entries", count)
			}
			KeyHealthOf(1, cooling.CooldownUntil+1)
			MarkKeyHealthy(1)
			select {
			case state := <-stream:
				t.Fatalf("healthy read/success emitted another event: %+v", state)
			default:
			}
		})
	}
}

func TestMaskChannelKey(t *testing.T) {
	for _, test := range []struct{ key, want string }{
		{"", ""},
		{"a", "••••"},
		{"12345678", "••••"},
		{"123456789", "123••••6789"},
		{"nva-test-tm0z", "nva••••tm0z"},
		{"sk-test-a21d", "sk-••••a21d"},
		{"一二三四五六七八", "••••"},
		{"一二三四五六七八九", "一二三••••六七八九"},
	} {
		if got := maskChannelKey(test.key); got != test.want {
			t.Errorf("mask %q = %q, want %q", test.key, got, test.want)
		}
	}
}

func TestKeyHealthLifecycleAndEvents(t *testing.T) {
	resetRelayRuntime(t)
	stream := OpenKeyHealthStream()
	defer CloseKeyHealthStream(stream)
	now := time.Now().UnixMilli()
	if state := KeyHealthOf(1, now); state.Status != KeyHealthOK || state.ChannelKeyID != 1 || !IsKeySelectable(1, now) {
		t.Fatalf("initial state: %+v", state)
	}
	MarkKeyCooling(1, 7, time.Minute, "rate limited")
	cooling := receiveKeyHealth(t, stream)
	if cooling.Status != KeyHealthCooling || cooling.ChannelID != 7 || cooling.CooldownUntil < now+60000 || cooling.UpdatedAt < now || IsKeySelectable(1, now) {
		t.Fatalf("cooling state: %+v", cooling)
	}
	if state := KeyHealthOf(1, cooling.CooldownUntil-1); state.Status != KeyHealthCooling {
		t.Fatalf("cooldown expired early: %+v", state)
	}
	if state := KeyHealthOf(1, cooling.CooldownUntil); state.Status != KeyHealthOK || state.CooldownUntil != 0 || state.Reason != "" {
		t.Fatalf("cooldown did not expire: %+v", state)
	}
	if state := receiveKeyHealth(t, stream); state.Status != KeyHealthOK {
		t.Fatalf("missing recovery event: %+v", state)
	}
	MarkKeyInvalid(1, 7, "invalid_api_key")
	invalid := receiveKeyHealth(t, stream)
	MarkKeyCooling(1, 7, time.Second, "must not downgrade")
	if state := KeyHealthOf(1, now+10000000); state != invalid || IsKeySelectable(1, now+10000000) {
		t.Fatalf("invalid state was downgraded or expired: %+v", state)
	}
	select {
	case state := <-stream:
		t.Fatalf("unexpected event when invalid state was retained: %+v", state)
	default:
	}
	ResetKeyHealth(1)
	if state := receiveKeyHealth(t, stream); state.Status != KeyHealthOK || !IsKeySelectable(1, now) {
		t.Fatalf("manual reset failed: %+v", state)
	}
	MarkKeyCooling(1, 7, time.Minute, "temporary")
	receiveKeyHealth(t, stream)
	MarkKeyHealthy(1)
	if state := receiveKeyHealth(t, stream); state.Status != KeyHealthOK || state.Reason != "" {
		t.Fatalf("success did not clear state: %+v", state)
	}
	MarkKeyHealthy(1)
	select {
	case state := <-stream:
		t.Fatalf("unchanged healthy state emitted: %+v", state)
	default:
	}
}

func TestClearChannelKeyHealth(t *testing.T) {
	resetRelayRuntime(t)
	MarkKeyInvalid(1, 10, "invalid")
	MarkKeyInvalid(2, 10, "invalid")
	MarkKeyCooling(3, 20, time.Hour, "limited")
	ClearChannelKeyHealth(10, 1)
	if !IsKeySelectable(1, time.Now().UnixMilli()) || IsKeySelectable(2, time.Now().UnixMilli()) {
		t.Fatal("specific-key cleanup affected other credentials")
	}
	stream := OpenKeyHealthStream()
	defer CloseKeyHealthStream(stream)
	ClearChannelKeyHealth(10)
	state := receiveKeyHealth(t, stream)
	if state.ChannelKeyID != 2 || state.Status != KeyHealthOK || state.ChannelID != 10 {
		t.Fatalf("clear event: %+v", state)
	}
	if !IsKeySelectable(2, time.Now().UnixMilli()) || IsKeySelectable(3, time.Now().UnixMilli()) {
		t.Fatal("channel cleanup crossed channel boundary")
	}
	keyHealthMu.Lock()
	_, retained := keyHealth[2]
	keyHealthMu.Unlock()
	if retained {
		t.Fatal("deleted credential retained in registry")
	}
}

func TestChannelKeyRuntimeSummaryAndMasking(t *testing.T) {
	resetRelayRuntime(t)
	keys := []model.ChannelKey{
		{ID: 3, ChannelID: 1, ChannelKeyConfig: model.ChannelKeyConfig{Name: "charlie", Key: "sk-secret-value-c333", Enabled: true}},
		{ID: 1, ChannelID: 1, ChannelKeyConfig: model.ChannelKeyConfig{Name: "alpha", Key: "sk-secret-value-a111", Enabled: true}},
		{ID: 4, ChannelID: 1, ChannelKeyConfig: model.ChannelKeyConfig{Name: "disabled", Key: "short", Enabled: false}},
		{ID: 2, ChannelID: 1, ChannelKeyConfig: model.ChannelKeyConfig{Name: "bravo", Key: "sk-secret-value-b222", Enabled: true}},
	}
	MarkKeyCooling(2, 1, time.Hour, "rate limited")
	MarkKeyInvalid(3, 1, "invalid")
	MarkKeyInvalid(4, 1, "disabled key remains excluded from invalid count")
	if got, want := ChannelKeyHealthSummaryOf(keys), (ChannelHealthSummary{Total: 4, Available: 1, Cooling: 1, Invalid: 1, Disabled: 1}); got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	runtimes := ChannelKeyRuntimesOf(keys)
	for i, name := range []string{"alpha", "bravo", "charlie", "disabled"} {
		if runtimes[i].Name != name {
			t.Fatalf("runtimes not sorted: %+v", runtimes)
		}
	}
	if runtimes[0].MaskedKey != "sk-••••a111" || runtimes[3].MaskedKey != "••••" {
		t.Fatalf("unexpected masks: %+v", runtimes)
	}
	data, err := json.Marshal(runtimes)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if strings.Contains(string(data), key.Key) {
			t.Fatalf("runtime leaked plaintext credential %d", key.ID)
		}
	}
	if got := ChannelKeyRuntimesOf(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty runtimes must be an array: %v", got)
	}
}

func TestKeyHealthStreamCongestionAndConcurrentClose(t *testing.T) {
	resetRelayRuntime(t)
	stream := OpenKeyHealthStream()
	for i := 0; i <= routeStreamBuffer; i++ {
		MarkKeyInvalid(1, 1, "invalid")
	}
	count := 0
	for range stream {
		count++
	}
	if count != routeStreamBuffer {
		t.Fatalf("buffered events = %d", count)
	}
	CloseKeyHealthStream(stream)
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				updates := OpenKeyHealthStream()
				MarkKeyInvalid(id+1, 1, "invalid")
				MarkKeyCooling(id+1, 1, time.Second, "limited")
				ResetKeyHealth(id + 1)
				MarkKeyHealthy(id + 1)
				KeyHealthOf(id+1, time.Now().UnixMilli())
				ClearChannelKeyHealth(1, id+1)
				CloseKeyHealthStream(updates)
			}
		}(worker)
	}
	wg.Wait()
}

func TestKeyHealthGenerationAndSequenceIsolation(t *testing.T) {
	resetRelayRuntime(t)

	// 1. 凭据处于健康态时发出旧请求，期间替换凭据（ClearChannelKeyHealth），旧请求迟到返回 401/429 不得污染新凭据。
	staleAttempt := BeginKeyAttempt(1, 10)
	ClearChannelKeyHealth(10, 1)
	if MarkKeyInvalidForAttempt(staleAttempt, 10, "stale 401") {
		t.Fatal("stale generation 401 should be ignored")
	}
	if MarkKeyCoolingForAttempt(staleAttempt, 10, time.Minute, "stale 429") {
		t.Fatal("stale generation 429 should be ignored")
	}
	if state := KeyHealthOf(1, time.Now().UnixMilli()); state.Status != KeyHealthOK {
		t.Fatalf("new key tainted by stale request: %+v", state)
	}

	// 2. 同一版本内，较早发出的成功请求迟到不得清除较新请求产生的 cooling 状态；较新成功请求可以清除 cooling。
	earlyReq := BeginKeyAttempt(1, 10)
	laterReq := BeginKeyAttempt(1, 10)
	newestReq := BeginKeyAttempt(1, 10)
	if !MarkKeyCoolingForAttempt(laterReq, 10, 30*time.Second, "rate limited") {
		t.Fatal("expected cooling to apply")
	}
	if MarkKeyHealthyForAttempt(earlyReq) {
		t.Fatal("older in-flight success must not clear newer cooling")
	}
	if state := KeyHealthOf(1, time.Now().UnixMilli()); state.Status != KeyHealthCooling {
		t.Fatalf("cooling cleared by stale success: %+v", state)
	}

	// 3. 多个 429 并发返回时保留更晚的冷却截止时间。
	longCool := BeginKeyAttempt(1, 10)
	shortCool := BeginKeyAttempt(1, 10)
	MarkKeyCoolingForAttempt(longCool, 10, 2*time.Minute, "long limit")
	beforeShort := KeyHealthOf(1, time.Now().UnixMilli())
	MarkKeyCoolingForAttempt(shortCool, 10, 10*time.Second, "short limit")
	afterShort := KeyHealthOf(1, time.Now().UnixMilli())
	if afterShort.CooldownUntil != beforeShort.CooldownUntil {
		t.Fatalf("shorter 429 overwrote later cooldown: got %d, want %d", afterShort.CooldownUntil, beforeShort.CooldownUntil)
	}

	// 最新成功请求可清除 cooling。
	afterAll := BeginKeyAttempt(1, 10)
	if !MarkKeyHealthyForAttempt(afterAll) || KeyHealthOf(1, time.Now().UnixMilli()).Status != KeyHealthOK {
		t.Fatalf("newest success did not clear cooling: %+v", KeyHealthOf(1, time.Now().UnixMilli()))
	}

	// 4. 已确认 invalid 后，在途成功（包括序号更新的请求）不得清除 invalid，仅人工恢复可解除。
	_ = newestReq
	inFlightSuccess := BeginKeyAttempt(1, 10)
	invalidReq := BeginKeyAttempt(1, 10)
	newerInFlight := BeginKeyAttempt(1, 10)
	MarkKeyInvalidForAttempt(invalidReq, 10, "invalid_api_key")
	if MarkKeyHealthyForAttempt(inFlightSuccess) || MarkKeyHealthyForAttempt(newerInFlight) {
		t.Fatal("in-flight success must not clear confirmed invalid")
	}
	if state := KeyHealthOf(1, time.Now().UnixMilli()); state.Status != KeyHealthInvalid {
		t.Fatalf("invalid cleared by in-flight success: %+v", state)
	}

	// 人工恢复推进 Generation，之前的请求结果全部失效。
	ResetKeyHealth(1)
	if state := KeyHealthOf(1, time.Now().UnixMilli()); state.Status != KeyHealthOK {
		t.Fatalf("manual reset failed: %+v", state)
	}
	if MarkKeyInvalidForAttempt(newerInFlight, 10, "late 401 after reset") {
		t.Fatal("pre-reset attempt should be ignored after manual reset")
	}
	if state := KeyHealthOf(1, time.Now().UnixMilli()); state.Status != KeyHealthOK {
		t.Fatalf("reset key tainted by pre-reset request: %+v", state)
	}
}
