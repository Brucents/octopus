package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/auth"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

func setupChannelHealthDB(t *testing.T) *model.ChannelDetail {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "health.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := op.InitCache(); err != nil {
		t.Fatal(err)
	}
	detail, err := op.ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{Name: "health", BaseURL: "https://upstream.invalid", Enabled: true},
		Keys: []model.ChannelKeyConfig{
			{Name: "zulu", Key: "test-secret-zulu-0001", Enabled: true},
			{Name: "alpha", Key: "test-secret-alpha-0002", Enabled: true},
		},
		Models: []model.ChannelModelConfig{{Name: "gpt-5", Protocols: model.ProtocolOpenAIChatCompletion}},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "gpt-5", KeyName: "zulu"},
			{ModelName: "gpt-5", KeyName: "alpha"},
		},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		relay.ClearChannelKeyHealth(detail.ID)
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return detail
}

func callHealthHandler(t *testing.T, handler gin.HandlerFunc, method, path, id string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		input = strings.NewReader(string(data))
	}
	request := httptest.NewRequest(method, path, input)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = request
	c.Params = gin.Params{{Key: "id", Value: id}}
	handler(c)
	return recorder
}

func TestChannelHealthAPIAndReset(t *testing.T) {
	detail := setupChannelHealthDB(t)
	keys := op.ChannelKeysByChannel(detail.ID)
	relay.MarkKeyInvalid(keys[0].ID, detail.ID, "invalid credential "+keys[0].Key)
	relay.MarkKeyCooling(keys[1].ID, detail.ID, time.Minute, "limited")
	response := callHealthHandler(t, getChannelHealth, http.MethodGet, "/health", strconv.Itoa(detail.ID), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("health response: %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Data []relay.ChannelKeyRuntime
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 2 || payload.Data[0].Name != "alpha" || payload.Data[0].Status != relay.KeyHealthInvalid || payload.Data[1].Status != relay.KeyHealthCooling {
		t.Fatalf("health runtime: %+v", payload)
	}
	for _, key := range keys {
		if strings.Contains(response.Body.String(), key.Key) {
			t.Fatalf("health API leaked credential %d", key.ID)
		}
	}
	stats := callHealthHandler(t, listChannelStats, http.MethodGet, "/stats", "", nil)
	var statsPayload struct {
		Data []channelStatsResponse
	}
	if err := json.Unmarshal(stats.Body.Bytes(), &statsPayload); err != nil {
		t.Fatal(err)
	}
	if len(statsPayload.Data) != 1 || statsPayload.Data[0].ChannelID != detail.ID || statsPayload.Data[0].KeyHealthSummary != (relay.ChannelHealthSummary{Total: 2, Invalid: 1, Cooling: 1}) {
		t.Fatalf("stats response lost existing fields or health: %s", stats.Body.String())
	}
	beforeReset := time.Now().UnixMilli()
	reset := callHealthHandler(t, resetChannelKeyHealth, http.MethodPost, "/reset", strconv.Itoa(keys[0].ID), nil)
	var resetPayload struct {
		Data relay.KeyHealthState
	}
	if err := json.Unmarshal(reset.Body.Bytes(), &resetPayload); err != nil {
		t.Fatal(err)
	}
	if reset.Code != http.StatusOK || resetPayload.Data.Status != relay.KeyHealthOK || resetPayload.Data.ChannelID != detail.ID || resetPayload.Data.ChannelKeyID != keys[0].ID || resetPayload.Data.UpdatedAt < beforeReset || !relay.IsKeySelectable(keys[0].ID, time.Now().UnixMilli()) {
		t.Fatalf("reset response invalid: %s", reset.Body.String())
	}
	// 再次重置已健康且不再存于健康注册表的 Key，也必须返回完整渠道和更新时间。
	beforeReset = time.Now().UnixMilli()
	reset = callHealthHandler(t, resetChannelKeyHealth, http.MethodPost, "/reset", strconv.Itoa(keys[0].ID), nil)
	if err := json.Unmarshal(reset.Body.Bytes(), &resetPayload); err != nil {
		t.Fatal(err)
	}
	if reset.Code != http.StatusOK || resetPayload.Data.Status != relay.KeyHealthOK || resetPayload.Data.ChannelID != detail.ID || resetPayload.Data.ChannelKeyID != keys[0].ID || resetPayload.Data.UpdatedAt < beforeReset {
		t.Fatalf("healthy reset response invalid: %s", reset.Body.String())
	}
	for _, test := range []struct {
		id   string
		want int
	}{{"bad", 400}, {"0", 400}, {"-1", 400}, {"99999", 404}} {
		for _, handler := range []gin.HandlerFunc{getChannelHealth, resetChannelKeyHealth} {
			result := callHealthHandler(t, handler, http.MethodPost, "/test", test.id, nil)
			if result.Code != test.want {
				t.Fatalf("id %q status=%d, want=%d", test.id, result.Code, test.want)
			}
		}
	}
}

func TestChannelEditClearsChangedAndDeletedKeyHealth(t *testing.T) {
	for _, mutation := range []string{"rename", "key", "delete_key", "delete_channel"} {
		t.Run(mutation, func(t *testing.T) {
			detail := setupChannelHealthDB(t)
			keys := op.ChannelKeysByChannel(detail.ID)
			first, second := keys[0], keys[1]
			relay.MarkKeyInvalid(first.ID, detail.ID, "invalid")
			relay.MarkKeyCooling(second.ID, detail.ID, time.Hour, "limited")
			switch mutation {
			case "rename":
				detail.Keys[0].Name = "alpha-renamed"
				detail.Grants[0].KeyName = "alpha-renamed"
			case "key":
				detail.Keys[0].Key = "test-secret-replacement-0003"
			case "delete_key":
				detail.Keys = detail.Keys[1:]
				detail.Grants = detail.Grants[1:]
			}
			var response *httptest.ResponseRecorder
			if mutation == "delete_channel" {
				response = callHealthHandler(t, deleteChannel, http.MethodDelete, "/delete", strconv.Itoa(detail.ID), nil)
			} else {
				response = callHealthHandler(t, updateChannel, http.MethodPost, "/update", "", detail)
			}
			if response.Code != http.StatusOK {
				t.Fatalf("channel mutation failed: %d %s", response.Code, response.Body.String())
			}
			want := relay.KeyHealthOK
			if mutation == "rename" {
				want = relay.KeyHealthInvalid
			}
			if got := relay.KeyHealthOf(first.ID, time.Now().UnixMilli()); got.Status != want {
				t.Fatalf("first credential health=%+v, want=%s", got, want)
			}
			want = relay.KeyHealthCooling
			if mutation == "delete_channel" {
				want = relay.KeyHealthOK
			}
			if got := relay.KeyHealthOf(second.ID, time.Now().UnixMilli()); got.Status != want {
				t.Fatalf("unmodified credential affected: %+v, want=%s", got, want)
			}
		})
	}
}

func TestGroupEventsIncludesKeyHealth(t *testing.T) {
	detail := setupChannelHealthDB(t)
	key := op.ChannelKeysByChannel(detail.ID)[0]
	engine := gin.New()
	engine.GET("/events", streamGroupEvents)
	server := httptest.NewServer(engine)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	relay.MarkKeyInvalid(key.ID, detail.ID, "invalid "+key.Key)
	scanner := bufio.NewScanner(response.Body)
	seenEvent := false
	seenData := false
	for scanner.Scan() {
		line := scanner.Text()
		if line == "event:key_health" || line == "event: key_health" {
			seenEvent = true
		}
		if strings.HasPrefix(line, "data:") {
			var state relay.KeyHealthState
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &state); err != nil {
				t.Fatal(err)
			}
			if state.ChannelKeyID != key.ID || state.Status != relay.KeyHealthInvalid || strings.Contains(state.Reason, key.Key) {
				t.Fatalf("invalid SSE state: %+v", state)
			}
			seenData = true
		}
		if line == "" && seenData {
			break
		}
	}
	if !seenEvent || !seenData {
		t.Fatalf("missing key_health SSE: event=%v data=%v err=%v", seenEvent, seenData, scanner.Err())
	}
}

func TestChannelHealthRoutesRequireAuthentication(t *testing.T) {
	detail := setupChannelHealthDB(t)
	engine := gin.New()
	if err := router.RegisterAll(engine); err != nil {
		t.Fatal(err)
	}
	key := op.ChannelKeysByChannel(detail.ID)[0]
	token, _, err := auth.GenerateJWTToken(60)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct {
		method, path string
	}{{http.MethodGet, fmt.Sprintf("/api/v1/channel/%d/health", detail.ID)}, {http.MethodPost, fmt.Sprintf("/api/v1/channel/key/%d/reset-health", key.ID)}} {
		for _, authenticated := range []bool{false, true} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.Header.Set("Content-Type", "application/json")
			if authenticated {
				req.AddCookie(&http.Cookie{Name: "auth", Value: token})
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			want := http.StatusUnauthorized
			if authenticated {
				want = http.StatusOK
			}
			if recorder.Code != want {
				t.Fatalf("%s authenticated=%v: %d %s", route.path, authenticated, recorder.Code, recorder.Body.String())
			}
		}
	}
}

func TestUpdateChannelReturnsConflictOnStaleRevision(t *testing.T) {
	detail := setupChannelHealthDB(t)
	stale := *detail

	detail.Name = "health-v2"
	firstResp := callHealthHandler(t, updateChannel, http.MethodPost, "/update", "", detail)
	if firstResp.Code != http.StatusOK {
		t.Fatalf("first update failed: %d %s", firstResp.Code, firstResp.Body.String())
	}

	stale.Name = "health-stale"
	conflictResp := callHealthHandler(t, updateChannel, http.MethodPost, "/update", "", stale)
	if conflictResp.Code != http.StatusConflict {
		t.Fatalf("stale update status = %d, want 409: %s", conflictResp.Code, conflictResp.Body.String())
	}
}

func TestImportDBClearsReplacedKeyHealthAndBumpsGeneration(t *testing.T) {
	detail := setupChannelHealthDB(t)
	keys := op.ChannelKeysByChannel(detail.ID)
	target := keys[0]

	staleAttempt := relay.BeginKeyAttempt(target.ID, detail.ID)
	relay.MarkKeyInvalidForAttempt(staleAttempt, detail.ID, "invalid old key")
	if relay.KeyHealthOf(target.ID, time.Now().UnixMilli()).Status != relay.KeyHealthInvalid {
		t.Fatal("expected key to be invalid before import")
	}

	dump, err := op.DBExportAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i := range dump.ChannelKeys {
		if dump.ChannelKeys[i].ID == target.ID {
			dump.ChannelKeys[i].Key = "test-secret-imported-replacement"
		}
	}

	resp := callHealthHandler(t, importDB, http.MethodPost, "/api/v1/setting/import", "", dump)
	if resp.Code != http.StatusOK {
		t.Fatalf("importDB failed: %d %s", resp.Code, resp.Body.String())
	}
	if state := relay.KeyHealthOf(target.ID, time.Now().UnixMilli()); state.Status != relay.KeyHealthOK {
		t.Fatalf("imported replacement key retained invalid status: %+v", state)
	}
	if relay.MarkKeyInvalidForAttempt(staleAttempt, detail.ID, "late 401") {
		t.Fatal("stale attempt tainted key replaced by backup import")
	}
}
