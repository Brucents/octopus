package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
)

type conversionRequestFailure struct {
	transformer.Outbound
	err error
}

func (conversionRequestFailure) APIFormat() llm.APIFormat { return llm.APIFormatOpenAIChatCompletion }

func (outbound conversionRequestFailure) TransformRequest(context.Context, *llm.Request) (*httpclient.Request, error) {
	return nil, outbound.err
}

func TestSendConvertedPreservesErrorsWithoutCapturedStatus(t *testing.T) {
	for _, status := range []int{401, 429, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			cause := &httpclient.Error{StatusCode: status, Body: []byte("upstream error"), Headers: http.Header{"Retry-After": {"123"}}}
			outbound := conversionRequestFailure{err: cause}
			raw := &httpclient.Request{Method: http.MethodPost, Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte("{\"model\":\"gpt-5\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}]}")}
			_, err := sendConverted(context.Background(), llm.APIFormatOpenAIChatCompletion, raw, model.Channel{}, outbound, false)
			var wrapper *upstreamError
			if errors.As(err, &wrapper) || !errors.Is(err, cause) {
				t.Fatalf("error without captured status was wrapped or lost: %v", err)
			}
			gotStatus, body, retryAfter := upstreamErrorDetails(err)
			if gotStatus != status || body != string(cause.Body) || retryAfter != 123*time.Second || classifyUpstreamError(err) != classifyUpstreamError(cause) {
				t.Fatalf("inner HTTP metadata was hidden: status=%d body=%q retryAfter=%v", gotStatus, body, retryAfter)
			}
		})
	}
}

func TestUpstreamPathsPreserveErrorMetadata(t *testing.T) {
	for _, path := range []string{"passthrough", "passthrough_stream", "converted", "converted_stream"} {
		for _, status := range []int{401, 403, 404, 429, 502} {
			t.Run(fmt.Sprintf("%s/%d", path, status), func(t *testing.T) {
				body := "{\"error\":{\"type\":\"model_not_found\",\"message\":\"raw upstream body\"}}"
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Retry-After", "123")
					w.WriteHeader(status)
					fmt.Fprint(w, body)
				}))
				defer upstream.Close()
				channel := model.Channel{ChannelConfig: model.ChannelConfig{BaseURL: upstream.URL, Dialect: model.DialectGeneric, OpenAIChatCompletionPath: "/v1/chat/completions", AnthropicMessagePath: "/v1/messages"}}
				key := model.ChannelKey{ChannelKeyConfig: model.ChannelKeyConfig{Key: "test-upstream-value", Enabled: true}}
				protocol := model.ProtocolOpenAIChatCompletion
				if strings.HasPrefix(path, "converted") {
					protocol = model.ProtocolAnthropicMessage
				}
				grant := model.ChannelGrant{Protocols: protocol}
				outbound, _, _, err := buildOutbound(channel, grant, key, model.ProtocolOpenAIChatCompletion)
				if err != nil {
					t.Fatal(err)
				}
				streaming := strings.HasSuffix(path, "_stream")
				raw := &httpclient.Request{Method: http.MethodPost, Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte(fmt.Sprintf("{\"model\":\"gpt-5\",\"max_tokens\":10,\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":%t}", streaming))}
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if strings.HasPrefix(path, "converted") {
					_, err = sendConverted(ctx, llm.APIFormatOpenAIChatCompletion, raw, channel, outbound, streaming)
				} else {
					_, err = sendPassthrough(ctx, llm.APIFormatOpenAIChatCompletion, raw, channel, outbound, streaming, "gpt-5")
				}
				var failure *upstreamError
				if !errors.As(err, &failure) {
					t.Fatalf("missing upstream wrapper: %T %v", err, err)
				}
				if failure.StatusCode != status || failure.Body != body || failure.RetryAfter != 123*time.Second || !strings.Contains(err.Error(), body) {
					t.Fatalf("metadata lost: %+v (text %s)", failure, err)
				}
				if got, want := classifyUpstreamError(err), classifyUpstreamError(testUpstreamError(status, body)); got != want {
					t.Fatalf("class = %v, want %v", got, want)
				}
			})
		}
	}
}

func TestPassthroughStreamRetryAfterHTTPDate(t *testing.T) {
	deadline := time.Now().Add(90 * time.Second).UTC().Truncate(time.Second)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", deadline.Format(http.TimeFormat))
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, "rate limited")
	}))
	defer upstream.Close()
	request := &httpclient.Request{URL: upstream.URL, Method: http.MethodPost, Headers: http.Header{}, Body: []byte("{}")}
	_, err := sendPassthroughStream(context.Background(), llm.APIFormatOpenAIChatCompletion, request, upstream.Client())
	var failure *upstreamError
	if !errors.As(err, &failure) || failure.RetryAfter < 85*time.Second || failure.RetryAfter > 90*time.Second {
		t.Fatalf("HTTP date not preserved: %v", err)
	}
}
