package op

import (
	"context"
	"errors"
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

func TestRefreshRespectsProtocolPriorityAndManualGrantExclusions(t *testing.T) {
	setupGroupDB(t)
	created, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:    "auto-ch",
			BaseURL: "https://upstream.invalid",
			Enabled: true,
		},
		Keys: []model.ChannelKeyConfig{
			{Name: "key-a", Key: "sk-a", Enabled: true},
			{Name: "key-b", Key: "sk-b", Enabled: true},
		},
		Models: []model.ChannelModelConfig{
			{Name: "chat-only", Protocols: model.ProtocolOpenAIChatCompletion},
		},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "chat-only", KeyName: "key-a"},
			{ModelName: "chat-only", KeyName: "key-b"},
		},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	group, err := GroupCreate(&model.GroupCreateRequest{
		Name:       "auto-chat",
		MatchRules: []model.GroupMatchRule{{Scope: "all", MatchRegex: "^chat-only$"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(group.Items) != 2 {
		t.Fatalf("initial auto group items = %d, want 2", len(group.Items))
	}

	// 手动取消 key-b 对 chat-only 的授权，应写入排除记录并同步更新分组。
	created.Grants = []model.ChannelGrantConfig{{ModelName: "chat-only", KeyName: "key-a"}}
	updated, err := ChannelUpdate(created, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 {
		t.Fatalf("revision = %d, want 2", updated.Revision)
	}
	loadedGroup, err := GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedGroup.Items) != 1 {
		t.Fatalf("group items after manual revoke = %d, want 1", len(loadedGroup.Items))
	}

	// 自动刷新回报 chat-only(Responses) 和 brand-new(Responses) 以及空白项：
	// 1. chat-only 保留原有 Chat 协议，不被并集污染；
	// 2. key-b 已被排除，不得恢复其 chat-only 授权，也不得重加回分组；
	// 3. brand-new 为新模型，初始化为 Responses 并授予 key-a 和 key-b；
	// 4. 空白模型名被忽略。
	keys := ChannelKeysByChannel(updated.ID)
	keyByName := map[string]model.ChannelKey{}
	for _, k := range keys {
		keyByName[k.Name] = k
	}
	newModels, changed, err := ApplyChannelModelRefresh(context.Background(), updated.ID, updated.Revision, updated.ChannelConfig, []ChannelKeyModelUpdate{
		{
			KeyID: keyByName["key-a"].ID, Key: keyByName["key-a"].Key,
			Models: []model.ChannelFetchModel{
				{Name: "   ", Protocols: model.ProtocolOpenAIResponse},
				{Name: " chat-only ", Protocols: model.ProtocolOpenAIResponse},
				{Name: "brand-new", Protocols: model.ProtocolOpenAIResponse},
			},
		},
		{
			KeyID: keyByName["key-b"].ID, Key: keyByName["key-b"].Key,
			Models: []model.ChannelFetchModel{
				{Name: "chat-only", Protocols: model.ProtocolOpenAIResponse},
				{Name: "brand-new", Protocols: model.ProtocolOpenAIResponse},
			},
		},
	})
	if err != nil || !changed {
		t.Fatalf("ApplyChannelModelRefresh changed=%v err=%v", changed, err)
	}
	if len(newModels) != 1 || newModels[0] != "brand-new" {
		t.Fatalf("newModels = %v, want [brand-new]", newModels)
	}

	afterRefresh, err := ChannelDetailGet(updated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterRefresh.Revision != 3 {
		t.Fatalf("revision after refresh = %d, want 3", afterRefresh.Revision)
	}
	modelProto := map[string]model.Protocol{}
	for _, m := range afterRefresh.Models {
		modelProto[m.Name] = m.Protocols
	}
	if modelProto["chat-only"] != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("existing model protocol polluted: got %d, want chat", modelProto["chat-only"])
	}
	if modelProto["brand-new"] != model.ProtocolOpenAIResponse {
		t.Fatalf("new model protocol = %d, want responses", modelProto["brand-new"])
	}
	for _, g := range afterRefresh.Grants {
		if g.ModelName == "chat-only" && g.KeyName == "key-b" {
			t.Fatalf("excluded grant (chat-only, key-b) was restored by refresh")
		}
	}
	loadedGroup, err = GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedGroup.Items) != 1 {
		t.Fatalf("excluded grant re-entered automatic group: %+v", loadedGroup.Items)
	}

	// 再次刷新无变化时，不应推进版本号。
	_, changed, err = ApplyChannelModelRefresh(context.Background(), afterRefresh.ID, afterRefresh.Revision, afterRefresh.ChannelConfig, []ChannelKeyModelUpdate{
		{
			KeyID: keyByName["key-b"].ID, Key: keyByName["key-b"].Key,
			Models: []model.ChannelFetchModel{{Name: "chat-only", Protocols: model.ProtocolOpenAIResponse}},
		},
	})
	if err != nil || changed {
		t.Fatalf("noop refresh changed=%v err=%v", changed, err)
	}
	if same, err := ChannelDetailGet(updated.ID); err != nil || same.Revision != 3 {
		t.Fatalf("noop refresh changed revision: %+v, %v", same.Revision, err)
	}

	// 凭据改名 + 新增 key-c 后刷新：改名的 key-b 仍保留排除，新 key-c 自动获得已有模型 chat-only 的授权。
	for i := range afterRefresh.Keys {
		if afterRefresh.Keys[i].Name == "key-b" {
			afterRefresh.Keys[i].Name = "key-b-renamed"
		}
	}
	for i := range afterRefresh.Grants {
		if afterRefresh.Grants[i].KeyName == "key-b" {
			afterRefresh.Grants[i].KeyName = "key-b-renamed"
		}
	}
	afterRefresh.Keys = append(afterRefresh.Keys, model.ChannelKeyConfig{Name: "key-c", Key: "sk-c", Enabled: true})
	renamed, err := ChannelUpdate(&afterRefresh, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keyByName = map[string]model.ChannelKey{}
	for _, k := range ChannelKeysByChannel(renamed.ID) {
		keyByName[k.Name] = k
	}
	_, changed, err = ApplyChannelModelRefresh(context.Background(), renamed.ID, renamed.Revision, renamed.ChannelConfig, []ChannelKeyModelUpdate{
		{
			KeyID: keyByName["key-b-renamed"].ID, Key: keyByName["key-b-renamed"].Key,
			Models: []model.ChannelFetchModel{{Name: "chat-only", Protocols: model.ProtocolOpenAIResponse}},
		},
		{
			KeyID: keyByName["key-c"].ID, Key: keyByName["key-c"].Key,
			Models: []model.ChannelFetchModel{{Name: "chat-only", Protocols: model.ProtocolOpenAIResponse}},
		},
	})
	if err != nil || !changed {
		t.Fatalf("refresh after rename/add key changed=%v err=%v", changed, err)
	}
	reloaded, err := ChannelDetailGet(renamed.ID)
	if err != nil {
		t.Fatal(err)
	}
	hasKeyCGrant := false
	for _, g := range reloaded.Grants {
		if g.ModelName == "chat-only" && g.KeyName == "key-b-renamed" {
			t.Fatal("renamed key lost its exclusion")
		}
		if g.ModelName == "chat-only" && g.KeyName == "key-c" {
			hasKeyCGrant = true
		}
	}
	if !hasKeyCGrant {
		t.Fatalf("new key-c did not receive automatic grant for existing model: %+v", reloaded.Grants)
	}

	// 手动重新勾选 key-b-renamed 的 chat-only 授权，应清除排除记录并恢复授权。
	reloaded.Grants = append(reloaded.Grants, model.ChannelGrantConfig{ModelName: "chat-only", KeyName: "key-b-renamed"})
	if _, err := ChannelUpdate(&reloaded, context.Background()); err != nil {
		t.Fatal(err)
	}
	var exclCount int64
	if err := db.GetDB().Model(&model.ChannelGrantExclusion{}).Where("channel_id = ?", reloaded.ID).Count(&exclCount).Error; err != nil {
		t.Fatal(err)
	}
	if exclCount != 0 {
		t.Fatalf("exclusions remaining after manual restore = %d, want 0", exclCount)
	}
}

func TestChannelOptimisticLockDetectsStaleEditsAndRefreshes(t *testing.T) {
	setupGroupDB(t)
	created, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{Name: "lock-ch", BaseURL: "https://upstream.invalid", Enabled: true},
		Keys:          []model.ChannelKeyConfig{{Name: "k1", Key: "sk-1", Enabled: true}},
		Models:        []model.ChannelModelConfig{{Name: "m1", Protocols: model.ProtocolOpenAIChatCompletion}},
		Grants:        []model.ChannelGrantConfig{{ModelName: "m1", KeyName: "k1"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	staleForm := *created
	key := ChannelKeysByChannel(created.ID)[0]

	// 后台刷新新增 m2 并推进 revision 到 2。
	_, changed, err := ApplyChannelModelRefresh(context.Background(), created.ID, created.Revision, created.ChannelConfig, []ChannelKeyModelUpdate{
		{KeyID: key.ID, Key: key.Key, Models: []model.ChannelFetchModel{{Name: "m2", Protocols: model.ProtocolOpenAIResponse}}},
	})
	if err != nil || !changed {
		t.Fatalf("background refresh failed: changed=%v err=%v", changed, err)
	}

	// 旧表单（revision=1）提交必须返回版本冲突，不得删除后台新增的 m2。
	staleForm.Name = "lock-ch-renamed"
	if _, err := ChannelUpdate(&staleForm, context.Background()); !errors.Is(err, ErrChannelRevisionConflict) {
		t.Fatalf("expected ErrChannelRevisionConflict, got %v", err)
	}
	current, err := ChannelDetailGet(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Name != "lock-ch" || len(current.Models) != 2 || current.Revision != 2 {
		t.Fatalf("stale update mutated channel: %+v", current)
	}

	// 启停渠道也会推进 revision。
	if err := ChannelEnabled(current.ID, false, context.Background()); err != nil {
		t.Fatal(err)
	}
	afterToggle, err := ChannelDetailGet(current.ID)
	if err != nil || afterToggle.Revision != 3 || afterToggle.Enabled {
		t.Fatalf("ChannelEnabled revision/enabled = %d/%v, err=%v", afterToggle.Revision, afterToggle.Enabled, err)
	}

	// 过期版本号的定时刷新应被静默跳过。
	_, changed, err = ApplyChannelModelRefresh(context.Background(), afterToggle.ID, current.Revision, afterToggle.ChannelConfig, []ChannelKeyModelUpdate{
		{KeyID: key.ID, Key: key.Key, Models: []model.ChannelFetchModel{{Name: "m3", Protocols: model.ProtocolOpenAIResponse}}},
	})
	if err != nil || changed {
		t.Fatalf("stale refresh should be skipped: changed=%v err=%v", changed, err)
	}
}
