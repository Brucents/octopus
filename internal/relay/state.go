package relay

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/charmbracelet/log"
	"github.com/google/uuid"
	"github.com/looplj/axonhub/llm"
)

// 客户端请求在转发过程中的当前状态。
type Status string

const (
	StatusRunning   Status = "running"   // 循环中: 正在选目标, 等待或请求上游。
	StatusCommitted Status = "committed" // 首字节已写出客户端, 此后不可再重试。
	StatusSuccess   Status = "success"   // 响应已完整交付客户端。
	StatusFailed    Status = "failed"    // 请求以错误结束。
	StatusCanceled  Status = "canceled"  // 客户端提前断开或管理员主动取消。
)

// ControlResult 表示对请求或轮次执行控制操作（取消/中止）的结果。
type ControlResult int

const (
	ControlOK ControlResult = iota
	ControlNotFound
	ControlConflict
)

var (
	errAdminCanceled    = errors.New("request canceled by administrator")
	errAdminInterrupted = errors.New("round interrupted by administrator")
)

// RequestSummary 是用于日志列表和 SSE 概览流的轻量请求快照。
// 全字段均为值类型，不包含正文与尝试切片，避免推送竞态、O(N²) 序列化和隐式内存驻留。
type RequestSummary struct {
	ID                 uint64         `json:"id"`
	RequestID          string         `json:"request_id"`
	Status             Status         `json:"status"`
	StartedAt          time.Time      `json:"started_at"`
	FinishedAt         *time.Time     `json:"finished_at,omitempty"`
	Duration           time.Duration  `json:"duration"`
	FirstTokenDuration time.Duration  `json:"first_token_duration"`
	StreamDuration     time.Duration  `json:"stream_duration"`
	ResponseDuration   time.Duration  `json:"response_duration"`
	Model              string         `json:"model"`
	ReasoningEffort    string         `json:"reasoning_effort"`
	Protocol           model.Protocol `json:"protocol"`
	GroupID            int             `json:"group_id"`
	GroupName          string          `json:"group_name"`
	GroupMode          model.GroupMode `json:"group_mode,omitempty"`
	RouteSource        string          `json:"route_source,omitempty"`
	APIKeyName         string          `json:"api_key_name"`
	Streaming          bool           `json:"streaming"`
	Usage              llm.Usage      `json:"usage"`
	UsageStatus        string         `json:"usage_status,omitempty"`
	Cost               float64        `json:"cost"`
	OutputEvents       int            `json:"output_events"`
	OutputChars        int            `json:"output_chars"` // 保留旧字段名以兼容，数值等同 output_events。

	Round                int            `json:"round"`
	AttemptCount         int            `json:"attempt_count"`
	FailedAttemptCount   int            `json:"failed_attempt_count"`
	RoundStartedAt       time.Time      `json:"round_started_at"`
	TargetChannelID      int            `json:"target_channel_id"`
	TargetChannelName    string         `json:"target_channel_name"`
	TargetChannelKeyID   int            `json:"target_channel_key_id"`
	TargetKeyName        string         `json:"target_key_name"`
	TargetChannelModelID int            `json:"target_channel_model_id"`
	TargetChannelKey     string         `json:"target_channel_key"`
	TargetModel          string         `json:"target_model"`
	TargetProtocol       model.Protocol `json:"target_protocol"`
	Sending              bool           `json:"sending"`
	Phase                string         `json:"phase,omitempty"`
	WaitReason           string         `json:"wait_reason,omitempty"`
	CancelReason         string         `json:"cancel_reason,omitempty"`
	Error                string         `json:"error,omitempty"`
	LastAttemptError     string         `json:"last_attempt_error,omitempty"`
	LastAttemptRound     int            `json:"last_attempt_round,omitempty"`
	HasRequestBody       bool           `json:"has_request_body"`
	HasResponseBody      bool           `json:"has_response_body"`
	RequestBodyStatus    string         `json:"request_body_status,omitempty"`
	ResponseBodyStatus   string         `json:"response_body_status,omitempty"`
	DetailRevision       uint64         `json:"detail_revision"`
}

// AttemptRecord 保存单次上游调用尝试的完整结构化上下文与路由决策结果，按请求独立查询。
type AttemptRecord struct {
	RequestID          string         `json:"request_id"`
	AttemptNo          int            `json:"attempt_no"`
	DispatchCycle      int            `json:"dispatch_cycle"`
	GroupID            int             `json:"group_id"`
	GroupName          string          `json:"group_name"`
	GroupMode          model.GroupMode `json:"group_mode,omitempty"`
	RouteSource        string          `json:"route_source,omitempty"`
	GroupConfigVersion uint64          `json:"group_config_version,omitempty"`
	GroupItemID        int            `json:"group_item_id"`
	ChannelID          int            `json:"channel_id"`
	ChannelName        string         `json:"channel_name"`
	ChannelModelID     int            `json:"channel_model_id"`
	TargetModel        string         `json:"target_model"`
	ChannelKeyID       int            `json:"channel_key_id"`
	KeyName            string         `json:"key_name"`
	ChannelGrantID     int            `json:"channel_grant_id"`
	InboundProtocol    model.Protocol `json:"inbound_protocol"`
	OutboundProtocol   model.Protocol `json:"outbound_protocol"`
	Passthrough        bool           `json:"passthrough"`
	Streaming          bool           `json:"streaming"`
	StartedAt          time.Time      `json:"started_at"`
	CommittedAt        *time.Time     `json:"committed_at,omitempty"`
	FinishedAt         *time.Time     `json:"finished_at,omitempty"`
	DurationMs         int64          `json:"duration_ms"`
	Status             string         `json:"status"` // running | committed | success | failed | interrupted | canceled
	FailurePhase       string         `json:"failure_phase,omitempty"`
	FailureClass       string         `json:"failure_class,omitempty"`
	HTTPStatus         int            `json:"http_status,omitempty"`
	ErrorSummary       string         `json:"error_summary,omitempty"`
	ErrorDetail        string         `json:"error_detail,omitempty"`
	IsProbe            bool           `json:"is_probe,omitempty"`
	AttemptBudget      int            `json:"attempt_budget,omitempty"`
	AttemptsUsed       int            `json:"attempts_used,omitempty"`
	RouteAction        string         `json:"route_action,omitempty"`
	DecisionReason     string         `json:"decision_reason,omitempty"`
	HealthEventIDs     []string       `json:"health_event_ids,omitempty"`
	UpstreamOutcome    string         `json:"upstream_outcome,omitempty"`
	DeliveryOutcome    string         `json:"delivery_outcome,omitempty"`
	CancelReason       string         `json:"cancel_reason,omitempty"`
}

// RequestAttemptsResponse 是按需查询单条请求调度与重试轨迹的响应结构。
type RequestAttemptsResponse struct {
	RequestID     string          `json:"request_id"`
	OmittedCount  int             `json:"omitted_count"`
	Attempts      []AttemptRecord `json:"attempts"`
}

// PayloadResponse 是按需查询请求体或响应体的结构化结果。
type PayloadResponse struct {
	Status  string `json:"status"` // available | partial | truncated | evicted | empty
	Content string `json:"content"`
}

// LogStreamEvent 是版本化日志 SSE 推送单元。
type LogStreamEvent struct {
	Event      string           `json:"-"`
	InstanceID string           `json:"instance_id"`
	Revision   uint64           `json:"revision"`
	Items      []RequestSummary `json:"items,omitempty"`
	Item       *RequestSummary  `json:"item,omitempty"`
	RemovedIDs []string         `json:"removed_ids,omitempty"`
}

// attemptStartInput 封装开启新一轮上游尝试时所需的完整身份快照。
type attemptStartInput struct {
	DispatchCycle      int
	GroupID            int
	GroupName          string
	GroupMode          model.GroupMode
	RouteSource        string
	GroupConfigVersion uint64
	GroupItemID        int
	ChannelID          int
	ChannelName        string
	ChannelModelID     int
	TargetModel        string
	ChannelKeyID       int
	KeyName            string
	ChannelGrantID     int
	OutboundProtocol   model.Protocol
	Passthrough        bool
	IsProbe            bool
	AttemptBudget      int
}

// attemptFinishInput 描述一轮上游尝试结束时的结构化结果。
type attemptFinishInput struct {
	Status          string
	FailurePhase    string
	FailureClass    string
	HTTPStatus      int
	ErrorSummary    string
	ErrorDetail     string
	AttemptsUsed    int
	RouteAction     string
	DecisionReason  string
	HealthEventIDs  []string
	UpstreamOutcome string
	DeliveryOutcome string
	CancelReason    string
}

// RequestState 是单条请求的进程内完整记录（外部通过 summary 与独立接口访问）。
type RequestState struct {
	summary         RequestSummary
	attempts        []AttemptRecord
	omittedAttempts int

	requestBody       string
	responseBody      string
	requestBodyBytes  int
	responseBodyBytes int
	apiKeyID          int

	requestCtx    context.Context
	requestCancel context.CancelCauseFunc
	roundCancel   context.CancelCauseFunc
	lastPublish   time.Time
	streamStarted time.Time
	finalized     bool
}

const (
	streamBuffer          = 128
	maxFinished           = 200
	maxAttemptsPerRequest = 100
	maxPayloadBytes       = 512 << 10 // 单条正文最多保存 512 KiB。
	maxTotalPayloadBytes  = 64 << 20  // 进程内全部正文总预算 64 MiB，超出优先回收最老已完成正文。
	outputPublishInterval = 500 * time.Millisecond
)

var (
	instanceID       = newInstanceID()
	idSeq            atomic.Uint64
	mu               sync.Mutex
	streamRevision   uint64
	requestsByID     = make(map[string]*RequestState)
	requestsBySeq    = make(map[uint64]*RequestState)
	finishedOrder    []string
	totalPayloadSize int
	watchers         = make(map[chan LogStreamEvent]struct{})
)

func newInstanceID() string {
	if id, err := uuid.NewV7(); err == nil {
		return "inst_" + id.String()
	}
	return "inst_" + uuid.NewString()
}

func newRequestUUID() string {
	if id, err := uuid.NewV7(); err == nil {
		return "req_" + id.String()
	}
	return "req_" + uuid.NewString()
}

func truncatePayloadUTF8(raw string, maxBytes int) (string, bool) {
	if len(raw) <= maxBytes {
		return raw, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return raw[:cut], true
}

// newRequestState 分配跨进程唯一 RequestID 并登记初始运行状态。
func newRequestState(ctx context.Context, modelName, reasoningEffort string, groupID int, groupName string, groupMode model.GroupMode, protocol model.Protocol, streaming bool, body string, apiKeyID int) *RequestState {
	requestCtx, requestCancel := context.WithCancelCause(ctx)
	apiKeyName := ""
	if apiKeyID > 0 {
		if apiKey, err := op.APIKeyGet(apiKeyID, ctx); err == nil {
			apiKeyName = apiKey.Name
		}
	}

	reqBody, reqTruncated := compactPayloadForLog(body, maxPayloadBytes)
	reqBodyStatus := "empty"
	if len(reqBody) > 0 {
		reqBodyStatus = "available"
		if reqTruncated {
			reqBodyStatus = "truncated"
		}
	}

	now := time.Now()
	seq := idSeq.Add(1)
	reqID := newRequestUUID()

	request := &RequestState{
		summary: RequestSummary{
			ID:                 seq,
			RequestID:          reqID,
			Status:             StatusRunning,
			StartedAt:          now,
			Model:              modelName,
			ReasoningEffort:    reasoningEffort,
			Protocol:           protocol,
			GroupID:            groupID,
			GroupName:          groupName,
			GroupMode:          groupMode,
			APIKeyName:         apiKeyName,
			Streaming:          streaming,
			Phase:              "selecting",
			HasRequestBody:     len(reqBody) > 0,
			RequestBodyStatus:  reqBodyStatus,
			ResponseBodyStatus: "empty",
		},
		requestBody:      reqBody,
		requestBodyBytes: len(reqBody),
		apiKeyID:         apiKeyID,
		requestCtx:       requestCtx,
		requestCancel:    requestCancel,
	}

	mu.Lock()
	requestsByID[reqID] = request
	requestsBySeq[seq] = request
	totalPayloadSize += request.requestBodyBytes
	enforcePayloadBudgetLocked(reqID)
	publishUpsertLocked(request)
	mu.Unlock()

	return request
}

func (r *RequestState) requestID() string {
	return r.summary.RequestID
}

func (r *RequestState) currentRound() int {
	mu.Lock()
	defer mu.Unlock()
	return r.summary.Round
}

func (r *RequestState) isFinalized() bool {
	mu.Lock()
	defer mu.Unlock()
	return r.finalized
}

// setWaiting 记录选路或退避等待原因，并同步最新分组模式，供前端展示而非盲目转圈。
func (r *RequestState) setWaiting(reason string, groupMode model.GroupMode) {
	mu.Lock()
	defer mu.Unlock()
	if r.finalized {
		return
	}
	nextMode := r.summary.GroupMode
	if groupMode != "" {
		nextMode = groupMode
	}
	if r.summary.Phase == "waiting" && r.summary.WaitReason == reason && !r.summary.Sending && r.summary.GroupMode == nextMode {
		return
	}
	r.summary.Phase = "waiting"
	r.summary.WaitReason = reason
	r.summary.GroupMode = nextMode
	r.summary.Sending = false
	publishUpsertLocked(r)
}

// startRound 记录新一轮目标与尝试快照，绝不清除此前轮次的历史记录。
func (r *RequestState) startRound(cancel context.CancelCauseFunc, input attemptStartInput) int {
	mu.Lock()
	defer mu.Unlock()

	now := time.Now()
	r.summary.Round++
	r.summary.AttemptCount++
	r.summary.RoundStartedAt = now
	r.summary.OutputEvents = 0
	r.summary.OutputChars = 0
	r.lastPublish = time.Time{}
	if input.GroupID > 0 {
		r.summary.GroupID = input.GroupID
	}
	if input.GroupName != "" {
		r.summary.GroupName = input.GroupName
	}
	if input.GroupMode != "" {
		r.summary.GroupMode = input.GroupMode
	}
	r.summary.RouteSource = input.RouteSource
	r.summary.TargetChannelID = input.ChannelID
	r.summary.TargetChannelName = input.ChannelName
	r.summary.TargetChannelKeyID = input.ChannelKeyID
	r.summary.TargetKeyName = input.KeyName
	r.summary.TargetChannelModelID = input.ChannelModelID
	r.summary.TargetChannelKey = input.ChannelName + " · " + input.KeyName
	r.summary.TargetModel = input.TargetModel
	r.summary.TargetProtocol = input.OutboundProtocol
	r.summary.Sending = true
	r.summary.Phase = "sending"
	r.summary.WaitReason = ""
	r.summary.Error = ""
	r.summary.DetailRevision++
	r.roundCancel = cancel

	attempt := AttemptRecord{
		RequestID:          r.summary.RequestID,
		AttemptNo:          r.summary.Round,
		DispatchCycle:      input.DispatchCycle,
		GroupID:            input.GroupID,
		GroupName:          input.GroupName,
		GroupMode:          input.GroupMode,
		RouteSource:        input.RouteSource,
		GroupConfigVersion: input.GroupConfigVersion,
		GroupItemID:        input.GroupItemID,
		ChannelID:          input.ChannelID,
		ChannelName:        input.ChannelName,
		ChannelModelID:     input.ChannelModelID,
		TargetModel:        input.TargetModel,
		ChannelKeyID:       input.ChannelKeyID,
		KeyName:            input.KeyName,
		ChannelGrantID:     input.ChannelGrantID,
		InboundProtocol:    r.summary.Protocol,
		OutboundProtocol:   input.OutboundProtocol,
		Passthrough:        input.Passthrough,
		Streaming:          r.summary.Streaming,
		StartedAt:          now,
		Status:             "running",
		IsProbe:            input.IsProbe,
		AttemptBudget:      input.AttemptBudget,
	}
	r.appendAttemptLocked(attempt)
	publishUpsertLocked(r)
	return r.summary.Round
}

func (r *RequestState) appendAttemptLocked(attempt AttemptRecord) {
	r.attempts = append(r.attempts, attempt)
	if len(r.attempts) <= maxAttemptsPerRequest {
		return
	}
	// 超出上限时优先淘汰中部不携带健康事件的普通尝试，保留最早 10 条、所有健康事件关联尝试及最近尝试。
	const keepHead = 10
	dropIndex := -1
	for i := keepHead; i < len(r.attempts)-1; i++ {
		if len(r.attempts[i].HealthEventIDs) == 0 {
			dropIndex = i
			break
		}
	}
	if dropIndex < 0 {
		dropIndex = keepHead
	}
	r.attempts = append(r.attempts[:dropIndex], r.attempts[dropIndex+1:]...)
	r.omittedAttempts++
}

func (r *RequestState) latestAttemptLocked() *AttemptRecord {
	if len(r.attempts) == 0 {
		return nil
	}
	return &r.attempts[len(r.attempts)-1]
}

// finishRound 更新最新一轮上游尝试的结构化结果。
func (r *RequestState) finishRound(result attemptFinishInput) {
	mu.Lock()
	defer mu.Unlock()

	now := time.Now()
	r.summary.Sending = false
	r.roundCancel = nil
	r.summary.DetailRevision++

	if attempt := r.latestAttemptLocked(); attempt != nil {
		attempt.FinishedAt = &now
		attempt.DurationMs = now.Sub(attempt.StartedAt).Milliseconds()
		if result.Status != "" {
			attempt.Status = result.Status
		}
		if result.FailurePhase != "" {
			attempt.FailurePhase = result.FailurePhase
		}
		if result.FailureClass != "" {
			attempt.FailureClass = result.FailureClass
		}
		if result.HTTPStatus != 0 {
			attempt.HTTPStatus = result.HTTPStatus
		}
		if result.ErrorSummary != "" {
			attempt.ErrorSummary = result.ErrorSummary
		}
		if result.ErrorDetail != "" {
			attempt.ErrorDetail = result.ErrorDetail
		}
		if result.AttemptsUsed > 0 {
			attempt.AttemptsUsed = result.AttemptsUsed
		}
		if result.RouteAction != "" {
			attempt.RouteAction = result.RouteAction
		}
		if result.DecisionReason != "" {
			attempt.DecisionReason = result.DecisionReason
		}
		if len(result.HealthEventIDs) > 0 {
			attempt.HealthEventIDs = append(attempt.HealthEventIDs, result.HealthEventIDs...)
		}
		if result.UpstreamOutcome != "" {
			attempt.UpstreamOutcome = result.UpstreamOutcome
		}
		if result.DeliveryOutcome != "" {
			attempt.DeliveryOutcome = result.DeliveryOutcome
		}
		if result.CancelReason != "" {
			attempt.CancelReason = result.CancelReason
		}
	}

	if result.Status == "failed" || result.Status == "interrupted" {
		if result.Status == "failed" {
			r.summary.FailedAttemptCount++
		}
		if result.ErrorSummary != "" {
			r.summary.Error = result.ErrorSummary
			r.summary.LastAttemptError = result.ErrorSummary
			r.summary.LastAttemptRound = r.summary.Round
		}
	}
	publishUpsertLocked(r)
}

// appendAttemptHealthEvents 将成功恢复等健康事件追加关联到当前最新尝试。
func (r *RequestState) appendAttemptHealthEvents(eventIDs []string) {
	if len(eventIDs) == 0 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if attempt := r.latestAttemptLocked(); attempt != nil {
		attempt.HealthEventIDs = append(attempt.HealthEventIDs, eventIDs...)
		r.summary.DetailRevision++
	}
}

// addOutput 每个实际成功转发的流式事件累加一次，按节流间隔发布快照。
func (r *RequestState) addOutput() {
	mu.Lock()
	defer mu.Unlock()

	r.summary.OutputEvents++
	r.summary.OutputChars = r.summary.OutputEvents
	if time.Since(r.lastPublish) >= outputPublishInterval {
		r.lastPublish = time.Now()
		if !r.streamStarted.IsZero() {
			r.summary.StreamDuration = time.Since(r.streamStarted)
		}
		publishUpsertLocked(r)
	}
}

func lookupRequestLocked(identifier string) *RequestState {
	if req := requestsByID[identifier]; req != nil {
		return req
	}
	if seq, err := strconv.ParseUint(identifier, 10, 64); err == nil {
		return requestsBySeq[seq]
	}
	return nil
}

// Interrupt 中止指定请求仍在等待响应且轮次匹配的上游请求，返回明确控制结果。
func Interrupt(identifier string, round int) ControlResult {
	mu.Lock()
	request := lookupRequestLocked(identifier)
	if request == nil {
		mu.Unlock()
		return ControlNotFound
	}
	if request.finalized || request.summary.Round != round || request.roundCancel == nil {
		mu.Unlock()
		return ControlConflict
	}
	cancel := request.roundCancel
	request.roundCancel = nil
	mu.Unlock()

	cancel(errAdminInterrupted)
	return ControlOK
}

// CancelRequest 取消指定的完整请求，返回明确控制结果。
func CancelRequest(identifier string) ControlResult {
	mu.Lock()
	request := lookupRequestLocked(identifier)
	if request == nil {
		mu.Unlock()
		return ControlNotFound
	}
	if request.finalized || request.requestCancel == nil {
		mu.Unlock()
		return ControlConflict
	}
	cancel := request.requestCancel
	request.requestCancel = nil
	mu.Unlock()

	cancel(errAdminCanceled)
	return ControlOK
}

// wait 在重新选择目标之前退避 seconds 秒；客户端断开或人工取消时定稿并返回 false。
func (r *RequestState) wait(ctx context.Context, seconds int, reason string, groupMode model.GroupMode) bool {
	return r.waitDuration(ctx, time.Duration(seconds)*time.Second, reason, groupMode)
}

// waitDuration 在重新选择目标之前退避指定时长；退避期间取消则返回 false（由调用方统一处理响应与定稿）。
func (r *RequestState) waitDuration(ctx context.Context, duration time.Duration, reason string, groupMode model.GroupMode) bool {
	if reason != "" {
		r.setWaiting(reason, groupMode)
	}
	if duration <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// markCommitted 标记响应已提交, 并按响应方式记录最终正确轮次的首字或完整响应耗时。
func (r *RequestState) markCommitted(streaming bool) {
	mu.Lock()
	defer mu.Unlock()

	now := time.Now()
	r.summary.Status = StatusCommitted
	r.summary.Phase = "streaming"
	if !streaming {
		r.summary.Phase = "committed"
	}
	r.summary.WaitReason = ""
	r.summary.Error = ""
	if streaming {
		r.summary.FirstTokenDuration = now.Sub(r.summary.RoundStartedAt)
		r.streamStarted = now
	} else {
		r.summary.ResponseDuration = now.Sub(r.summary.RoundStartedAt)
	}
	if attempt := r.latestAttemptLocked(); attempt != nil {
		attempt.CommittedAt = &now
		attempt.Status = "committed"
	}
	r.summary.DetailRevision++
	publishUpsertLocked(r)
}

// finishStream 记录首字节提交至流式响应实际结束的耗时。
func (r *RequestState) finishStream() {
	mu.Lock()
	defer mu.Unlock()

	if !r.streamStarted.IsZero() {
		r.summary.StreamDuration = time.Since(r.streamStarted)
	}
}

// markSucceeded 以成功终态定稿请求，同时保留此前轮次的失败轨迹与最近错误摘要以便溯源。
func (r *RequestState) markSucceeded(responseBody string, usage *llm.Usage, usageStatus string) {
	statsArgs := r.finalize(StatusSuccess, "", "", responseBody, false, usage, usageStatus, attemptFinishInput{
		Status:          "success",
		UpstreamOutcome: "completed",
		DeliveryOutcome: "delivered",
	})
	recordRequestStats(statsArgs)
}

// markFailed 以失败终态定稿请求，保留可能存在的部分响应体和明确故障阶段。
func (r *RequestState) markFailed(err error, secrets []string, responseBody string, partialResponse bool, usage *llm.Usage, usageStatus, failurePhase, upstreamOutcome, deliveryOutcome string) {
	errSummary := sanitizeErrorSummary(err.Error(), secrets...)
	errDetail := sanitizeErrorDetail(err.Error(), secrets...)
	status := StatusFailed
	cancelReason := ""
	if r.requestCtx.Err() != nil {
		status = StatusCanceled
		cancelReason = resolveCancelReason(r.requestCtx)
		if errSummary == "" {
			errSummary = sanitizeErrorSummary(r.requestCtx.Err().Error(), secrets...)
		}
	}
	statsArgs := r.finalize(status, errSummary, cancelReason, responseBody, partialResponse, usage, usageStatus, attemptFinishInput{
		Status:          string(status),
		FailurePhase:    failurePhase,
		ErrorSummary:    errSummary,
		ErrorDetail:     errDetail,
		UpstreamOutcome: upstreamOutcome,
		DeliveryOutcome: deliveryOutcome,
		CancelReason:    cancelReason,
	})
	recordRequestStats(statsArgs)
	log.Warn("relay request finished with failure",
		"request_id", r.summary.RequestID,
		"model", r.summary.Model,
		"status", status,
		"rounds", r.summary.Round,
		"phase", failurePhase,
		"error", errSummary,
	)
}

// markCanceled 以取消终态定稿请求，明确区分客户端断开与管理员取消。
func (r *RequestState) markCanceled(cancelReason string, err error, responseBody string, partialResponse bool, usage *llm.Usage, usageStatus string) {
	errSummary := ""
	if err != nil {
		errSummary = sanitizeErrorSummary(err.Error())
	} else if cancelReason != "" {
		errSummary = cancelReason
	}
	statsArgs := r.finalize(StatusCanceled, errSummary, cancelReason, responseBody, partialResponse, usage, usageStatus, attemptFinishInput{
		Status:          "canceled",
		FailurePhase:    "canceled",
		ErrorSummary:    errSummary,
		UpstreamOutcome: "canceled",
		DeliveryOutcome: cancelReason,
		CancelReason:    cancelReason,
	})
	recordRequestStats(statsArgs)
}

type requestStatsInput struct {
	shouldRecord bool
	apiKeyID     int
	metrics      model.StatsMetrics
}

func (r *RequestState) finalize(status Status, errSummary, cancelReason, responseBody string, partialResponse bool, usage *llm.Usage, usageStatus string, attemptUpdate attemptFinishInput) requestStatsInput {
	var (
		compactedResponseBody string
		responseBodyTruncated bool
	)
	if responseBody != "" {
		compactedResponseBody, responseBodyTruncated = compactPayloadForLog(responseBody, maxPayloadBytes)
	}

	mu.Lock()
	if r.finalized {
		mu.Unlock()
		return requestStatsInput{}
	}
	r.finalized = true
	now := time.Now()
	r.summary.Status = status
	r.summary.Phase = "finished"
	r.summary.WaitReason = ""
	r.summary.Sending = false
	r.summary.FinishedAt = &now
	r.summary.Duration = now.Sub(r.summary.StartedAt)
	r.summary.CancelReason = cancelReason
	if status == StatusSuccess {
		r.summary.Error = ""
	} else {
		r.summary.Error = errSummary
	}
	r.summary.UsageStatus = usageStatus
	r.roundCancel = nil
	if r.requestCancel != nil {
		r.requestCancel(context.Canceled)
		r.requestCancel = nil
	}

	if responseBody != "" {
		body, truncated := compactedResponseBody, responseBodyTruncated
		totalPayloadSize -= r.responseBodyBytes
		r.responseBody = body
		r.responseBodyBytes = len(body)
		totalPayloadSize += r.responseBodyBytes
		r.summary.HasResponseBody = len(body) > 0
		switch {
		case truncated:
			r.summary.ResponseBodyStatus = "truncated"
		case partialResponse:
			r.summary.ResponseBodyStatus = "partial"
		default:
			r.summary.ResponseBodyStatus = "available"
		}
	}

	if attempt := r.latestAttemptLocked(); attempt != nil && (attempt.Status == "running" || attempt.Status == "committed") {
		attempt.FinishedAt = &now
		attempt.DurationMs = now.Sub(attempt.StartedAt).Milliseconds()
		if attemptUpdate.Status != "" {
			attempt.Status = attemptUpdate.Status
		}
		if attemptUpdate.FailurePhase != "" {
			attempt.FailurePhase = attemptUpdate.FailurePhase
		}
		if attemptUpdate.ErrorSummary != "" {
			attempt.ErrorSummary = attemptUpdate.ErrorSummary
		}
		if attemptUpdate.ErrorDetail != "" {
			attempt.ErrorDetail = attemptUpdate.ErrorDetail
		}
		if attemptUpdate.UpstreamOutcome != "" {
			attempt.UpstreamOutcome = attemptUpdate.UpstreamOutcome
		}
		if attemptUpdate.DeliveryOutcome != "" {
			attempt.DeliveryOutcome = attemptUpdate.DeliveryOutcome
		}
		if attemptUpdate.CancelReason != "" {
			attempt.CancelReason = attemptUpdate.CancelReason
		}
	}

	if usage != nil {
		r.summary.Usage = *usage
	}
	metrics := usageMetrics(r.summary.TargetModel, usage)
	r.summary.Cost = metrics.InputCost + metrics.OutputCost
	metrics.WaitTime = r.summary.Duration.Milliseconds()
	if status == StatusSuccess {
		metrics.RequestSuccess = 1
	} else {
		metrics.RequestFailed = 1
	}
	r.summary.DetailRevision++
	publishUpsertLocked(r)

	// 按完成顺序（FIFO）追加淘汰队列，避免长请求完成后因创建 ID 最小而被立即自删。
	finishedOrder = append(finishedOrder, r.summary.RequestID)
	evictedIDs := evictFinishedFIFOLocked()
	if len(evictedIDs) > 0 {
		publishRemovedLocked(evictedIDs)
	}
	enforcePayloadBudgetLocked(r.summary.RequestID)

	apiKeyID := r.apiKeyID
	mu.Unlock()

	return requestStatsInput{
		shouldRecord: true,
		apiKeyID:     apiKeyID,
		metrics:      metrics,
	}
}

// recordRequestStats 在释放 relay 全局锁之后执行统计与跨日落盘，避免写库阻塞实时日志流。
func recordRequestStats(input requestStatsInput) {
	if !input.shouldRecord {
		return
	}
	_ = op.StatsTotalUpdate(input.metrics)
	_ = op.StatsHourlyUpdate(input.metrics)
	if err := op.StatsDailyUpdate(context.Background(), input.metrics); err != nil {
		log.Warnf("stats daily update error: %v", err)
	}
	if input.apiKeyID > 0 {
		_ = op.StatsAPIKeyUpdate(input.apiKeyID, input.metrics)
	}
}

func evictFinishedFIFOLocked() []string {
	var removed []string
	for len(finishedOrder) > maxFinished {
		oldestID := finishedOrder[0]
		finishedOrder = finishedOrder[1:]
		if req := requestsByID[oldestID]; req != nil {
			totalPayloadSize -= req.requestBodyBytes + req.responseBodyBytes
			delete(requestsByID, oldestID)
			delete(requestsBySeq, req.summary.ID)
			removed = append(removed, oldestID)
		}
	}
	return removed
}

// enforcePayloadBudgetLocked 超出总正文内存预算时，从最老已完成请求开始回收正文，保留摘要与重试轨迹。
func enforcePayloadBudgetLocked(protectRequestID string) {
	if totalPayloadSize <= maxTotalPayloadBytes {
		return
	}
	for _, reqID := range finishedOrder {
		if totalPayloadSize <= maxTotalPayloadBytes {
			break
		}
		if reqID == protectRequestID {
			continue
		}
		req := requestsByID[reqID]
		if req == nil {
			continue
		}
		changed := false
		if req.requestBodyBytes > 0 {
			totalPayloadSize -= req.requestBodyBytes
			req.requestBody = ""
			req.requestBodyBytes = 0
			req.summary.HasRequestBody = false
			req.summary.RequestBodyStatus = "evicted"
			changed = true
		}
		if req.responseBodyBytes > 0 {
			totalPayloadSize -= req.responseBodyBytes
			req.responseBody = ""
			req.responseBodyBytes = 0
			req.summary.HasResponseBody = false
			req.summary.ResponseBodyStatus = "evicted"
			changed = true
		}
		if changed {
			publishUpsertLocked(req)
		}
	}
}

func resolveCancelReason(ctx context.Context) string {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errAdminCanceled):
		return "admin_cancel"
	case errors.Is(cause, errAdminInterrupted):
		return "admin_interrupt"
	case errors.Is(cause, errNonStreamResponseTimeout), errors.Is(cause, errStreamFirstEventTimeout):
		return "upstream_timeout"
	default:
		return "client_disconnect"
	}
}

// usageMetrics 将统一用量按模型单价转换为 Token 与费用统计; 无用量或价格时对应费用为零。
func usageMetrics(modelName string, usage *llm.Usage) model.StatsMetrics {
	if usage == nil {
		return model.StatsMetrics{}
	}
	metrics := model.StatsMetrics{InputToken: usage.PromptTokens, OutputToken: usage.CompletionTokens}
	price, err := op.LLMGet(modelName)
	if err != nil {
		return metrics
	}
	cachedTokens, writeCachedTokens := int64(0), int64(0)
	if usage.PromptTokensDetails != nil {
		cachedTokens = usage.PromptTokensDetails.CachedTokens
		writeCachedTokens = usage.PromptTokensDetails.WriteCachedTokens
	}
	inputTokens := max(int64(0), usage.PromptTokens-cachedTokens-writeCachedTokens)
	metrics.InputCost = (float64(inputTokens)*price.Input + float64(cachedTokens)*price.CacheRead + float64(writeCachedTokens)*price.CacheWrite) / 1_000_000
	metrics.OutputCost = float64(usage.CompletionTokens) * price.Output / 1_000_000
	return metrics
}

func publishEventLocked(event LogStreamEvent) {
	streamRevision++
	event.InstanceID = instanceID
	event.Revision = streamRevision
	for stream := range watchers {
		select {
		case stream <- event:
		default:
			delete(watchers, stream)
			close(stream)
		}
	}
}

func publishUpsertLocked(request *RequestState) {
	snap := request.summary
	publishEventLocked(LogStreamEvent{
		Event: "upsert",
		Item:  &snap,
	})
}

func publishRemovedLocked(requestIDs []string) {
	if len(requestIDs) == 0 {
		return
	}
	publishEventLocked(LogStreamEvent{
		Event:      "removed",
		RemovedIDs: slices.Clone(requestIDs),
	})
}

func publishClearedLocked(removedIDs []string) {
	publishEventLocked(LogStreamEvent{
		Event:      "cleared",
		RemovedIDs: slices.Clone(removedIDs),
	})
}

// OpenRequestStream 原子注册状态流订阅并返回当前按请求 ID 倒序的完整快照事件和后续增量通道。
func OpenRequestStream() (LogStreamEvent, chan LogStreamEvent) {
	mu.Lock()
	defer mu.Unlock()

	stream := make(chan LogStreamEvent, streamBuffer)
	watchers[stream] = struct{}{}

	items := make([]RequestSummary, 0, len(requestsByID))
	for _, request := range requestsByID {
		items = append(items, request.summary)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	snapshot := LogStreamEvent{
		Event:      "snapshot",
		InstanceID: instanceID,
		Revision:   streamRevision,
		Items:      items,
	}
	return snapshot, stream
}

// CloseRequestStream 注销并关闭指定请求状态流连接。
func CloseRequestStream(stream chan LogStreamEvent) {
	mu.Lock()
	defer mu.Unlock()

	if _, exists := watchers[stream]; exists {
		delete(watchers, stream)
		close(stream)
	}
}

// RequestAttempts 返回指定请求的完整调度与重试尝试轨迹深拷贝。
func RequestAttempts(identifier string) (RequestAttemptsResponse, bool) {
	mu.Lock()
	defer mu.Unlock()

	request := lookupRequestLocked(identifier)
	if request == nil {
		return RequestAttemptsResponse{}, false
	}
	copied := make([]AttemptRecord, len(request.attempts))
	for i, attempt := range request.attempts {
		if len(attempt.HealthEventIDs) > 0 {
			attempt.HealthEventIDs = slices.Clone(attempt.HealthEventIDs)
		}
		copied[i] = attempt
	}
	return RequestAttemptsResponse{
		RequestID:    request.summary.RequestID,
		OmittedCount: request.omittedAttempts,
		Attempts:     copied,
	}, true
}

// RequestPayload 返回指定请求的原始请求体与采集状态，不存在时返回 false。
func RequestPayload(identifier string) (PayloadResponse, bool) {
	mu.Lock()
	defer mu.Unlock()

	request := lookupRequestLocked(identifier)
	if request == nil {
		return PayloadResponse{}, false
	}
	return PayloadResponse{
		Status:  request.summary.RequestBodyStatus,
		Content: request.requestBody,
	}, true
}

// ResponsePayload 返回指定请求的响应体与采集状态（含部分响应），不存在时返回 false。
func ResponsePayload(identifier string) (PayloadResponse, bool) {
	mu.Lock()
	defer mu.Unlock()

	request := lookupRequestLocked(identifier)
	if request == nil {
		return PayloadResponse{}, false
	}
	return PayloadResponse{
		Status:  request.summary.ResponseBodyStatus,
		Content: request.responseBody,
	}, true
}

// Clear 删除全部已结束的请求记录并通知所有 SSE 订阅者同步清理。
func Clear() {
	mu.Lock()
	defer mu.Unlock()

	var removedIDs []string
	for id, request := range requestsByID {
		if request.summary.Status != StatusRunning && request.summary.Status != StatusCommitted {
			totalPayloadSize -= request.requestBodyBytes + request.responseBodyBytes
			delete(requestsByID, id)
			delete(requestsBySeq, request.summary.ID)
			removedIDs = append(removedIDs, id)
		}
	}
	finishedOrder = nil
	if totalPayloadSize < 0 {
		totalPayloadSize = 0
	}
	publishClearedLocked(removedIDs)
}
