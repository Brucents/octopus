package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/charmbracelet/log"
	"github.com/gin-contrib/sse"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/anthropic"
	"github.com/looplj/axonhub/llm/transformer/openai"
	"github.com/looplj/axonhub/llm/transformer/openai/responses"
	"github.com/tidwall/sjson"
)

// hopByHopHeaders 是代理转发时不得原样复制给下游的逐跳响应头。
var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// Forward 按客户端协议承载一个请求的完整转发过程: 解析请求, 定位分组, 循环选目标请求上游, 直至提交响应或请求结束。
func Forward(format llm.APIFormat) gin.HandlerFunc {
	// 客户端协议同时定出入站转换器和请求协议位: 后者随请求状态推给界面, 也是每轮选择上游协议的首选。
	var inbound transformer.Inbound
	requestProtocol := model.ProtocolOpenAIChatCompletion
	switch format {
	case llm.APIFormatOpenAIResponse:
		inbound = responses.NewInboundTransformer()
		requestProtocol = model.ProtocolOpenAIResponse
	case llm.APIFormatAnthropicMessage:
		inbound = anthropic.NewInboundTransformer()
		requestProtocol = model.ProtocolAnthropicMessage
	default:
		inbound = openai.NewInboundTransformer()
	}

	return func(c *gin.Context) {
		// 完整读取客户端请求, 正文先登记到请求状态, 后续每轮直接改写为当前目标请求。
		raw, err := httpclient.ReadHTTPRequest(c.Request)
		if err != nil {
			log.Warn("relay request rejected: read body failed", "protocol", format.String(), "error", sanitizeErrorSummary(err.Error()))
			rejectRequest(c, inbound, err)
			return
		}

		// 此处只读取选组和分流所需字段; 完整协议校验由同协议上游或跨协议 pipeline 完成。
		var metadata struct {
			Model     string `json:"model"`  // 客户端请求的分组名称。
			Streaming bool   `json:"stream"` // 客户端是否请求流式响应。
		}
		if err := json.Unmarshal(raw.Body, &metadata); err != nil {
			log.Warn("relay request rejected: invalid json", "protocol", format.String(), "error", sanitizeErrorSummary(err.Error()))
			rejectRequest(c, inbound, err)
			return
		}

		// API Key 限定了模型范围时只放行范围内的模型, 为空表示不限制。
		if allowed, ok := c.Get("supported_models"); ok {
			if names, _ := allowed.([]string); len(names) > 0 && !slices.Contains(names, metadata.Model) {
				log.Warn("relay request rejected: model not allowed", "model", metadata.Model, "api_key_id", c.GetInt("api_key_id"))
				rejectRequest(c, inbound, errors.New("model not supported by this api key"))
				return
			}
		}

		// 客户端请求的模型名称即分组名称; 分组不存在说明模型名错误, 等待也不会出现该分组。
		group, err := op.GroupGetByName(metadata.Model)
		if err != nil {
			log.Warn("relay request rejected: group not found", "model", metadata.Model, "api_key_id", c.GetInt("api_key_id"))
			rejectRequest(c, inbound, errors.New("model not found"))
			return
		}

		// 登记进程内请求状态, 返回的记录是后续全部状态写入和前端可视化推送的入口。
		// 入站转换器统一解析各协议的思考等级; 解析失败仍由原有转发流程处理请求。
		reasoningEffort := ""
		if parsed, parseErr := inbound.TransformRequest(c.Request.Context(), raw); parseErr == nil {
			reasoningEffort = parsed.ReasoningEffort
		}
		request := newRequestState(c.Request.Context(), metadata.Model, reasoningEffort, group.ID, group.Name, group.Mode, requestProtocol, metadata.Streaming, string(raw.Body), c.GetInt("api_key_id"))
		ctx := request.requestCtx

		// 跟踪当前活跃资源，确保发生 panic 或异常退出时释放探测槽、关闭流连接并定稿请求，避免僵尸记录。
		var (
			activeGroup     model.Group
			activeItemID    int
			activeRouteSeq  uint64
			activeResult    *upstreamResponse
			activeSecret    string
		)
		releaseActive := func() {
			if activeResult != nil {
				if activeResult.events != nil {
					activeResult.events.Close()
				}
				if activeResult.closeIdle != nil {
					activeResult.closeIdle()
				}
				activeResult = nil
			}
			if activeItemID != 0 {
				releaseRouteProbeForAttempt(activeGroup, activeItemID, activeRouteSeq)
				activeItemID = 0
				activeRouteSeq = 0
			}
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				releaseActive()
				if !request.isFinalized() {
					panicErr := fmt.Errorf("panic during relay: %v", recovered)
					request.markFailed(panicErr, []string{activeSecret}, "", false, nil, "", "panic", "panic", "panic")
				}
				panic(recovered)
			}
			releaseActive()
		}()

		triedItems := make(map[int]bool)
		brokenItems := make(map[int]bool)     // 本轮授权缺失或不可用的成员，不能作为重试候选。
		triedNodes := make(map[int]bool)
		nodeAttempts := make(map[int]int)     // 当前轮次在各渠道模型节点内的失败次数。
		nextRetryAt := make(map[int]time.Time) // 同一成员下次允许重试的最早时间。
		dispatchCycle := 1

		handlePreCommitCancel := func() {
			releaseActive()
			cancelReason := resolveCancelReason(ctx)
			request.markCanceled(cancelReason, ctx.Err(), "", false, nil, "")
			// 若是管理员取消且客户端连接仍存在、尚未写出响应头，返回符合客户端协议的错误而非 Gin 默认 200 空体。
			if cancelReason == "admin_cancel" && c.Request.Context().Err() == nil && !c.Writer.Written() {
				rejectRequestWithStatus(c, inbound, http.StatusServiceUnavailable, "request_canceled", errAdminCanceled.Error())
			}
		}

		for {
			if ctx.Err() != nil {
				handlePreCommitCancel()
				return
			}

			// 分组配置和成员随时可改, 故每轮重新读取; 分组被删除时等待它重新出现。
			group, err = op.GroupGetByName(metadata.Model)
			if err != nil {
				if !request.wait(ctx, model.DefaultGroupRelayConfig().MemberRetryIntervalSeconds, "group_missing", "") {
					handlePreCommitCancel()
					return
				}
				continue
			}

			// 先选节点再校验授权与渠道、检查重试间隔; 需要等待时先退避再回到顶部重读最新配置，
			// 避免等待期间人工切换节点、停用渠道或替换凭据被旧选路结果覆盖。
			selection := selectGroupTarget(group, triedItems, brokenItems, triedNodes, nextRetryAt, request.requestID(), request.currentRound()+1)
			if selection.waitFor > 0 {
				if !request.waitDuration(ctx, selection.waitFor, selection.waitReason, group.Mode) {
					handlePreCommitCancel()
					return
				}
				continue
			}
			if selection.exhausted {
				if len(triedItems) > 0 || len(brokenItems) > 0 || len(triedNodes) > 0 || len(nextRetryAt) > 0 {
					clear(triedItems)
					clear(brokenItems)
					clear(triedNodes)
					clear(nodeAttempts)
					clear(nextRetryAt)
					dispatchCycle++
				}
				if !request.wait(ctx, group.RelayConfig.MemberRetryIntervalSeconds, selection.waitReason, group.Mode) {
					handlePreCommitCancel()
					return
				}
				continue
			}
			item := selection.item
			grant := selection.grant
			channelModel := grant.ChannelModel
			channelKey := grant.ChannelKey
			channel := selection.channel
			activeGroup = group
			activeItemID = item.ID
			activeRouteSeq = selection.routeSeq
			activeSecret = channelKey.Key

			// 将分组成员配置的真实模型写入本轮上游请求。
			raw.Body, err = sjson.SetBytes(raw.Body, "model", channelModel.Name)
			if err != nil {
				releaseActive()
				request.markFailed(err, []string{channelKey.Key}, "", false, nil, "", "prepare_request", "prepare_error", "not_delivered")
				rejectRequest(c, inbound, err)
				return
			}
			// OpenAI Chat 流式响应需显式要求上游在末尾附带用量。
			if metadata.Streaming && format == llm.APIFormatOpenAIChatCompletion {
				raw.Body, err = sjson.SetBytes(raw.Body, "stream_options.include_usage", true)
				if err != nil {
					releaseActive()
					request.markFailed(err, []string{channelKey.Key}, "", false, nil, "", "prepare_request", "prepare_error", "not_delivered")
					rejectRequest(c, inbound, err)
					return
				}
			}

			// 在渠道授权支持的协议内选出本轮上游协议, 按该协议的路径与授权绑定的凭据构造出站转换器。
			outbound, targetProtocol, passthrough, err := buildOutbound(channel, grant, *channelKey, requestProtocol)

			// 为本轮上游调用建立独立取消入口并登记当前尝试快照。
			roundCtx, cancelRoundCause := context.WithCancelCause(ctx)
			cancelRound := func() {
				cancelRoundCause(context.Canceled)
			}
			attemptNo := request.startRound(cancelRoundCause, attemptStartInput{
				DispatchCycle:      dispatchCycle,
				GroupID:            group.ID,
				GroupName:          group.Name,
				GroupMode:          group.Mode,
				RouteSource:        selection.routeSource,
				GroupConfigVersion: group.ConfigVersion,
				GroupItemID:        item.ID,
				ChannelID:          channel.ID,
				ChannelName:        channel.Name,
				ChannelModelID:     channelModel.ID,
				TargetModel:        channelModel.Name,
				ChannelKeyID:       channelKey.ID,
				KeyName:            channelKey.Name,
				ChannelGrantID:     grant.ID,
				OutboundProtocol:   targetProtocol,
				Passthrough:        passthrough,
				IsProbe:            selection.isProbe,
				AttemptBudget:      group.RelayConfig.MemberMaxAttempts,
			})

			roundStartedAt := time.Now()
			failurePhase := "upstream_request"
			if err != nil {
				failurePhase = "build_outbound"
			}

			// 请求上游并等待首个有效响应: 非流式等待完整响应, 流式暂存启动事件直到输出开始或成功结束。
			var result *upstreamResponse
			if err == nil {
				timeoutSeconds := group.RelayConfig.MemberNonStreamResponseTimeoutSeconds
				timeoutErr := errNonStreamResponseTimeout
				if metadata.Streaming {
					timeoutSeconds = group.RelayConfig.MemberStreamFirstEventTimeoutSeconds
					timeoutErr = errStreamFirstEventTimeout
				}
				timeoutTimer := time.AfterFunc(time.Duration(timeoutSeconds)*time.Second, func() {
					cancelRoundCause(timeoutErr)
				})
				if passthrough {
					result, err = sendPassthrough(roundCtx, format, raw, channel, outbound, metadata.Streaming, channelModel.Name)
				} else {
					result, err = sendConverted(roundCtx, format, raw, channel, outbound, metadata.Streaming)
				}
				if !timeoutTimer.Stop() {
					cancelRoundCause(timeoutErr)
				}
				if context.Cause(roundCtx) == timeoutErr {
					err = timeoutErr
					if result != nil {
						if result.events != nil {
							result.events.Close()
						}
						if result.closeIdle != nil {
							result.closeIdle()
						}
						result = nil
					}
				}
			}

			eventMeta := healthEventMeta{
				RequestID:      request.requestID(),
				AttemptNo:      attemptNo,
				GroupID:        group.ID,
				GroupName:      group.Name,
				ChannelID:      channel.ID,
				ChannelName:    channel.Name,
				ChannelModelID: channelModel.ID,
				TargetModel:    channelModel.Name,
				ChannelKeyID:   channelKey.ID,
				KeyName:        channelKey.Name,
				GroupItemID:    item.ID,
				Secret:         channelKey.Key,
			}

			if err != nil {
				// 父上下文结束说明客户端断开或管理员取消整条请求，归还探测占用并以取消终态结束。
				if ctx.Err() != nil {
					cancelReason := resolveCancelReason(ctx)
					request.finishRound(attemptFinishInput{
						Status:          "canceled",
						FailurePhase:    "canceled",
						ErrorSummary:    sanitizeErrorSummary(ctx.Err().Error(), channelKey.Key),
						UpstreamOutcome: "canceled",
						DeliveryOutcome: cancelReason,
						CancelReason:    cancelReason,
					})
					handlePreCommitCancel()
					return
				}
				// 仅人工中止本轮时不计渠道失败也不等待，记录为 interrupted 后立即重新选路。
				if errors.Is(context.Cause(roundCtx), errAdminInterrupted) || context.Cause(roundCtx) == context.Canceled {
					request.finishRound(attemptFinishInput{
						Status:          "interrupted",
						FailurePhase:    "interrupted",
						ErrorSummary:    errAdminInterrupted.Error(),
						RouteAction:     "interrupted",
						DecisionReason:  "admin_interrupt",
						UpstreamOutcome: "interrupted",
						DeliveryOutcome: "not_delivered",
						CancelReason:    "admin_interrupt",
					})
					releaseActive()
					continue
				}
				cancelRound()

				// 本轮真实失败计入当前渠道和成员统计。
				metrics := model.StatsMetrics{WaitTime: time.Since(roundStartedAt).Milliseconds(), RequestFailed: 1}
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)

				triedItems[item.ID] = true
				nextRetryAt[item.ID] = time.Now().Add(time.Duration(group.RelayConfig.MemberRetryIntervalSeconds) * time.Second)
				nodeAttempts[item.ChannelModelID]++
				decision := recordRouteFailureWithDecision(group, item.ID, selection.attempt, selection.routeSeq, nodeAttempts[item.ChannelModelID], err, eventMeta)
				activeItemID = 0
				activeRouteSeq = 0
				if decision.Exhausted {
					triedNodes[item.ChannelModelID] = true
				}

				errSummary := sanitizeErrorSummary(err.Error(), channelKey.Key)
				errDetail := sanitizeErrorDetail(err.Error(), channelKey.Key)
				request.finishRound(attemptFinishInput{
					Status:          "failed",
					FailurePhase:    failurePhase,
					FailureClass:    decision.FailureClass.String(),
					HTTPStatus:      decision.HTTPStatus,
					ErrorSummary:    errSummary,
					ErrorDetail:     errDetail,
					AttemptsUsed:    decision.AttemptsUsed,
					RouteAction:     decision.RouteAction,
					DecisionReason:  decision.DecisionReason,
					HealthEventIDs:  decision.HealthEventIDs,
					UpstreamOutcome: "failed",
					DeliveryOutcome: "not_delivered",
				})
				log.Warn("relay upstream attempt failed",
					"request_id", request.requestID(),
					"attempt", attemptNo,
					"group", group.Name,
					"channel", channel.Name,
					"model", channelModel.Name,
					"key", channelKey.Name,
					"http_status", decision.HTTPStatus,
					"failure_class", decision.FailureClass.String(),
					"route_action", decision.RouteAction,
					"reason", decision.DecisionReason,
					"error", errSummary,
				)
				continue
			}

			activeResult = result
			// 请求级取消可能与上游成功同时到达，关闭资源并释放探测后退出。
			if ctx.Err() != nil {
				cancelReason := resolveCancelReason(ctx)
				request.finishRound(attemptFinishInput{
					Status:          "canceled",
					FailurePhase:    "canceled",
					ErrorSummary:    sanitizeErrorSummary(ctx.Err().Error(), channelKey.Key),
					UpstreamOutcome: "canceled",
					DeliveryOutcome: cancelReason,
					CancelReason:    cancelReason,
				})
				handlePreCommitCancel()
				return
			}

			roundWaitTime := time.Since(roundStartedAt).Milliseconds()
			// 上游取得可提交响应后解除该成员的冷却与探测占用，并关联恢复事件。
			recoveryEvents := recordRouteSuccessWithContext(group, item.ID, selection.attempt, selection.routeSeq, eventMeta)
			activeItemID = 0
			activeRouteSeq = 0
			request.appendAttemptHealthEvents(recoveryEvents)

			// 复制透传响应头时过滤逐跳头；流式重新编码 SSE 时剔除 Content-Length 与 Content-Encoding 防止截断。
			copyResponseHeaders(c.Writer.Header(), result.header, metadata.Streaming)

			// 非流式响应已经完整取得, 提交后一次写给客户端。
			if !metadata.Streaming {
				cancelRound()
				activeResult = nil
				if c.Writer.Header().Get("Content-Type") == "" {
					c.Header("Content-Type", "application/json")
				}
				metrics := usageMetrics(channelModel.Name, result.usage)
				metrics.WaitTime = roundWaitTime
				metrics.RequestSuccess = 1
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				request.markCommitted(false)
				n, writeErr := c.Writer.Write(result.body)
				if writeErr == nil && n != len(result.body) {
					writeErr = io.ErrShortWrite
				}
				usageStatus := classifyUsageStatus(result.usage, nil)
				if writeErr != nil {
					if ctx.Err() != nil {
						request.markCanceled(resolveCancelReason(ctx), ctx.Err(), string(result.body), false, result.usage, usageStatus)
					} else {
						request.markFailed(writeErr, []string{channelKey.Key}, string(result.body), false, result.usage, usageStatus, "downstream_write", "completed", "downstream_write_error")
					}
					return
				}
				request.markSucceeded(string(result.body), result.usage, usageStatus)
				return
			}

			// 流式响应逐帧转发并校验协议终态。
			if c.Writer.Header().Get("Content-Type") == "" {
				c.Header("Content-Type", "text/event-stream")
			}
			var encoded bytes.Buffer
			var chunks []*httpclient.StreamEvent
			event := result.first
			last := result.last
			committed := false
			var (
				upstreamStreamErr   error
				downstreamWriteErr  error
			)
			for {
				if event != nil {
					chunks = append(chunks, event)
					encoded.Reset()
					if encodeErr := sse.Encode(&encoded, sse.Event{Id: event.LastEventID, Event: event.Type, Data: event.Data}); encodeErr != nil {
						downstreamWriteErr = encodeErr
						break
					}
					if !committed {
						request.markCommitted(true)
						committed = true
					}
					n, writeErr := c.Writer.Write(encoded.Bytes())
					if writeErr == nil && n != encoded.Len() {
						writeErr = io.ErrShortWrite
					}
					if writeErr != nil {
						downstreamWriteErr = writeErr
						break
					}
					c.Writer.Flush()
					// 仅在写入下游成功后累加流式输出事件计数。
					request.addOutput()
				}
				if last {
					break
				}
				if !result.events.Next() {
					if readErr := result.events.Err(); readErr != nil {
						upstreamStreamErr = readErr
					} else if ctx.Err() == nil && upstreamStreamErr == nil {
						// 上游在未发送协议终态（[DONE] / response.completed / message_stop）前提前关闭流。
						upstreamStreamErr = llm.ErrStreamIncomplete
					}
					break
				}
				event = result.events.Current()
				var inspectErr error
				last, inspectErr = inspectStreamEvent(format, event)
				if inspectErr != nil && upstreamStreamErr == nil {
					upstreamStreamErr = inspectErr
				}
			}
			request.finishStream()
			if result.streamErr != nil {
				if rawPostErr := result.streamErr(); rawPostErr != nil {
					upstreamStreamErr = rawPostErr
				}
			}
			result.events.Close()
			if result.closeIdle != nil {
				result.closeIdle()
			}
			activeResult = nil
			cancelRound()

			// 使用客户端协议转换器聚合已转发事件，统一取得最终响应正文和用量。
			responseBody, meta, aggregateErr := inbound.AggregateStreamChunks(context.WithoutCancel(ctx), chunks)
			if aggregateErr == nil && meta.Usage != nil {
				result.usage = meta.Usage
			}
			usageStatus := classifyUsageStatus(result.usage, aggregateErr)

			// 区分上游失败、下游写入失败与客户端/管理员取消，避免将人工取消或客户端断开误计为上游渠道故障。
			metrics := usageMetrics(channelModel.Name, result.usage)
			metrics.WaitTime = roundWaitTime
			switch {
			case ctx.Err() != nil:
				// 客户端断开或管理员取消：保留已有用量统计但不计为渠道失败。
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				request.markCanceled(resolveCancelReason(ctx), ctx.Err(), string(responseBody), true, result.usage, usageStatus)
				return
			case downstreamWriteErr != nil:
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				request.markFailed(downstreamWriteErr, []string{channelKey.Key}, string(responseBody), true, result.usage, usageStatus, "downstream_write", "interrupted_by_downstream", "downstream_write_error")
				return
			case upstreamStreamErr != nil:
				metrics.RequestFailed = 1
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				request.markFailed(upstreamStreamErr, []string{channelKey.Key}, string(responseBody), true, result.usage, usageStatus, "stream_midway", "stream_error", "partial_delivered")
				return
			default:
				metrics.RequestSuccess = 1
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				request.markSucceeded(string(responseBody), result.usage, usageStatus)
				return
			}
		}
	}
}

func copyResponseHeaders(dst, src http.Header, streaming bool) {
	for key, values := range src {
		canonical := http.CanonicalHeaderKey(key)
		if hopByHopHeaders[canonical] {
			continue
		}
		if streaming && (canonical == "Content-Length" || canonical == "Content-Encoding") {
			continue
		}
		dst[key] = slices.Clone(values)
	}
}

func classifyUsageStatus(usage *llm.Usage, aggregateErr error) string {
	if aggregateErr != nil {
		return "aggregate_failed"
	}
	if usage == nil {
		return "missing"
	}
	if usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.TotalTokens == 0 {
		return "missing"
	}
	return "verified"
}

// rejectRequest 以客户端协议的错误格式返回请求级失败, 用于尚未登记状态因而无需定稿的请求。
func rejectRequest(c *gin.Context, inbound transformer.Inbound, err error) {
	rejectRequestWithStatus(c, inbound, http.StatusBadRequest, "invalid_request_error", err.Error())
}

func rejectRequestWithStatus(c *gin.Context, inbound transformer.Inbound, statusCode int, errType, message string) {
	response := inbound.TransformError(c.Request.Context(), &llm.ResponseError{
		StatusCode: statusCode,
		Detail:     llm.ErrorDetail{Message: message, Type: errType},
	})
	c.Data(response.StatusCode, "application/json", response.Body)
	c.Abort()
}
