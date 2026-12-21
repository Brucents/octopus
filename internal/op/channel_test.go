package op

import (
	"context"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
)

func TestChannelDeclaredProtocolsOverrideModels(t *testing.T) {
	setupGroupDB(t)

	detail, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "chat-only",
			BaseURL:   "https://upstream.invalid",
			Enabled:   true,
			Protocols: model.ProtocolOpenAIChatCompletion,
		},
		Keys:   []model.ChannelKeyConfig{{Name: "default", Key: "sk-test", Enabled: true}},
		Models: []model.ChannelModelConfig{{Name: "nvidia-model", Protocols: model.ProtocolOpenAIResponse}},
		Grants: []model.ChannelGrantConfig{{ModelName: "nvidia-model", KeyName: "default"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if detail.Protocols != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("channel protocols = %d, want %d", detail.Protocols, model.ProtocolOpenAIChatCompletion)
	}
	if len(detail.Models) != 1 || detail.Models[0].Protocols != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("model protocols = %+v, want declared chat", detail.Models)
	}

	// 切回自动后保留已提交的模型协议位。
	detail.Protocols = 0
	detail.Models[0].Protocols = model.ProtocolOpenAIChatCompletion
	updated, err := ChannelUpdate(detail, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if updated.Protocols != 0 || updated.Models[0].Protocols != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("auto update = protocols %d, model %d", updated.Protocols, updated.Models[0].Protocols)
	}

	// 再声明 Responses 时覆盖模型原有协议位并持久化。
	updated.Protocols = model.ProtocolOpenAIResponse
	updated, err = ChannelUpdate(updated, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if updated.Protocols != model.ProtocolOpenAIResponse || updated.Models[0].Protocols != model.ProtocolOpenAIResponse {
		t.Fatalf("declared update = protocols %d, model %d", updated.Protocols, updated.Models[0].Protocols)
	}
	reloaded, err := ChannelDetailGet(updated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Protocols != model.ProtocolOpenAIResponse || reloaded.Models[0].Protocols != model.ProtocolOpenAIResponse {
		t.Fatalf("reloaded = protocols %d, model %d", reloaded.Protocols, reloaded.Models[0].Protocols)
	}
}

func TestMergeChannelModelsAppliesDeclaredProtocols(t *testing.T) {
	setupGroupDB(t)
	channel, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "refresh",
			BaseURL:   "https://upstream.invalid",
			Enabled:   true,
			Protocols: model.ProtocolOpenAIChatCompletion,
		},
		Keys: []model.ChannelKeyConfig{{Name: "default", Key: "sk-test", Enabled: true}},
		Models: []model.ChannelModelConfig{
			{Name: "model-a", Protocols: model.ProtocolOpenAIChatCompletion},
			{Name: "model-b", Protocols: model.ProtocolOpenAIChatCompletion},
		},
		Grants: []model.ChannelGrantConfig{{ModelName: "model-a", KeyName: "default"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	var key model.ChannelKey
	if err := db.GetDB().Where("channel_id = ?", channel.ID).First(&key).Error; err != nil {
		t.Fatal(err)
	}
	// model-a 已被手动加上 Responses, 刷新时仍应以渠道声明为准; model-b 不在本次拉取结果里, 保留原值。
	if err := db.GetDB().Model(&model.ChannelModel{}).Where("channel_id = ? AND name = ?", channel.ID, "model-a").
		Update("protocols", model.ProtocolOpenAIChatCompletion|model.ProtocolOpenAIResponse).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.GetDB().Model(&model.ChannelModel{}).Where("channel_id = ? AND name = ?", channel.ID, "model-b").
		Update("protocols", model.ProtocolOpenAIResponse|model.ProtocolAnthropicMessage).Error; err != nil {
		t.Fatal(err)
	}

	_, changed, err := mergeChannelModels(db.GetDB(), channel.ID, model.ProtocolOpenAIChatCompletion, []ChannelKeyModelUpdate{{
		KeyID: key.ID, Key: key.Key,
		Models: []model.ChannelFetchModel{
			{Name: "model-a", Protocols: model.ProtocolOpenAIChatCompletion | model.ProtocolOpenAIResponse},
			{Name: "model-c", Protocols: model.ProtocolOpenAIChatCompletion},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected model changes to be reported")
	}

	protocolsByName := make(map[string]model.Protocol)
	var models []model.ChannelModel
	if err := db.GetDB().Where("channel_id = ?", channel.ID).Find(&models).Error; err != nil {
		t.Fatal(err)
	}
	for _, channelModel := range models {
		protocolsByName[channelModel.Name] = channelModel.Protocols
	}
	if protocolsByName["model-a"] != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("model-a protocols = %d, want declared chat", protocolsByName["model-a"])
	}
	if protocolsByName["model-c"] != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("model-c protocols = %d, want declared chat", protocolsByName["model-c"])
	}
	if protocolsByName["model-b"] != model.ProtocolOpenAIResponse|model.ProtocolAnthropicMessage {
		t.Fatalf("model-b protocols = %d, want untouched", protocolsByName["model-b"])
	}
}

func TestChannelRejectsUndefinedProtocols(t *testing.T) {
	setupGroupDB(t)
	_, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "invalid",
			BaseURL:   "https://upstream.invalid",
			Enabled:   true,
			Protocols: model.Protocol(1 << 0),
		},
		Keys:   []model.ChannelKeyConfig{{Name: "default", Key: "sk-test", Enabled: true}},
		Models: []model.ChannelModelConfig{{Name: "gpt-5", Protocols: model.ProtocolOpenAIResponse}},
		Grants: []model.ChannelGrantConfig{{ModelName: "gpt-5", KeyName: "default"}},
	}, context.Background())
	if err == nil {
		t.Fatal("expected error for undefined channel protocol bits")
	}
}

func TestZeroProtocolModelMarkedUnavailable(t *testing.T) {
	setupGroupDB(t)
	channel := createGroupTestChannel(t, "broken", "key-1")
	group, err := GroupCreate(&model.GroupCreateRequest{
		Name:  "broken-group",
		Items: groupInputsForChannels(channel.ID),
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if err := db.GetDB().Model(&model.ChannelModel{}).Where("channel_id = ?", channel.ID).Update("protocols", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := refreshCaches(context.Background()); err != nil {
		t.Fatal(err)
	}

	candidates := ChannelGrantCandidates()
	if len(candidates) != 1 || candidates[0].Protocols != 0 || candidates[0].Available {
		t.Fatalf("zero-protocol candidate should be unavailable: %+v", candidates)
	}
	loaded, err := GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Items) != 1 || loaded.Items[0].Protocols != 0 || loaded.Items[0].Available {
		t.Fatalf("zero-protocol group item should be unavailable: %+v", loaded.Items)
	}
	if _, err := ChannelGrantGet(candidates[0].ID); err == nil {
		t.Fatal("expected ChannelGrantGet to reject zero-protocol model")
	}

	channel.Models[0].Protocols = model.ProtocolAnthropicMessage
	if _, err := ChannelUpdate(channel, context.Background()); err != nil {
		t.Fatal(err)
	}
	repaired, err := GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repaired.Items) != 1 || repaired.Items[0].Protocols != model.ProtocolAnthropicMessage || !repaired.Items[0].Available {
		t.Fatalf("repaired group item should be available: %+v", repaired.Items)
	}
}
