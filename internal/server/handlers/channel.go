package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/bestruirui/octopus/internal/channelfetch"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/rhttp"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/channel").
		Use(middleware.Auth()).
		Use(middleware.RequireJSON()).
		AddRoute(
			router.NewRoute("/detail/:id", http.MethodGet).
				Handle(getChannelDetail),
		).
		AddRoute(
			router.NewRoute("/stats", http.MethodGet).
				Handle(listChannelStats),
		).
		AddRoute(
			router.NewRoute("/:id/health", http.MethodGet).
				Handle(getChannelHealth),
		).
		AddRoute(
			router.NewRoute("/key/:id/reset-health", http.MethodPost).
				Handle(resetChannelKeyHealth),
		).
		AddRoute(
			router.NewRoute("/grants", http.MethodGet).
				Handle(listChannelGrant),
		).
		AddRoute(
			router.NewRoute("/create", http.MethodPost).
				Handle(createChannel),
		).
		AddRoute(
			router.NewRoute("/update", http.MethodPost).
				Handle(updateChannel),
		).
		AddRoute(
			router.NewRoute("/enable", http.MethodPost).
				Handle(enableChannel),
		).
		AddRoute(
			router.NewRoute("/delete/:id", http.MethodDelete).
				Handle(deleteChannel),
		).
		AddRoute(
			router.NewRoute("/fetch-model", http.MethodPost).
				Handle(fetchModel),
		)
}

// getChannelDetail 返回单个渠道的完整配置, 供编辑表单打开时读取。
// 与列表分开: 整份配置带着路径, 代理与凭据明文, 只有正在编辑的那一个渠道用得上。
func getChannelDetail(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidParam)
		return
	}
	detail, err := op.ChannelDetailGet(id)
	if err != nil {
		resp.Error(c, http.StatusNotFound, err.Error())
		return
	}
	resp.Success(c, detail)
}

// channelStatsResponse 保留已有统计字段，补齐凭据健康概览。
type channelStatsResponse struct {
	model.ChannelStats
	KeyHealthSummary relay.ChannelHealthSummary `json:"key_health_summary"`
}

// listChannelStats 返回全部渠道及其模型的累计统计和凭据健康概览。
func listChannelStats(c *gin.Context) {
	stats := op.ChannelStatsList()
	keysByChannel := make(map[int][]model.ChannelKey)
	for _, key := range op.ChannelKeysAll() {
		keysByChannel[key.ChannelID] = append(keysByChannel[key.ChannelID], key)
	}
	responses := make([]channelStatsResponse, 0, len(stats))
	for _, stat := range stats {
		responses = append(responses, channelStatsResponse{ChannelStats: stat, KeyHealthSummary: relay.ChannelKeyHealthSummaryOf(keysByChannel[stat.ChannelID])})
	}
	resp.Success(c, responses)
}

func getChannelHealth(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidParam)
		return
	}
	if _, err := op.ChannelGet(id); err != nil {
		resp.Error(c, http.StatusNotFound, err.Error())
		return
	}
	resp.Success(c, relay.ChannelKeyRuntimesOf(op.ChannelKeysByChannel(id)))
}

func resetChannelKeyHealth(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidParam)
		return
	}
	if _, exists := op.ChannelKeyGet(id); !exists {
		resp.Error(c, http.StatusNotFound, "channel key not found")
		return
	}
	resp.Success(c, relay.ResetKeyHealth(id))
}

// listChannelGrant 返回全部渠道授权候选, 供分组页选取成员。
func listChannelGrant(c *gin.Context) {
	resp.Success(c, op.ChannelGrantCandidates())
}

func createChannel(c *gin.Context) {
	req := model.ChannelDetail{ChannelConfig: model.ChannelConfig{Enabled: true}}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidJSON)
		return
	}
	channel, err := op.ChannelCreate(&req, c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	publishGroupEvent(groupEvent{Name: "sources", Data: true})
	if err := addChannelModelPrices(channel.Models, c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, channel)
}

func updateChannel(c *gin.Context) {
	var req model.ChannelDetail
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidJSON)
		return
	}
	if req.ID == 0 {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidParam)
		return
	}
	previousKeys := op.ChannelKeysByChannel(req.ID)
	channel, err := op.ChannelUpdate(&req, c.Request.Context())
	if err != nil {
		switch {
		case errors.Is(err, op.ErrChannelRevisionConflict):
			resp.Error(c, http.StatusConflict, err.Error())
		case errors.Is(err, op.ErrChannelNotFound):
			resp.Error(c, http.StatusNotFound, err.Error())
		default:
			resp.Error(c, http.StatusInternalServerError, err.Error())
		}
		return
	}
	currentKeys := make(map[int]string)
	for _, key := range op.ChannelKeysByChannel(req.ID) {
		currentKeys[key.ID] = key.Key
	}
	var resetIDs []int
	for _, key := range previousKeys {
		if current, exists := currentKeys[key.ID]; !exists || current != key.Key {
			resetIDs = append(resetIDs, key.ID)
		}
	}
	if len(resetIDs) > 0 {
		relay.ClearChannelKeyHealth(req.ID, resetIDs...)
	}
	publishGroupEvent(groupEvent{Name: "sources", Data: true})
	if err := addChannelModelPrices(channel.Models, c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if err := op.LLMCleanupGhosts(c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, channel)
}

func enableChannel(c *gin.Context) {
	var request struct {
		ID      int  `json:"id"`
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidJSON)
		return
	}
	if err := op.ChannelEnabled(request.ID, request.Enabled, c.Request.Context()); err != nil {
		if errors.Is(err, op.ErrChannelNotFound) {
			resp.Error(c, http.StatusNotFound, err.Error())
			return
		}
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	publishGroupEvent(groupEvent{Name: "sources", Data: true})
	resp.Success(c, nil)
}

func deleteChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidParam)
		return
	}
	if err := op.ChannelDel(id, c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	relay.ClearChannelKeyHealth(id)
	publishGroupEvent(groupEvent{Name: "sources", Data: true})
	if err := op.LLMCleanupGhosts(c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, nil)
}

// addChannelModelPrices 为渠道模型匹配校准价格，并批量写入尚不存在的价格记录。
func addChannelModelPrices(models []model.ChannelModelConfig, ctx context.Context) error {
	seen := make(map[string]struct{}, len(models))
	llmInfos := make([]model.LLMInfo, 0, len(models))
	for _, channelModel := range models {
		modelName := channelModel.Name
		modelName = strings.ToLower(modelName)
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

// fetchModel 按提交的渠道配置与凭据拉取上游模型列表, 并按过滤表达式筛选后返回。
// 具体拉取与过滤逻辑在 channelfetch 中, 定时刷新任务与这里共用同一套实现。
func fetchModel(c *gin.Context) {
	var request model.ChannelFetchModelRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.Error(c, http.StatusBadRequest, resp.ErrInvalidJSON)
		return
	}
	ctx := c.Request.Context()
	target := request.Channel
	target.BaseURL = strings.TrimSpace(target.BaseURL)
	target.ChannelProxy = strings.TrimSpace(target.ChannelProxy)
	target.MatchRegex = strings.TrimSpace(target.MatchRegex)
	if target.BaseURL == "" {
		resp.Error(c, http.StatusBadRequest, "channel base url is required")
		return
	}

	httpClient, cleanup, err := fetchModelHTTPClient(target)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		resp.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	// 设置缺失按不过滤处理: 启动初始化会补齐默认值, 缺行只可能出现在旧库尚未刷新的瞬间。
	globalFilter, _ := op.SettingGetString(model.SettingKeyModelFilter)
	models, err := channelfetch.Fetch(ctx, httpClient, target, request.Key, globalFilter)
	if err != nil {
		var requestErr *channelfetch.RequestError
		if errors.As(err, &requestErr) {
			resp.Error(c, http.StatusBadRequest, requestErr.Error())
			return
		}
		// 上游鉴权失败或地址不通属于调用方配置问题, 按 502 返回并带上上游原文, 便于在界面上直接看到原因。
		resp.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	resp.Success(c, models)
}

// fetchModelHTTPClient 按渠道代理配置选择拉取模型列表使用的客户端。
// 渠道专用代理每次新建, 用完须关闭空闲连接; 直连与应用代理为共享客户端。
func fetchModelHTTPClient(target model.ChannelConfig) (*http.Client, func(), error) {
	switch {
	case !target.Proxy:
		client, err := rhttp.Direct()
		return client, nil, err
	case target.ChannelProxy == "":
		client, err := rhttp.Proxy()
		return client, nil, err
	default:
		client, err := rhttp.New(target.ChannelProxy)
		if err != nil {
			return nil, nil, err
		}
		return client, client.CloseIdleConnections, nil
	}
}
