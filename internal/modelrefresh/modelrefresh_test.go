package modelrefresh

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

func TestRefreshAllBackfillsMissingPricesAndSkipsBlankModels(t *testing.T) {
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "refresh.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := op.InitCache(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":""},{"id":"  "},{"id":"gpt-refresh-price"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	channel, err := op.ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "refresh-price",
			BaseURL:   server.URL,
			Enabled:   true,
			Protocols: model.ProtocolOpenAIChatCompletion,
		},
		Keys:   []model.ChannelKeyConfig{{Name: "k1", Key: "sk-1", Enabled: true}},
		Models: []model.ChannelModelConfig{{Name: "existing-model", Protocols: model.ProtocolOpenAIChatCompletion}},
		Grants: []model.ChannelGrantConfig{{ModelName: "existing-model", KeyName: "k1"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// 首次刷新创建新模型和价格记录，且过滤空白 ID。
	if err := RefreshAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := op.LLMGet("gpt-refresh-price"); err != nil {
		t.Fatalf("expected price record after first refresh: %v", err)
	}
	detail, err := op.ChannelDetailGet(channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range detail.Models {
		if m.Name == "" {
			t.Fatal("blank model polluted channel_models")
		}
	}

	// 模拟已有渠道模型缺失价格（例如上次刷新价格写入失败），同时存在人工配置的价格。
	manualPrice := model.LLMInfo{
		Name: "gpt-manual-price",
		LLMPrice: model.LLMPrice{
			Input:  12.34,
			Output: 56.78,
		},
	}
	if err := op.LLMCreate(manualPrice, context.Background()); err != nil {
		t.Fatal(err)
	}

	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"gpt-missing-price"},{"id":"gpt-manual-price"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server2.Close()

	_, err = op.ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "existing-no-price",
			BaseURL:   server2.URL,
			Enabled:   true,
			Protocols: model.ProtocolOpenAIChatCompletion,
		},
		Keys: []model.ChannelKeyConfig{{Name: "k3", Key: "sk-3", Enabled: true}},
		Models: []model.ChannelModelConfig{
			{Name: "gpt-missing-price", Protocols: model.ProtocolOpenAIChatCompletion},
			{Name: "gpt-manual-price", Protocols: model.ProtocolOpenAIChatCompletion},
		},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "gpt-missing-price", KeyName: "k3"},
			{ModelName: "gpt-manual-price", KeyName: "k3"},
		},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := op.LLMGet("gpt-missing-price"); err == nil {
		t.Fatal("gpt-missing-price should not have price before refresh")
	}

	// 对 existing-no-price 而言本次刷新 changed=false，仍须补齐缺失价格且不覆盖人工价格。
	if err := RefreshAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := op.LLMGet("gpt-missing-price"); err != nil {
		t.Fatalf("missing price was not backfilled when channel unchanged: %v", err)
	}
	gotManual, err := op.LLMGet("gpt-manual-price")
	if err != nil || gotManual.Input != 12.34 || gotManual.Output != 56.78 {
		t.Fatalf("manual price was overwritten: %+v, err=%v", gotManual, err)
	}
}
