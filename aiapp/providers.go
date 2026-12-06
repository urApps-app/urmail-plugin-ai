package aiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Supported AI provider identifiers.
const (
	ProviderOpenAI    = "openai"
	ProviderAnthropic = "anthropic"
	ProviderAzure     = "azure"
	ProviderOllama    = "ollama"
)

var (
	errInvalidRequest      = errors.New("ai: invalid request")
	errProviderDisabled    = errors.New("ai: provider disabled")
	errProviderUnauth      = errors.New("ai: provider unauthorized")
	errProviderRateLimit   = errors.New("ai: provider rate limit exceeded")
	errProviderUnreachable = errors.New("ai: provider unreachable")
	errInvalidResponse     = errors.New("ai: invalid provider response")
)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type completionRequest struct {
	Model       string
	Messages    []chatMessage
	MaxTokens   int
	Temperature *float64
	JSONMode    bool
}

type completionResponse struct {
	Content      string
	PromptTokens int
	OutputTokens int
	TotalTokens  int
}

type providerConfig struct {
	Kind     string
	Endpoint string
	Model    string
	APIKey   string
}

func completeWithProvider(ctx context.Context, plat Platform, cfg providerConfig, req completionRequest) (completionResponse, error) {
	if req.Model == "" {
		req.Model = cfg.Model
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return completionResponse{}, errProviderDisabled
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Kind)) {
	case "", ProviderOpenAI:
		return completeOpenAI(ctx, plat, cfg, req)
	case ProviderAnthropic:
		return completeAnthropic(ctx, plat, cfg, req)
	case ProviderAzure:
		return completeAzure(ctx, plat, cfg, req)
	case ProviderOllama:
		return completeOllama(ctx, plat, cfg, req)
	default:
		return completionResponse{}, errInvalidRequest
	}
}

func fetchModelsWithProvider(ctx context.Context, plat Platform, cfg providerConfig) ([]string, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, errProviderDisabled
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Kind)) {
	case "", ProviderOpenAI:
		return fetchOpenAIModels(ctx, plat, cfg)
	case ProviderAnthropic:
		return fetchAnthropicModels(ctx, plat, cfg)
	case ProviderAzure:
		if cfg.Model != "" {
			return []string{cfg.Model}, nil
		}
		return []string{}, nil
	case ProviderOllama:
		return fetchOllamaModels(ctx, plat, cfg)
	default:
		return nil, errInvalidRequest
	}
}

func doPluginHTTPJSON(ctx context.Context, plat Platform, method, targetURL string, headers map[string]string, payload any, timeoutMS int) (int, []byte, error) {
	var bodyB64 string
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyB64 = base64.StdEncoding.EncodeToString(raw)
	}
	if timeoutMS <= 0 {
		timeoutMS = 55000
	}
	resp, err := plat.DoHTTPRequest(ctx, HostHTTPRequest{
		Method:    method,
		URL:       targetURL,
		Headers:   headers,
		BodyB64:   bodyB64,
		TimeoutMS: timeoutMS,
	})
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s", errProviderUnreachable, err.Error())
	}
	if resp.Error != "" {
		return 0, nil, fmt.Errorf("%w: %s", errProviderUnreachable, resp.Error)
	}
	var respBytes []byte
	if resp.BodyB64 != "" {
		respBytes, err = base64.StdEncoding.DecodeString(resp.BodyB64)
		if err != nil {
			return resp.Status, nil, fmt.Errorf("%w: decode response body: %s", errInvalidResponse, err.Error())
		}
	}
	if resp.Status == 401 || resp.Status == 403 {
		return resp.Status, respBytes, errProviderUnauth
	}
	if resp.Status == 429 {
		return resp.Status, respBytes, errProviderRateLimit
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return resp.Status, respBytes, fmt.Errorf("%w: HTTP %d", errProviderUnreachable, resp.Status)
	}
	return resp.Status, respBytes, nil
}

func openAIBaseURL(endpoint string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(trimmed, "/chat/completions") {
		return strings.TrimSuffix(trimmed, "/chat/completions")
	}
	if strings.HasSuffix(trimmed, "/v1") || strings.Contains(trimmed, "/v1/") {
		return trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err == nil && (parsed.Path == "" || parsed.Path == "/") {
		return trimmed + "/v1"
	}
	return trimmed
}

func completeOpenAI(ctx context.Context, plat Platform, cfg providerConfig, req completionRequest) (completionResponse, error) {
	base := openAIBaseURL(cfg.Endpoint)
	target := base + "/chat/completions"

	body := map[string]any{
		"model":    req.Model,
		"messages": req.Messages,
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.JSONMode {
		body["response_format"] = map[string]string{"type": "json_object"}
	}

	headers := map[string]string{"Content-Type": "application/json"}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(cfg.APIKey)
	}

	_, raw, err := doPluginHTTPJSON(ctx, plat, "POST", target, headers, body, 55000)
	if err != nil {
		return completionResponse{}, err
	}
	return parseOpenAICompletion(raw)
}

func parseOpenAICompletion(raw []byte) (completionResponse, error) {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return completionResponse{}, errInvalidResponse
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return completionResponse{}, errInvalidResponse
	}
	total := parsed.Usage.TotalTokens
	if total == 0 {
		total = parsed.Usage.PromptTokens + parsed.Usage.CompletionTokens
	}
	return completionResponse{
		Content:      stripJSONCodeFence(content),
		PromptTokens: parsed.Usage.PromptTokens,
		OutputTokens: parsed.Usage.CompletionTokens,
		TotalTokens:  total,
	}, nil
}

func fetchOpenAIModels(ctx context.Context, plat Platform, cfg providerConfig) ([]string, error) {
	base := openAIBaseURL(cfg.Endpoint)
	headers := map[string]string{}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "GET", base+"/models", headers, nil, 15000)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errInvalidResponse
	}
	models := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, nil
}

func completeAzure(ctx context.Context, plat Platform, cfg providerConfig, req completionRequest) (completionResponse, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	target := endpoint
	if !strings.Contains(endpoint, "/chat/completions") {
		target = fmt.Sprintf("%s/openai/deployments/%s/chat/completions?api-version=2024-06-01", endpoint, url.PathEscape(req.Model))
	}
	body := map[string]any{
		"messages": req.Messages,
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.JSONMode {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["api-key"] = strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "POST", target, headers, body, 55000)
	if err != nil {
		return completionResponse{}, err
	}
	return parseOpenAICompletion(raw)
}

func anthropicBaseURL(endpoint string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(trimmed, "/messages") {
		return strings.TrimSuffix(trimmed, "/messages")
	}
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed
	}
	return trimmed + "/v1"
}

func completeAnthropic(ctx context.Context, plat Platform, cfg providerConfig, req completionRequest) (completionResponse, error) {
	base := anthropicBaseURL(cfg.Endpoint)
	var sysParts []string
	var msgs []chatMessage
	for _, m := range req.Messages {
		if m.Role == "system" {
			sysParts = append(sysParts, m.Content)
		} else {
			msgs = append(msgs, m)
		}
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	body := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTokens,
		"messages":   msgs,
	}
	if len(sysParts) > 0 {
		body["system"] = strings.Join(sysParts, "\n\n")
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	headers := map[string]string{
		"Content-Type":      "application/json",
		"anthropic-version": "2023-06-01",
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["x-api-key"] = strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "POST", base+"/messages", headers, body, 55000)
	if err != nil {
		return completionResponse{}, err
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return completionResponse{}, errInvalidResponse
	}
	var text strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" || c.Text != "" {
			text.WriteString(c.Text)
		}
	}
	out := strings.TrimSpace(text.String())
	if out == "" {
		return completionResponse{}, errInvalidResponse
	}
	return completionResponse{
		Content:      stripJSONCodeFence(out),
		PromptTokens: parsed.Usage.InputTokens,
		OutputTokens: parsed.Usage.OutputTokens,
		TotalTokens:  parsed.Usage.InputTokens + parsed.Usage.OutputTokens,
	}, nil
}

func fetchAnthropicModels(ctx context.Context, plat Platform, cfg providerConfig) ([]string, error) {
	base := anthropicBaseURL(cfg.Endpoint)
	headers := map[string]string{
		"anthropic-version": "2023-06-01",
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["x-api-key"] = strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "GET", base+"/models", headers, nil, 15000)
	if err == nil {
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &parsed) == nil && len(parsed.Data) > 0 {
			models := make([]string, 0, len(parsed.Data))
			for _, m := range parsed.Data {
				if id := strings.TrimSpace(m.ID); id != "" {
					models = append(models, id)
				}
			}
			return models, nil
		}
	}
	if errors.Is(err, errProviderUnauth) {
		return nil, err
	}
	// Fallback: verify with minimal messages ping if /models is unsupported by compatible gateway.
	model := cfg.Model
	if model == "" {
		model = "claude-3-5-sonnet-latest"
	}
	_, pingErr := completeAnthropic(ctx, plat, cfg, completionRequest{
		Model:     model,
		Messages:  []chatMessage{{Role: "user", Content: "ping"}},
		MaxTokens: 8,
	})
	if pingErr != nil {
		return nil, pingErr
	}
	return []string{model}, nil
}

func completeOllama(ctx context.Context, plat Platform, cfg providerConfig, req completionRequest) (completionResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	body := map[string]any{
		"model":    req.Model,
		"messages": req.Messages,
		"stream":   false,
	}
	if req.JSONMode {
		body["format"] = "json"
	}
	if req.Temperature != nil || req.MaxTokens > 0 {
		opts := map[string]any{}
		if req.Temperature != nil {
			opts["temperature"] = *req.Temperature
		}
		if req.MaxTokens > 0 {
			opts["num_predict"] = req.MaxTokens
		}
		body["options"] = opts
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "POST", base+"/api/chat", headers, body, 55000)
	if err != nil {
		return completionResponse{}, err
	}
	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return completionResponse{}, errInvalidResponse
	}
	content := strings.TrimSpace(parsed.Message.Content)
	if content == "" {
		return completionResponse{}, errInvalidResponse
	}
	return completionResponse{
		Content:      stripJSONCodeFence(content),
		PromptTokens: parsed.PromptEvalCount,
		OutputTokens: parsed.EvalCount,
		TotalTokens:  parsed.PromptEvalCount + parsed.EvalCount,
	}, nil
}

func fetchOllamaModels(ctx context.Context, plat Platform, cfg providerConfig) ([]string, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	headers := map[string]string{}
	if strings.TrimSpace(cfg.APIKey) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(cfg.APIKey)
	}
	_, raw, err := doPluginHTTPJSON(ctx, plat, "GET", base+"/api/tags", headers, nil, 15000)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errInvalidResponse
	}
	models := make([]string, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		if name := strings.TrimSpace(m.Name); name != "" {
			models = append(models, name)
		}
	}
	return models, nil
}

func stripJSONCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	trimmed = strings.TrimSuffix(trimmed, "```")
	return strings.TrimSpace(trimmed)
}
