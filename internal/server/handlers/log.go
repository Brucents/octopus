package handlers

import (
	"net/http"
	"strconv"
	"time"

	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-contrib/sse"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/log").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/overview/stream", http.MethodGet).
				Handle(streamOverview),
		).
		AddRoute(
			router.NewRoute("/requests/:id/attempts", http.MethodGet).
				Handle(getRequestAttempts),
		).
		AddRoute(
			router.NewRoute("/request-body/:id", http.MethodGet).
				Handle(getRequestBody),
		).
		AddRoute(
			router.NewRoute("/response-body/:id", http.MethodGet).
				Handle(getResponseBody),
		).
		AddRoute(
			router.NewRoute("/stop/:id", http.MethodPost).
				Handle(stopRequest),
		).
		AddRoute(
			router.NewRoute("/stop/:id/:round", http.MethodPost).
				Handle(stopRequest),
		).
		AddRoute(
			router.NewRoute("/clear", http.MethodDelete).
				Handle(clearLog),
		).
		AddRoute(
			router.NewRoute("/health-events", http.MethodGet).
				Handle(getHealthEvents),
		).
		AddRoute(
			router.NewRoute("/health-events", http.MethodDelete).
				Handle(clearHealthEvents),
		)
}

// stopRequest 按是否提供轮次参数，中止单个轮次或整个请求；不存在返回 404，状态冲突返回 409。
func stopRequest(c *gin.Context) {
	requestID := c.Param("id")
	if requestID == "" {
		resp.Error(c, http.StatusBadRequest, "invalid request id")
		return
	}
	var result relay.ControlResult
	if roundText := c.Param("round"); roundText != "" {
		round, err := strconv.Atoi(roundText)
		if err != nil || round < 1 {
			resp.Error(c, http.StatusBadRequest, "invalid round")
			return
		}
		result = relay.Interrupt(requestID, round)
	} else {
		result = relay.CancelRequest(requestID)
	}
	switch result {
	case relay.ControlNotFound:
		resp.Error(c, http.StatusNotFound, "request not found")
	case relay.ControlConflict:
		resp.Error(c, http.StatusConflict, "request or round is no longer active")
	default:
		c.Status(http.StatusNoContent)
	}
}

// clearLog 删除全部已完成的请求记录并广播同步事件，不再手动调用阻塞式 runtime.GC。
func clearLog(c *gin.Context) {
	relay.Clear()
	c.Status(http.StatusNoContent)
}

// getRequestAttempts 返回指定请求的完整调度与重试尝试轨迹。
func getRequestAttempts(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		resp.Error(c, http.StatusBadRequest, "invalid request id")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	attempts, ok := relay.RequestAttempts(id)
	if !ok {
		resp.Error(c, http.StatusNotFound, "request not found")
		return
	}
	resp.Success(c, attempts)
}

// getRequestBody 返回指定请求的原始请求体与采集状态。
func getRequestBody(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		resp.Error(c, http.StatusBadRequest, "invalid request id")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	payload, ok := relay.RequestPayload(id)
	if !ok {
		resp.Error(c, http.StatusNotFound, "request not found")
		return
	}
	resp.Success(c, payload)
}

// getResponseBody 返回指定请求保存的响应体（含部分响应）与采集状态。
func getResponseBody(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		resp.Error(c, http.StatusBadRequest, "invalid request id")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	payload, ok := relay.ResponsePayload(id)
	if !ok {
		resp.Error(c, http.StatusNotFound, "request not found")
		return
	}
	resp.Success(c, payload)
}

// getHealthEvents 查询持久化的熔断、冷却、失效、探测与恢复事件历史。
func getHealthEvents(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	filter := op.HealthEventFilter{
		Scope:     c.Query("scope"),
		EventType: c.Query("event_type"),
		RequestID: c.Query("request_id"),
	}
	if v, err := strconv.Atoi(c.Query("group_id")); err == nil && v > 0 {
		filter.GroupID = v
	}
	if v, err := strconv.Atoi(c.Query("channel_id")); err == nil && v > 0 {
		filter.ChannelID = v
	}
	if v, err := strconv.Atoi(c.Query("channel_model_id")); err == nil && v > 0 {
		filter.ChannelModelID = v
	}
	if v, err := strconv.Atoi(c.Query("channel_key_id")); err == nil && v > 0 {
		filter.ChannelKeyID = v
	}
	if v, err := strconv.Atoi(c.Query("group_item_id")); err == nil && v > 0 {
		filter.GroupItemID = v
	}
	if v, err := strconv.Atoi(c.Query("limit")); err == nil && v > 0 {
		filter.Limit = v
	}
	events, err := op.QueryHealthEvents(c.Request.Context(), filter)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, events)
}

// clearHealthEvents 独立清空健康事件历史（不影响当前正在生效的熔断或冷却状态）。
func clearHealthEvents(c *gin.Context) {
	if err := op.ClearHealthEvents(c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}

// streamOverview 发送版本化初始快照与后续增量/淘汰/清空事件。
func streamOverview(c *gin.Context) {
	prepareSSE(c)
	snapshot, updates := relay.OpenRequestStream()
	defer relay.CloseRequestStream(updates)

	if err := sse.Encode(c.Writer, sse.Event{Event: snapshot.Event, Data: snapshot}); err != nil {
		return
	}
	c.Writer.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := c.Writer.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			c.Writer.Flush()
		case event, ok := <-updates:
			if !ok {
				// 服务端通道拥塞关闭时显式通知客户端立即重连全量同步。
				_ = sse.Encode(c.Writer, sse.Event{Event: "resync", Data: map[string]bool{"resync": true}})
				c.Writer.Flush()
				return
			}
			if err := sse.Encode(c.Writer, sse.Event{Event: event.Event, Data: event}); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

// prepareSSE 设置实时日志连接需要的响应头。
func prepareSSE(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
}
