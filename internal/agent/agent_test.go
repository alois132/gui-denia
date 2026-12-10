package agent

import (
	"context"
	"strings"
	"testing"

	"denia/internal/host"
	"denia/internal/llm"
	"denia/internal/tools"
)

// TestAgentLoopWithMock 跑一遍完整循环：
// 观察 → 按编号点击 → 再观察 → 用工具结果回答。
func TestAgentLoopWithMock(t *testing.T) {
	h := host.NewMock()
	reg := tools.NewRegistry()
	if err := tools.NewComputer(h).Register(reg); err != nil {
		t.Fatalf("register: %v", err)
	}

	a := New(llm.NewMock(), reg)

	var (
		msgs      []llm.Message
		toolCalls []string
		tokens    strings.Builder
	)
	err := a.Run(context.Background(), &msgs, "帮我算 12+34", func(ev Event) {
		switch ev.Type {
		case "tool_call":
			toolCalls = append(toolCalls, ev.Name)
		case "token":
			tokens.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(toolCalls) < 2 || toolCalls[0] != "computer_launch" || toolCalls[1] != "computer_observe" {
		t.Fatalf("应该是 launch → observe 开头，实际: %v", toolCalls)
	}
	if !strings.Contains(strings.Join(toolCalls, ","), "computer_click") {
		t.Fatalf("应该有点击动作: %v", toolCalls)
	}
	if got := tokens.String(); !strings.Contains(got, "46") {
		t.Fatalf("最终回答应包含 46，实际: %q", got)
	}
}
