// Package llm 定义与具体厂商无关的对话模型接口。
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

// Role 是对话角色。
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall 是一次工具调用请求。
type ToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"` // JSON 字符串
}

// Message 是对话中的一条消息。
type Message struct {
	Role Role `json:"role"`
	// Images 是本地图片路径，由 provider 负责编码成 data URL。
	Images     []string   `json:"images,omitempty"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ToolSchema 是暴露给模型的工具定义（JSON Schema）。
type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Sink 接收流式增量：content 是最终回答，thinking 是推理过程（推理模型才有）。
type Sink struct {
	Content  func(string)
	Thinking func(string)
}

// StreamingProvider 是能同时输出"回答"和"思考"的 provider。
// 不支持推理过程的实现只要实现 Provider 即可，Agent 会自动降级。
type StreamingProvider interface {
	ChatStream(ctx context.Context, msgs []Message, tools []ToolSchema, sink Sink) (Message, error)
}

// Provider 是模型provider。
//
// Chat 以流式方式返回：文本增量通过 onToken 回调（可为 nil），
// 最终返回完整 assistant 消息（可能带 ToolCalls）。
type Provider interface {
	Chat(ctx context.Context, msgs []Message, tools []ToolSchema, onToken func(string)) (Message, error)
	// Name 用于界面展示。
	Name() string
}

// ErrNoProvider 在未配置任何 provider 时返回。
var ErrNoProvider = errors.New("no llm provider configured")
