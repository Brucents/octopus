package task

import (
	"context"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/modelrefresh"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	"github.com/charmbracelet/log"
)

const (
	TaskPriceUpdate        = "price_update"
	TaskStatsSave          = "stats_save"
	TaskCleanLLM           = "clean_llm"
	TaskPruneHealthEvents  = "prune_health_events"
)

func Init() {
	priceUpdateIntervalHours, err := op.SettingGetInt(model.SettingKeyModelInfoUpdateInterval)
	if err != nil {
		log.Errorf("failed to get model info update interval: %v", err)
		return
	}
	priceUpdateInterval := time.Duration(priceUpdateIntervalHours) * time.Hour
	// 注册价格更新任务
	Register(string(model.SettingKeyModelInfoUpdateInterval), priceUpdateInterval, true, func() {
		if err := price.UpdateLLMPrice(context.Background()); err != nil {
			log.Warnf("failed to update price info: %v", err)
		}
	})

	// 注册统计保存任务
	statsSaveIntervalMinutes, err := op.SettingGetInt(model.SettingKeyStatsSaveInterval)
	if err != nil {
		log.Warnf("failed to get stats save interval: %v", err)
		return
	}
	statsSaveInterval := time.Duration(statsSaveIntervalMinutes) * time.Minute
	Register(TaskStatsSave, statsSaveInterval, false, op.StatsSaveDBTask)

	// 注册渠道凭据模型定时刷新任务, 0 小时表示暂停。
	modelRefreshIntervalHours, err := op.SettingGetInt(model.SettingKeyModelRefreshInterval)
	if err != nil {
		log.Warnf("failed to get model refresh interval: %v", err)
		return
	}
	modelRefreshInterval := time.Duration(modelRefreshIntervalHours) * time.Hour
	Register(string(model.SettingKeyModelRefreshInterval), modelRefreshInterval, false, func() {
		if err := modelrefresh.RefreshAll(context.Background()); err != nil {
			log.Warnf("failed to refresh channel models: %v", err)
		}
	})

	// 注册健康事件定期清理任务，默认每 6 小时清理一次过期与超量记录。
	Register(TaskPruneHealthEvents, 6*time.Hour, true, op.PruneHealthEventsTask)
}
