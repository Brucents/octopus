package channelfetch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

func TestFetchRespectsDeclaredProtocols(t *testing.T) {
	var mu sync.Mutex
	hits := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/models": // Chat 路径派生出的 /models。
			if r.Header.Get("Authorization") != "Bearer test-key" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"chat-model"}]}`)
		case "/v2/models": // Responses 路径派生出的 /models。
			if r.Header.Get("Authorization") != "Bearer test-key" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"response-model"}]}`)
		case "/v3/models": // Anthropic 路径派生出的 /models。
			if r.Header.Get("X-Api-Key") != "test-key" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"message-model"}],"has_more":false}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	base := model.ChannelConfig{
		BaseURL:                  server.URL,
		OpenAIChatCompletionPath: "/v1/chat/completions",
		OpenAIResponsePath:       "/v2/responses",
		AnthropicMessagePath:     "/v3/messages",
	}

	tests := []struct {
		name      string
		protocols model.Protocol
		want      map[string]model.Protocol
		wantHits  []string
	}{
		{
			name: "auto probes both sides and infers per side",
			want: map[string]model.Protocol{
				"response-model": model.ProtocolOpenAIResponse,
				"message-model":  model.ProtocolAnthropicMessage,
			},
			wantHits: []string{"/v2/models", "/v3/models"},
		},
		{
			name:      "declared chat only probes chat side",
			protocols: model.ProtocolOpenAIChatCompletion,
			want:      map[string]model.Protocol{"chat-model": model.ProtocolOpenAIChatCompletion},
			wantHits:  []string{"/v1/models"},
		},
		{
			name:      "declared message only skips openai side",
			protocols: model.ProtocolAnthropicMessage,
			want:      map[string]model.Protocol{"message-model": model.ProtocolAnthropicMessage},
			wantHits:  []string{"/v3/models"},
		},
		{
			name:      "declared chat and message merges both sides under declaration",
			protocols: model.ProtocolOpenAIChatCompletion | model.ProtocolAnthropicMessage,
			want: map[string]model.Protocol{
				"chat-model":    model.ProtocolOpenAIChatCompletion | model.ProtocolAnthropicMessage,
				"message-model": model.ProtocolOpenAIChatCompletion | model.ProtocolAnthropicMessage,
			},
			wantHits: []string{"/v1/models", "/v3/models"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			clear(hits)
			mu.Unlock()
			config := base
			config.Protocols = tc.protocols
			models, err := Fetch(context.Background(), server.Client(), config, "test-key", "")
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			got := make(map[string]model.Protocol, len(models))
			for _, m := range models {
				got[m.Name] = m.Protocols
			}
			if len(got) != len(tc.want) {
				t.Fatalf("models = %+v, want %+v", got, tc.want)
			}
			for name, protocols := range tc.want {
				if got[name] != protocols {
					t.Fatalf("model %q protocols = %d, want %d", name, got[name], protocols)
				}
			}
			mu.Lock()
			gotHits := make([]string, 0, len(hits))
			for path := range hits {
				gotHits = append(gotHits, path)
			}
			mu.Unlock()
			slices.Sort(gotHits)
			wantHits := slices.Clone(tc.wantHits)
			slices.Sort(wantHits)
			if !slices.Equal(gotHits, wantHits) {
				t.Fatalf("probed paths = %v, want %v", gotHits, wantHits)
			}
		})
	}
}

func TestFetchDeclaredChatFailsWhenOnlyProbedSideFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v3/models" {
			fmt.Fprint(w, `{"data":[{"id":"message-model"}],"has_more":false}`)
			return
		}
		http.Error(w, "upstream error", http.StatusInternalServerError)
	}))
	defer server.Close()

	config := model.ChannelConfig{
		BaseURL:                  server.URL,
		OpenAIChatCompletionPath: "/v1/chat/completions",
		OpenAIResponsePath:       "/v2/responses",
		AnthropicMessagePath:     "/v3/messages",
		Protocols:                model.ProtocolOpenAIChatCompletion,
	}
	if _, err := Fetch(context.Background(), server.Client(), config, "test-key", ""); err == nil {
		t.Fatal("expected error when the declared chat side fails")
	}
}

func TestFetchRejectsUndefinedProtocolBits(t *testing.T) {
	config := model.ChannelConfig{BaseURL: "https://upstream.invalid", Protocols: model.Protocol(1 << 0)}
	if _, err := Fetch(context.Background(), http.DefaultClient, config, "test-key", ""); err == nil {
		t.Fatal("expected error for undefined protocol bits")
	}
}

func TestFetchNormalizesDefaultPathsAndFiltersBlankModels(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":""},{"id":"   "},{"id":" gpt-chat "},{"id":"gpt-chat"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// 仅声明 Chat 且路径留空时，应回退默认 /v1/chat/completions 并推导出 /v1/models，而非 /models。
	config := model.ChannelConfig{
		BaseURL:   server.URL,
		Protocols: model.ProtocolOpenAIChatCompletion,
	}
	models, err := Fetch(context.Background(), server.Client(), config, "test-key", "")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !slices.Equal(paths, []string{"/v1/models"}) {
		t.Fatalf("probed paths = %v, want [/v1/models]", paths)
	}
	if len(models) != 1 || models[0].Name != "gpt-chat" || models[0].Protocols != model.ProtocolOpenAIChatCompletion {
		t.Fatalf("models = %+v, want single trimmed gpt-chat", models)
	}

	// 缺少前导斜杠的路径应返回 RequestError。
	badConfig := model.ChannelConfig{
		BaseURL:                  server.URL,
		OpenAIChatCompletionPath: "v1/chat/completions",
	}
	if _, err := Fetch(context.Background(), server.Client(), badConfig, "test-key", ""); err == nil {
		t.Fatal("expected error for protocol path missing leading slash")
	}
}
