package model

// RelayHealthEvent 记录凭据、授权与渠道模型节点的健康状态变更历史（熔断、冷却、失效、探测与恢复）。
// 使用独立表名 relay_health_events，避免与历史迁移 009 删除的 relay_logs 表冲突。
type RelayHealthEvent struct {
	ID                 uint64 `json:"id" gorm:"primaryKey;autoIncrement"`
	EventID            string `json:"event_id" gorm:"size:64;uniqueIndex;not null"`
	OccurredAt         int64  `json:"occurred_at" gorm:"index;not null"`
	Scope              string `json:"scope" gorm:"size:16;index;not null"`          // node | grant | key
	EventType          string `json:"event_type" gorm:"size:32;index;not null"`     // circuit_open | probe_started | probe_failed | probe_recovered | grant_cooldown | grant_recovered | key_invalid | key_cooling | key_recovered | key_reset
	PreviousState      string `json:"previous_state" gorm:"size:24;not null;default:''"`
	NewState           string `json:"new_state" gorm:"size:24;not null;default:''"`
	GroupID            int    `json:"group_id" gorm:"index;not null;default:0"`
	GroupName          string `json:"group_name" gorm:"size:128;not null;default:''"`
	ChannelID          int    `json:"channel_id" gorm:"index;not null;default:0"`
	ChannelName        string `json:"channel_name" gorm:"size:128;not null;default:''"`
	ChannelModelID     int    `json:"channel_model_id" gorm:"index;not null;default:0"`
	TargetModel        string `json:"target_model" gorm:"size:128;not null;default:''"`
	ChannelKeyID       int    `json:"channel_key_id" gorm:"index;not null;default:0"`
	KeyName            string `json:"key_name" gorm:"size:128;not null;default:''"`
	GroupItemID        int    `json:"group_item_id" gorm:"index;not null;default:0"`
	TriggerRequestID   string `json:"trigger_request_id" gorm:"size:64;index;not null;default:''"`
	TriggerAttemptNo   int    `json:"trigger_attempt_no" gorm:"not null;default:0"`
	FailureClass       string `json:"failure_class" gorm:"size:32;not null;default:''"`
	DecisionReason     string `json:"decision_reason" gorm:"size:64;not null;default:''"`
	HTTPStatus         int    `json:"http_status" gorm:"not null;default:0"`
	ErrorSummary       string `json:"error_summary" gorm:"type:text;not null;default:''"`
	AttemptsUsed       int    `json:"attempts_used" gorm:"not null;default:0"`
	AttemptLimit       int    `json:"attempt_limit" gorm:"not null;default:0"`
	DistinctFailedKeys int    `json:"distinct_failed_keys" gorm:"not null;default:0"`
	AvailableKeys      int    `json:"available_keys" gorm:"not null;default:0"`
	CooldownUntil      int64  `json:"cooldown_until" gorm:"not null;default:0"`
}

func (RelayHealthEvent) TableName() string {
	return "relay_health_events"
}
