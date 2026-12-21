package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
)

func setupForwardDB(t *testing.T) {
	t.Helper()
	resetRelayRuntime(t)
	gin.SetMode(gin.TestMode)
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "relay.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := op.InitCache(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		Clear()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
}

func createForwardChannel(t *testing.T, name, baseURL string, keyCount int) *model.ChannelDetail {
	t.Helper()
	detail := &model.ChannelDetail{ChannelConfig: model.ChannelConfig{Name: name, Enabled: true, BaseURL: baseURL}, Models: []model.ChannelModelConfig{{Name: "gpt-5", Protocols: model.ProtocolOpenAIChatCompletion}}}
	for i := 1; i <= keyCount; i++ {
		keyName := fmt.Sprintf("key-%03d", i)
		detail.Keys = append(detail.Keys, model.ChannelKeyConfig{Name: keyName, Key: "test-value-" + keyName, Enabled: true})
		detail.Grants = append(detail.Grants, model.ChannelGrantConfig{ModelName: "gpt-5", KeyName: keyName})
	}
	created, err := op.ChannelCreate(detail, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func createForwardGroup(t *testing.T, name string, strategy model.GroupKeyStrategy, channels ...int) model.Group {
	t.Helper()
	req := &model.GroupCreateRequest{Name: name, Mode: model.GroupModeFailover, KeyStrategy: strategy, RelayConfig: model.DefaultGroupRelayConfig()}
	for _, channelID := range channels {
		for _, candidate := range op.ChannelGrantCandidates() {
			if candidate.ChannelID == channelID {
				req.Items = append(req.Items, model.GroupItemInput{ChannelGrantID: candidate.ID})
			}
		}
	}
	group, err := op.GroupCreate(req, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return *group
}

func forwardRequest(t *testing.T, engine *gin.Engine, group string, streaming bool, timeout time.Duration) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	body := fmt.Sprintf("{\"model\":%q,\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":%t}", group, streaming)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)
	if ctx.Err() != nil {
		t.Fatalf("forward request did not finish before deadline: %v", ctx.Err())
	}
	return response
}

func writeForwardSuccess(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, "{\"id\":\"chatcmpl-test\",\"object\":\"chat.completion\",\"created\":1,\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}")
}

func TestForwardSingleKeyFailureBudget(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusUnauthorized, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			setupForwardDB(t)
			var callsMu sync.Mutex
			var calls []string
			var attemptedAt []time.Time
			failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callsMu.Lock()
				calls = append(calls, "A:"+r.Header.Get("Authorization"))
				attemptedAt = append(attemptedAt, time.Now())
				callsMu.Unlock()
				w.WriteHeader(status)
				fmt.Fprint(w, "{\"error\":{\"message\":\"upstream failure\"}}")
			}))
			defer failed.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callsMu.Lock()
				calls = append(calls, "B:"+r.Header.Get("Authorization"))
				callsMu.Unlock()
				writeForwardSuccess(w)
			}))
			defer backup.Close()
			first := createForwardChannel(t, "A", failed.URL, 1)
			second := createForwardChannel(t, "B", backup.URL, 1)
			group := createForwardGroup(t, "single-key", model.GroupKeyStrategyPriority, first.ID, second.ID)
			config := group.RelayConfig
			config.MemberRetryIntervalSeconds = 10 // 401/429 必须立即切换，错误等待将超过请求期限。
			want := []string{"A:Bearer test-value-key-001", "B:Bearer test-value-key-001"}
			if status == http.StatusBadGateway {
				config.MemberRetryIntervalSeconds = 1
				want = []string{"A:Bearer test-value-key-001", "A:Bearer test-value-key-001", "B:Bearer test-value-key-001"}
			}
			if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{RelayConfig: &config}, context.Background()); err != nil {
				t.Fatal(err)
			}
			engine := gin.New()
			engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
			response := forwardRequest(t, engine, group.Name, false, 5*time.Second)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ok") {
				t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
			}
			callsMu.Lock()
			got := append([]string{}, calls...)
			times := append([]time.Time{}, attemptedAt...)
			callsMu.Unlock()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("upstream attempts=%v, want=%v", got, want)
			}
			if status == http.StatusBadGateway && times[1].Sub(times[0]) < time.Second {
				t.Fatalf("same key retried before retry interval: %v", times[1].Sub(times[0]))
			}
			if state := RouteStateOf(group); state.NodeCooldowns[group.Items[0].ChannelModelID] <= time.Now().UnixMilli() {
				t.Fatalf("exhausted node is not cooling: %+v", state)
			}
		})
	}
}

func TestForward100KeyFailureBudget(t *testing.T) {
	for _, scenario := range []string{"502", "nonstream_timeout", "first_event_timeout"} {
		t.Run(scenario, func(t *testing.T) {
			setupForwardDB(t)
			var callsMu sync.Mutex
			var attempts []string
			stop := make(chan struct{})
			failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				callsMu.Lock()
				attempts = append(attempts, "A:"+r.Header.Get("Authorization"))
				callsMu.Unlock()
				if scenario == "502" {
					w.WriteHeader(http.StatusBadGateway)
					fmt.Fprint(w, "{\"error\":{\"message\":\"bad gateway\"}}")
					return
				}
				if scenario == "first_event_timeout" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-stop:
				}
			}))
			defer failed.Close()
			defer close(stop)
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callsMu.Lock()
				attempts = append(attempts, "B:"+r.Header.Get("Authorization"))
				callsMu.Unlock()
				if scenario == "first_event_timeout" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"id\":\"chatcmpl-test\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n")
					return
				}
				writeForwardSuccess(w)
			}))
			defer backup.Close()
			first := createForwardChannel(t, "A", failed.URL, 100)
			second := createForwardChannel(t, "B", backup.URL, 1)
			group := createForwardGroup(t, "budget", model.GroupKeyStrategyPriority, first.ID, second.ID)
			config := group.RelayConfig
			config.MemberRetryIntervalSeconds = 10 // 错误地等待重试会超过请求总期限。
			config.MemberNonStreamResponseTimeoutSeconds = 1
			config.MemberStreamFirstEventTimeoutSeconds = 1
			if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{RelayConfig: &config}, context.Background()); err != nil {
				t.Fatal(err)
			}
			engine := gin.New()
			engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
			response := forwardRequest(t, engine, group.Name, scenario == "first_event_timeout", 8*time.Second)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ok") {
				t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
			}
			want := []string{"A:Bearer test-value-key-001", "A:Bearer test-value-key-002", "B:Bearer test-value-key-001"}
			callsMu.Lock()
			got := append([]string{}, attempts...)
			callsMu.Unlock()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("upstream attempts=%v, want=%v", got, want)
			}
			state := RouteStateOf(group)
			if state.NodeCooldowns[group.Items[0].ChannelModelID] <= time.Now().UnixMilli() {
				t.Fatalf("failed node not cooling: %+v", state)
			}
			forwardRequest(t, engine, group.Name, scenario == "first_event_timeout", 3*time.Second)
			callsMu.Lock()
			got = append([]string{}, attempts...)
			callsMu.Unlock()
			if len(got) != 4 || !strings.HasPrefix(got[3], "B:") {
				t.Fatalf("next request revisited failed node: %v", got)
			}
		})
	}
}

func TestForwardSharedInvalidKeyAndManualRoundRobin(t *testing.T) {
	setupForwardDB(t)
	var callsMu sync.Mutex
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		callsMu.Lock()
		calls = append(calls, key)
		callsMu.Unlock()
		if strings.HasSuffix(key, "key-001") {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "{\"error\":{\"code\":\"invalid_api_key\",\"message\":\"invalid key\"}}")
			return
		}
		writeForwardSuccess(w)
	}))
	defer upstream.Close()
	channel := createForwardChannel(t, "A", upstream.URL, 3)
	first := createForwardGroup(t, "first", model.GroupKeyStrategyPriority, channel.ID)
	second := createForwardGroup(t, "second", model.GroupKeyStrategyPriority, channel.ID)
	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	forwardRequest(t, engine, first.Name, false, 2*time.Second)
	forwardRequest(t, engine, second.Name, false, 2*time.Second)
	callsMu.Lock()
	got := append([]string{}, calls...)
	callsMu.Unlock()
	want := []string{"Bearer test-value-key-001", "Bearer test-value-key-002", "Bearer test-value-key-002"}
	if !reflect.DeepEqual(got, want) || len(RouteStateOf(first).NodeCooldowns) != 0 {
		t.Fatalf("invalid key not isolated across groups: calls=%v, runtime=%+v", got, RouteStateOf(first))
	}
	manual := model.GroupModeManual
	roundRobin := model.GroupKeyStrategyRoundRobin
	active := second.Items[0].ID
	if _, err := op.GroupUpdate(second.ID, &model.GroupUpdateRequest{Mode: &manual, KeyStrategy: &roundRobin, ActiveItemID: &active}, context.Background()); err != nil {
		t.Fatal(err)
	}
	ResetRouteState(second.ID)
	for i := 0; i < 4; i++ {
		forwardRequest(t, engine, second.Name, false, 2*time.Second)
	}
	callsMu.Lock()
	got = append([]string{}, calls[3:]...)
	callsMu.Unlock()
	want = []string{"Bearer test-value-key-002", "Bearer test-value-key-003", "Bearer test-value-key-002", "Bearer test-value-key-003"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("manual healthy key rotation = %v, want %v", got, want)
	}
}

func TestForwardSwitchManualNodeDuringRetryWait(t *testing.T) {
	setupForwardDB(t)
	var callsMu sync.Mutex
	var calls []string
	firstFailed := make(chan struct{}, 1)

	nodeA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsMu.Lock()
		calls = append(calls, "A")
		callsMu.Unlock()
		select {
		case firstFailed <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"error":{"message":"bad gateway"}}`)
	}))
	defer nodeA.Close()

	nodeB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsMu.Lock()
		calls = append(calls, "B")
		callsMu.Unlock()
		writeForwardSuccess(w)
	}))
	defer nodeB.Close()

	chA := createForwardChannel(t, "A", nodeA.URL, 1)
	chB := createForwardChannel(t, "B", nodeB.URL, 1)
	group := createForwardGroup(t, "manual-switch", model.GroupKeyStrategyPriority, chA.ID, chB.ID)
	manual := model.GroupModeManual
	activeA := group.Items[0].ID
	activeB := group.Items[1].ID
	config := group.RelayConfig
	config.MemberMaxAttempts = 2
	config.MemberRetryIntervalSeconds = 1
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{
		Mode:         &manual,
		ActiveItemID: &activeA,
		RelayConfig:  &config,
	}, context.Background()); err != nil {
		t.Fatal(err)
	}

	// 首次请求命中 A 并返回 502 后进入重试等待，期间手动切换到 B，下一次重试必须立即发往 B。
	go func() {
		<-firstFailed
		time.Sleep(150 * time.Millisecond)
		_, _ = op.GroupUpdate(group.ID, &model.GroupUpdateRequest{ActiveItemID: &activeB}, context.Background())
	}()

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	response := forwardRequest(t, engine, group.Name, false, 5*time.Second)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ok") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	callsMu.Lock()
	got := append([]string{}, calls...)
	callsMu.Unlock()
	want := []string{"A", "B"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v (stale node was retried after manual switch)", got, want)
	}
}

func TestForwardReplacedKeyNotTaintedByInFlight401(t *testing.T) {
	setupForwardDB(t)
	inFlightStarted := make(chan struct{}, 1)
	releaseOldReq := make(chan struct{})
	var oldDone sync.WaitGroup

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "Bearer test-value-key-001" {
			select {
			case inFlightStarted <- struct{}{}:
			default:
			}
			<-releaseOldReq
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"code":"invalid_api_key","message":"old key revoked"}}`)
			return
		}
		writeForwardSuccess(w)
	}))
	defer upstream.Close()

	ch := createForwardChannel(t, "A", upstream.URL, 1)
	group := createForwardGroup(t, "replace-key", model.GroupKeyStrategyPriority, ch.ID)
	config := group.RelayConfig
	config.MemberRetryIntervalSeconds = 1
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{RelayConfig: &config}, context.Background()); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))

	oldDone.Add(1)
	var firstResp *httptest.ResponseRecorder
	go func() {
		defer oldDone.Done()
		firstResp = forwardRequest(t, engine, group.Name, false, 5*time.Second)
	}()

	<-inFlightStarted
	// 在途请求尚未返回期间替换凭据值并清理旧健康版本。
	keyID := op.ChannelKeysByChannel(ch.ID)[0].ID
	ch.Keys[0].Key = "test-value-key-new"
	if _, err := op.ChannelUpdate(ch, context.Background()); err != nil {
		t.Fatal(err)
	}
	ClearChannelKeyHealth(ch.ID, keyID)
	close(releaseOldReq)

	oldDone.Wait()
	if firstResp.Code != http.StatusOK {
		t.Fatalf("request should succeed after retry with replaced key: %d %s", firstResp.Code, firstResp.Body.String())
	}
	if state := KeyHealthOf(keyID, time.Now().UnixMilli()); state.Status != KeyHealthOK {
		t.Fatalf("replaced key was tainted by in-flight 401: %+v", state)
	}
}

func TestForwardPerRoundAttemptBudgetRecoversOnNextRound(t *testing.T) {
	setupForwardDB(t)
	var callsMu sync.Mutex
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsMu.Lock()
		calls++
		attempt := calls
		callsMu.Unlock()
		if attempt == 1 {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"error":{"message":"temporary outage"}}`)
			return
		}
		writeForwardSuccess(w)
	}))
	defer upstream.Close()

	ch := createForwardChannel(t, "A", upstream.URL, 1)
	group := createForwardGroup(t, "per-round", model.GroupKeyStrategyPriority, ch.ID)
	manual := model.GroupModeManual
	active := group.Items[0].ID
	config := group.RelayConfig
	config.MemberMaxAttempts = 1
	config.MemberRetryIntervalSeconds = 1
	if _, err := op.GroupUpdate(group.ID, &model.GroupUpdateRequest{
		Mode:         &manual,
		ActiveItemID: &active,
		RelayConfig:  &config,
	}, context.Background()); err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.POST("/v1/chat/completions", Forward(llm.APIFormatOpenAIChatCompletion))
	start := time.Now()
	response := forwardRequest(t, engine, group.Name, false, 5*time.Second)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ok") {
		t.Fatalf("expected recovery on second round: %d %s", response.Code, response.Body.String())
	}
	if time.Since(start) < time.Second {
		t.Fatalf("next round started before retry interval: %v", time.Since(start))
	}
	callsMu.Lock()
	gotCalls := calls
	callsMu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("calls = %d, want 2", gotCalls)
	}
}
