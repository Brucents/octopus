package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/gin-gonic/gin"
)

func setupLogHandlerTestDB(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "log_handler.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := op.InitCache(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		relay.Clear()
		op.ResetHealthEventsInMemory()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
}

func TestLogEndpointsNotFoundAndHealthEventsLifecycle(t *testing.T) {
	setupLogHandlerTestDB(t)

	engine := gin.New()
	engine.GET("/api/v1/log/requests/:id/attempts", getRequestAttempts)
	engine.GET("/api/v1/log/request-body/:id", getRequestBody)
	engine.GET("/api/v1/log/response-body/:id", getResponseBody)
	engine.POST("/api/v1/log/stop/:id", stopRequest)
	engine.POST("/api/v1/log/stop/:id/:round", stopRequest)
	engine.GET("/api/v1/log/health-events", getHealthEvents)
	engine.DELETE("/api/v1/log/health-events", clearHealthEvents)

	// 不存在的请求 ID 统一返回 404，不再返回 200 空串。
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/log/requests/req_missing/attempts"},
		{http.MethodGet, "/api/v1/log/request-body/req_missing"},
		{http.MethodGet, "/api/v1/log/response-body/req_missing"},
		{http.MethodPost, "/api/v1/log/stop/req_missing"},
		{http.MethodPost, "/api/v1/log/stop/req_missing/1"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d, want 404 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 记录一条持久化健康事件并验证按过滤条件查询与独立清空。
	recorded := op.RecordHealthEvent(model.RelayHealthEvent{
		Scope:            "node",
		EventType:        "circuit_open",
		GroupID:          9,
		GroupName:        "gpt-group",
		ChannelID:        3,
		ChannelName:      "upstream-a",
		ChannelModelID:   31,
		TargetModel:      "gpt-5",
		TriggerRequestID: "req_abc",
		TriggerAttemptNo: 2,
		DecisionReason:   "node_attempts_exhausted",
		HTTPStatus:       502,
		ErrorSummary:     "502 bad gateway",
	})
	if err := op.FlushHealthEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/log/health-events?scope=node&request_id=req_abc", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET health-events status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data []model.RelayHealthEvent `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 1 || payload.Data[0].EventID != recorded.EventID || payload.Data[0].DecisionReason != "node_attempts_exhausted" {
		t.Fatalf("unexpected health events response: %+v", payload.Data)
	}

	// 独立清空健康事件后查询应为空。
	delRec := httptest.NewRecorder()
	engine.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v1/log/health-events", nil))
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE health-events status=%d", delRec.Code)
	}

	rec2 := httptest.NewRecorder()
	engine.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/log/health-events", nil))
	payload.Data = nil
	if err := json.Unmarshal(rec2.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 0 {
		t.Fatalf("health events not cleared: %+v", payload.Data)
	}
}
