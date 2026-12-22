package relay

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
)

// TestFailoverSuccessRetainsAttemptsAndPersistsCircuitReason 验证核心痛点：
// 渠道 A 连续 502 触发熔断，渠道 B 第 3 次成功后，尝试轨迹、熔断原因与持久化健康事件全部可溯源。
func TestFailoverSuccessRetainsAttemptsAndPersistsCircuitReason(t *testing.T) {
	setupForwardDB(t)

	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"error":{"message":"bad gateway with secret test-value-key-001"}}`)
	}))
	defer failed.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeForwardSuccess(w)
	}))
	defer backup.Close()

	first := createForwardChannel(t, "A", failed.URL, 1)
	second := createForwardChannel(t, "B", backup.URL, 1)
	group := createForwardGroup(t, "trace-model", model.GroupKeyStrategyPriority, first.ID, second.ID)
	cfg := group.RelayConfig
	cfg.MemberRetryIntervalSeconds = 1
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{RelayConfig: &cfg}, context.Background()); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	resp := forwardRequest(t, engine, group.Name, false, 5*time.Second)
	if resp.Code != http.StatusOK {
		t.Fatalf("unexpected response: %d %s", resp.Code, resp.Body.String())
	}

	snapshot, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snapshot.Items) != 1 {
		t.Fatalf("expected 1 request summary, got %d", len(snapshot.Items))
	}
	summary := snapshot.Items[0]
	if summary.Status != StatusSuccess {
		t.Fatalf("status=%s, want success", summary.Status)
	}
	if summary.GroupMode != model.GroupModeFailover || summary.RouteSource != routeSourceFailover {
		t.Fatalf("group_mode=%q route_source=%q, want failover/failover", summary.GroupMode, summary.RouteSource)
	}
	if summary.AttemptCount != 3 || summary.FailedAttemptCount != 2 {
		t.Fatalf("attempt_count=%d failed=%d, want 3/2", summary.AttemptCount, summary.FailedAttemptCount)
	}
	if summary.LastAttemptRound != 2 || !strings.Contains(summary.LastAttemptError, "502") {
		t.Fatalf("missing last attempt error summary: round=%d err=%q", summary.LastAttemptRound, summary.LastAttemptError)
	}
	// 确认凭据脱敏生效，日志摘要中不包含明文 key。
	if strings.Contains(summary.LastAttemptError, "test-value-key-001") {
		t.Fatalf("raw api key leaked into summary error: %q", summary.LastAttemptError)
	}

	attemptsResp, ok := RequestAttempts(summary.RequestID)
	if !ok || len(attemptsResp.Attempts) != 3 {
		t.Fatalf("attempts=%+v ok=%v, want 3 attempts", attemptsResp, ok)
	}
	if attemptsResp.Attempts[0].ChannelName != "A" || attemptsResp.Attempts[0].Status != "failed" || attemptsResp.Attempts[0].HTTPStatus != 502 {
		t.Fatalf("attempt 1 mismatch: %+v", attemptsResp.Attempts[0])
	}
	if attemptsResp.Attempts[0].GroupMode != model.GroupModeFailover || attemptsResp.Attempts[0].RouteSource != routeSourcePrimary {
		t.Fatalf("attempt 1 route meta mismatch: %+v", attemptsResp.Attempts[0])
	}
	if attemptsResp.Attempts[1].RouteAction != "circuit_open" || attemptsResp.Attempts[1].DecisionReason != "node_attempts_exhausted" || len(attemptsResp.Attempts[1].HealthEventIDs) == 0 {
		t.Fatalf("attempt 2 did not record circuit_open decision: %+v", attemptsResp.Attempts[1])
	}
	if attemptsResp.Attempts[1].GroupMode != model.GroupModeFailover || attemptsResp.Attempts[1].RouteSource != routeSourcePrimary {
		t.Fatalf("attempt 2 route meta mismatch: %+v", attemptsResp.Attempts[1])
	}
	if strings.Contains(attemptsResp.Attempts[1].ErrorDetail, "test-value-key-001") {
		t.Fatalf("raw api key leaked into attempt error detail: %q", attemptsResp.Attempts[1].ErrorDetail)
	}
	if attemptsResp.Attempts[2].ChannelName != "B" || attemptsResp.Attempts[2].Status != "success" {
		t.Fatalf("attempt 3 mismatch: %+v", attemptsResp.Attempts[2])
	}
	if attemptsResp.Attempts[2].GroupMode != model.GroupModeFailover || attemptsResp.Attempts[2].RouteSource != routeSourceFailover {
		t.Fatalf("attempt 3 route meta mismatch: %+v", attemptsResp.Attempts[2])
	}

	// 验证路由快照保留熔断原因详情。
	routeState := RouteStateOf(group)
	detail, exists := routeState.NodeCooldownDetails[group.Items[0].ChannelModelID]
	if !exists || detail.DecisionReason != "node_attempts_exhausted" || detail.TriggerRequestID != summary.RequestID || detail.HTTPStatus != 502 {
		t.Fatalf("missing node cooldown detail: %+v", routeState.NodeCooldownDetails)
	}

	// 排空异步写队列后验证健康事件已落库并可按 request_id 查回。
	if err := op.FlushHealthEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, err := op.QueryHealthEvents(context.Background(), op.HealthEventFilter{RequestID: summary.RequestID})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[0].EventType != "circuit_open" || events[0].ChannelName != "A" || events[0].DecisionReason != "node_attempts_exhausted" {
		t.Fatalf("persisted health events mismatch: %+v", events)
	}
}

// TestLongRequestDoesNotSelfEvictOnFinish 验证按完成顺序 FIFO 淘汰：长请求在 200+ 个短请求之后完成不会被立即自删。
func TestLongRequestDoesNotSelfEvictOnFinish(t *testing.T) {
	resetRelayRuntime(t)
	longReq := newRequestState(context.Background(), "m", "", 1, "g", model.GroupModeFailover, model.ProtocolOpenAIChatCompletion, false, `{"model":"m"}`, 0)

	// 先完成 maxFinished 个更新 ID 的短请求。
	for i := 0; i < maxFinished; i++ {
		shortReq := newRequestState(context.Background(), "m", "", 1, "g", model.GroupModeFailover, model.ProtocolOpenAIChatCompletion, false, `{"model":"m"}`, 0)
		shortReq.markSucceeded(`{"ok":true}`, nil, "missing")
	}

	// 长请求此时才结束，应保留在列表中，而被淘汰的应是最早完成的短请求。
	longReq.markSucceeded(`{"long":"kept"}`, nil, "missing")

	payload, ok := ResponsePayload(longReq.requestID())
	if !ok || payload.Content != `{"long":"kept"}` {
		t.Fatalf("long request was evicted on finish: ok=%v payload=%+v", ok, payload)
	}
}

// TestClearBroadcastsClearedEvent 验证 Clear() 向 SSE 订阅者广播 cleared 事件。
func TestClearBroadcastsClearedEvent(t *testing.T) {
	resetRelayRuntime(t)
	req := newRequestState(context.Background(), "m", "", 1, "g", model.GroupModeFailover, model.ProtocolOpenAIChatCompletion, false, `{}`, 0)
	req.markSucceeded(`{"ok":true}`, nil, "missing")

	snap, stream := OpenRequestStream()
	defer CloseRequestStream(stream)
	if snap.Event != "snapshot" || len(snap.Items) != 1 {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	Clear()

	select {
	case evt := <-stream:
		if evt.Event != "cleared" || len(evt.RemovedIDs) != 1 || evt.RemovedIDs[0] != req.requestID() {
			t.Fatalf("unexpected clear event: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("did not receive cleared event from SSE stream")
	}
}

// TestStreamPrematureEOFMarkedFailed 验证同协议 Chat 流在缺少 [DONE] 时提前 EOF 不会被误判为成功。
func TestStreamPrematureEOFMarkedFailed(t *testing.T) {
	setupForwardDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n")
		// 故意不发送 [DONE] 直接关闭连接。
	}))
	defer upstream.Close()

	ch := createForwardChannel(t, "stream-eof", upstream.URL, 1)
	group := createForwardGroup(t, "stream-eof-group", model.GroupKeyStrategyPriority, ch.ID)

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	_ = forwardRequest(t, engine, group.Name, true, 5*time.Second)

	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 request, got %d", len(snap.Items))
	}
	if snap.Items[0].Status != StatusFailed {
		t.Fatalf("premature EOF was marked as %s, want failed", snap.Items[0].Status)
	}
	// 部分响应体仍可拉取以便排查。
	payload, ok := ResponsePayload(snap.Items[0].RequestID)
	if !ok || payload.Status != "partial" {
		t.Fatalf("expected partial response payload, got ok=%v payload=%+v", ok, payload)
	}
}

// TestSSEStripsUpstreamContentLength 验证同协议流式透传不会把上游 Content-Length 带给重编码后的 SSE 响应导致截断。
func TestSSEStripsUpstreamContentLength(t *testing.T) {
	setupForwardDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := "data:{\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata:[DONE]\n\n"
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		fmt.Fprint(w, body)
	}))
	defer upstream.Close()

	ch := createForwardChannel(t, "cl-channel", upstream.URL, 1)
	group := createForwardGroup(t, "cl-group", model.GroupKeyStrategyPriority, ch.ID)

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	gw := httptest.NewServer(engine)
	defer gw.Close()

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"stream":true}`, group.Name)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("gateway request failed: %v", err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	if _, err := fmt.Fprint(buf, ""); err != nil {
		t.Fatal(err)
	}
	rawBytes := make([]byte, 0, 512)
	tmp := make([]byte, 128)
	for {
		n, readErr := resp.Body.Read(tmp)
		if n > 0 {
			rawBytes = append(rawBytes, tmp[:n]...)
		}
		if readErr != nil {
			if readErr.Error() != "EOF" {
				t.Fatalf("reading downstream SSE failed (truncated?): %v", readErr)
			}
			break
		}
	}
	if !strings.Contains(string(rawBytes), "[DONE]") {
		t.Fatalf("downstream SSE missing [DONE]: %q", string(rawBytes))
	}
	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 1 || snap.Items[0].Status != StatusSuccess {
		t.Fatalf("expected success log, got %+v", snap.Items)
	}
}

// TestAdminCancelPreCommitReturnsErrorStatus 验证选路等待期人工取消返回明确协议错误而非 200 空响应。
func TestAdminCancelPreCommitReturnsErrorStatus(t *testing.T) {
	setupForwardDB(t)
	// 手动模式不选任何活动成员，请求会进入选路等待。
	ch := createForwardChannel(t, "manual-ch", "http://127.0.0.1:1", 1)
	req := &model.GroupCreateRequest{
		Name:        "manual-wait",
		Mode:        model.GroupModeManual,
		KeyStrategy: model.GroupKeyStrategyPriority,
		RelayConfig: model.DefaultGroupRelayConfig(),
	}
	for _, c := range op.ChannelGrantCandidates() {
		if c.ChannelID == ch.ID {
			req.Items = append(req.Items, model.GroupItemInput{ChannelGrantID: c.ID})
		}
	}
	group, err := op.GroupCreate(req, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))

	_, stream := OpenRequestStream()
	defer CloseRequestStream(stream)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- forwardRequest(t, engine, group.Name, false, 5*time.Second)
	}()

	var reqID string
	deadline := time.After(2 * time.Second)
	for reqID == "" {
		select {
		case evt := <-stream:
			if evt.Event == "upsert" && evt.Item != nil {
				reqID = evt.Item.RequestID
			}
		case <-deadline:
			t.Fatal("timed out waiting for running request")
		}
	}

	if res := CancelRequest(reqID); res != ControlOK {
		t.Fatalf("CancelRequest=%v, want ControlOK", res)
	}

	recorder := <-done
	if recorder.Code == http.StatusOK || recorder.Body.Len() == 0 {
		t.Fatalf("admin pre-commit cancel returned %d body=%q, want non-200 error response", recorder.Code, recorder.Body.String())
	}

	snap, s2 := OpenRequestStream()
	CloseRequestStream(s2)
	if len(snap.Items) != 1 || snap.Items[0].Status != StatusCanceled || snap.Items[0].CancelReason != "admin_cancel" {
		t.Fatalf("unexpected summary after admin cancel: %+v", snap.Items)
	}
	if snap.Items[0].GroupMode != model.GroupModeManual || snap.Items[0].RouteSource != "" {
		t.Fatalf("unexpected route metadata after manual waiting cancel: %+v", snap.Items[0])
	}
}

// TestLateSuccessDoesNotClearNewerProbeOrGrantCooldown 验证并发迟到成功不会错误解除新一轮探测或较新的授权冷却。
func TestLateSuccessDoesNotClearNewerProbeOrGrantCooldown(t *testing.T) {
	setupForwardDB(t)
	ch := createForwardChannel(t, "probe-ch", "http://127.0.0.1:1", 1)
	group := createForwardGroup(t, "probe-race", model.GroupKeyStrategyPriority, ch.ID)

	selA := selectGroupTarget(group, map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]time.Time{}, "req_A", 1)
	selB := selectGroupTarget(group, map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]time.Time{}, "req_B", 1)

	// B 失败触发节点熔断。
	dec := recordRouteFailureWithDecision(group, selB.item.ID, selB.attempt, selB.routeSeq, 2, testUpstreamError(502, "bad gateway"), healthEventMeta{RequestID: "req_B", AttemptNo: 2})
	if dec.NodeAction != "circuit_open" {
		t.Fatalf("expected circuit_open, got %+v", dec)
	}

	// 模拟冷却到期，C 拿到探测资格。
	routeMu.Lock()
	routes[group.ID].NodeCooldowns[selB.item.ChannelModelID] = time.Now().UnixMilli() - 1
	routeMu.Unlock()
	selC := selectGroupTarget(group, map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]time.Time{}, "req_C", 1)
	if !selC.isProbe {
		t.Fatalf("expected C to be recovery probe: %+v", selC)
	}

	// 较早的请求 A 此时迟到成功，不得解除 C 的探测槽与节点熔断。
	recordRouteSuccessWithContext(group, selA.item.ID, selA.attempt, selA.routeSeq, healthEventMeta{RequestID: "req_A", AttemptNo: 1})
	state := RouteStateOf(group)
	if state.ProbeModelID != selC.item.ChannelModelID || state.NodeCooldowns[selC.item.ChannelModelID] == 0 {
		t.Fatalf("late request A cleared newer probe/circuit owned by C: %+v", state)
	}

	// 测试较新的授权冷却不被较早请求 A 清除。
	selD := selectGroupTarget(group, map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]time.Time{}, "req_D", 1)
	_ = selD
	recordRouteFailureWithDecision(group, selC.item.ID, selC.attempt, selC.routeSeq, 1, testUpstreamError(404, "model_not_found"), healthEventMeta{RequestID: "req_C", AttemptNo: 1})
	if RouteStateOf(group).Cooldowns[selC.item.ID] <= time.Now().UnixMilli() {
		t.Fatal("expected grant cooldown to be set by C")
	}
	recordRouteSuccessWithContext(group, selA.item.ID, selA.attempt, selA.routeSeq, healthEventMeta{RequestID: "req_A", AttemptNo: 1})
	if RouteStateOf(group).Cooldowns[selC.item.ID] <= time.Now().UnixMilli() {
		t.Fatal("late success A cleared newer grant cooldown set by C")
	}
}

// TestSanitizeErrorMessageRedactsSecretsAndHTML 验证统一脱敏覆盖凭据、URL 参数、Bearer 与整页 HTML。
func TestSanitizeErrorMessageRedactsSecretsAndHTML(t *testing.T) {
	raw := `POST https://api.example.com/v1?key=my-query-secret-123 failed: Authorization: Bearer top-secret-token-999, invalid key my-raw-channel-key <!DOCTYPE html><html><head><title>502 Bad Gateway</title></head><body>` + strings.Repeat("x", 5000) + `</body></html>`
	cleaned := sanitizeErrorSummary(raw, "my-raw-channel-key")
	for _, secret := range []string{"my-query-secret-123", "top-secret-token-999", "my-raw-channel-key", "<body>"} {
		if strings.Contains(cleaned, secret) {
			t.Fatalf("sanitized text still contains %q: %q", secret, cleaned)
		}
	}
	if !strings.Contains(cleaned, "[HTML error page: 502 Bad Gateway]") {
		t.Fatalf("expected collapsed HTML title, got %q", cleaned)
	}
}

// TestCrossProtocolResponsesFailedStreamMarkedFailed 验证跨协议 Responses 提交后返回 response.failed 时，
// 转为 Chat 流不会误记为成功，并保留真实上游失败信息。
func TestCrossProtocolResponsesFailedStreamMarkedFailed(t *testing.T) {
	setupForwardDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
		fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
		fmt.Fprint(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_1\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream exploded\"}}}\n\n")
	}))
	defer upstream.Close()

	detail := &model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{Name: "resp-upstream", Enabled: true, BaseURL: upstream.URL},
		Models:        []model.ChannelModelConfig{{Name: "gpt-5", Protocols: model.ProtocolOpenAIResponse}},
		Keys:          []model.ChannelKeyConfig{{Name: "key-001", Key: "test-resp-key", Enabled: true}},
		Grants:        []model.ChannelGrantConfig{{ModelName: "gpt-5", KeyName: "key-001"}},
	}
	ch, err := op.ChannelCreate(detail, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	group := createForwardGroup(t, "cross-resp-group", model.GroupKeyStrategyPriority, ch.ID)

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	_ = forwardRequest(t, engine, group.Name, true, 5*time.Second)

	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(snap.Items))
	}
	if snap.Items[0].Status != StatusFailed {
		t.Fatalf("cross-protocol response.failed marked as %s, want failed", snap.Items[0].Status)
	}
	if !strings.Contains(snap.Items[0].Error, "upstream exploded") {
		t.Fatalf("expected upstream failure message preserved, got %q", snap.Items[0].Error)
	}
}

type panicResponseWriter struct {
	gin.ResponseWriter
	panicOnWrite bool
}

func (w *panicResponseWriter) Write(b []byte) (int, error) {
	if w.panicOnWrite {
		panic("simulated downstream write panic")
	}
	return w.ResponseWriter.Write(b)
}

// TestPanicAfterCommitFinalizesRequest 验证在已提交响应后发生 panic 不会遗留永久 committed 僵尸记录，且可被 Clear 清理。
func TestPanicAfterCommitFinalizesRequest(t *testing.T) {
	setupForwardDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeForwardSuccess(w)
	}))
	defer upstream.Close()

	ch := createForwardChannel(t, "panic-ch", upstream.URL, 1)
	group := createForwardGroup(t, "panic-group", model.GroupKeyStrategyPriority, ch.ID)

	engine := gin.New()
	engine.Use(gin.CustomRecovery(func(c *gin.Context, _ any) {
		if !c.Writer.Written() {
			c.Status(http.StatusInternalServerError)
		}
		c.Abort()
	}))
	engine.Use(func(c *gin.Context) {
		c.Writer = &panicResponseWriter{ResponseWriter: c.Writer, panicOnWrite: true}
		c.Next()
	})
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))

	_ = forwardRequest(t, engine, group.Name, false, 5*time.Second)

	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 1 || snap.Items[0].Status != StatusFailed {
		t.Fatalf("expected finalized failed state after panic, got %+v", snap.Items)
	}
	Clear()
	snapAfter, streamAfter := OpenRequestStream()
	CloseRequestStream(streamAfter)
	if len(snapAfter.Items) != 0 {
		t.Fatalf("panicked request stuck after Clear(): %+v", snapAfter.Items)
	}
}

// TestDeletedGroupLateFailureDoesNotRecreateRoute 验证已删除分组的迟到失败不会重新创建幽灵路由状态。
func TestDeletedGroupLateFailureDoesNotRecreateRoute(t *testing.T) {
	setupForwardDB(t)
	ch := createForwardChannel(t, "del-ch", "http://127.0.0.1:1", 1)
	group := createForwardGroup(t, "del-group", model.GroupKeyStrategyPriority, ch.ID)

	sel := selectGroupTarget(group, map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]time.Time{}, "req_del", 1)
	if sel.item.ID == 0 {
		t.Fatal("failed to select initial target")
	}
	if err := op.GroupDel(group.ID, context.Background()); err != nil {
		t.Fatal(err)
	}
	ResetRouteState(group.ID)

	dec := recordRouteFailureWithDecision(group, sel.item.ID, sel.attempt, sel.routeSeq, 2, testUpstreamError(502, "bad gateway"), healthEventMeta{RequestID: "req_del", AttemptNo: 2})
	if dec.IgnoredReason != "group_deleted" {
		t.Fatalf("expected ignored reason group_deleted, got %+v", dec)
	}
	routeMu.Lock()
	_, recreated := routes[group.ID]
	routeMu.Unlock()
	if recreated {
		t.Fatal("deleted group route state was recreated by late failure")
	}
}

// TestRouteSourceAffinityProbeAndDisabledFirstNode 验证亲和直达、恢复探测与首位渠道禁用不误报故障转移。
func TestRouteSourceAffinityProbeAndDisabledFirstNode(t *testing.T) {
	setupForwardDB(t)

	failA := true
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failA {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"error":{"message":"node A down"}}`)
			return
		}
		writeForwardSuccess(w)
	}))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeForwardSuccess(w)
	}))
	defer serverB.Close()

	chA := createForwardChannel(t, "A", serverA.URL, 1)
	chB := createForwardChannel(t, "B", serverB.URL, 1)
	group := createForwardGroup(t, "affinity-model", model.GroupKeyStrategyPriority, chA.ID, chB.ID)
	cfg := group.RelayConfig
	cfg.MemberMaxAttempts = 1
	cfg.MemberRetryIntervalSeconds = 1
	cfg.MemberAffinitySeconds = 300
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{RelayConfig: &cfg}, context.Background()); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))

	// 请求 1：主节点 A 失败触发熔断并切到 B，建立 B 的亲和。
	if resp := forwardRequest(t, engine, group.Name, false, 5*time.Second); resp.Code != http.StatusOK {
		t.Fatalf("request 1 failed: %d %s", resp.Code, resp.Body.String())
	}
	// 请求 2：0 失败直达亲和节点 B，RouteSource 必须标记为 affinity。
	if resp := forwardRequest(t, engine, group.Name, false, 5*time.Second); resp.Code != http.StatusOK {
		t.Fatalf("request 2 failed: %d %s", resp.Code, resp.Body.String())
	}

	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(snap.Items))
	}
	affinityReq := snap.Items[0]
	if affinityReq.FailedAttemptCount != 0 || affinityReq.GroupMode != model.GroupModeFailover || affinityReq.RouteSource != routeSourceAffinity {
		t.Fatalf("affinity request summary mismatch: %+v", affinityReq)
	}

	// 到期后解除亲和并触发 A 的恢复探测，RouteSource 必须标记为 probe。
	failA = false
	routeMu.Lock()
	routes[group.ID].AffinityUntil = 0
	routes[group.ID].NodeCooldowns[group.Items[0].ChannelModelID] = time.Now().UnixMilli() - 1
	routeMu.Unlock()

	if resp := forwardRequest(t, engine, group.Name, false, 5*time.Second); resp.Code != http.StatusOK {
		t.Fatalf("request 3 probe failed: %d %s", resp.Code, resp.Body.String())
	}
	snap2, stream2 := OpenRequestStream()
	CloseRequestStream(stream2)
	probeReq := snap2.Items[0]
	if probeReq.GroupMode != model.GroupModeFailover || probeReq.RouteSource != routeSourceProbe {
		t.Fatalf("probe request summary mismatch: %+v", probeReq)
	}
	probeAttempts, ok := RequestAttempts(probeReq.RequestID)
	if !ok || len(probeAttempts.Attempts) != 1 || !probeAttempts.Attempts[0].IsProbe || probeAttempts.Attempts[0].RouteSource != routeSourceProbe {
		t.Fatalf("probe attempt mismatch: %+v", probeAttempts)
	}

	// 将首位渠道 A 静态禁用后，命中渠道 B 应判定为 primary 而非 failover。
	detailA, err := op.ChannelDetailGet(chA.ID)
	if err != nil {
		t.Fatal(err)
	}
	detailA.Enabled = false
	if _, err := op.ChannelUpdate(&detailA, context.Background()); err != nil {
		t.Fatal(err)
	}
	ResetRouteState(group.ID)
	if resp := forwardRequest(t, engine, group.Name, false, 5*time.Second); resp.Code != http.StatusOK {
		t.Fatalf("request 4 disabled-first failed: %d %s", resp.Code, resp.Body.String())
	}
	snap3, stream3 := OpenRequestStream()
	CloseRequestStream(stream3)
	if snap3.Items[0].TargetChannelName != "B" || snap3.Items[0].RouteSource != routeSourcePrimary {
		t.Fatalf("disabled primary misclassified as failover: %+v", snap3.Items[0])
	}
}

// TestManualModeExhaustedActionAndMidRequestModeSwitch 验证手动模式耗尽动作语义，以及请求中途切为故障转移后的逐轮溯源。
func TestManualModeExhaustedActionAndMidRequestModeSwitch(t *testing.T) {
	setupForwardDB(t)

	manualFailed := make(chan struct{}, 1)
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case manualFailed <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"rate limit"}}`)
	}))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeForwardSuccess(w)
	}))
	defer serverB.Close()

	chA := createForwardChannel(t, "A", serverA.URL, 1)
	chB := createForwardChannel(t, "B", serverB.URL, 1)
	cfg := model.DefaultGroupRelayConfig()
	cfg.MemberMaxAttempts = 1
	cfg.MemberRetryIntervalSeconds = 1
	cfg.KeyCooldownSeconds = 60
	req := &model.GroupCreateRequest{
		Name:        "switch-mode-model",
		Mode:        model.GroupModeManual,
		KeyStrategy: model.GroupKeyStrategyPriority,
		RelayConfig: cfg,
	}
	for _, cid := range []int{chA.ID, chB.ID} {
		for _, c := range op.ChannelGrantCandidates() {
			if c.ChannelID == cid {
				req.Items = append(req.Items, model.GroupItemInput{ChannelGrantID: c.ID})
			}
		}
	}
	group, err := op.GroupCreate(req, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	activeID := group.Items[0].ID
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{ActiveItemID: &activeID}, context.Background()); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- forwardRequest(t, engine, group.Name, false, 6*time.Second)
	}()

	select {
	case <-manualFailed:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first manual attempt")
	}

	// 等待第 1 轮失败进入退避后，将分组从手动切到故障转移，验证后续轮次改由备节点 B 完成。
	time.Sleep(150 * time.Millisecond)
	failoverMode := model.GroupModeFailover
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{Mode: &failoverMode}, context.Background()); err != nil {
		t.Fatal(err)
	}
	ResetRouteState(group.ID)

	recorder := <-done
	if recorder.Code != http.StatusOK {
		t.Fatalf("mid-request mode switch failed: %d %s", recorder.Code, recorder.Body.String())
	}

	snap, stream := OpenRequestStream()
	CloseRequestStream(stream)
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(snap.Items))
	}
	summary := snap.Items[0]
	if summary.GroupMode != model.GroupModeFailover || summary.RouteSource != routeSourceFailover || summary.TargetChannelName != "B" {
		t.Fatalf("final summary mismatch after mode switch: %+v", summary)
	}

	attemptsResp, ok := RequestAttempts(summary.RequestID)
	if !ok || len(attemptsResp.Attempts) < 2 {
		t.Fatalf("expected at least 2 attempts, got %+v", attemptsResp)
	}
	first := attemptsResp.Attempts[0]
	last := attemptsResp.Attempts[len(attemptsResp.Attempts)-1]
	if first.GroupMode != model.GroupModeManual || first.RouteSource != routeSourceManual || first.RouteAction != "manual_retry_backoff" {
		t.Fatalf("first manual attempt mismatch: %+v", first)
	}
	if last.GroupMode != model.GroupModeFailover || last.RouteSource != routeSourceFailover || last.Status != "success" {
		t.Fatalf("final failover attempt mismatch: %+v", last)
	}
}

// TestDisabledPrimaryRaceWithFailedSecondNodeMarksThirdNodeFailover 验证首选实时停用且次节点已在失败排除集时，第三节点仍标记为 failover。
func TestDisabledPrimaryRaceWithFailedSecondNodeMarksThirdNodeFailover(t *testing.T) {
	setupForwardDB(t)

	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeForwardSuccess(w) }))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeForwardSuccess(w) }))
	defer serverB.Close()
	serverC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeForwardSuccess(w) }))
	defer serverC.Close()

	chA := createForwardChannel(t, "A", serverA.URL, 1)
	chB := createForwardChannel(t, "B", serverB.URL, 1)
	chC := createForwardChannel(t, "C", serverC.URL, 1)
	group := createForwardGroup(t, "three-node-race", model.GroupKeyStrategyPriority, chA.ID, chB.ID, chC.ID)

	// 保留停用前的 group 快照（A.Available 仍为 true），随后实时停用渠道 A，同时模拟 B 已在 excludeNodes 中（例如亲和节点失败后）。
	staleGroup := group
	detailA, err := op.ChannelDetailGet(chA.ID)
	if err != nil {
		t.Fatal(err)
	}
	detailA.Enabled = false
	if _, err := op.ChannelUpdate(&detailA, context.Background()); err != nil {
		t.Fatal(err)
	}

	excludeNodes := map[int]bool{staleGroup.Items[1].ChannelModelID: true}
	selection := selectGroupTarget(staleGroup, map[int]bool{}, map[int]bool{}, excludeNodes, map[int]time.Time{}, "req_race", 2)
	if selection.exhausted || selection.channel.ID != chC.ID {
		t.Fatalf("expected channel C selected, got %+v", selection)
	}
	if selection.routeSource != routeSourceFailover {
		t.Fatalf("expected route_source=failover when B failed and A was disabled mid-flight, got %q", selection.routeSource)
	}
}
