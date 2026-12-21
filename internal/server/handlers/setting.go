package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/bestruirui/octopus/internal/task"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/setting").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/list", http.MethodGet).
				Handle(getSettingList),
		).
		AddRoute(
			router.NewRoute("/set", http.MethodPost).
				Use(middleware.RequireJSON()).
				Handle(setSetting),
		).
		AddRoute(
			router.NewRoute("/export", http.MethodGet).
				Handle(exportDB),
		).
		AddRoute(
			router.NewRoute("/import", http.MethodPost).
				Handle(importDB),
		)
}

func getSettingList(c *gin.Context) {
	settings, err := op.SettingList(c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, settings)
}

func setSetting(c *gin.Context) {
	var setting model.Setting
	if err := c.ShouldBindJSON(&setting); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := setting.Validate(); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := op.SettingSetString(setting.Key, setting.Value); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	switch setting.Key {
	case model.SettingKeyStatsSaveInterval, model.SettingKeyModelInfoUpdateInterval, model.SettingKeyModelRefreshInterval:
		if err := applyRuntimeSettings(); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	resp.Success(c, setting)
}

// applyRuntimeSettings 统一读取最新系统设置并同步到运行中的后台定时任务。
// 单项设置更新与备份导入共用此入口，确保运行时调度状态与数据库保持一致。
func applyRuntimeSettings() error {
	priceHours, err := op.SettingGetInt(model.SettingKeyModelInfoUpdateInterval)
	if err != nil {
		return err
	}
	if priceHours < 0 {
		return fmt.Errorf("model info update interval must not be negative")
	}
	task.Update(string(model.SettingKeyModelInfoUpdateInterval), time.Duration(priceHours)*time.Hour)

	refreshHours, err := op.SettingGetInt(model.SettingKeyModelRefreshInterval)
	if err != nil {
		return err
	}
	if refreshHours < 0 {
		return fmt.Errorf("model refresh interval must not be negative")
	}
	task.Update(string(model.SettingKeyModelRefreshInterval), time.Duration(refreshHours)*time.Hour)

	statsMinutes, err := op.SettingGetInt(model.SettingKeyStatsSaveInterval)
	if err != nil {
		return err
	}
	if statsMinutes < 0 {
		return fmt.Errorf("stats save interval must not be negative")
	}
	task.Update(task.TaskStatsSave, time.Duration(statsMinutes)*time.Minute)
	return nil
}

func exportDB(c *gin.Context) {
	dump, err := op.DBExportAll(c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", "attachment; filename=\"octopus-export-"+time.Now().Format("20060102150405")+".json\"")
	c.JSON(http.StatusOK, dump)
}

func importDB(c *gin.Context) {
	var dump model.DBDump

	contentType := c.GetHeader("Content-Type")
	if strings.Contains(contentType, "multipart/form-data") {
		fh, err := c.FormFile("file")
		if err != nil {
			resp.Error(c, http.StatusBadRequest, "missing upload file field 'file'")
			return
		}
		f, err := fh.Open()
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		defer f.Close()
		body, err := io.ReadAll(f)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := decodeDBDump(body, &dump); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := decodeDBDump(body, &dump); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	seenLLMNames := make(map[string]struct{}, len(dump.LLMInfos))
	for i := range dump.LLMInfos {
		dump.LLMInfos[i].Name = strings.ToLower(strings.TrimSpace(dump.LLMInfos[i].Name))
		if dump.LLMInfos[i].Name == "" {
			resp.Error(c, http.StatusBadRequest, "model price name cannot be empty")
			return
		}
		if _, ok := seenLLMNames[dump.LLMInfos[i].Name]; ok {
			resp.Error(c, http.StatusBadRequest, "duplicate model price: "+dump.LLMInfos[i].Name)
			return
		}
		seenLLMNames[dump.LLMInfos[i].Name] = struct{}{}
	}
	for i := range dump.Groups {
		if dump.Groups[i].Mode == "" {
			dump.Groups[i].Mode = model.GroupModeManual
		}
		model.NormalizeGroupRelayConfig(&dump.Groups[i].RelayConfig)
		if dump.Groups[i].Mode != model.GroupModeManual && dump.Groups[i].Mode != model.GroupModeFailover {
			resp.Error(c, http.StatusBadRequest, "invalid group relay mode")
			return
		}
	}

	previousKeys := op.ChannelKeysAll()
	result, err := op.DBImportIncremental(c.Request.Context(), &dump)
	if err != nil {
		status := http.StatusBadRequest
		if result != nil { // 导入已提交，缓存刷新失败。
			status = http.StatusInternalServerError
		}
		resp.Error(c, status, err.Error())
		return
	}

	// 备份导入替换或删除凭据后，清理并推进其运行时健康版本，避免新凭据继承旧状态或被旧请求污染。
	currentKeys := make(map[int]string)
	for _, key := range op.ChannelKeysAll() {
		currentKeys[key.ID] = key.Key
	}
	resetByChannel := make(map[int][]int)
	for _, key := range previousKeys {
		if current, exists := currentKeys[key.ID]; !exists || current != key.Key {
			resetByChannel[key.ChannelID] = append(resetByChannel[key.ChannelID], key.ID)
		}
	}
	for channelID, ids := range resetByChannel {
		relay.ClearChannelKeyHealth(channelID, ids...)
	}

	if err := applyRuntimeSettings(); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	publishGroupEvent(groupEvent{Name: "sources", Data: true})
	resp.Success(c, result)
}

func decodeDBDump(body []byte, dump *model.DBDump) error {
	if dump == nil {
		return json.Unmarshal(body, &struct{}{})
	}

	if err := json.Unmarshal(body, dump); err != nil {
		return err
	}

	if dump.Version == 0 &&
		len(dump.Channels) == 0 &&
		len(dump.Groups) == 0 &&
		len(dump.ChannelModels) == 0 &&
		len(dump.GroupItems) == 0 &&
		len(dump.Settings) == 0 &&
		len(dump.APIKeys) == 0 &&
		len(dump.LLMInfos) == 0 &&
		len(dump.StatsDaily) == 0 &&
		len(dump.StatsHourly) == 0 &&
		len(dump.StatsTotal) == 0 &&
		len(dump.StatsAPIKey) == 0 {
		var wrapper struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &wrapper); err == nil && len(wrapper.Data) > 0 {
			return json.Unmarshal(wrapper.Data, dump)
		}
	}

	return nil
}
