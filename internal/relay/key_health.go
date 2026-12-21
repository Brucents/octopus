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
	Revision      uint64          `json:"revision,omitempty"`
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
	Revision      uint64          `json:"revision,omitempty"`
}

// keyRuntime 维护单个凭据的运行时版本与已应用结果顺序，避免旧请求污染替换后的新凭据或覆盖更新的异常状态。
type keyRuntime struct {
	ChannelID  int
	Generation uint64
	LastResult uint64
}

// KeyAttempt 记录一次实际发往上游的凭据版本与发起序号。
type KeyAttempt struct {
	KeyID      int
	Generation uint64
	Sequence   uint64
}

// healthEventMeta 传递触发健康状态变更时的请求与目标快照，用于独立健康事件留痕。
type healthEventMeta struct {
	RequestID      string
	AttemptNo      int
	GroupID        int
	GroupName      string
	ChannelID      int
	ChannelName    string
	ChannelModelID int
	TargetModel    string
	ChannelKeyID   int
	KeyName        string
	GroupItemID    int
	Secret         string
	HTTPStatus     int
}

// keyHealthMutation 描述一次凭据健康更新的实际结果。
type keyHealthMutation struct {
	Applied bool
	Changed bool
	EventID string
	Status  KeyHealthStatus
	Until   int64
}

var (
	keyHealthMu      sync.Mutex
	keyHealth        = make(map[int]KeyHealthState) // 仅保存非 OK 的活跃异常状态，恢复或清理后删除。
	keyRuntimes      = make(map[int]*keyRuntime)    // 独立保留凭据运行时版本，避免删除健康记录后版本回退。
	keyAttemptSeq    uint64
	keyHealthRev     uint64
	keyHealthStreams = make(map[chan KeyHealthState]struct{})
)

func ensureKeyRuntimeLocked(keyID, channelID int) *keyRuntime {
	rt := keyRuntimes[keyID]
	if rt == nil {
		rt = &keyRuntime{ChannelID: channelID, Generation: 1}
		keyRuntimes[keyID] = rt
	} else if channelID != 0 && rt.ChannelID == 0 {
		rt.ChannelID = channelID
	}
	return rt
}

// BeginKeyAttempt 为即将发出的上游请求签发当前凭据版本和递增发起序号。
func BeginKeyAttempt(keyID, channelID int) KeyAttempt {
	if keyID <= 0 {
		return KeyAttempt{}
	}
	keyHealthMu.Lock()
	defer keyHealthMu.Unlock()
	rt := ensureKeyRuntimeLocked(keyID, channelID)
	keyAttemptSeq++
	return KeyAttempt{
		KeyID:      keyID,
		Generation: rt.Generation,
		Sequence:   keyAttemptSeq,
	}
}

// MarkKeyInvalid 在人工重置或凭据更新前永久排除该凭据。
func MarkKeyInvalid(keyID, channelID int, reason string) {
	MarkKeyInvalidForAttempt(KeyAttempt{KeyID: keyID}, channelID, reason)
}

// MarkKeyInvalidForAttempt 在版本匹配时标记凭据失效；若该请求属于已被替换/恢复的旧凭据版本则忽略并返回 false。
func MarkKeyInvalidForAttempt(attempt KeyAttempt, channelID int, reason string) bool {
	return markKeyInvalidForAttemptDetailed(attempt, channelID, reason, healthEventMeta{}).Applied
}

func markKeyInvalidForAttemptDetailed(attempt KeyAttempt, channelID int, reason string, meta healthEventMeta) keyHealthMutation {
	if attempt.KeyID <= 0 {
		return keyHealthMutation{}
	}
	reason = keyHealthReasonWithSecret(attempt.KeyID, meta.Secret, reason)
	var pendingEvent *model.RelayHealthEvent

	keyHealthMu.Lock()
	rt := ensureKeyRuntimeLocked(attempt.KeyID, channelID)
	if attempt.Generation != 0 && attempt.Generation != rt.Generation {
		keyHealthMu.Unlock()
		return keyHealthMutation{}
	}
	seq := attempt.Sequence
	if seq == 0 {
		keyAttemptSeq++
		seq = keyAttemptSeq
	}
	if seq > rt.LastResult {
		rt.LastResult = seq
	}
	prev, existed := keyHealth[attempt.KeyID]
	prevStatus := KeyHealthOK
	if existed {
		prevStatus = prev.Status
	}
	now := time.Now().UnixMilli()
	keyHealthRev++
	state := KeyHealthState{
		ChannelKeyID: attempt.KeyID,
		ChannelID:    channelID,
		Status:       KeyHealthInvalid,
		Reason:       reason,
		UpdatedAt:    now,
		Revision:     keyHealthRev,
	}
	keyHealth[attempt.KeyID] = state
	publishKeyHealthLocked(state)
	changed := !existed || prev.Status != KeyHealthInvalid || prev.Reason != reason
	var eventID string
	if changed {
		eventID = op.NewHealthEventID()
		evt := buildKeyHealthEvent(eventID, now, "key_invalid", string(prevStatus), string(KeyHealthInvalid), "key_invalid", reason, 0, attempt.KeyID, channelID, meta)
		pendingEvent = &evt
	}
	keyHealthMu.Unlock()

	if pendingEvent != nil {
		op.RecordHealthEvent(*pendingEvent)
	}
	return keyHealthMutation{
		Applied: true,
		Changed: changed,
		EventID: eventID,
		Status:  KeyHealthInvalid,
	}
}

// MarkKeyCooling 临时排除凭据，不覆盖已经确认失效的状态。
func MarkKeyCooling(keyID, channelID int, duration time.Duration, reason string) {
	MarkKeyCoolingForAttempt(KeyAttempt{KeyID: keyID}, channelID, duration, reason)
}

// MarkKeyCoolingForAttempt 在版本匹配时设置冷却状态：
// 旧版本请求忽略；已确认 invalid 不降级；多个 429 并发返回时保留较晚的冷却截止时间。
// 返回 false 表示请求已过期被忽略（旧凭据版本）。
func MarkKeyCoolingForAttempt(attempt KeyAttempt, channelID int, duration time.Duration, reason string) bool {
	return markKeyCoolingForAttemptDetailed(attempt, channelID, duration, reason, healthEventMeta{}).Applied
}

func markKeyCoolingForAttemptDetailed(attempt KeyAttempt, channelID int, duration time.Duration, reason string, meta healthEventMeta) keyHealthMutation {
	if attempt.KeyID <= 0 {
		return keyHealthMutation{}
	}
	reason = keyHealthReasonWithSecret(attempt.KeyID, meta.Secret, reason)
	var pendingEvent *model.RelayHealthEvent

	keyHealthMu.Lock()
	rt := ensureKeyRuntimeLocked(attempt.KeyID, channelID)
	if attempt.Generation != 0 && attempt.Generation != rt.Generation {
		keyHealthMu.Unlock()
		return keyHealthMutation{}
	}
	seq := attempt.Sequence
	if seq == 0 {
		keyAttemptSeq++
		seq = keyAttemptSeq
	}
	if seq > rt.LastResult {
		rt.LastResult = seq
	}
	current, exists := keyHealth[attempt.KeyID]
	if exists && current.Status == KeyHealthInvalid {
		keyHealthMu.Unlock()
		return keyHealthMutation{Applied: true, Changed: false, Status: KeyHealthInvalid}
	}
	now := time.Now()
	cooldownUntil := now.Add(duration).UnixMilli()
	if exists && current.Status == KeyHealthCooling && current.CooldownUntil >= cooldownUntil {
		keyHealthMu.Unlock()
		return keyHealthMutation{Applied: true, Changed: false, Status: KeyHealthCooling, Until: current.CooldownUntil}
	}
	prevStatus := KeyHealthOK
	if exists {
		prevStatus = current.Status
	}
	keyHealthRev++
	state := KeyHealthState{
		ChannelKeyID:  attempt.KeyID,
		ChannelID:     channelID,
		Status:        KeyHealthCooling,
		CooldownUntil: cooldownUntil,
		Reason:        reason,
		UpdatedAt:     now.UnixMilli(),
		Revision:      keyHealthRev,
	}
	keyHealth[attempt.KeyID] = state
	publishKeyHealthLocked(state)
	eventID := op.NewHealthEventID()
	evt := buildKeyHealthEvent(eventID, state.UpdatedAt, "key_cooling", string(prevStatus), string(KeyHealthCooling), "key_rate_limited_or_quota", reason, cooldownUntil, attempt.KeyID, channelID, meta)
	pendingEvent = &evt
	keyHealthMu.Unlock()

	if pendingEvent != nil {
		op.RecordHealthEvent(*pendingEvent)
	}
	return keyHealthMutation{
		Applied: true,
		Changed: true,
		EventID: eventID,
		Status:  KeyHealthCooling,
		Until:   cooldownUntil,
	}
}

// MarkKeyHealthy 成功后清除冷却异常，仅在状态发生变化时通知订阅者；不解除已确认的 invalid 状态。
func MarkKeyHealthy(keyID int) {
	MarkKeyHealthyForAttempt(KeyAttempt{KeyID: keyID})
}

// MarkKeyHealthyForAttempt 按凭据版本与请求序号校验后恢复健康状态：
// 旧版本请求、早于最新异常的迟到成功请求、以及已确认 invalid 的凭据一律保持现状不清除。
func MarkKeyHealthyForAttempt(attempt KeyAttempt) bool {
	return markKeyHealthyForAttemptDetailed(attempt, healthEventMeta{}).Applied
}

func markKeyHealthyForAttemptDetailed(attempt KeyAttempt, meta healthEventMeta) keyHealthMutation {
	if attempt.KeyID <= 0 {
		return keyHealthMutation{}
	}
	var pendingEvent *model.RelayHealthEvent

	keyHealthMu.Lock()
	rt := keyRuntimes[attempt.KeyID]
	if attempt.Generation != 0 {
		if rt == nil || attempt.Generation != rt.Generation {
			keyHealthMu.Unlock()
			return keyHealthMutation{}
		}
		if attempt.Sequence != 0 && attempt.Sequence < rt.LastResult {
			keyHealthMu.Unlock()
			return keyHealthMutation{}
		}
	}
	state, exists := keyHealth[attempt.KeyID]
	if !exists || state.Status == KeyHealthOK {
		if rt != nil && attempt.Sequence > rt.LastResult {
			rt.LastResult = attempt.Sequence
		}
		keyHealthMu.Unlock()
		return keyHealthMutation{Applied: true, Changed: false, Status: KeyHealthOK}
	}
	// 已确认 invalid 只能由人工恢复或替换凭据解除，在途成功响应不得清除。
	if state.Status == KeyHealthInvalid {
		keyHealthMu.Unlock()
		return keyHealthMutation{Applied: false, Changed: false, Status: KeyHealthInvalid}
	}
	if rt != nil {
		if attempt.Sequence > rt.LastResult {
			rt.LastResult = attempt.Sequence
		} else if attempt.Sequence == 0 {
			keyAttemptSeq++
			rt.LastResult = keyAttemptSeq
		}
	}
	prevStatus := state.Status
	now := time.Now().UnixMilli()
	setKeyHealthyLocked(state, now)
	eventID := op.NewHealthEventID()
	evt := buildKeyHealthEvent(eventID, now, "key_recovered", string(prevStatus), string(KeyHealthOK), "request_succeeded", "", 0, attempt.KeyID, state.ChannelID, meta)
	pendingEvent = &evt
	keyHealthMu.Unlock()

	if pendingEvent != nil {
		op.RecordHealthEvent(*pendingEvent)
	}
	return keyHealthMutation{Applied: true, Changed: true, EventID: eventID, Status: KeyHealthOK}
}

// ResetKeyHealth 是人工恢复入口，推进凭据运行时版本并立即恢复可用。
func ResetKeyHealth(keyID int) KeyHealthState {
	if keyID <= 0 {
		return KeyHealthState{}
	}
	key, _ := op.ChannelKeyGet(keyID)
	var pendingEvent *model.RelayHealthEvent

	keyHealthMu.Lock()
	rt := ensureKeyRuntimeLocked(keyID, key.ChannelID)
	rt.Generation++
	rt.LastResult = 0
	state, exists := keyHealth[keyID]
	if !exists {
		state = KeyHealthState{ChannelKeyID: keyID, ChannelID: key.ChannelID}
	}
	prevStatus := state.Status
	now := time.Now().UnixMilli()
	restored := setKeyHealthyLocked(state, now)
	if exists && prevStatus != KeyHealthOK {
		evt := buildKeyHealthEvent(op.NewHealthEventID(), now, "key_reset", string(prevStatus), string(KeyHealthOK), "manual_reset", "", 0, keyID, state.ChannelID, healthEventMeta{
			ChannelID:    key.ChannelID,
			ChannelKeyID: keyID,
			KeyName:      key.Name,
		})
		pendingEvent = &evt
	}
	keyHealthMu.Unlock()

	if pendingEvent != nil {
		op.RecordHealthEvent(*pendingEvent)
	}
	return restored
}

// ClearChannelKeyHealth 清理整个渠道或指定凭据，并推进凭据版本以隔离尚未返回的旧请求。
// 即使凭据当前处于健康状态（不在 keyHealth 表中），也会递增其 Generation。
func ClearChannelKeyHealth(channelID int, keyIDs ...int) {
	selected := make(map[int]bool, len(keyIDs))
	for _, id := range keyIDs {
		if id > 0 {
			selected[id] = true
		}
	}
	var pendingEvents []model.RelayHealthEvent

	keyHealthMu.Lock()
	now := time.Now().UnixMilli()

	if len(keyIDs) > 0 {
		for id := range selected {
			rt := ensureKeyRuntimeLocked(id, channelID)
			rt.Generation++
			rt.LastResult = 0
		}
	} else {
		for _, rt := range keyRuntimes {
			if rt.ChannelID == channelID {
				rt.Generation++
				rt.LastResult = 0
			}
		}
	}

	for id, state := range keyHealth {
		if (len(keyIDs) == 0 && state.ChannelID == channelID) || selected[id] {
			if len(keyIDs) == 0 {
				if rt := keyRuntimes[id]; rt != nil && rt.ChannelID == 0 {
					rt.ChannelID = state.ChannelID
					rt.Generation++
					rt.LastResult = 0
				}
			}
			prevStatus := state.Status
			delete(keyHealth, id)
			keyHealthRev++
			state.Status, state.CooldownUntil, state.Reason, state.UpdatedAt, state.Revision = KeyHealthOK, 0, "", now, keyHealthRev
			publishKeyHealthLocked(state)
			if prevStatus != KeyHealthOK {
				pendingEvents = append(pendingEvents, buildKeyHealthEvent(op.NewHealthEventID(), now, "key_reset", string(prevStatus), string(KeyHealthOK), "credential_replaced", "", 0, id, state.ChannelID, healthEventMeta{
					ChannelID:    state.ChannelID,
					ChannelKeyID: id,
				}))
			}
		}
	}
	keyHealthMu.Unlock()

	for _, evt := range pendingEvents {
		op.RecordHealthEvent(evt)
	}
}

// KeyHealthOf 返回有效状态，过期冷却在读取时恢复并发布一次更新。
func KeyHealthOf(keyID int, nowMs int64) KeyHealthState {
	var pendingEvent *model.RelayHealthEvent

	keyHealthMu.Lock()
	state, exists := keyHealth[keyID]
	if exists && state.Status == KeyHealthCooling && state.CooldownUntil <= nowMs {
		prevStatus := state.Status
		state = setKeyHealthyLocked(state, nowMs)
		evt := buildKeyHealthEvent(op.NewHealthEventID(), nowMs, "key_recovered", string(prevStatus), string(KeyHealthOK), "cooldown_expired", "", 0, keyID, state.ChannelID, healthEventMeta{
			ChannelID:    state.ChannelID,
			ChannelKeyID: keyID,
		})
		pendingEvent = &evt
	}
	keyHealthMu.Unlock()

	if pendingEvent != nil {
		op.RecordHealthEvent(*pendingEvent)
	}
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
			Status: state.Status, CooldownUntil: state.CooldownUntil, Reason: redactKeyReason(state.Reason, key.Key), UpdatedAt: state.UpdatedAt, Revision: state.Revision,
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
	return keyHealthReasonWithSecret(keyID, "", reason)
}

func keyHealthReasonWithSecret(keyID int, secret, reason string) string {
	cachedSecret := ""
	if key, ok := op.ChannelKeyGet(keyID); ok {
		cachedSecret = key.Key
	}
	return sanitizeErrorSummary(reason, secret, cachedSecret)
}

func buildKeyHealthEvent(eventID string, nowMs int64, eventType, prevState, newState, decisionReason, errorSummary string, cooldownUntil int64, keyID, channelID int, meta healthEventMeta) model.RelayHealthEvent {
	channelName := meta.ChannelName
	keyName := meta.KeyName
	if keyName == "" && keyID > 0 {
		if key, ok := op.ChannelKeyGet(keyID); ok {
			keyName = key.Name
			if channelID == 0 {
				channelID = key.ChannelID
			}
		}
	}
	if channelName == "" && channelID > 0 {
		if ch, err := op.ChannelGet(channelID); err == nil {
			channelName = ch.Name
		}
	}
	return model.RelayHealthEvent{
		EventID:          eventID,
		OccurredAt:       nowMs,
		Scope:            "key",
		EventType:        eventType,
		PreviousState:    prevState,
		NewState:         newState,
		GroupID:          meta.GroupID,
		GroupName:        meta.GroupName,
		ChannelID:        channelID,
		ChannelName:      channelName,
		ChannelModelID:   meta.ChannelModelID,
		TargetModel:      meta.TargetModel,
		ChannelKeyID:     keyID,
		KeyName:          keyName,
		GroupItemID:      meta.GroupItemID,
		TriggerRequestID: meta.RequestID,
		TriggerAttemptNo: meta.AttemptNo,
		FailureClass:     keyFailureClassForEvent(eventType),
		DecisionReason:   decisionReason,
		HTTPStatus:       meta.HTTPStatus,
		ErrorSummary:     errorSummary,
		CooldownUntil:    cooldownUntil,
	}
}

func keyFailureClassForEvent(eventType string) string {
	switch eventType {
	case "key_invalid":
		return failureKeyInvalid.String()
	case "key_cooling":
		return failureKeyCooldown.String()
	default:
		return ""
	}
}

func setKeyHealthyLocked(state KeyHealthState, nowMs int64) KeyHealthState {
	keyHealthRev++
	state.Status, state.CooldownUntil, state.Reason, state.UpdatedAt, state.Revision = KeyHealthOK, 0, "", nowMs, keyHealthRev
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
