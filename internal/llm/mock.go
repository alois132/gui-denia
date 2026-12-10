package llm

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
)

// Mock 是一个脚本化的假模型：不联网也能演示完整的
// 「观察 → 定位 → 动作 → 再观察 → 回答」循环。
//
// 它只会做一件事：把用户话里的算式拆成点击序列，在 mock 计算器上按一遍。
type Mock struct {
	seq atomic.Int64
}

func NewMock() *Mock { return &Mock{} }

func (m *Mock) Name() string { return "mock(scripted)" }

var (
	exprRe   = regexp.MustCompile(`-?\d+(?:\.\d+)?(?:\s*[-+*/]\s*-?\d+(?:\.\d+)?)+`)
	buttonRe = regexp.MustCompile(`\[(\d+)\]\s+(?:AX)?Button\s+(?:"([^"]*)"|desc="([^"]*)")`)
	valueRe  = regexp.MustCompile(`value="([^"]*)"`)
)

func (m *Mock) newID() string {
	return fmt.Sprintf("mock_call_%d", m.seq.Add(1))
}

func (m *Mock) Chat(_ context.Context, msgs []Message, _ []ToolSchema, onToken func(string)) (Message, error) {
	lastUser := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return Message{Role: RoleAssistant, Content: "（mock）先发一句话。"}, nil
	}

	userText := msgs[lastUser].Content
	expr := exprRe.FindString(userText)

	var toolResults []Message
	for _, msg := range msgs[lastUser+1:] {
		if msg.Role == RoleTool {
			toolResults = append(toolResults, msg)
		}
	}

	if expr == "" {
		text := "现在是 mock 模式（没有接真模型）。我只会操作 mock 计算器，" +
			"你可以发：「帮我算 12+34」，我会先观察界面、再点按钮、最后读数。"
		streamOut(text, onToken)
		return Message{Role: RoleAssistant, Content: text}, nil
	}

	clean := strings.ReplaceAll(expr, " ", "")

	observe := func() Message {
		return Message{Role: RoleAssistant, ToolCalls: []ToolCall{{
			ID: m.newID(), Name: "computer_observe", Args: `{"app":"com.apple.calculator"}`,
		}}}
	}

	// 1) 第一步：把计算器拉到前台（真机 / mock 都支持这个动作）
	if len(toolResults) == 0 {
		return Message{Role: RoleAssistant, ToolCalls: []ToolCall{{
			ID: m.newID(), Name: "computer_launch", Args: `{"app":"com.apple.calculator"}`,
		}}}, nil
	}

	last := strings.TrimSpace(toolResults[len(toolResults)-1].Content)

	// 工具报错时直接收尾，别把步数耗光
	if strings.HasPrefix(last, "ERROR") {
		text := "这步没成功：" + last + "\n\n" +
			"常见原因：计算器没启动、或当前进程没有辅助功能权限。可以重试一次，或先手动打开计算器。"
		streamOut(text, onToken)
		return Message{Role: RoleAssistant, Content: text}, nil
	}

	lastIsObs := strings.HasPrefix(last, "app=")

	clicked := false
	for _, r := range toolResults {
		if strings.HasPrefix(r.Content, "已点击") || strings.HasPrefix(r.Content, "已按键") {
			clicked = true
		}
	}

	// 2) 刚做完动作 → 再看一眼结果
	if !lastIsObs {
		return observe(), nil
	}

	// 3) 已经点过一轮并重新观察 → 读结果回答
	if clicked {
		value := "?"
		if v := lastValue(last); v != "" {
			value = v
		}
		text := fmt.Sprintf("%s = %s", clean, value)
		streamOut(text, onToken)
		return Message{Role: RoleAssistant, Content: text}, nil
	}

	// 4) 第一次观察且还没动手 → 按元素编号点一遍
	buttons := map[string]int{}
	for _, mt := range buttonRe.FindAllStringSubmatch(last, -1) {
		var idx int
		fmt.Sscanf(mt[1], "%d", &idx)
		label := mt[2]
		if label == "" {
			label = mt[3]
		}
		buttons[normLabel(label)] = idx
	}
	click := func(idx int) ToolCall {
		return ToolCall{ID: m.newID(), Name: "computer_click",
			Args: fmt.Sprintf(`{"index":%d}`, idx)}
	}
	var calls []ToolCall
	// 先清零，避免计算器里残留上一次的表达式
	if idx, ok := buttons["C"]; ok {
		calls = append(calls, click(idx))
	}
	for _, ch := range clean {
		if idx, ok := buttons[string(ch)]; ok {
			calls = append(calls, click(idx))
		}
	}
	if idx, ok := buttons["="]; ok {
		calls = append(calls, click(idx))
	}
	if len(calls) == 0 {
		text := fmt.Sprintf("在「%s」里没找到需要的按钮（识别到 %d 个）。"+
			"如果这不是计算器，先把它切到前台；或者换一句包含算式的指令。",
			firstLine(last), len(buttons))
		streamOut(text, onToken)
		return Message{Role: RoleAssistant, Content: text}, nil
	}
	return Message{Role: RoleAssistant, ToolCalls: calls}, nil
}

func streamOut(text string, onToken func(string)) {
	if onToken == nil {
		return
	}
	r := []rune(text)
	for i := 0; i < len(r); i += 6 {
		j := i + 6
		if j > len(r) {
			j = len(r)
		}
		onToken(string(r[i:j]))
	}
}

// normLabel 把不同平台的按钮文案归一成同一种语义。
func normLabel(s string) string {
	s = strings.TrimSpace(s)
	switch s {
	case "加", "添加", "add", "Add", "+":
		return "+"
	case "减", "subtract", "Subtract", "-":
		return "-"
	case "乘", "multiply", "Multiply", "*":
		return "*"
	case "除", "divide", "Divide", "/":
		return "/"
	case "等于", "equals", "Equals", "=":
		return "="
	case "点", "小数点", "decimal", ".", "．":
		return "."
	case "全部清除", "clear", "Clear", "C", "AC":
		return "C"
	}
	return s
}

// lastValue 取最后一个 value="..."，因为真实应用里前面的可能是历史记录。
func lastValue(s string) string {
	ms := valueRe.FindAllStringSubmatch(s, -1)
	if len(ms) == 0 {
		return ""
	}
	v := ms[len(ms)-1][1]
	// %q 渲染会把不可见字符写成字面量（反斜杠 + u200e），真实 rune 也要清
	for _, lit := range []string{`\u200e`, `\u200f`, `\u202a`, `\u202c`, `\u2066`, `\u2069`} {
		v = strings.ReplaceAll(v, lit, "")
	}
	v = strings.Map(func(r rune) rune {
		switch r {
		case '\u200e', '\u200f', '\u202a', '\u202c', '\u2066', '\u2069':
			return -1
		}
		return r
	}, v)
	return strings.TrimSpace(v)
}

// firstLine 取观察文本第一行，用于提示。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
