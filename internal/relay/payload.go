package relay

import (
	"bytes"
	"encoding/json"
	"errors"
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

	// 限制单次结构化裁剪的节点数、嵌套深度、保留字符串总字节及并发度，防止大负载并发触发堆内存放大/OOM。
	maxCompactJSONNodes     = 16384
	maxCompactJSONDepth     = 48
	maxCompactDecodedBytes  = 4 << 20
	maxConcurrentCompaction = 4
)

var (
	errCompactBudgetExceeded = errors.New("compact json decode budget exceeded")
	jsonCompactSem           = make(chan struct{}, maxConcurrentCompaction)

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

// truncatedString 表示流式解码阶段已确认超过总预算的超长非 base64 字符串，
// 仅保留最高裁剪阶段所需前缀与原始字节数，避免大字符串常驻内存。
type truncatedString struct {
	prefix    string
	origBytes int
}

// pendingBase64Data 在解码对象字段期间暂存超长疑似 base64 的 data 字段长度，
// 待对象同级 type/media_type 读取完毕后再生成最终占位文本，避免滞留整段大字符串。
type pendingBase64Data struct {
	rawLen int
}

// compactPayloadForLog 在不超过 maxBytes 的前提下压缩日志正文：
// 未超限时原样返回；超限且为合法 JSON 时，先在受控内存预算内流式解码并内联剥离 base64 二进制内容，
// 再按需逐级直接写出裁剪后的合法 JSON（无中间整树复制且超限即早停）；
// 若超出结构化解码预算则生成合法 JSON 摘要，非 JSON 文本则回退为按 UTF-8 边界截断。
func compactPayloadForLog(raw string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(raw) > 0
	}
	if len(raw) <= maxBytes {
		return raw, false
	}

	trimmed := trimASCIIWhitespace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return truncatePayloadUTF8(raw, maxBytes)
	}

	jsonCompactSem <- struct{}{}
	defer func() { <-jsonCompactSem }()

	root, changed, budgetExceeded, ok := decodeCompactJSON(trimmed, maxBytes)
	if budgetExceeded {
		if summary, built := buildTruncatedJSONSummary(raw, maxBytes); built {
			return summary, true
		}
		return truncatePayloadUTF8(raw, maxBytes)
	}
	if !ok {
		return truncatePayloadUTF8(raw, maxBytes)
	}

	var buf bytes.Buffer
	buf.Grow(min(maxBytes, 64<<10))

	// 第一级：仅压缩空白并保留流式阶段已剥离的 base64 占位，未发生实质删减时 truncated 为 false。
	if encoded, trimmedInStage, fit := marshalTrimmedJSON(&buf, root, jsonTrimLimit{}, maxBytes); fit {
		return encoded, changed || trimmedInStage
	}

	// 第二/三级：直接将按阶段收敛后的结构写出到复用缓冲区，避免多轮整树深拷贝。
	for _, stage := range jsonTrimStages {
		if encoded, _, fit := marshalTrimmedJSON(&buf, root, stage, maxBytes); fit {
			return encoded, true
		}
	}

	// 极端兜底（例如深层嵌套空容器导致常规裁剪仍超限）：生成合法 JSON 摘要对象。
	if summary, built := buildTruncatedJSONSummary(raw, maxBytes); built {
		return summary, true
	}
	return truncatePayloadUTF8(raw, maxBytes)
}

func trimASCIIWhitespace(s string) string {
	start := 0
	for start < len(s) && isASCIIWhitespace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isASCIIWhitespace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

type compactJSONDecoder struct {
	dec           *json.Decoder
	maxBytes      int
	maxPrefixKeep int
	nodes         int
	retainedBytes int
	changed       bool
}

func decodeCompactJSON(trimmed string, maxBytes int) (root any, changed bool, budgetExceeded bool, ok bool) {
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	state := &compactJSONDecoder{
		dec:           dec,
		maxBytes:      maxBytes,
		maxPrefixKeep: jsonTrimStages[0].maxStringBytes,
	}

	tok, err := dec.Token()
	if err != nil {
		return nil, false, false, false
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim || (delim != '{' && delim != '[') {
		return nil, false, false, false
	}

	root, err = state.readContainer(delim, 1)
	if err != nil {
		if errors.Is(err, errCompactBudgetExceeded) {
			return nil, true, true, false
		}
		return nil, false, false, false
	}

	// 确认尾部没有多余非空白内容，避免把拼接的多个 JSON / SSE 误判为单个 JSON。
	if _, err := dec.Token(); err != io.EOF {
		return nil, false, false, false
	}
	return root, state.changed, false, true
}

func (d *compactJSONDecoder) chargeNode(bytesDelta int) error {
	d.nodes++
	d.retainedBytes += bytesDelta
	if d.nodes > maxCompactJSONNodes || d.retainedBytes > maxCompactDecodedBytes {
		return errCompactBudgetExceeded
	}
	return nil
}

func (d *compactJSONDecoder) readContainer(open json.Delim, depth int) (any, error) {
	if depth > maxCompactJSONDepth {
		return nil, errCompactBudgetExceeded
	}
	if err := d.chargeNode(0); err != nil {
		return nil, err
	}
	if open == '{' {
		return d.readObject(depth)
	}
	return d.readArray(depth)
}

func (d *compactJSONDecoder) readObject(depth int) (map[string]any, error) {
	obj := make(map[string]any)
	var (
		hasPendingData bool
		dataKey        string
	)
	for d.dec.More() {
		keyTok, err := d.dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected object key string")
		}
		if err := d.chargeNode(len(key)); err != nil {
			return nil, err
		}

		val, deferredData, err := d.readValue(key, depth+1)
		if err != nil {
			return nil, err
		}
		obj[key] = val
		if deferredData {
			hasPendingData = true
			dataKey = key
		}
	}
	endTok, err := d.dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("expected closing brace")
	}

	if hasPendingData {
		d.resolveObjectDataField(obj, dataKey)
	}
	return obj, nil
}

func (d *compactJSONDecoder) resolveObjectDataField(obj map[string]any, dataKey string) {
	isTypedBase64 := false
	if t, ok := obj["type"].(string); ok && strings.EqualFold(t, "base64") {
		isTypedBase64 = true
	}
	mediaType, _ := obj["media_type"].(string)

	switch v := obj[dataKey].(type) {
	case pendingBase64Data:
		d.changed = true
		if isTypedBase64 && mediaType != "" {
			obj[dataKey] = fmt.Sprintf("[omitted base64 (%s), %s]", mediaType, formatByteSize(v.rawLen))
			return
		}
		obj[dataKey] = fmt.Sprintf("[omitted base64, %s]", formatByteSize(v.rawLen))
	case string:
		if isTypedBase64 && len(v) >= minTypedBase64OmitBytes {
			d.changed = true
			if mediaType != "" {
				obj[dataKey] = fmt.Sprintf("[omitted base64 (%s), %s]", mediaType, formatByteSize(len(v)))
				return
			}
			obj[dataKey] = fmt.Sprintf("[omitted base64, %s]", formatByteSize(len(v)))
		}
	}
}

func (d *compactJSONDecoder) readArray(depth int) ([]any, error) {
	arr := make([]any, 0)
	for d.dec.More() {
		val, _, err := d.readValue("", depth+1)
		if err != nil {
			return nil, err
		}
		arr = append(arr, val)
	}
	endTok, err := d.dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != ']' {
		return nil, errors.New("expected closing bracket")
	}
	return arr, nil
}

func (d *compactJSONDecoder) readValue(key string, depth int) (val any, deferredData bool, err error) {
	tok, err := d.dec.Token()
	if err != nil {
		return nil, false, err
	}
	switch v := tok.(type) {
	case json.Delim:
		if v != '{' && v != '[' {
			return nil, false, errors.New("unexpected json delimiter")
		}
		container, err := d.readContainer(v, depth)
		return container, false, err
	case string:
		return d.processString(v, key)
	default:
		if err := d.chargeNode(0); err != nil {
			return nil, false, err
		}
		return v, false, nil
	}
}

func (d *compactJSONDecoder) processString(s, key string) (val any, deferredData bool, err error) {
	// 1. 优先识别 data:<mime>;base64,... 与明确独立规则（不依赖父对象字段）。
	if len(s) >= minDataURLOmitBytes {
		if mime, payloadLen, ok := parseDataBase64URL(s); ok && payloadLen >= minDataURLOmitBytes/2 {
			d.changed = true
			var placeholder string
			if mime != "" {
				placeholder = fmt.Sprintf("[omitted data:%s;base64, %s]", mime, formatByteSize(len(s)))
			} else {
				placeholder = fmt.Sprintf("[omitted data:base64, %s]", formatByteSize(len(s)))
			}
			if err := d.chargeNode(len(placeholder)); err != nil {
				return nil, false, err
			}
			return placeholder, false, nil
		}
	}

	lowerKey := strings.ToLower(key)
	// 2. 对象内的 data 字段可能依赖同级 type: "base64" / media_type；超长疑似 base64 立即丢弃原串仅留长度。
	if lowerKey == "data" && len(s) >= minTypedBase64OmitBytes {
		if len(s) >= minNamedBase64OmitBytes && looksLikeBase64(s) {
			if err := d.chargeNode(32); err != nil {
				return nil, false, err
			}
			return pendingBase64Data{rawLen: len(s)}, true, nil
		}
		if len(s) < minNamedBase64OmitBytes {
			if err := d.chargeNode(len(s)); err != nil {
				return nil, false, err
			}
			return s, true, nil
		}
	}

	// 3. b64_json 等已知二进制键名及通用超长连续 base64 串。
	if replacement, ok := replaceBase64String(s, key, nil); ok {
		d.changed = true
		if err := d.chargeNode(len(replacement)); err != nil {
			return nil, false, err
		}
		return replacement, false, nil
	}

	// 4. 单个非 base64 字符串本身已超过总预算时，提前裁剪至最高阶段前缀，避免常驻多 MiB 字符串。
	if len(s) > d.maxBytes {
		d.changed = true
		prefix := trimUTF8Prefix(s, d.maxPrefixKeep)
		if err := d.chargeNode(len(prefix)); err != nil {
			return nil, false, err
		}
		return truncatedString{prefix: prefix, origBytes: len(s)}, false, nil
	}

	if err := d.chargeNode(len(s)); err != nil {
		return nil, false, err
	}
	return s, false, nil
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

type trimmedJSONWriter struct {
	buf      *bytes.Buffer
	enc      *json.Encoder
	limit    jsonTrimLimit
	maxBytes int
	exceeded bool
	trimmed  bool
}

func marshalTrimmedJSON(buf *bytes.Buffer, root any, limit jsonTrimLimit, maxBytes int) (encoded string, trimmed bool, fit bool) {
	buf.Reset()
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	w := &trimmedJSONWriter{
		buf:      buf,
		enc:      enc,
		limit:    limit,
		maxBytes: maxBytes,
	}
	w.writeNode(root)
	if w.exceeded || buf.Len() > maxBytes {
		return "", w.trimmed, false
	}
	return buf.String(), w.trimmed, true
}

func (w *trimmedJSONWriter) writeByte(b byte) {
	if w.exceeded {
		return
	}
	w.buf.WriteByte(b)
	if w.buf.Len() > w.maxBytes {
		w.exceeded = true
	}
}

func (w *trimmedJSONWriter) writeRaw(s string) {
	if w.exceeded {
		return
	}
	w.buf.WriteString(s)
	if w.buf.Len() > w.maxBytes {
		w.exceeded = true
	}
}

func (w *trimmedJSONWriter) writeJSONString(s string) {
	if w.exceeded {
		return
	}
	if err := w.enc.Encode(s); err != nil {
		w.exceeded = true
		return
	}
	if n := w.buf.Len(); n > 0 && w.buf.Bytes()[n-1] == '\n' {
		w.buf.Truncate(n - 1)
	}
	if w.buf.Len() > w.maxBytes {
		w.exceeded = true
	}
}

func (w *trimmedJSONWriter) writeNode(node any) {
	if w.exceeded {
		return
	}
	switch val := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		omitted := 0
		if w.limit.maxObjectKeys > 0 && len(keys) > w.limit.maxObjectKeys {
			omitted = len(keys) - w.limit.maxObjectKeys
			keys = keys[:w.limit.maxObjectKeys]
			w.trimmed = true
		}

		w.writeByte('{')
		hasOmittedKey := false
		for i, k := range keys {
			if i > 0 {
				w.writeByte(',')
			}
			if k == "_omitted_keys" {
				hasOmittedKey = true
			}
			w.writeJSONString(k)
			w.writeByte(':')
			w.writeNode(val[k])
			if w.exceeded {
				return
			}
		}
		if omitted > 0 && !hasOmittedKey {
			if len(keys) > 0 {
				w.writeByte(',')
			}
			w.writeJSONString("_omitted_keys")
			w.writeByte(':')
			w.writeJSONString(fmt.Sprintf("%d keys omitted", omitted))
		}
		w.writeByte('}')

	case []any:
		w.writeByte('[')
		if w.limit.maxArrayItems > 0 && len(val) > w.limit.maxArrayItems {
			keepHead := max(1, w.limit.maxArrayItems/2)
			keepTail := max(1, w.limit.maxArrayItems-keepHead)
			if keepHead+keepTail < len(val) {
				w.trimmed = true
				omitted := len(val) - keepHead - keepTail
				first := true
				for _, item := range val[:keepHead] {
					if !first {
						w.writeByte(',')
					}
					first = false
					w.writeNode(item)
					if w.exceeded {
						return
					}
				}
				if !first {
					w.writeByte(',')
				}
				w.writeJSONString(fmt.Sprintf("[... %d items omitted]", omitted))
				for _, item := range val[len(val)-keepTail:] {
					w.writeByte(',')
					w.writeNode(item)
					if w.exceeded {
						return
					}
				}
				w.writeByte(']')
				return
			}
		}
		for i, item := range val {
			if i > 0 {
				w.writeByte(',')
			}
			w.writeNode(item)
			if w.exceeded {
				return
			}
		}
		w.writeByte(']')

	case truncatedString:
		w.trimmed = true
		prefix := val.prefix
		if w.limit.maxStringBytes > 0 && len(prefix) > w.limit.maxStringBytes {
			prefix = trimUTF8Prefix(prefix, w.limit.maxStringBytes)
		}
		w.writeJSONString(fmt.Sprintf("%s... [truncated, total %s]", prefix, formatByteSize(val.origBytes)))

	case string:
		if w.limit.maxStringBytes > 0 && len(val) > w.limit.maxStringBytes {
			w.trimmed = true
			prefix := trimUTF8Prefix(val, w.limit.maxStringBytes)
			w.writeJSONString(fmt.Sprintf("%s... [truncated, total %s]", prefix, formatByteSize(len(val))))
			return
		}
		w.writeJSONString(val)

	case json.Number:
		w.writeRaw(string(val))

	case bool:
		if val {
			w.writeRaw("true")
		} else {
			w.writeRaw("false")
		}

	case nil:
		w.writeRaw("null")

	default:
		encoded, err := marshalCompactJSON(val)
		if err != nil {
			w.exceeded = true
			return
		}
		w.writeRaw(encoded)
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

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// indexASCIIFold 在 s 中按纯 ASCII 忽略大小写查找全小写子串 lowerNeedle，
// 保证返回的字节索引与原字符串严格一致，避免 Unicode 大小写映射改变 UTF-8 字节长度导致切片越界。
func indexASCIIFold(s, lowerNeedle string) int {
	n := len(lowerNeedle)
	if n == 0 || len(s) < n {
		return -1
	}
	for i := 0; i <= len(s)-n; i++ {
		matched := true
		for j := 0; j < n; j++ {
			if asciiLowerByte(s[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func parseDataBase64URL(s string) (mime string, payloadLen int, ok bool) {
	headLen := min(len(s), 128)
	head := s[:headLen]
	if len(head) < 13 || indexASCIIFold(head[:5], "data:") != 0 {
		return "", 0, false
	}
	relIdx := indexASCIIFold(head[5:], ";base64,")
	if relIdx < 0 {
		return "", 0, false
	}
	markerIdx := 5 + relIdx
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
