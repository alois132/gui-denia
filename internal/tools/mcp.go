package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"denia/internal/mcp"
)

// RegisterMCP 把一个 MCP server 的工具注册进来，命名规则 mcp_<server>_<tool>，
// 避免不同 server 之间重名冲突。
func RegisterMCP(r *Registry, server string, c *mcp.Client, list []mcp.ToolInfo) (int, error) {
	count := 0
	for _, info := range list {
		name := "mcp_" + sanitize(server) + "_" + sanitize(info.Name)
		desc := info.Description
		if desc == "" {
			desc = info.Name
		}
		desc = fmt.Sprintf("[MCP %s] %s", server, desc)

		schema := info.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}

		toolName := info.Name
		err := r.Add(&Tool{
			Name:        name,
			Description: desc,
			Schema:      schema,
			Run: func(ctx context.Context, args json.RawMessage) (string, error) {
				return c.CallTool(ctx, toolName, args)
			},
		})
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// sanitize 把任意名字收敛成 [a-zA-Z0-9_-]，并限制长度。
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := b.String()
	if out == "" {
		return "x"
	}
	return out
}
