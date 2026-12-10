package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"denia/internal/vision"
)

// OpenAI 兼容协议（OpenAI / Ollama / vLLM 及各类兼容网关均可用）。
type OpenAI struct {
	BaseURL string // 例如 https://api.openai.com/v1
	APIKey  string
	Model   string // 例如 ep-2024xxxx 或 gpt-4o-mini
	HTTP    *http.Client
	Temp    float64
}

func NewOpenAI(baseURL, apiKey, model string) *OpenAI {
	return &OpenAI{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTP:    &http.Client{Timeout: 0}, // 流式请求不设总超时，由 ctx 控制
		Temp:    0.3,
	}
}

func (p *OpenAI) Name() string {
	if p.Model != "" {
		return "openai-compatible:" + p.Model
	}
	return "openai-compatible"
}

type oaFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type oaTool struct {
	Type     string        `json:"type"`
	Function oaFunctionDef `json:"function"`
}

type oaToolCall struct {
	Index    int    `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type oaContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url,omitempty"`
}

type oaMessage struct {
	Role             string       `json:"role"`
	Content          any          `json:"content,omitempty"`
	ReasoningContent string       `json:"reasoning_content,omitempty"`
	ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
}

type oaRequest struct {
	Model       string      `json:"model"`
	Messages    []oaMessage `json:"messages"`
	Tools       []oaTool    `json:"tools,omitempty"`
	Stream      bool        `json:"stream"`
	Temperature float64     `json:"temperature,omitempty"`
}

type oaChunk struct {
	Choices []struct {
		Delta struct {
			Content          string       `json:"content"`
			ReasoningContent string       `json:"reasoning_content"`
			ToolCalls        []oaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

type oaResponse struct {
	Choices []struct {
		Message oaMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (p *OpenAI) Chat(ctx context.Context, msgs []Message, toolSchemas []ToolSchema, onToken func(string)) (Message, error) {
	return p.ChatStream(ctx, msgs, toolSchemas, Sink{Content: onToken})
}

// ChatStream 同时输出正文与推理过程（reasoning_content）。
func (p *OpenAI) ChatStream(ctx context.Context, msgs []Message, toolSchemas []ToolSchema, sink Sink) (Message, error) {
	onToken := sink.Content
	onThinking := sink.Thinking

	req := oaRequest{Model: p.Model, Stream: true, Temperature: p.Temp}
	for _, m := range msgs {
		om := oaMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		if len(m.Images) > 0 {
			parts := make([]oaContentPart, 0, len(m.Images)+1)
			if m.Content != "" {
				parts = append(parts, oaContentPart{Type: "text", Text: m.Content})
			}
			for _, p := range m.Images {
				url, err := vision.Encode(p)
				if err != nil {
					continue // 单张图失败不影响整轮对话
				}
				part := oaContentPart{Type: "image_url"}
				part.ImageURL = &struct {
					URL string `json:"url"`
				}{URL: url}
				parts = append(parts, part)
			}
			om.Content = parts
		} else {
			om.Content = m.Content
		}
		for _, tc := range m.ToolCalls {
			var otc oaToolCall
			otc.ID = tc.ID
			otc.Type = "function"
			otc.Function.Name = tc.Name
			otc.Function.Arguments = tc.Args
			om.ToolCalls = append(om.ToolCalls, otc)
		}
		req.Messages = append(req.Messages, om)
	}
	for _, t := range toolSchemas {
		req.Tools = append(req.Tools, oaTool{Type: "function",
			Function: oaFunctionDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters}})
	}

	body, err := json.Marshal(req)
	if err != nil {
		return Message{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Message{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	client := p.HTTP
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return Message{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Message{}, fmt.Errorf("llm http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	// 少数网关忽略 stream=true，直接返回完整 JSON。
	if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "application/json") {
		var out oaResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return Message{}, err
		}
		if out.Error != nil {
			return Message{}, fmt.Errorf("llm error: %s", out.Error.Message)
		}
		if len(out.Choices) == 0 {
			return Message{}, fmt.Errorf("llm returned no choices")
		}
		msg := Message{Role: RoleAssistant, Content: contentString(out.Choices[0].Message.Content)}
		for _, tc := range out.Choices[0].Message.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments})
		}
		if out.Choices[0].Message.ReasoningContent != "" && onThinking != nil {
			onThinking(out.Choices[0].Message.ReasoningContent)
		}
		if onToken != nil && msg.Content != "" {
			onToken(msg.Content)
		}
		return msg, nil
	}

	var content strings.Builder
	calls := map[int]*ToolCall{}
	order := []int{}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var chunk oaChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue // 忽略心跳等非 JSON 行
		}
		if chunk.Error != nil {
			return Message{}, fmt.Errorf("llm error: %s", chunk.Error.Message)
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" && onThinking != nil {
				onThinking(ch.Delta.ReasoningContent)
			}
			if ch.Delta.Content != "" {
				content.WriteString(ch.Delta.Content)
				if onToken != nil {
					onToken(ch.Delta.Content)
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				cur, ok := calls[tc.Index]
				if !ok {
					cur = &ToolCall{}
					calls[tc.Index] = cur
					order = append(order, tc.Index)
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cur.Name += tc.Function.Name
				}
				cur.Args += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return Message{}, err
	}

	msg := Message{Role: RoleAssistant, Content: content.String()}
	for _, idx := range order {
		tc := calls[idx]
		if tc.Name == "" {
			continue
		}
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d", idx)
		}
		if tc.Args == "" {
			tc.Args = "{}"
		}
		msg.ToolCalls = append(msg.ToolCalls, *tc)
	}
	return msg, nil
}

// contentString 兼容 string 与 content parts 两种返回形式。
func contentString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, p := range t {
			if m, ok := p.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	}
	return ""
}
