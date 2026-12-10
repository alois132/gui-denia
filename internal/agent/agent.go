// Package agent 是主循环：模型决定调用哪个工具，这里负责执行并把结果喂回去。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"denia/internal/host"
	"denia/internal/llm"
	"denia/internal/tools"
)

// Event 是推给界面的增量事件。
type Event struct {
	Type string `json:"type"` // thinking | token | tool_call | tool_result | done | error
	Text string `json:"text,omitempty"`
	Name string `json:"name,omitempty"`
	Args string `json:"args,omitempty"`
	Code string `json:"code,omitempty"`
	OK   bool   `json:"ok"`
}

// Agent 的配置。
type Agent struct {
	Provider     llm.Provider
	Tools        *tools.Registry
	System       string
	MaxSteps     int // 单轮最多几次模型调用
	MaxToolChars int // 单次工具结果喂给模型的最大字符数
}

// New 创建 Agent，并补齐默认值。
func New(p llm.Provider, r *tools.Registry) *Agent {
	return &Agent{
		Provider:     p,
		Tools:        r,
		System:       SystemPrompt,
		MaxSteps:     20,
		MaxToolChars: 8000,
	}
}

// Run 处理一轮用户输入，把过程通过 emit 推给界面。
//
// msgs 由调用方持有（会话历史），本函数会就地追加。
func (a *Agent) Run(ctx context.Context, msgs *[]llm.Message, userText string, emit func(Event)) error {
	if emit == nil {
		emit = func(Event) {}
	}
	if len(*msgs) == 0 {
		*msgs = append(*msgs, llm.Message{Role: llm.RoleSystem, Content: a.System})
	}
	*msgs = append(*msgs, llm.Message{Role: llm.RoleUser, Content: userText})

	for step := 0; step < a.MaxSteps; step++ {
		schemas := a.Tools.Schemas()
		var reply llm.Message
		var err error
		if sp, ok := a.Provider.(llm.StreamingProvider); ok {
			reply, err = sp.ChatStream(ctx, *msgs, schemas, llm.Sink{
				Content:  func(tok string) { emit(Event{Type: "token", Text: tok}) },
				Thinking: func(tok string) { emit(Event{Type: "thinking", Text: tok}) },
			})
		} else {
			reply, err = a.Provider.Chat(ctx, *msgs, schemas, func(tok string) {
				emit(Event{Type: "token", Text: tok})
			})
		}
		if err != nil {
			if ctx.Err() != nil {
				emit(Event{Type: "error", Text: "已取消", Code: "CANCELLED"})
				return ctx.Err()
			}
			emit(Event{Type: "error", Text: err.Error(), Code: "LLM_ERROR"})
			return err
		}

		*msgs = append(*msgs, reply)

		if len(reply.ToolCalls) == 0 {
			emit(Event{Type: "done", OK: true})
			return nil
		}

		for _, call := range reply.ToolCalls {
			emit(Event{Type: "tool_call", Name: call.Name, Args: call.Args})

			started := time.Now()
			result, callErr := a.Tools.Call(ctx, call.Name, json.RawMessage(call.Args))
			code := ""
			ok := callErr == nil
			if callErr != nil {
				code = errorCode(callErr)
				var he *host.Error
				if errors.As(callErr, &he) {
					result = fmt.Sprintf("ERROR %s: %s", he.Code, he.Message)
				} else {
					result = "ERROR: " + callErr.Error()
				}
			}
			log.Printf("[tool] %s %s -> ok=%v code=%s %dms",
				call.Name, oneLine(call.Args, 160), ok, code, time.Since(started).Milliseconds())

			result = truncate(result, a.MaxToolChars)

			*msgs = append(*msgs, llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: call.ID,
				Name:       call.Name,
				Content:    result,
			})
			emit(Event{Type: "tool_result", Name: call.Name, Text: result, Code: code, OK: ok})

			// 观察里带了截图就跟一条带图的消息，让多模态模型真的"看到"界面
			if m := shotRe.FindStringSubmatch(result); len(m) == 2 {
				*msgs = append(*msgs, llm.Message{
					Role:    llm.RoleUser,
					Content: "（这是上一步观察到的窗口截图，用来核对界面）",
					Images:  []string{m[1]},
				})
			}
		}
	}

	err := fmt.Errorf("超过最大步数 %d，已停止", a.MaxSteps)
	emit(Event{Type: "error", Text: err.Error(), Code: "MAX_STEPS"})
	return err
}

var shotRe = regexp.MustCompile(`\[screenshot\]\s+(\S+)`)

// errorCode 提取稳定错误码，供前端配色与模型决策。
func errorCode(err error) string {
	var he *host.Error
	if errors.As(err, &he) {
		return he.Code
	}
	return "TOOL_ERROR"
}

func oneLine(s string, max int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// truncate 做「保留头部 + 明确告知截断」的处理。
// 直接砍掉会让模型误以为界面就这么多内容。
func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") +
		fmt.Sprintf("\n... (结果过长已截断，原始长度 %d 字符；如需细节请缩小观察范围)", len(s))
}
