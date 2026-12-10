// Package tools 是工具注册表：把"模型能调用的动作"和它们的 JSON Schema 收在一起。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"denia/internal/llm"
)

// Tool 是一个可被模型调用的工具。
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Run         func(ctx context.Context, args json.RawMessage) (string, error)
}

// Registry 是工具注册表。
type Registry struct {
	mu     sync.RWMutex
	order  []string
	byName map[string]*Tool
}

func NewRegistry() *Registry {
	return &Registry{byName: map[string]*Tool{}}
}

// Add 注册工具，重名会报错（避免 MCP 工具覆盖内置工具）。
func (r *Registry) Add(t *Tool) error {
	if t == nil || t.Name == "" || t.Run == nil {
		return fmt.Errorf("invalid tool")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byName[t.Name]; exists {
		return fmt.Errorf("tool %q already registered", t.Name)
	}
	r.byName[t.Name] = t
	r.order = append(r.order, t.Name)
	return nil
}

// Schemas 返回给模型看的工具定义。
func (r *Registry) Schemas() []llm.ToolSchema {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]llm.ToolSchema, 0, len(r.order))
	for _, name := range r.order {
		t := r.byName[name]
		out = append(out, llm.ToolSchema{Name: t.Name, Description: t.Description, Parameters: t.Schema})
	}
	return out
}

// Call 执行工具。
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	r.mu.RLock()
	t, ok := r.byName[name]
	r.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("unknown tool %q (available: %v)", name, r.Names())
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return t.Run(ctx, args)
}

// Names 返回所有工具名（排序后，便于界面展示）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := append([]string(nil), r.order...)
	sort.Strings(out)
	return out
}
