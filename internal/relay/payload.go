package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	minDataURLOmitBytes      = 256
	minTypedBase64OmitBytes  = 256
	minNamedBase64OmitBytes  = 1024
	minGenericBase64OmitSize = 4096
	base64SampleWindow       = 512
)

var (
	// binaryPayloadKeys 是各协议中常见承载纯 base64 二进制内容的字段名。
	binaryPayloadKeys = map[string]struct{}{
		"b64_json":  {},
		"data":      {},
		"file_data": {},
		"audio":     {},
		"image":     {},
	}

	// jsonTrimStages 按信息损失从小到大排列，确保超限 JSON 在保留语法有效性的前提下收敛到预算内。
	jsonTrimStages = []jsonTrimLimit{
		{maxStringBytes: 16 << 10, maxArrayItems: 0, maxObjectKeys: 0},
		{maxStringBytes: 4 << 10, maxArrayItems: 0, maxObjectKeys: 0},
		{maxStringBytes: 1 << 10, maxArrayItems: 0, maxObjectKeys: 0},
		{maxStringBytes: 1 << 10, maxArrayItems: 64, maxObjectKeys: 0},
		{maxStringBytes: 512, maxArrayItems: 24, maxObjectKeys: 0},
		{maxStringBytes: 256, maxArrayItems: 12, maxObjectKeys: 64},
		{maxStringBytes: 128, maxArrayItems: 6, maxObjectKeys: 32},
		{maxStringBytes: 64, maxArrayItems: 4, maxObjectKeys: 16},
	}
)

type jsonTrimLimit struct {
	maxStringBytes int
	maxArrayItems  int
	maxObjectKeys  int
}

// compactPayloadForLog 在不超过 maxBytes 的前提下压缩日志正文：
// 未超限时原样返回；超限且为合法 JSON 时，优先替换内嵌 base64 二进制内容，
// 再按需逐级收敛超长字符串、数组与对象键，尽量保持输出仍为合法 JSON；
// 非 JSON 文本则回退为按 UTF-8 边界截断。
func compactPayloadForLog(raw string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(raw) > 0
	}
	if len(raw) <= maxBytes {
		return raw, false
	}

	root, ok := decodeJSONPayload(raw)
	if !ok {
		return truncatePayloadUTF8(raw, maxBytes)
	}

	// 第一级：优先清理 data:*;base64,... 与各协议内嵌 base64 字段，保留完整文本上下文与参数。
	stripped := stripEmbeddedBase64(root, "", nil)
	if encoded, err := marshalCompactJSON(stripped); err == nil && len(encoded) <= maxBytes {
		return encoded, true
	}

	// 第二/三级：逐步收紧超长字符串、数组和对象键，始终产出合法 JSON。
	for _, stage := range jsonTrimStages {
		trimmed := trimJSONNode(stripped, stage)
		if encoded, err := marshalCompactJSON(trimmed); err == nil && len(encoded) <= maxBytes {
			return encoded, true
		}
	}

	// 极端兜底（例如深层嵌套空容器导致常规裁剪仍超限）：生成合法 JSON 摘要对象。
	if summary, ok := buildTruncatedJSONSummary(raw, maxBytes); ok {
		return summary, true
	}
	return truncatePayloadUTF8(raw, maxBytes)
}

func decodeJSONPayload(raw string) (any, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return nil, false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, false
	}
	// 确认尾部没有多余非空白内容，避免把拼接的多个 JSON / SSE 误判为单个 JSON。
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return root, true
}

func marshalCompactJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func stripEmbeddedBase64(node any, key string, parent map[string]any) any {
	switch val := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, v := range val {
			out[k] = stripEmbeddedBase64(v, k, val)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = stripEmbeddedBase64(item, "", nil)
		}
		return out
	case string:
		if replacement, ok := replaceBase64String(val, key, parent); ok {
			return replacement
		}
		return val
	default:
		return node
	}
}

func replaceBase64String(s, key string, parent map[string]any) (string, bool) {
	if len(s) < minDataURLOmitBytes {
		return "", false
	}

	// 1. data:<mime>;base64,<...>（如 OpenAI Chat image_url.url、Responses input_image/file_data）。
	if mime, payloadLen, ok := parseDataBase64URL(s); ok && payloadLen >= minDataURLOmitBytes/2 {
		if mime != "" {
			return fmt.Sprintf("[omitted data:%s;base64, %s]", mime, formatByteSize(len(s))), true
		}
		return fmt.Sprintf("[omitted data:base64, %s]", formatByteSize(len(s))), true
	}

	lowerKey := strings.ToLower(key)

	// 2. Anthropic / 通用显式声明 type: "base64" 的对象中的 data 字段。
	if lowerKey == "data" && len(s) >= minTypedBase64OmitBytes && parent != nil {
		if t, ok := parent["type"].(string); ok && strings.EqualFold(t, "base64") {
			if mediaType, ok := parent["media_type"].(string); ok && mediaType != "" {
				return fmt.Sprintf("[omitted base64 (%s), %s]", mediaType, formatByteSize(len(s))), true
			}
			return fmt.Sprintf("[omitted base64, %s]", formatByteSize(len(s))), true
		}
	}

	// 3. b64_json 等已知二进制键名。
	if lowerKey == "b64_json" && len(s) >= minTypedBase64OmitBytes {
		return fmt.Sprintf("[omitted base64, %s]", formatByteSize(len(s))), true
	}
	if _, known := binaryPayloadKeys[lowerKey]; known && len(s) >= minNamedBase64OmitBytes && looksLikeBase64(s) {
		return fmt.Sprintf("[omitted base64, %s]", formatByteSize(len(s))), true
	}

	// 4. 通用超长连续 base64 串（无空白、字符集匹配），防止未知协议字段撑爆预算。
	if len(s) >= minGenericBase64OmitSize && looksLikeBase64(s) {
		return fmt.Sprintf("[omitted base64, %s]", formatByteSize(len(s))), true
	}

	return "", false
}

func parseDataBase64URL(s string) (mime string, payloadLen int, ok bool) {
	headLen := min(len(s), 128)
	head := s[:headLen]
	if len(head) < 13 || !strings.EqualFold(head[:5], "data:") {
		return "", 0, false
	}
	lowerHead := strings.ToLower(head)
	markerIdx := strings.Index(lowerHead, ";base64,")
	if markerIdx < 0 {
		return "", 0, false
	}
	mime = strings.TrimSpace(head[5:markerIdx])
	payloadStart := markerIdx + len(";base64,")
	return mime, len(s) - payloadStart, true
}

// looksLikeBase64 抽样校验字符串首/中/尾窗口，判断其是否为无空白的连续 base64 数据，避免全量扫描大字符串。
func looksLikeBase64(s string) bool {
	if len(s) < 64 {
		return false
	}
	hasAlpha := false
	hasDigit := false
	checkWindow := func(segment string) bool {
		for i := 0; i < len(segment); i++ {
			c := segment[i]
			switch {
			case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
				hasAlpha = true
			case c >= '0' && c <= '9':
				hasDigit = true
			case c == '+', c == '/', c == '=', c == '-', c == '_':
			default:
				return false
			}
		}
		return true
	}

	if len(s) <= base64SampleWindow*3 {
		return checkWindow(s) && hasAlpha && hasDigit
	}
	midStart := (len(s) - base64SampleWindow) / 2
	if !checkWindow(s[:base64SampleWindow]) {
		return false
	}
	if !checkWindow(s[midStart : midStart+base64SampleWindow]) {
		return false
	}
	if !checkWindow(s[len(s)-base64SampleWindow:]) {
		return false
	}
	return hasAlpha && hasDigit
}

func trimJSONNode(node any, limit jsonTrimLimit) any {
	switch val := node.(type) {
	case map[string]any:
		if limit.maxObjectKeys > 0 && len(val) > limit.maxObjectKeys {
			keys := make([]string, 0, len(val))
			for k := range val {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make(map[string]any, limit.maxObjectKeys+1)
			for _, k := range keys[:limit.maxObjectKeys] {
				out[k] = trimJSONNode(val[k], limit)
			}
			out["_omitted_keys"] = fmt.Sprintf("%d keys omitted", len(val)-limit.maxObjectKeys)
			return out
		}
		out := make(map[string]any, len(val))
		for k, v := range val {
			out[k] = trimJSONNode(v, limit)
		}
		return out
	case []any:
		if limit.maxArrayItems > 0 && len(val) > limit.maxArrayItems {
			keepHead := max(1, limit.maxArrayItems/2)
			keepTail := max(1, limit.maxArrayItems-keepHead)
			if keepHead+keepTail >= len(val) {
				out := make([]any, len(val))
				for i, item := range val {
					out[i] = trimJSONNode(item, limit)
				}
				return out
			}
			omitted := len(val) - keepHead - keepTail
			out := make([]any, 0, keepHead+1+keepTail)
			for _, item := range val[:keepHead] {
				out = append(out, trimJSONNode(item, limit))
			}
			out = append(out, fmt.Sprintf("[... %d items omitted]", omitted))
			for _, item := range val[len(val)-keepTail:] {
				out = append(out, trimJSONNode(item, limit))
			}
			return out
		}
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = trimJSONNode(item, limit)
		}
		return out
	case string:
		if limit.maxStringBytes > 0 && len(val) > limit.maxStringBytes {
			prefix := trimUTF8Prefix(val, limit.maxStringBytes)
			return fmt.Sprintf("%s... [truncated, total %s]", prefix, formatByteSize(len(val)))
		}
		return val
	default:
		return node
	}
}

func trimUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func buildTruncatedJSONSummary(raw string, maxBytes int) (string, bool) {
	for _, previewBudget := range []int{min(max(maxBytes-128, 0), 256), 64, 0} {
		summary := map[string]any{
			"_truncated":      true,
			"_original_bytes": len(raw),
		}
		if previewBudget > 0 {
			summary["_preview"] = trimUTF8Prefix(raw, previewBudget)
		}
		encoded, err := marshalCompactJSON(summary)
		if err == nil && len(encoded) <= maxBytes {
			return encoded, true
		}
	}
	return "", false
}

func formatByteSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
