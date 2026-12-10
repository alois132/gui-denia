// Package obs 把观察树压缩成模型能读的文本。
//
// 这一步是整个电脑操作 Agent 的成败关键：屏幕上有几千个元素，
// 全塞给模型既贵又慢。这里做三件事：
//  1. 只保留对操作有意义的字段（角色/标题/值/是否可用/动作）；
//  2. 用「[编号] 缩进」表达层级，模型可以稳定引用；
//  3. 控制总量，超长时截断并明确告知被截断。
package obs

import (
	"fmt"
	"strings"

	"denia/internal/host"
)

// MaxLines 是单次渲染的最大行数。
const MaxLines = 400

// Render 把一次观察渲染成文本。
func Render(o *host.Observation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "app=%s pid=%d window=%q obs=%d\n",
		o.App, o.PID, o.Window, o.Seq)

	if o.Root == nil {
		b.WriteString("(窗口没有可访问的元素)\n")
		return b.String()
	}

	lines := 0
	var walk func(n *host.Node, depth int)
	walk = func(n *host.Node, depth int) {
		if lines >= MaxLines {
			return
		}
		lines++

		// 按钮类元素在真实 App 里常常只有 desc（没有 title），
		// 统一当成"名字"输出，否则模型很难看出这是个数字键。
		label := n.Title
		if label == "" && strings.Contains(n.Role, "Button") {
			label = n.Desc
		}

		attrs := make([]string, 0, 4)
		if label != "" {
			attrs = append(attrs, fmt.Sprintf("%q", label))
		}
		if n.Value != "" {
			attrs = append(attrs, fmt.Sprintf("value=%q", n.Value))
		}
		if n.Desc != "" && n.Desc != label {
			attrs = append(attrs, fmt.Sprintf("desc=%q", n.Desc))
		}
		if !n.Enabled {
			attrs = append(attrs, "disabled")
		}
		if n.Focused {
			attrs = append(attrs, "focused")
		}
		if len(n.Actions) > 0 {
			attrs = append(attrs, "actions="+strings.Join(n.Actions, "|"))
		}

		indent := strings.Repeat("  ", depth)
		fmt.Fprintf(&b, "%s[%d] %s %s\n", indent, n.Index, n.Role, strings.Join(attrs, " "))
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	walk(o.Root, 0)

	if lines >= MaxLines {
		b.WriteString("... (元素过多，已截断；可先用 computer_click 缩小范围或换个窗口)\n")
	}
	return b.String()
}
