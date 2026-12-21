package relay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm/httpclient"
)

type failureClass uint8

const (
	failureOther failureClass = iota
	failureKeyInvalid
	failureKeyCooldown
	failureGrantCooldown
	failureNode
)

func (c failureClass) String() string {
	switch c {
	case failureKeyInvalid:
		return "key_invalid"
	case failureKeyCooldown:
		return "key_cooldown"
	case failureGrantCooldown:
		return "grant_cooldown"
	case failureNode:
		return "node"
	default:
		return "other"
	}
}

var (
	errNonStreamResponseTimeout = errors.New("upstream non-stream response timeout")
	errStreamFirstEventTimeout  = errors.New("upstream stream first event timeout")
)

// upstreamError 保留分类所需的上游原始信息，Error 与 Unwrap 沿用原有诊断文本。
type upstreamError struct {
	StatusCode int
	Body       string
	RetryAfter time.Duration
	Err        error
}

func (e *upstreamError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "upstream error: " + strconv.Itoa(e.StatusCode) + ": " + e.Body
}

func (e *upstreamError) Unwrap() error { return e.Err }

func classifyUpstreamError(err error) failureClass {
	status, body, _ := upstreamErrorDetails(err)
	body = strings.ToLower(body)
	switch status {
	case http.StatusUnauthorized:
		return failureKeyInvalid
	case http.StatusForbidden:
		if containsErrorMarker(body, "invalid_api_key", "api_key_revoked", "api_key_disabled", "api_key_expired", "account_deactivated", "account_suspended", "account_disabled", "authentication_error",
			"api key has been revoked", "api key is invalid", "api key has been disabled", "account has been disabled", "account is disabled", "account is suspended") {
			return failureKeyInvalid
		}
		if modelAccessError(body) {
			return failureGrantCooldown
		}
	case http.StatusNotFound:
		if modelAccessError(body) {
			return failureGrantCooldown
		}
	case http.StatusTooManyRequests, http.StatusPaymentRequired:
		return failureKeyCooldown
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return failureNode
	}
	if status >= 520 && status <= 529 {
		return failureNode
	}
	// 有明确 HTTP 状态码时不按正文中的网络词汇推断，避免误伤凭据。
	if status != 0 {
		return failureOther
	}
	var networkErr net.Error
	var tlsErr tls.RecordHeaderError
	var verificationErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidCertificate x509.CertificateInvalidError
	if errors.As(err, &networkErr) || errors.As(err, &tlsErr) || errors.As(err, &verificationErr) ||
		errors.As(err, &unknownAuthority) || errors.As(err, &hostnameErr) || errors.As(err, &invalidCertificate) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errNonStreamResponseTimeout) || errors.Is(err, errStreamFirstEventTimeout) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return failureNode
	}
	return failureOther
}

func modelAccessError(body string) bool {
	return containsErrorMarker(body, "model_not_found", "does not exist", "not_found_error", "not allowed to access model", "permission_error")
}

func containsErrorMarker(body string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}

func upstreamErrorDetails(err error) (int, string, time.Duration) {
	var upstream *upstreamError
	if errors.As(err, &upstream) {
		return upstream.StatusCode, upstream.Body, upstream.RetryAfter
	}
	var failure *httpclient.Error
	if errors.As(err, &failure) {
		return failure.StatusCode, string(failure.Body), parseRetryAfter(failure.Headers.Get("Retry-After"), time.Now())
	}
	return 0, "", 0
}

// parseRetryAfter 同时接受秒数与 HTTP-Date，返回值钳位在 1 秒到 1 小时。
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Duration(max(int64(1), min(seconds, int64(3600)))) * time.Second
	}
	if deadline, err := http.ParseTime(value); err == nil {
		return max(time.Second, min(deadline.Sub(now), time.Hour))
	}
	return 0
}

func keyCooldownDuration(err error, config model.GroupRelayConfig) time.Duration {
	status, _, retryAfter := upstreamErrorDetails(err)
	if status == http.StatusTooManyRequests && retryAfter != 0 {
		return max(time.Second, min(retryAfter, time.Hour))
	}
	model.NormalizeGroupRelayConfig(&config)
	return time.Duration(config.KeyCooldownSeconds) * time.Second
}
