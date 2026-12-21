package handlers

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/task"
)

func registerTestRuntimeTasks(t *testing.T) {
	t.Helper()
	names := []string{
		string(model.SettingKeyModelInfoUpdateInterval),
		string(model.SettingKeyModelRefreshInterval),
		task.TaskStatsSave,
	}
	for _, name := range names {
		task.Unregister(name)
	}
	task.Register(string(model.SettingKeyModelInfoUpdateInterval), 24*time.Hour, false, func() {})
	task.Register(string(model.SettingKeyModelRefreshInterval), 24*time.Hour, false, func() {})
	task.Register(task.TaskStatsSave, 10*time.Minute, false, func() {})
	t.Cleanup(func() {
		for _, name := range names {
			task.Unregister(name)
		}
	})
}

func TestImportDBAppliesRuntimeTaskIntervals(t *testing.T) {
	setupChannelHealthDB(t)
	registerTestRuntimeTasks(t)

	dump, err := op.DBExportAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dump.Settings = []model.Setting{
		{Key: model.SettingKeyModelRefreshInterval, Value: "0"},
		{Key: model.SettingKeyModelInfoUpdateInterval, Value: "12"},
		{Key: model.SettingKeyStatsSaveInterval, Value: "5"},
	}

	resp := callHealthHandler(t, importDB, http.MethodPost, "/api/v1/setting/import", "", dump)
	if resp.Code != http.StatusOK {
		t.Fatalf("importDB failed: %d %s", resp.Code, resp.Body.String())
	}

	if got, ok := task.Interval(string(model.SettingKeyModelRefreshInterval)); !ok || got != 0 {
		t.Fatalf("model_refresh_interval task = (%v, %v), want (0, true)", got, ok)
	}
	if got, ok := task.Interval(string(model.SettingKeyModelInfoUpdateInterval)); !ok || got != 12*time.Hour {
		t.Fatalf("model_info_update_interval task = (%v, %v), want (12h, true)", got, ok)
	}
	if got, ok := task.Interval(task.TaskStatsSave); !ok || got != 5*time.Minute {
		t.Fatalf("stats_save task = (%v, %v), want (5m, true)", got, ok)
	}

	// 再次导入恢复刷新间隔为 6 小时，定时任务应立即同步恢复。
	dump.Settings = []model.Setting{
		{Key: model.SettingKeyModelRefreshInterval, Value: "6"},
	}
	resp = callHealthHandler(t, importDB, http.MethodPost, "/api/v1/setting/import", "", dump)
	if resp.Code != http.StatusOK {
		t.Fatalf("second importDB failed: %d %s", resp.Code, resp.Body.String())
	}
	if got, ok := task.Interval(string(model.SettingKeyModelRefreshInterval)); !ok || got != 6*time.Hour {
		t.Fatalf("resumed model_refresh_interval task = (%v, %v), want (6h, true)", got, ok)
	}
}

func TestSetSettingValidatesNegativeIntervalsAndAppliesRuntime(t *testing.T) {
	setupChannelHealthDB(t)
	registerTestRuntimeTasks(t)

	for _, key := range []model.SettingKey{
		model.SettingKeyModelInfoUpdateInterval,
		model.SettingKeyModelRefreshInterval,
		model.SettingKeyStatsSaveInterval,
	} {
		resp := callHealthHandler(t, setSetting, http.MethodPost, "/api/v1/setting/set", "", model.Setting{
			Key:   key,
			Value: "-1",
		})
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("setSetting(%s=-1) status = %d, want 400: %s", key, resp.Code, resp.Body.String())
		}
	}

	resp := callHealthHandler(t, setSetting, http.MethodPost, "/api/v1/setting/set", "", model.Setting{
		Key:   model.SettingKeyModelInfoUpdateInterval,
		Value: "0",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("setSetting(model_info_update_interval=0) failed: %d %s", resp.Code, resp.Body.String())
	}
	if got, ok := task.Interval(string(model.SettingKeyModelInfoUpdateInterval)); !ok || got != 0 {
		t.Fatalf("model_info_update_interval task = (%v, %v), want (0, true)", got, ok)
	}
}
