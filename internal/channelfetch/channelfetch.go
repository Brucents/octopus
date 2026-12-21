package channelfetch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/dlclark/regexp2"
)

// RequestError 表示调用方提交的渠道配置无法完成模型拉取, 例如地址为空或过滤表达式非法。
// 上游网络与鉴权问题不属于此类。
type RequestError struct {
	Err error
}

func (e *RequestError) Error() string {
	return e.Err.Error()
}

func (e *RequestError) Unwrap() error {
	return e.Err
}

// Fetch 按渠道配置与凭据拉取上游模型列表, 并按渠道与全局过滤表达式筛选后返回。
// 渠道未声明上游协议(Protocols 为 0)时同时探测 OpenAI 与 Anthropic 两侧, 谁返回了哪些模型, 就给对应协议位打勾:
// OpenAI 侧记为 Responses 而不是 Chat (Chat Completions 已被官方标记弃用), Anthropic 侧记为 Messages。
// 渠道声明了上游协议时以声明为准: 只探测声明涉及的协议侧, 且返回的模型统一取声明值, 不再按探测侧推断。
// 单协议上游只有一侧会成功, "哪侧成功" 本身就是协议支持的证据; 只有被探测的侧全部失败才算失败。
func Fetch(ctx context.Context, client *http.Client, config model.ChannelConfig, key, globalFilter string) ([]model.ChannelFetchModel, error) {
	target := config
	target.BaseURL = strings.TrimSpace(target.BaseURL)
	target.ChannelProxy = strings.TrimSpace(target.ChannelProxy)
	target.MatchRegex = strings.TrimSpace(target.MatchRegex)
	if target.BaseURL == "" {
		return nil, &RequestError{Err: fmt.Errorf("channel base url is required")}
	}
	if err := model.NormalizeChannelProtocolPaths(&target); err != nil {
		return nil, &RequestError{Err: err}
	}

	allProtocols := model.ProtocolOpenAIChatCompletion | model.ProtocolOpenAIResponse | model.ProtocolAnthropicMessage
	if target.Protocols&^allProtocols != 0 {
		return nil, &RequestError{Err: fmt.Errorf("channel protocols %d contains undefined bits", target.Protocols)}
	}
	// 渠道声明了上游协议时以声明为准: 只探测声明涉及的协议侧, 模型协议位统一取声明值。
	// 未声明时沿用探测推断: OpenAI 侧记为 Responses (Chat 已弃用), Anthropic 侧记为 Messages。
	declared := target.Protocols
	probeOpenAI := declared == 0 || declared&(model.ProtocolOpenAIChatCompletion|model.ProtocolOpenAIResponse) != 0
	probeAnthropic := declared == 0 || declared&model.ProtocolAnthropicMessage != 0
	openaiProtocol, anthropicProtocol := model.ProtocolOpenAIResponse, model.ProtocolAnthropicMessage
	openaiPath := target.OpenAIResponsePath
	if declared != 0 {
		openaiProtocol, anthropicProtocol = declared, declared
		// 只声明 Chat 时, /models 由 Chat 路径推导, 不再依赖 Responses 路径。
		if declared&model.ProtocolOpenAIResponse == 0 {
			openaiPath = target.OpenAIChatCompletionPath
		}
	}

	var openaiModels, anthropicModels []string
	var openaiErr, anthropicErr error
	var wg sync.WaitGroup
	attempted := 0
	if probeOpenAI {
		wg.Add(1)
		attempted++
		go func() {
			defer wg.Done()
			openaiModels, openaiErr = fetchOpenAIModels(client, ctx, target, key, modelsURL(target.BaseURL, openaiPath))
		}()
	}
	if probeAnthropic {
		wg.Add(1)
		attempted++
		go func() {
			defer wg.Done()
			anthropicModels, anthropicErr = fetchAnthropicModels(client, ctx, target, key, modelsURL(target.BaseURL, target.AnthropicMessagePath))
		}()
	}
	wg.Wait()

	failed := 0
	var errs []string
	if probeOpenAI && openaiErr != nil {
		failed++
		errs = append(errs, fmt.Sprintf("openai: %v", openaiErr))
	}
	if probeAnthropic && anthropicErr != nil {
		failed++
		errs = append(errs, fmt.Sprintf("anthropic: %v", anthropicErr))
	}
	if attempted > 0 && failed == attempted {
		// 上游鉴权失败或地址不通属于调用方配置问题, 交由调用方带回上游原文, 便于定位原因。
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	if openaiErr != nil {
		openaiModels = nil
	}
	if anthropicErr != nil {
		anthropicModels = nil
	}

	var re, reGlobal *regexp2.Regexp
	var err error
	if target.MatchRegex != "" {
		if re, err = regexp2.Compile(target.MatchRegex, regexp2.ECMAScript); err != nil {
			return nil, &RequestError{Err: err}
		}
	}
	// 全局过滤由设置页维护, 与渠道过滤同取 AND: 模型须同时通过两枚正则才保留, 留空的一侧不生效。
	if globalFilter != "" {
		if reGlobal, err = regexp2.Compile(globalFilter, regexp2.ECMAScript); err != nil {
			return nil, &RequestError{Err: err}
		}
	}

	// 模型名须同时通过渠道与全局两枚过滤正则, 编译与匹配错误统一按请求错误返回。
	matches := func(name string) (bool, error) {
		if re != nil {
			matched, err := re.MatchString(name)
			if err != nil {
				return false, err
			}
			if !matched {
				return false, nil
			}
		}
		if reGlobal != nil {
			matched, err := reGlobal.MatchString(name)
			if err != nil {
				return false, err
			}
			if !matched {
				return false, nil
			}
		}
		return true, nil
	}

	// 两侧结果按名称合并成一份有序集合: 同名模型在两侧都出现时, 协议位取并集。
	// 保持首次出现的顺序, 界面上模型的排列才与上游返回的一致;
	// 先并入 OpenAI 再并入 Anthropic, 顺序写死而不用 map 遍历, 否则界面上的模型排列会随每次刷新变化。
	protocolsByModel := make(map[string]model.Protocol, len(openaiModels)+len(anthropicModels))
	order := make([]string, 0, len(openaiModels)+len(anthropicModels))
	for _, rawName := range openaiModels {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		matched, err := matches(name)
		if err != nil {
			return nil, &RequestError{Err: err}
		}
		if !matched {
			continue
		}
		if _, ok := protocolsByModel[name]; !ok {
			order = append(order, name)
		}
		protocolsByModel[name] |= openaiProtocol
	}
	for _, rawName := range anthropicModels {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		matched, err := matches(name)
		if err != nil {
			return nil, &RequestError{Err: err}
		}
		if !matched {
			continue
		}
		if _, ok := protocolsByModel[name]; !ok {
			order = append(order, name)
		}
		protocolsByModel[name] |= anthropicProtocol
	}

	models := make([]model.ChannelFetchModel, 0, len(order))
	for _, name := range order {
		models = append(models, model.ChannelFetchModel{Name: name, Protocols: protocolsByModel[name]})
	}
	return models, nil
}

// modelsURL 取协议请求路径的父级目录, 与地址拼成同级的 /models 地址。
// 例如 /v1/chat/completions 与 /v1/messages 都得到 /v1/models, /chat/completions 得到 /models。
func modelsURL(baseURL, protocolPath string) string {
	parent := path.Dir(strings.TrimRight(protocolPath, "/"))
	// Anthropic 的 /v1/messages 只有一层, 父级即 /v1; Chat 的 /v1/chat/completions 需要再上一层。
	if strings.HasSuffix(parent, "/chat") {
		parent = path.Dir(parent)
	}
	if parent == "." || parent == "/" {
		parent = ""
	}
	return strings.TrimRight(baseURL, "/") + parent + "/models"
}

// refer: https://platform.openai.com/docs/api-reference/models/list
func fetchOpenAIModels(httpClient *http.Client, ctx context.Context, target model.ChannelConfig, key, url string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	for _, header := range target.CustomHeader {
		if header.HeaderKey != "" {
			req.Header.Set(header.HeaderKey, header.HeaderValue)
		}
	}

	response, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	result, err := decodeModelList[model.OpenAIModelList](response)
	if err != nil {
		return nil, err
	}

	models := make([]string, 0, len(result.Data))
	for _, m := range result.Data {
		models = append(models, m.ID)
	}
	return models, nil
}

// refer: https://platform.claude.com/docs
func fetchAnthropicModels(httpClient *http.Client, ctx context.Context, target model.ChannelConfig, key, url string) ([]string, error) {
	var allModels []string
	var afterID string
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Api-Key", key)
		req.Header.Set("Anthropic-Version", "2023-06-01")
		for _, header := range target.CustomHeader {
			if header.HeaderKey != "" {
				req.Header.Set(header.HeaderKey, header.HeaderValue)
			}
		}
		if afterID != "" {
			q := req.URL.Query()
			q.Set("after_id", afterID)
			req.URL.RawQuery = q.Encode()
		}

		response, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		// 分页时每轮都会新建响应, 必须当轮读完即关; 用 defer 会攒到整个函数返回才释放。
		result, err := decodeModelList[model.AnthropicModelList](response)
		if err != nil {
			return nil, err
		}
		for _, m := range result.Data {
			allModels = append(allModels, m.ID)
		}
		if !result.HasMore {
			break
		}
		afterID = result.LastID
	}
	return allModels, nil
}

// decodeModelList 关闭响应并把响应体解成模型列表; 非 2xx 时按上游错误返回。
// 两侧解析流程一致, 只有目标结构不同, 故用类型参数收敛; 分页调用要求当轮读完即关, 关闭点放在此处最稳。
func decodeModelList[T any](response *http.Response) (T, error) {
	defer response.Body.Close()
	var result T
	// 上游报错时响应体常是能被正常解码的 JSON, 若不先拦下, 模型列表会解成空列表并当作成功;
	// 响应体截断到 512 字节: 部分上游在鉴权失败时返回整页 HTML, 全文带到界面上无用。
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		body, err := io.ReadAll(io.LimitReader(response.Body, 512))
		if err != nil {
			return result, fmt.Errorf("upstream %s", response.Status)
		}
		return result, fmt.Errorf("upstream %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return result, err
	}
	return result, nil
}
