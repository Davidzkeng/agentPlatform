package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 调用类型（内部提示，不发送给 OpenAI）。
const (
	KindRoute         = "route"
	KindRoles         = "roles"
	KindSpeech        = "speech"
	KindPhaseArtifact = "phase_artifact"
	KindSummary       = "summary"
	KindTool          = "tool"
)

// ToolSpec 是提供给 LLM 的一个可调用工具（OpenAI function tool）。
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ToolCall 是 LLM 返回的一次工具调用；Arguments 为 JSON 字符串。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message 是一条对话消息。
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
}

// AssistantTurn 是一次带工具调用能力的模型回复。
type AssistantTurn struct {
	Content      string     `json:"content"`
	ToolCalls    []ToolCall `json:"toolCalls,omitempty"`
	FinishReason string     `json:"finishReason,omitempty"`
}

// RequestHints 是 Mock 专用提示，不发送给 OpenAI。
type RequestHints struct {
	Topic                string
	PhaseKey             string
	PhaseName            string
	AgentName            string
	AgentRole            string
	ParticipantIDs       []string
	CompletionCheckItems []string
	RoleCount            int
}

// ChatRequest 是一次 LLM 调用请求。
type ChatRequest struct {
	Model       string
	Messages    []Message
	Temperature float64
	MaxTokens   int
	Kind        string       // route | roles | speech | phase_artifact | summary | tool
	Hints       RequestHints // Mock 专用提示
	Tools       []ToolSpec   `json:"-"` // 仅 ChatWithTools 使用，不直接序列化
}

// Client 是与 LLM 交互的统一接口。
type Client interface {
	Chat(ctx context.Context, req ChatRequest) (string, error)
	ChatStream(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (string, error)
}

// ToolCallingClient 是可选接口：支持工具调用的 LLM 客户端。
type ToolCallingClient interface {
	Client
	ChatWithTools(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error)
}

// OpenAIClient 调用 OpenAI 兼容的 chat/completions 接口。
type OpenAIClient struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

var (
	_ Client            = (*OpenAIClient)(nil)
	_ ToolCallingClient = (*OpenAIClient)(nil)
)

// NewOpenAIClient 构造 OpenAI 兼容客户端。
func NewOpenAIClient(baseURL, apiKey, model string, timeout time.Duration) *OpenAIClient {
	return &OpenAIClient{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:     strings.TrimSpace(apiKey),
		model:      model,
		httpClient: &http.Client{Timeout: timeout},
	}
}

type chatWireMessage struct {
	Role       string             `json:"role"`
	Content    string             `json:"content"`
	ToolCallID string             `json:"tool_call_id,omitempty"`
	ToolCalls  []chatWireToolCall `json:"tool_calls,omitempty"`
}

type chatWireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type,omitempty"`
	Function chatWireFunction `json:"function"`
}

type chatWireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatWireTool struct {
	Type     string             `json:"type"`
	Function chatWireToolSpecFn `json:"function"`
}

type chatWireToolSpecFn struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type chatCompletionRequest struct {
	Model       string            `json:"model"`
	Messages    []chatWireMessage `json:"messages"`
	Temperature float64           `json:"temperature,omitempty"`
	MaxTokens   int               `json:"max_tokens,omitempty"`
	Stream      bool              `json:"stream"`
	Tools       []chatWireTool    `json:"tools,omitempty"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content   string             `json:"content"`
			ToolCalls []chatWireToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

type chatCompletionChunk struct {
	Choices []struct {
		Delta struct {
			Content   string                  `json:"content"`
			ToolCalls []chatWireToolCallDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

type chatWireToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Chat 发起非流式补全请求。
func (c *OpenAIClient) Chat(ctx context.Context, req ChatRequest) (string, error) {
	payload, err := json.Marshal(c.buildBody(req, false))
	if err != nil {
		return "", fmt.Errorf("llm: marshal request: %w", err)
	}
	httpReq, err := c.newHTTPRequest(ctx, payload)
	if err != nil {
		return "", err
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("llm: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", statusError(resp)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("llm: read response: %w", err)
	}

	var result chatCompletionResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return "", fmt.Errorf("llm: decode response: %w", err)
	}
	if len(result.Choices) == 0 {
		return "", errors.New("llm: response has no choices")
	}
	return result.Choices[0].Message.Content, nil
}

// ChatStream 发起流式补全请求，逐段回调 onDelta，返回完整拼接文本。
func (c *OpenAIClient) ChatStream(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (string, error) {
	payload, err := json.Marshal(c.buildBody(req, true))
	if err != nil {
		return "", fmt.Errorf("llm: marshal request: %w", err)
	}
	httpReq, err := c.newHTTPRequest(ctx, payload)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("llm: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", statusError(resp)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var full strings.Builder
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var chunk chatCompletionChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return "", fmt.Errorf("llm: decode stream chunk: %w", err)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta.Content
		if delta == "" {
			continue
		}
		full.WriteString(delta)
		if onDelta != nil {
			if err := onDelta(delta); err != nil {
				return "", err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("llm: read stream: %w", err)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return full.String(), nil
}

// ChatWithTools 发起支持工具调用的补全请求。
// onDelta 为 nil 时使用非流式请求；非 nil 时使用流式请求并逐段回调文本增量。
func (c *OpenAIClient) ChatWithTools(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error) {
	if onDelta == nil {
		return c.chatWithToolsNonStream(ctx, req)
	}
	return c.chatWithToolsStream(ctx, req, onDelta)
}

func (c *OpenAIClient) chatWithToolsNonStream(ctx context.Context, req ChatRequest) (AssistantTurn, error) {
	payload, err := json.Marshal(c.buildBody(req, false))
	if err != nil {
		return AssistantTurn{}, fmt.Errorf("llm: marshal request: %w", err)
	}
	httpReq, err := c.newHTTPRequest(ctx, payload)
	if err != nil {
		return AssistantTurn{}, err
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return AssistantTurn{}, ctx.Err()
		}
		return AssistantTurn{}, fmt.Errorf("llm: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return AssistantTurn{}, statusError(resp)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return AssistantTurn{}, ctx.Err()
		}
		return AssistantTurn{}, fmt.Errorf("llm: read response: %w", err)
	}
	if ctx.Err() != nil {
		return AssistantTurn{}, ctx.Err()
	}

	var result chatCompletionResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return AssistantTurn{}, fmt.Errorf("llm: decode response: %w", err)
	}
	if len(result.Choices) == 0 {
		return AssistantTurn{}, errors.New("llm: response has no choices")
	}
	choice := result.Choices[0]
	turn := AssistantTurn{
		Content:      choice.Message.Content,
		FinishReason: choice.FinishReason,
	}
	if len(choice.Message.ToolCalls) > 0 {
		turn.ToolCalls = make([]ToolCall, 0, len(choice.Message.ToolCalls))
		for _, tc := range choice.Message.ToolCalls {
			turn.ToolCalls = append(turn.ToolCalls, ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
	}
	return turn, nil
}

func (c *OpenAIClient) chatWithToolsStream(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error) {
	payload, err := json.Marshal(c.buildBody(req, true))
	if err != nil {
		return AssistantTurn{}, fmt.Errorf("llm: marshal request: %w", err)
	}
	httpReq, err := c.newHTTPRequest(ctx, payload)
	if err != nil {
		return AssistantTurn{}, err
	}
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return AssistantTurn{}, ctx.Err()
		}
		return AssistantTurn{}, fmt.Errorf("llm: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return AssistantTurn{}, statusError(resp)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	type toolCallAgg struct {
		id        strings.Builder
		name      strings.Builder
		arguments strings.Builder
	}
	aggs := make(map[int]*toolCallAgg)
	var full strings.Builder
	finishReason := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var chunk chatCompletionChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return AssistantTurn{}, fmt.Errorf("llm: decode stream chunk: %w", err)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != "" {
			finishReason = choice.FinishReason
		}
		if delta := choice.Delta.Content; delta != "" {
			full.WriteString(delta)
			if err := onDelta(delta); err != nil {
				return AssistantTurn{}, err
			}
		}
		for _, tc := range choice.Delta.ToolCalls {
			agg := aggs[tc.Index]
			if agg == nil {
				agg = &toolCallAgg{}
				aggs[tc.Index] = agg
			}
			if tc.ID != "" {
				agg.id.WriteString(tc.ID)
			}
			if tc.Function.Name != "" {
				agg.name.WriteString(tc.Function.Name)
			}
			if tc.Function.Arguments != "" {
				agg.arguments.WriteString(tc.Function.Arguments)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return AssistantTurn{}, ctx.Err()
		}
		return AssistantTurn{}, fmt.Errorf("llm: read stream: %w", err)
	}
	if ctx.Err() != nil {
		return AssistantTurn{}, ctx.Err()
	}

	turn := AssistantTurn{
		Content:      full.String(),
		FinishReason: finishReason,
	}
	if len(aggs) > 0 {
		indices := make([]int, 0, len(aggs))
		for idx := range aggs {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		turn.ToolCalls = make([]ToolCall, 0, len(indices))
		for _, idx := range indices {
			agg := aggs[idx]
			turn.ToolCalls = append(turn.ToolCalls, ToolCall{
				ID:        agg.id.String(),
				Name:      agg.name.String(),
				Arguments: agg.arguments.String(),
			})
		}
	}
	return turn, nil
}

func (c *OpenAIClient) buildBody(req ChatRequest, stream bool) chatCompletionRequest {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.model
	}
	msgs := make([]chatWireMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, toWireMessage(m))
	}
	var wireTools []chatWireTool
	if len(req.Tools) > 0 {
		wireTools = make([]chatWireTool, 0, len(req.Tools))
		for _, spec := range req.Tools {
			wireTools = append(wireTools, chatWireTool{
				Type: "function",
				Function: chatWireToolSpecFn{
					Name:        spec.Name,
					Description: spec.Description,
					Parameters:  spec.Parameters,
				},
			})
		}
	}
	return chatCompletionRequest{
		Model:       model,
		Messages:    msgs,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Stream:      stream,
		Tools:       wireTools,
	}
}

func toWireMessage(m Message) chatWireMessage {
	wire := chatWireMessage{Role: m.Role, Content: m.Content}
	if len(m.ToolCalls) > 0 {
		wire.ToolCalls = make([]chatWireToolCall, 0, len(m.ToolCalls))
		for _, tc := range m.ToolCalls {
			wire.ToolCalls = append(wire.ToolCalls, chatWireToolCall{
				ID:       tc.ID,
				Type:     "function",
				Function: chatWireFunction{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
	}
	if m.ToolCallID != "" {
		wire.ToolCallID = m.ToolCallID
	}
	return wire
}

func (c *OpenAIClient) newHTTPRequest(ctx context.Context, payload []byte) (*http.Request, error) {
	if c.baseURL == "" {
		return nil, errors.New("llm: base URL is empty")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("llm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	return httpReq, nil
}

func statusError(resp *http.Response) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	snippet = bytes.TrimSpace(snippet)
	if len(snippet) == 0 {
		return fmt.Errorf("llm: request failed with status %d", resp.StatusCode)
	}
	return fmt.Errorf("llm: request failed with status %d: %s", resp.StatusCode, string(snippet))
}
