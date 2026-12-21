package relay

import (
	"regexp"
	"strings"
)

const (
	maxErrorSummaryRunes = 512
	maxErrorDetailRunes  = 4096
)

var (
	// 匹配 URL 查询参数中的常见敏感凭据字段。
	sensitiveQueryPattern = regexp.MustCompile(`(?i)([?&](?:api_?key|key|access_token|token|secret|auth|authorization)=)([^&\s"'<>]+)`)
	// 匹配 Bearer / Basic 认证头内容。
	sensitiveBearerPattern = regexp.MustCompile(`(?i)(Bearer\s+)([A-Za-z0-9._~+/=-]{6,})`)
	// 匹配 x-api-key / Authorization 键值。
	sensitiveHeaderPattern = regexp.MustCompile(`(?i)((?:x-api-key|api-key|authorization)\s*[:=]\s*["']?)([^\s"',;}{]+)`)
	// 匹配常见的 sk-/key- 前缀长凭据。
	sensitiveKeyTokenPattern = regexp.MustCompile(`\b((?:sk|rk|pk|AIza)[-_A-Za-z0-9]{12,})\b`)
	// 提取 HTML 错误页标题。
	htmlTitlePattern = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

// sanitizeErrorSummary 对错误文本进行凭据脱敏、HTML 折叠与摘要截断，供概览与健康事件使用。
func sanitizeErrorSummary(raw string, secrets ...string) string {
	return truncateRunes(sanitizeErrorText(raw, secrets...), maxErrorSummaryRunes)
}

// sanitizeErrorDetail 对错误文本进行凭据脱敏、HTML 折叠与详情截断，供单轮尝试诊断使用。
func sanitizeErrorDetail(raw string, secrets ...string) string {
	return truncateRunes(sanitizeErrorText(raw, secrets...), maxErrorDetailRunes)
}

// sanitizeErrorText 统一清理明文凭据与整页 HTML 噪音，保留可诊断信息。
func sanitizeErrorText(raw string, secrets ...string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, maskChannelKey(secret))
		}
	}
	text = collapseHTMLErrorPage(text)
	text = sensitiveQueryPattern.ReplaceAllString(text, "${1}[REDACTED]")
	text = sensitiveBearerPattern.ReplaceAllString(text, "${1}[REDACTED]")
	text = sensitiveHeaderPattern.ReplaceAllString(text, "${1}[REDACTED]")
	text = sensitiveKeyTokenPattern.ReplaceAllStringFunc(text, func(token string) string {
		return maskChannelKey(token)
	})
	return text
}

// collapseHTMLErrorPage 将内嵌的大段 HTML 错误页折叠为简短前缀与页面标题，避免几十 KB 网页污染日志。
func collapseHTMLErrorPage(text string) string {
	lower := strings.ToLower(text)
	idx := strings.Index(lower, "<!doctype html")
	if idx < 0 {
		idx = strings.Index(lower, "<html")
	}
	if idx < 0 {
		return text
	}
	prefix := strings.TrimSpace(text[:idx])
	htmlPart := text[idx:]
	title := ""
	if match := htmlTitlePattern.FindStringSubmatch(htmlPart); len(match) > 1 {
		title = strings.Join(strings.Fields(match[1]), " ")
	}
	summary := "[HTML response omitted]"
	if title != "" {
		summary = "[HTML error page: " + title + "]"
	}
	if prefix != "" {
		return prefix + " " + summary
	}
	return summary
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
