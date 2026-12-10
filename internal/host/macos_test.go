package host

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestParseObserveResult 校验 helper JSON → 观察树的解析与编号。
func TestParseObserveResult(t *testing.T) {
	raw := []byte(`{
	  "seq": 7, "app": "com.apple.TextEdit", "pid": 123, "window": "未命名",
	  "tree": {
	    "index": 1, "role": "AXWindow", "title": "未命名", "enabled": true, "actions": ["AXRaise"],
	    "children": [
	      {"index": 2, "role": "AXTextArea", "value": "hello", "enabled": true, "focused": true},
	      {"index": 3, "role": "AXButton", "title": "关闭", "enabled": false, "actions": ["AXPress"]}
	    ]
	  }
	}`)

	var out axObserve
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	obs := NewObservation(out.Seq, out.App, out.PID, out.Window, toNode(&out.Tree))

	if obs.Seq != 7 || obs.App != "com.apple.TextEdit" || obs.Window != "未命名" {
		t.Fatalf("元信息错误: %+v", obs)
	}
	if n, ok := obs.Lookup(2); !ok || n.Value != "hello" || !n.Focused {
		t.Fatalf("编号 2 解析错误: %+v", n)
	}
	if n, ok := obs.Lookup(3); !ok || n.Title != "关闭" || n.Enabled {
		t.Fatalf("编号 3 解析错误: %+v", n)
	}
	if len(obs.Root.Children) != 2 {
		t.Fatalf("子节点数量错误: %d", len(obs.Root.Children))
	}
}

// TestMacOSHelperIntegration 用真实 helper 做只读验证（不点、不打字）。
// 没编译 helper 时自动跳过。
func TestMacOSHelperIntegration(t *testing.T) {
	path := "../../bin/axhelper"
	if _, err := os.Stat(path); err != nil {
		t.Skip("bin/axhelper 不存在，跳过（make helper 后再跑）")
	}

	m, err := StartMacOS(path)
	if err != nil {
		t.Skipf("helper 启动失败: %v", err)
	}
	defer m.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	axTrusted, _, err := m.Ping(ctx)
	if err != nil {
		t.Fatalf("ping: %v", err)
	}
	if !axTrusted {
		t.Skip("当前进程没有辅助功能权限，跳过真实观察")
	}

	apps, err := m.ListApps(ctx)
	if err != nil {
		t.Fatalf("list_apps: %v", err)
	}
	if len(apps) == 0 {
		t.Skip("没有可观察的应用")
	}

	obs, err := m.Observe(ctx, "")
	if err != nil {
		t.Fatalf("observe 前台应用: %v", err)
	}
	if obs.Seq <= 0 || obs.Root == nil {
		t.Fatalf("观察结果异常: %+v", obs)
	}

	text := renderForTest(obs)
	if !strings.Contains(text, "app=") || !strings.Contains(text, "[1]") {
		t.Fatalf("渲染结果不符合预期:\n%s", text)
	}
	t.Logf("观察到 %s 窗口 %q，前几行:\n%s", obs.App, obs.Window, firstLines(text, 6))
}

// 这里刻意不直接用 obs.Render，避免测试包引入 obs 造成循环依赖，
// 只做最小校验。
func renderForTest(o *Observation) string {
	var b strings.Builder
	var walk func(n *Node, depth int)
	walk = func(n *Node, depth int) {
		b.WriteString(strings.Repeat("  ", depth))
		b.WriteString("[")
		b.WriteString(strconv.Itoa(n.Index))
		b.WriteString("] ")
		b.WriteString(n.Role)
		b.WriteString("\n")
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	b.WriteString("app=" + o.App + "\n")
	if o.Root != nil {
		walk(o.Root, 0)
	}
	return b.String()
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
