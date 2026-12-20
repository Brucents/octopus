package relay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm/httpclient"
)

func testUpstreamError(status int, body string) error {
	return &upstreamError{StatusCode: status, Body: body, Err: fmt.Errorf("upstream responded %d: %s", status, body)}
}

func TestClassifyUpstreamError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want failureClass
	}{
		{"unauthorized", testUpstreamError(401, "invalid_api_key"), failureKeyInvalid},
		{"unauthorized_without_body", testUpstreamError(401, ""), failureKeyInvalid},
		{"proxy_authentication", testUpstreamError(407, "invalid_api_key"), failureOther},
		{"revoked", testUpstreamError(403, "api_key_revoked"), failureKeyInvalid},
		{"disabled_key", testUpstreamError(403, "api_key_disabled"), failureKeyInvalid},
		{"expired_key", testUpstreamError(403, "api_key_expired"), failureKeyInvalid},
		{"disabled_account", testUpstreamError(403, "account_disabled"), failureKeyInvalid},
		{"deactivated", testUpstreamError(403, "account_deactivated"), failureKeyInvalid},
		{"suspended", testUpstreamError(403, "ACCOUNT_SUSPENDED"), failureKeyInvalid},
		{"authentication", testUpstreamError(403, "authentication_error"), failureKeyInvalid},
		{"generic_forbidden", testUpstreamError(403, "request forbidden"), failureOther},
		{"model_forbidden", testUpstreamError(403, "not allowed to access model gpt-5"), failureGrantCooldown},
		{"permission", testUpstreamError(403, "permission_error"), failureGrantCooldown},
		{"model_missing", testUpstreamError(404, "model_not_found"), failureGrantCooldown},
		{"model_does_not_exist", testUpstreamError(404, "model gpt-5 does not exist"), failureGrantCooldown},
		{"not_found_error", testUpstreamError(404, "not_found_error"), failureGrantCooldown},
		{"endpoint_missing", testUpstreamError(404, "wrong endpoint"), failureOther},
		{"rate_limit", testUpstreamError(429, "rate limit"), failureKeyCooldown},
		{"payment", testUpstreamError(402, "insufficient balance"), failureKeyCooldown},
		{"bad_request", testUpstreamError(400, "invalid_api_key, connection timeout"), failureOther},
		{"server_error", testUpstreamError(500, ""), failureNode},
		{"bad_gateway", testUpstreamError(502, ""), failureNode},
		{"unavailable", testUpstreamError(503, ""), failureNode},
		{"gateway_timeout", testUpstreamError(504, ""), failureNode},
		{"cloudflare_min", testUpstreamError(520, ""), failureNode},
		{"cloudflare_max", testUpstreamError(529, ""), failureNode},
		{"outside_cloudflare", testUpstreamError(530, ""), failureOther},
		{"dns", &net.DNSError{Err: "no such host", Name: "upstream.invalid"}, failureNode},
		{"connection", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, failureNode},
		{"tls", tls.RecordHeaderError{Msg: "invalid TLS record"}, failureNode},
		{"certificate", x509.UnknownAuthorityError{}, failureNode},
		{"deadline", fmt.Errorf("wrapped: %w", context.DeadlineExceeded), failureNode},
		{"nonstream_timeout", errNonStreamResponseTimeout, failureNode},
		{"first_event_timeout", errStreamFirstEventTimeout, failureNode},
		{"eof", io.EOF, failureNode},
		{"unexpected_eof", io.ErrUnexpectedEOF, failureNode},
		{"cancellation", context.Canceled, failureOther},
		{"unstructured_auth_text", errors.New("invalid_api_key"), failureOther},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyUpstreamError(test.err); got != test.want {
				t.Fatalf("class = %v, want %v (%v)", got, test.want, test.err)
			}
		})
	}
	for _, status := range []int{401, 403, 404, 429, 502} {
		underlying := &httpclient.Error{StatusCode: status, Body: []byte("model_not_found"), Headers: http.Header{"Retry-After": {"90"}}}
		if got, want := classifyUpstreamError(fmt.Errorf("wrapped: %w", underlying)), classifyUpstreamError(testUpstreamError(status, "model_not_found")); got != want {
			t.Fatalf("httpclient status %d: got %v, want %v", status, got, want)
		}
	}
}

func TestRetryAfterAndCooldownDuration(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		value string
		want  time.Duration
	}{
		{"", 0}, {"invalid", 0}, {"0", time.Second}, {"-5", time.Second}, {"2", 2 * time.Second},
		{" 90 ", 90 * time.Second}, {"999999999999", time.Hour},
		{now.Add(120 * time.Second).Format(http.TimeFormat), 120 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), time.Second},
		{now.Add(2 * time.Hour).Format(http.TimeFormat), time.Hour},
	}
	for _, test := range tests {
		if got := parseRetryAfter(test.value, now); got != test.want {
			t.Errorf("Retry-After %q = %s, want %s", test.value, got, test.want)
		}
	}
	config := model.DefaultGroupRelayConfig()
	config.KeyCooldownSeconds = 37
	for _, status := range []int{402, 429} {
		if got := keyCooldownDuration(testUpstreamError(status, ""), config); got != 37*time.Second {
			t.Fatalf("status %d default = %s", status, got)
		}
	}
	for _, duration := range []time.Duration{-time.Second, 500 * time.Millisecond, 90 * time.Second, 2 * time.Hour} {
		err := &upstreamError{StatusCode: 429, RetryAfter: duration}
		if got, want := keyCooldownDuration(err, config), max(time.Second, min(duration, time.Hour)); got != want {
			t.Fatalf("cooldown = %s, want %s", got, want)
		}
	}
	if got := keyCooldownDuration(&httpclient.Error{StatusCode: 429, Headers: http.Header{"Retry-After": {"123"}}}, config); got != 123*time.Second {
		t.Fatalf("raw httpclient Retry-After = %s", got)
	}
}

func TestUpstreamErrorPreservesCauseAndText(t *testing.T) {
	cause := errors.New("original upstream error")
	err := &upstreamError{StatusCode: 401, Body: "invalid_api_key", Err: fmt.Errorf("%w: invalid_api_key", cause)}
	if !errors.Is(err, cause) || err.Error() != "original upstream error: invalid_api_key" {
		t.Fatalf("cause or text lost: %v", err)
	}
	var wrapped *upstreamError
	if !errors.As(fmt.Errorf("outer: %w", err), &wrapped) || wrapped.StatusCode != 401 || wrapped.Body != "invalid_api_key" {
		t.Fatal("upstream metadata lost after wrapping")
	}
}
