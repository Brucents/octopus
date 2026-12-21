package modelrefresh

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bestruirui/octopus/internal/channelfetch"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	"github.com/bestruirui/octopus/internal/rhttp"
	"github.com/charmbracelet/log"
)

const (
	concurrency    = 3
	requestDelay   = 500 * time.Millisecond
	requestTimeout = 60 * time.Second
)

var running atomic.Bool

type refreshTarget struct {
	channelID   int
	channelName string
	revision    uint64
	config      model.ChannelConfig
	keyID       int
	keyName     string
	key         string
}

type channelRefreshResult struct {
	revision uint64
	config   model.ChannelConfig
	updates  []op.ChannelKeyModelUpdate
}

// RefreshAll 刷新所有渠道中已启用凭据的模型列表。
// 并发 3 个请求且每次请求之间留出间隔, 单条失败只记录日志, 不影响其他渠道与凭据。
func RefreshAll(ctx context.Context) error {
	if !running.CompareAndSwap(false, true) {
		log.Debugf("model refresh skipped: previous run still in progress")
		return nil
	}
	defer running.Store(false)

	start := time.Now()
	targets := collectTargets()
	if len(targets) == 0 {
		log.Debugf("model refresh skipped: no enabled channel keys")
		return nil
	}
	globalFilter, _ := op.SettingGetString(model.SettingKeyModelFilter)

	jobs := make(chan refreshTarget)
	results := make(map[int]*channelRefreshResult)
	var resultsMu sync.Mutex
	var succeeded, failed atomic.Int32
	var wg sync.WaitGroup

	workers := concurrency
	if len(targets) < workers {
		workers = len(targets)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case target, ok := <-jobs:
					if !ok {
						return
					}
					models, ok := fetchTarget(ctx, target, globalFilter)
					if ok {
						succeeded.Add(1)
						resultsMu.Lock()
						result := results[target.channelID]
						if result == nil {
							result = &channelRefreshResult{revision: target.revision, config: target.config}
							results[target.channelID] = result
						}
						result.updates = append(result.updates, op.ChannelKeyModelUpdate{
							KeyID:  target.keyID,
							Key:    target.key,
							Models: models,
						})
						resultsMu.Unlock()
					} else {
						failed.Add(1)
					}
					if !delay(ctx, requestDelay) {
						return
					}
				}
			}
		}()
	}

send:
	for _, target := range targets {
		select {
		case jobs <- target:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()

	channelIDs := make([]int, 0, len(results))
	for channelID := range results {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	appliedChannels := 0
	newModelCount := 0
	for _, channelID := range channelIDs {
		if ctx.Err() != nil {
			break
		}
		result := results[channelID]
		sort.Slice(result.updates, func(i, j int) bool { return result.updates[i].KeyID < result.updates[j].KeyID })
		newModels, changed, err := op.ApplyChannelModelRefresh(ctx, channelID, result.revision, result.config, result.updates)
		if err != nil {
			log.Warnf("failed to apply refreshed models for channel %d: %v", channelID, err)
			continue
		}
		// 对本次成功刷新涉及的有效模型补齐缺失价格: 即使本次未新增模型, 也允许修复上次写入失败的价格记录。
		if err := ensureModelPrices(ctx, collectPriceModels(channelID, result.updates)); err != nil {
			log.Warnf("failed to add prices for refreshed channel models: %v", err)
		}
		if !changed {
			continue
		}
		appliedChannels++
		newModelCount += len(newModels)
	}

	log.Debugf("model refresh finished in %s: %d channels applied, %d keys succeeded, %d keys failed, %d new models",
		time.Since(start), appliedChannels, succeeded.Load(), failed.Load(), newModelCount)
	return nil
}

func collectTargets() []refreshTarget {
	stats := op.ChannelStatsList()
	sort.Slice(stats, func(i, j int) bool { return stats[i].ChannelID < stats[j].ChannelID })
	var targets []refreshTarget
	for _, stat := range stats {
		if !stat.Enabled {
			continue
		}
		detail, err := op.ChannelDetailGet(stat.ChannelID)
		if err != nil {
			continue
		}
		if strings.TrimSpace(detail.BaseURL) == "" {
			continue
		}
		keys := append([]model.ChannelKeyConfig(nil), detail.Keys...)
		sort.Slice(keys, func(i, j int) bool { return keys[i].Name < keys[j].Name })
		for _, key := range keys {
			if !key.Enabled || key.KeyID == nil || strings.TrimSpace(key.Key) == "" {
				continue
			}
			targets = append(targets, refreshTarget{
				channelID:   stat.ChannelID,
				channelName: stat.ChannelName,
				revision:    detail.Revision,
				config:      detail.ChannelConfig,
				keyID:       *key.KeyID,
				keyName:     key.Name,
				key:         key.Key,
			})
		}
	}
	return targets
}

func fetchTarget(ctx context.Context, target refreshTarget, globalFilter string) ([]model.ChannelFetchModel, bool) {
	client, cleanup, err := fetchHTTPClient(target.config)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		log.Warnf("refresh models for channel %q key %q failed: %v", target.channelName, target.keyName, err)
		return nil, false
	}
	fetchCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	models, err := channelfetch.Fetch(fetchCtx, client, target.config, target.key, globalFilter)
	if err != nil {
		message := strings.ReplaceAll(err.Error(), target.key, "[redacted]")
		log.Warnf("refresh models for channel %q key %q failed: %s", target.channelName, target.keyName, message)
		return nil, false
	}
	if len(models) == 0 {
		log.Warnf("refresh models for channel %q key %q returned no models", target.channelName, target.keyName)
		return nil, false
	}
	return models, true
}

func fetchHTTPClient(config model.ChannelConfig) (*http.Client, func(), error) {
	switch {
	case !config.Proxy:
		client, err := rhttp.Direct()
		return client, nil, err
	case strings.TrimSpace(config.ChannelProxy) == "":
		client, err := rhttp.Proxy()
		return client, nil, err
	default:
		client, err := rhttp.New(strings.TrimSpace(config.ChannelProxy))
		if err != nil {
			return nil, nil, err
		}
		return client, client.CloseIdleConnections, nil
	}
}

func collectPriceModels(channelID int, updates []op.ChannelKeyModelUpdate) []string {
	detail, err := op.ChannelDetailGet(channelID)
	if err != nil {
		return nil
	}
	existing := make(map[string]struct{}, len(detail.Models))
	for _, m := range detail.Models {
		if name := strings.TrimSpace(m.Name); name != "" {
			existing[name] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(existing))
	names := make([]string, 0, len(existing))
	for _, update := range updates {
		for _, fetched := range update.Models {
			name := strings.TrimSpace(fetched.Name)
			if name == "" {
				continue
			}
			if _, ok := existing[name]; !ok {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	return names
}

func ensureModelPrices(ctx context.Context, modelNames []string) error {
	if len(modelNames) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(modelNames))
	llmInfos := make([]model.LLMInfo, 0, len(modelNames))
	for _, modelName := range modelNames {
		modelName = strings.ToLower(strings.TrimSpace(modelName))
		if modelName == "" {
			continue
		}
		if _, ok := seen[modelName]; ok {
			continue
		}
		seen[modelName] = struct{}{}
		llmInfo := model.LLMInfo{Name: modelName}
		if modelPrice := price.GetLLMPrice(modelName); modelPrice != nil {
			llmInfo.LLMPrice = *modelPrice
		}
		llmInfos = append(llmInfos, llmInfo)
	}
	return op.LLMBatchCreate(llmInfos, ctx)
}

func delay(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
