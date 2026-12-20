package relay

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

// 凭据健康状态跨分组共享，只在当前进程内保存。
type KeyHealthStatus string

const (
	KeyHealthOK      KeyHealthStatus = "ok"
	KeyHealthCooling KeyHealthStatus = "cooling"
	KeyHealthInvalid KeyHealthStatus = "invalid"
)

type KeyHealthState struct {
	ChannelKeyID  int             `json:"channel_key_id"`
	ChannelID     int             `json:"channel_id"`
	Status        KeyHealthStatus `json:"status"`
	CooldownUntil int64           `json:"cooldown_until"`
	Reason        string          `json:"reason,omitempty"`
	UpdatedAt     int64           `json:"updated_at"`
}

type ChannelHealthSummary struct {
	Total     int `json:"total"`
	Available int `json:"available"`
	Cooling   int `json:"cooling"`
	Invalid   int `json:"invalid"`
	Disabled  int `json:"disabled"`
}

// ChannelKeyRuntime 只公开脱敏凭据与健康状态。
type ChannelKeyRuntime struct {
	ID            int             `json:"id"`
	ChannelID     int             `json:"channel_id"`
	Name          string          `json:"name"`
	MaskedKey     string          `json:"masked_key"`
	Enabled       bool            `json:"enabled"`
	Status        KeyHealthStatus `json:"status"`
	CooldownUntil int64           `json:"cooldown_until"`
	Reason        string          `json:"reason,omitempty"`
	UpdatedAt     int64           `json:"updated_at"`
}

var (
	keyHealthMu      sync.Mutex
	keyHealth        = make(map[int]KeyHealthState)
	keyHealthStreams = make(map[chan KeyHealthState]struct{})
)

// MarkKeyInvalid 在人工重置或凭据更新前永久排除该凭据。
func MarkKeyInvalid(keyID, channelID int, reason string) {
	if keyID <= 0 {
		return
	}
	reason = keyHealthReason(keyID, reason)
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	state := KeyHealthState{ChannelKeyID: keyID, ChannelID: channelID, Status: KeyHealthInvalid, Reason: reason, UpdatedAt: time.Now().UnixMilli()}
	keyHealth[keyID] = state
	publishKeyHealthLocked(state)
}

// MarkKeyCooling 临时排除凭据，不覆盖已经确认失效的状态。
func MarkKeyCooling(keyID, channelID int, duration time.Duration, reason string) {
	if keyID <= 0 {
		return
	}
	reason = keyHealthReason(keyID, reason)
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	if keyHealth[keyID].Status == KeyHealthInvalid {
		return
	}
	now := time.Now()
	state := KeyHealthState{ChannelKeyID: keyID, ChannelID: channelID, Status: KeyHealthCooling, CooldownUntil: now.Add(duration).UnixMilli(), Reason: reason, UpdatedAt: now.UnixMilli()}
	keyHealth[keyID] = state
	publishKeyHealthLocked(state)
}

// MarkKeyHealthy 成功后清除异常，仅在状态发生变化时通知订阅者。
func MarkKeyHealthy(keyID int) {
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	state, exists := keyHealth[keyID]
	if !exists || state.Status == KeyHealthOK {
		return
	}
	setKeyHealthyLocked(state, time.Now().UnixMilli())
}

// ResetKeyHealth 是人工恢复入口，重置后立即可参与选路。
func ResetKeyHealth(keyID int) KeyHealthState {
	if keyID <= 0 {
		return KeyHealthState{}
	}
	key, _ := op.ChannelKeyGet(keyID)
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	state, exists := keyHealth[keyID]
	if !exists {
		state = KeyHealthState{ChannelKeyID: keyID, ChannelID: key.ChannelID}
	}
	return setKeyHealthyLocked(state, time.Now().UnixMilli())
}

// ClearChannelKeyHealth 清理整个渠道或指定凭据，并通知各分组解除异常展示。
func ClearChannelKeyHealth(channelID int, keyIDs ...int) {
	selected := make(map[int]bool, len(keyIDs))
	for _, id := range keyIDs {
		selected[id] = true
	}
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	now := time.Now().UnixMilli()
	for id, state := range keyHealth {
		if (len(keyIDs) == 0 && state.ChannelID == channelID) || selected[id] {
			delete(keyHealth, id)
			state.Status, state.CooldownUntil, state.Reason, state.UpdatedAt = KeyHealthOK, 0, "", now
			publishKeyHealthLocked(state)
		}
	}
}

// KeyHealthOf 返回有效状态，过期冷却在读取时恢复并发布一次更新。
func KeyHealthOf(keyID int, nowMs int64) KeyHealthState {
	keyHealthMu.Lock()
	state, exists := keyHealth[keyID]
	if exists && state.Status == KeyHealthCooling && state.CooldownUntil <= nowMs {
		state = setKeyHealthyLocked(state, nowMs)
	}
	keyHealthMu.Unlock()
	if !exists {
		return KeyHealthState{ChannelKeyID: keyID, Status: KeyHealthOK}
	}
	return state
}

func IsKeySelectable(keyID int, nowMs int64) bool {
	return KeyHealthOf(keyID, nowMs).Status == KeyHealthOK
}

func ChannelKeyHealthSummaryOf(keys []model.ChannelKey) ChannelHealthSummary {
	summary := ChannelHealthSummary{Total: len(keys)}
	now := time.Now().UnixMilli()
	for _, key := range keys {
		if !key.Enabled {
			summary.Disabled++
			continue
		}
		switch KeyHealthOf(key.ID, now).Status {
		case KeyHealthCooling:
			summary.Cooling++
		case KeyHealthInvalid:
			summary.Invalid++
		default:
			summary.Available++
		}
	}
	return summary
}

func ChannelKeyRuntimesOf(keys []model.ChannelKey) []ChannelKeyRuntime {
	runtimes := make([]ChannelKeyRuntime, 0, len(keys))
	now := time.Now().UnixMilli()
	for _, key := range keys {
		state := KeyHealthOf(key.ID, now)
		runtimes = append(runtimes, ChannelKeyRuntime{
			ID: key.ID, ChannelID: key.ChannelID, Name: key.Name, MaskedKey: maskChannelKey(key.Key), Enabled: key.Enabled,
			Status: state.Status, CooldownUntil: state.CooldownUntil, Reason: redactKeyReason(state.Reason, key.Key), UpdatedAt: state.UpdatedAt,
		})
	}
	sort.Slice(runtimes, func(i, j int) bool {
		if runtimes[i].Name != runtimes[j].Name {
			return runtimes[i].Name < runtimes[j].Name
		}
		return runtimes[i].ID < runtimes[j].ID
	})
	return runtimes
}

func maskChannelKey(key string) string {
	if key == "" {
		return ""
	}
	runes := []rune(key)
	if len(runes) > 8 {
		return string(runes[:3]) + "••••" + string(runes[len(runes)-4:])
	}
	return "••••"
}

func redactKeyReason(reason, key string) string {
	if key != "" {
		reason = strings.ReplaceAll(reason, key, maskChannelKey(key))
	}
	return reason
}

func keyHealthReason(keyID int, reason string) string {
	key, _ := op.ChannelKeyGet(keyID)
	reason = redactKeyReason(reason, key.Key)
	runes := []rune(reason)
	if len(runes) > 512 {
		reason = string(runes[:512])
	}
	return reason
}

func setKeyHealthyLocked(state KeyHealthState, nowMs int64) KeyHealthState {
	state.Status, state.CooldownUntil, state.Reason, state.UpdatedAt = KeyHealthOK, 0, "", nowMs
	delete(keyHealth, state.ChannelKeyID)
	publishKeyHealthLocked(state)
	return state
}

func publishKeyHealthLocked(state KeyHealthState) {
	for stream := range keyHealthStreams {
		select {
		case stream <- state:
		default:
			delete(keyHealthStreams, stream)
			close(stream)
		}
	}
}

// OpenKeyHealthStream 注册非阻塞凭据健康事件流，拥塞时关闭以便客户端重连。
func OpenKeyHealthStream() chan KeyHealthState {
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	stream := make(chan KeyHealthState, routeStreamBuffer)
	keyHealthStreams[stream] = struct{}{}
	return stream
}

func CloseKeyHealthStream(stream chan KeyHealthState) {
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	if _, exists := keyHealthStreams[stream]; exists {
		delete(keyHealthStreams, stream)
		close(stream)
	}
}
