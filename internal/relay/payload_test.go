package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

func TestCompactPayloadForLogWithinBudgetUnchanged(t *testing.T) {
	raw := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,` + strings.Repeat("AbCdEf0123", 40) + `"}}]}]}`
	got, truncated := compactPayloadForLog(raw, maxPayloadBytes)
	if truncated {
		t.Fatalf("expected truncated=false for payload within budget")
	}
	if got != raw {
		t.Fatalf("expected payload within budget to remain byte-identical")
	}
}

func TestCompactPayloadForLogStripsDataURLBase64AndKeepsValidJSON(t *testing.T) {
	bigBase64 := strings.Repeat("AbCdEf0123456789+/", 40000) // ~720 KiB
	raw := fmt.Sprintf(
		`{"model":"gofish","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,%s"}},{"type":"text","text":"请分析这张图里的错误原因"}]}],"temperature":0.2}`,
		bigBase64,
	)

	got, truncated := compactPayloadForLog(raw, maxPayloadBytes)
	if !truncated {
		t.Fatalf("expected truncated=true")
	}
	if len(got) > maxPayloadBytes {
		t.Fatalf("expected compacted payload <= %d bytes, got %d", maxPayloadBytes, len(got))
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("expected valid JSON after compaction, got error: %v", err)
	}
	if parsed["model"] != "gofish" {
		t.Fatalf("expected model preserved, got %v", parsed["model"])
	}
	if !strings.Contains(got, "请分析这张图里的错误原因") {
		t.Fatalf("expected trailing text prompt to be preserved after stripping image base64")
	}
	if !strings.Contains(got, "[omitted data:image/jpeg;base64,") {
		t.Fatalf("expected data URL placeholder, got %s", got)
	}
}

func TestCompactPayloadForLogStripsAnthropicAndResponseBase64(t *testing.T) {
	bigBase64 := strings.Repeat("ZyXwVu9876543210+/", 35000)
	anthropicReq := fmt.Sprintf(
		`{"model":"claude-sonnet-4","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}},{"type":"text","text":"summarize"}]}]}`,
		bigBase64,
	)

	got, truncated := compactPayloadForLog(anthropicReq, maxPayloadBytes)
	if !truncated {
		t.Fatalf("expected truncated=true for oversized Anthropic image request")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("expected valid JSON for Anthropic request: %v", err)
	}
	if !strings.Contains(got, "[omitted base64 (image/png),") {
		t.Fatalf("expected Anthropic base64 placeholder, got %s", got)
	}
	if !strings.Contains(got, "summarize") {
		t.Fatalf("expected text prompt preserved")
	}

	imageResp := fmt.Sprintf(`{"created":123456,"data":[{"b64_json":"%s","revised_prompt":"a cat"}]}`, bigBase64)
	gotResp, respTruncated := compactPayloadForLog(imageResp, maxPayloadBytes)
	if !respTruncated {
		t.Fatalf("expected truncated=true for oversized image response")
	}
	if !json.Valid([]byte(gotResp)) {
		t.Fatalf("expected valid JSON for image response")
	}
	if !strings.Contains(gotResp, "[omitted base64,") || !strings.Contains(gotResp, "a cat") {
		t.Fatalf("expected b64_json replaced and revised_prompt preserved, got %s", gotResp)
	}
}

func TestCompactPayloadForLogTrimsHugeTextAndArraysKeepingValidJSON(t *testing.T) {
	// 超长纯文本（非 base64，含空格与中文）
	longText := strings.Repeat("这是一段非常长的上下文说明 text prompt with spaces. ", 15000)
	textReq, err := json.Marshal(map[string]any{
		"model": "gpt-4o",
		"messages": []map[string]any{
			{"role": "system", "content": longText},
			{"role": "user", "content": "final question"},
		},
	})
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	gotText, truncated := compactPayloadForLog(string(textReq), maxPayloadBytes)
	if !truncated {
		t.Fatalf("expected truncated=true for huge text payload")
	}
	if len(gotText) > maxPayloadBytes {
		t.Fatalf("expected <= %d bytes, got %d", maxPayloadBytes, len(gotText))
	}
	if !json.Valid([]byte(gotText)) {
		t.Fatalf("expected valid JSON after string trimming")
	}
	if !strings.Contains(gotText, "final question") {
		t.Fatalf("expected short user message preserved")
	}
	if !strings.Contains(gotText, "[truncated, total ") {
		t.Fatalf("expected truncated string marker")
	}

	// 超大数组裁剪，保留头尾并插入省略提示
	items := make([]map[string]any, 200)
	for i := range items {
		items[i] = map[string]any{
			"role":    "user",
			"content": fmt.Sprintf("msg-%d %s", i, strings.Repeat("hello world ", 40)),
		}
	}
	arrReq, err := json.Marshal(map[string]any{"model": "gpt-4o", "messages": items})
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	gotArr, arrTruncated := compactPayloadForLog(string(arrReq), 8<<10)
	if !arrTruncated {
		t.Fatalf("expected truncated=true for huge array payload")
	}
	if len(gotArr) > 8<<10 {
		t.Fatalf("expected <= 8192 bytes, got %d", len(gotArr))
	}
	if !json.Valid([]byte(gotArr)) {
		t.Fatalf("expected valid JSON after array trimming")
	}
	if !strings.Contains(gotArr, "msg-0 ") || !strings.Contains(gotArr, "msg-199 ") {
		t.Fatalf("expected head and tail array items preserved, got %s", gotArr)
	}
	if !strings.Contains(gotArr, "items omitted]") {
		t.Fatalf("expected omitted items placeholder, got %s", gotArr)
	}
}

func TestCompactPayloadForLogFallsBackForNonJSON(t *testing.T) {
	raw := strings.Repeat("event: message\ndata: hello 世界\n\n", 1000)
	got, truncated := compactPayloadForLog(raw, 256)
	if !truncated {
		t.Fatalf("expected truncated=true")
	}
	if len(got) > 256 {
		t.Fatalf("expected <= 256 bytes, got %d", len(got))
	}
	if !strings.HasPrefix(got, "event: message") {
		t.Fatalf("expected raw prefix preserved for non-JSON")
	}
}

func TestRequestStateStoresValidJSONForOversizedImageRequestAndResponse(t *testing.T) {
	resetRelayRuntime(t)
	bigBase64 := strings.Repeat("AbCdEf0123456789+/", 40000)
	rawReq := fmt.Sprintf(
		`{"model":"gofish","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,%s"}},{"type":"text","text":"tail"}]}]}`,
		bigBase64,
	)

	req := newRequestState(context.Background(), "gofish", "", 1, "g", model.GroupModeFailover, model.ProtocolOpenAIChatCompletion, false, rawReq, 0)
	payload, ok := RequestPayload(req.requestID())
	if !ok {
		t.Fatalf("expected request payload to exist")
	}
	if payload.Status != "truncated" {
		t.Fatalf("expected status=truncated, got %q", payload.Status)
	}
	if !json.Valid([]byte(payload.Content)) {
		t.Fatalf("expected stored request payload to be valid JSON")
	}
	if !strings.Contains(payload.Content, `"tail"`) {
		t.Fatalf("expected tail message preserved in stored request payload")
	}

	rawResp := fmt.Sprintf(`{"id":"resp_1","data":[{"b64_json":"%s","revised_prompt":"ok"}]}`, bigBase64)
	req.finalize(StatusSuccess, "", "", rawResp, false, nil, "", attemptFinishInput{Status: "success"})
	respPayload, ok := ResponsePayload(req.requestID())
	if !ok {
		t.Fatalf("expected response payload to exist")
	}
	if respPayload.Status != "truncated" {
		t.Fatalf("expected response status=truncated, got %q", respPayload.Status)
	}
	if !json.Valid([]byte(respPayload.Content)) {
		t.Fatalf("expected stored response payload to be valid JSON")
	}
	if !strings.Contains(respPayload.Content, `"ok"`) {
		t.Fatalf("expected revised_prompt preserved in stored response payload")
	}
}

func TestParseDataBase64URLHandlesExpandingUnicodeWithoutPanic(t *testing.T) {
	// U+023A (Ⱥ, UTF-8 2 bytes) 在 Go strings.ToLower 中变为 U+2C65 (ⱥ, UTF-8 3 bytes)。
	// 若复用 strings.ToLower 的字节偏移切片原串，这里会触发 slice bounds out of range panic。
	mimePart := strings.Repeat("\u023a", 55)
	payload := strings.Repeat("AbCdEf0123456789+/", 20)
	rawURL := "DATA:" + mimePart + ";BASE64," + payload

	mime, payloadLen, ok := parseDataBase64URL(rawURL)
	if !ok {
		t.Fatalf("expected data URL to be parsed")
	}
	if mime != mimePart {
		t.Fatalf("expected mime=%q, got %q", mimePart, mime)
	}
	if payloadLen != len(payload) {
		t.Fatalf("expected payloadLen=%d, got %d", len(payload), payloadLen)
	}
}

func TestCompactPayloadForLogWhitespaceOnlyDoesNotMarkTruncated(t *testing.T) {
	// 仅靠去除格式化空白即可收敛到预算内，未丢弃任何内容时 truncated 应为 false。
	raw := "{\n" + strings.Repeat(" ", 4096) + `"model": "gpt-4o",` + "\n" + strings.Repeat(" ", 4096) + `"messages": [{"role": "user", "content": "hi"}]` + "\n}"
	got, truncated := compactPayloadForLog(raw, 1024)
	if truncated {
		t.Fatalf("expected truncated=false when only formatting whitespace was removed, got=%s", got)
	}
	if len(got) > 1024 || !json.Valid([]byte(got)) {
		t.Fatalf("expected valid compact JSON <= 1024 bytes, got len=%d: %s", len(got), got)
	}
}

func TestCompactPayloadForLogBoundsHugeNodeCountToValidSummary(t *testing.T) {
	// 构造超过 512 KiB 且超过节点上限的超大对象数组，验证受控预算回退到合法 JSON 摘要而不放大内存。
	var b strings.Builder
	b.WriteString(`{"items":[`)
	for i := 0; i < 80000; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"k":1}`)
	}
	b.WriteString(`]}`)

	got, truncated := compactPayloadForLog(b.String(), maxPayloadBytes)
	if !truncated {
		t.Fatalf("expected truncated=true for huge node count payload")
	}
	if len(got) > maxPayloadBytes {
		t.Fatalf("expected <= %d bytes, got %d", maxPayloadBytes, len(got))
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("expected valid JSON summary, got err=%v content=%s", err, got)
	}
	if parsed["_truncated"] != true {
		t.Fatalf("expected _truncated=true in summary, got %+v", parsed)
	}
}

func TestCompactPayloadForLogAnthropicDataBeforeTypePreservesMediaType(t *testing.T) {
	bigBase64 := strings.Repeat("ZyXwVu9876543210+/", 35000)
	raw := fmt.Sprintf(
		`{"model":"claude-sonnet-4","messages":[{"role":"user","content":[{"type":"image","source":{"data":"%s","media_type":"image/webp","type":"base64"}},{"type":"text","text":"tail"}]}]}`,
		bigBase64,
	)

	got, truncated := compactPayloadForLog(raw, maxPayloadBytes)
	if !truncated {
		t.Fatalf("expected truncated=true")
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("expected valid JSON, got %s", got)
	}
	if !strings.Contains(got, "[omitted base64 (image/webp),") {
		t.Fatalf("expected media_type preserved even when data precedes type, got %s", got)
	}
	if !strings.Contains(got, `"tail"`) {
		t.Fatalf("expected tail prompt preserved")
	}
}
