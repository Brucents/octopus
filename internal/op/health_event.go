package op

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/charmbracelet/log"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	healthEventRingCapacity  = 500
	healthEventQueueCapacity = 512
	healthEventMaxRetention  = 14 * 24 * time.Hour
	healthEventMaxRows       = 5000
)

// HealthEventFilter 定义健康事件查询过滤条件。
type HealthEventFilter struct {
	GroupID        int
	ChannelID      int
	ChannelModelID int
	ChannelKeyID   int
	GroupItemID    int
	Scope          string
	EventType      string
	RequestID      string
	Limit          int
}

type healthEventWriteJob struct {
	conn  *gorm.DB
	event model.RelayHealthEvent
}

var (
	healthEventMu      sync.Mutex
	healthEventRing    []model.RelayHealthEvent
	healthEventSeq     uint64
	healthEventQueue   chan healthEventWriteJob
	healthEventWorker  sync.Once
	healthEventPending sync.WaitGroup
)

func ensureHealthEventWorker() {
	healthEventWorker.Do(func() {
		healthEventQueue = make(chan healthEventWriteJob, healthEventQueueCapacity)
		go runHealthEventWriter()
	})
}

func runHealthEventWriter() {
	for job := range healthEventQueue {
		persistHealthEvent(job.conn, job.event)
		healthEventPending.Done()
	}
}

func persistHealthEvent(conn *gorm.DB, event model.RelayHealthEvent) {
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	toWrite := event
	toWrite.ID = 0
	if err := conn.WithContext(ctx).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).
		Create(&toWrite).Error; err != nil {
		log.Debugf("persist relay health event %s failed: %v", event.EventID, err)
	}
}

// NewHealthEventID 生成跨进程唯一的事件标识（优先 UUIDv7）。
func NewHealthEventID() string {
	if id, err := uuid.NewV7(); err == nil {
		return "evt_" + id.String()
	}
	return "evt_" + uuid.NewString()
}

// RecordHealthEvent 记录一条健康状态变更事件：立即可在内存中查询、异步落库，并输出结构化服务端日志。
func RecordHealthEvent(event model.RelayHealthEvent) model.RelayHealthEvent {
	if event.EventID == "" {
		event.EventID = NewHealthEventID()
	}
	if event.OccurredAt == 0 {
		event.OccurredAt = time.Now().UnixMilli()
	}

	healthEventMu.Lock()
	healthEventSeq++
	if event.ID == 0 {
		event.ID = healthEventSeq
	}
	healthEventRing = append(healthEventRing, event)
	if len(healthEventRing) > healthEventRingCapacity {
		healthEventRing = append([]model.RelayHealthEvent(nil), healthEventRing[len(healthEventRing)-healthEventRingCapacity:]...)
	}
	healthEventMu.Unlock()

	logHealthEvent(event)

	if conn := db.GetDB(); conn != nil {
		ensureHealthEventWorker()
		healthEventPending.Add(1)
		select {
		case healthEventQueue <- healthEventWriteJob{conn: conn, event: event}:
		default:
			healthEventPending.Done()
			log.Warn("relay health event queue full, dropping db persistence for event", "event_id", event.EventID, "type", event.EventType)
		}
	}
	return event
}

func logHealthEvent(event model.RelayHealthEvent) {
	attrs := []any{
		"event_id", event.EventID,
		"scope", event.Scope,
		"type", event.EventType,
	}
	if event.GroupID > 0 {
		attrs = append(attrs, "group_id", event.GroupID)
	}
	if event.GroupName != "" {
		attrs = append(attrs, "group", event.GroupName)
	}
	if event.ChannelName != "" {
		attrs = append(attrs, "channel", event.ChannelName)
	} else if event.ChannelID > 0 {
		attrs = append(attrs, "channel_id", event.ChannelID)
	}
	if event.TargetModel != "" {
		attrs = append(attrs, "model", event.TargetModel)
	} else if event.ChannelModelID > 0 {
		attrs = append(attrs, "channel_model_id", event.ChannelModelID)
	}
	if event.KeyName != "" {
		attrs = append(attrs, "key", event.KeyName)
	} else if event.ChannelKeyID > 0 {
		attrs = append(attrs, "channel_key_id", event.ChannelKeyID)
	}
	if event.DecisionReason != "" {
		attrs = append(attrs, "reason", event.DecisionReason)
	}
	if event.HTTPStatus > 0 {
		attrs = append(attrs, "http_status", event.HTTPStatus)
	}
	if event.TriggerRequestID != "" {
		attrs = append(attrs, "request_id", event.TriggerRequestID, "attempt", event.TriggerAttemptNo)
	}
	if event.ErrorSummary != "" {
		attrs = append(attrs, "error", event.ErrorSummary)
	}

	switch event.EventType {
	case "circuit_open", "probe_failed", "key_invalid", "key_cooling", "grant_cooldown":
		log.Warn("relay health event", attrs...)
	case "probe_started":
		log.Debug("relay health event", attrs...)
	default:
		log.Info("relay health event", attrs...)
	}
}

// QueryHealthEvents 查询健康状态变更事件，合并内存最新事件与数据库历史并按时间倒序去重返回。
func QueryHealthEvents(ctx context.Context, filter HealthEventFilter) ([]model.RelayHealthEvent, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	seen := make(map[string]model.RelayHealthEvent, limit)

	if conn := db.GetDB(); conn != nil {
		query := conn.WithContext(ctx).Model(&model.RelayHealthEvent{})
		if filter.GroupID > 0 {
			query = query.Where("group_id = ?", filter.GroupID)
		}
		if filter.ChannelID > 0 {
			query = query.Where("channel_id = ?", filter.ChannelID)
		}
		if filter.ChannelModelID > 0 {
			query = query.Where("channel_model_id = ?", filter.ChannelModelID)
		}
		if filter.ChannelKeyID > 0 {
			query = query.Where("channel_key_id = ?", filter.ChannelKeyID)
		}
		if filter.GroupItemID > 0 {
			query = query.Where("group_item_id = ?", filter.GroupItemID)
		}
		if filter.Scope != "" {
			query = query.Where("scope = ?", filter.Scope)
		}
		if filter.EventType != "" {
			query = query.Where("event_type = ?", filter.EventType)
		}
		if filter.RequestID != "" {
			query = query.Where("trigger_request_id = ?", filter.RequestID)
		}
		var rows []model.RelayHealthEvent
		if err := query.Order("occurred_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			seen[row.EventID] = row
		}
	}

	healthEventMu.Lock()
	ringCopy := append([]model.RelayHealthEvent(nil), healthEventRing...)
	healthEventMu.Unlock()

	for _, event := range ringCopy {
		if !matchHealthEventFilter(event, filter) {
			continue
		}
		if _, exists := seen[event.EventID]; !exists {
			seen[event.EventID] = event
		}
	}

	result := make([]model.RelayHealthEvent, 0, len(seen))
	for _, event := range seen {
		result = append(result, event)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].OccurredAt != result[j].OccurredAt {
			return result[i].OccurredAt > result[j].OccurredAt
		}
		if result[i].ID != result[j].ID {
			return result[i].ID > result[j].ID
		}
		return result[i].EventID > result[j].EventID
	})
	if len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

func matchHealthEventFilter(event model.RelayHealthEvent, filter HealthEventFilter) bool {
	if filter.GroupID > 0 && event.GroupID != filter.GroupID {
		return false
	}
	if filter.ChannelID > 0 && event.ChannelID != filter.ChannelID {
		return false
	}
	if filter.ChannelModelID > 0 && event.ChannelModelID != filter.ChannelModelID {
		return false
	}
	if filter.ChannelKeyID > 0 && event.ChannelKeyID != filter.ChannelKeyID {
		return false
	}
	if filter.GroupItemID > 0 && event.GroupItemID != filter.GroupItemID {
		return false
	}
	if filter.Scope != "" && event.Scope != filter.Scope {
		return false
	}
	if filter.EventType != "" && event.EventType != filter.EventType {
		return false
	}
	if filter.RequestID != "" && event.TriggerRequestID != filter.RequestID {
		return false
	}
	return true
}

// ClearHealthEvents 独立清空健康事件历史（内存与数据库），不影响当前生效的熔断或冷却状态。
func ClearHealthEvents(ctx context.Context) error {
	_ = FlushHealthEvents(ctx)
	healthEventMu.Lock()
	healthEventRing = nil
	healthEventMu.Unlock()

	if conn := db.GetDB(); conn != nil {
		if err := conn.WithContext(ctx).Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.RelayHealthEvent{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ResetHealthEventsInMemory 仅清理内存环，供测试隔离使用。
func ResetHealthEventsInMemory() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = FlushHealthEvents(ctx)
	healthEventMu.Lock()
	healthEventRing = nil
	healthEventSeq = 0
	healthEventMu.Unlock()
}

// FlushHealthEvents 等待当前异步落库队列排空，供进程优雅退出或测试调用。
func FlushHealthEvents(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		healthEventPending.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FlushHealthEventsShutdown 为 shutdown.Register 提供的关闭排空入口。
func FlushHealthEventsShutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return FlushHealthEvents(ctx)
}

// PruneHealthEvents 清理超出保留时长或最大条数的旧健康事件，跨 SQLite/MySQL/PostgreSQL 兼容。
func PruneHealthEvents(ctx context.Context, maxRows int, maxAge time.Duration) error {
	conn := db.GetDB()
	if conn == nil {
		return nil
	}
	if maxRows <= 0 {
		maxRows = healthEventMaxRows
	}
	if maxAge <= 0 {
		maxAge = healthEventMaxRetention
	}
	cutoff := time.Now().Add(-maxAge).UnixMilli()
	if err := conn.WithContext(ctx).Where("occurred_at < ?", cutoff).Delete(&model.RelayHealthEvent{}).Error; err != nil {
		return err
	}
	var total int64
	if err := conn.WithContext(ctx).Model(&model.RelayHealthEvent{}).Count(&total).Error; err != nil {
		return err
	}
	if total <= int64(maxRows) {
		return nil
	}
	var boundary model.RelayHealthEvent
	if err := conn.WithContext(ctx).
		Order("occurred_at DESC, id DESC").
		Offset(maxRows - 1).
		Limit(1).
		First(&boundary).Error; err != nil {
		return nil
	}
	return conn.WithContext(ctx).
		Where("occurred_at < ? OR (occurred_at = ? AND id < ?)", boundary.OccurredAt, boundary.OccurredAt, boundary.ID).
		Delete(&model.RelayHealthEvent{}).Error
}

// PruneHealthEventsTask 供定时任务调用的健康事件清理入口。
func PruneHealthEventsTask() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := PruneHealthEvents(ctx, healthEventMaxRows, healthEventMaxRetention); err != nil {
		log.Warnf("prune relay health events error: %v", err)
	}
}
