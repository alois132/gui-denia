package tools

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"denia/internal/host"
)

var shotLineRe = regexp.MustCompile(`\[screenshot\]\s+(\S+)`)

func TestObserveWithScreenshot(t *testing.T) {
	h := host.NewMock()
	reg := NewRegistry()
	if err := NewComputer(h).Register(reg); err != nil {
		t.Fatal(err)
	}

	out, err := reg.Call(context.Background(), "computer_observe",
		json.RawMessage(`{"screenshot":true}`))
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	m := shotLineRe.FindStringSubmatch(out)
	if len(m) != 2 {
		t.Fatalf("结果里应该有截图标记，实际:\n%s", out)
	}
	st, err := os.Stat(m[1])
	if err != nil {
		t.Fatalf("截图文件不存在: %v", err)
	}
	if st.Size() < 100 {
		t.Fatalf("截图太小，可能是空文件: %d", st.Size())
	}
}

func TestObserveWithoutScreenshot(t *testing.T) {
	h := host.NewMock()
	reg := NewRegistry()
	if err := NewComputer(h).Register(reg); err != nil {
		t.Fatal(err)
	}
	out, err := reg.Call(context.Background(), "computer_observe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if shotLineRe.MatchString(out) {
		t.Fatalf("没要求截图时不该有截图: %s", out)
	}
}

func TestClickByIndexMatchesObservedTree(t *testing.T) {
	h := host.NewMock()
	comp := NewComputer(h)
	reg := NewRegistry()
	if err := comp.Register(reg); err != nil {
		t.Fatal(err)
	}

	obsText, err := reg.Call(context.Background(), "computer_observe",
		json.RawMessage(`{"app":"com.apple.calculator"}`))
	if err != nil {
		t.Fatal(err)
	}

	idx := -1
	for _, line := range strings.Split(obsText, "\n") {
		if m := buttonOneRe.FindStringSubmatch(line); len(m) == 2 {
			idx, _ = strconv.Atoi(m[1])
			break
		}
	}
	if idx < 0 {
		t.Fatalf("没找到按钮 \"1\"，观察结果:\n%s", obsText)
	}
	if _, err := reg.Call(context.Background(), "computer_click",
		json.RawMessage(`{"index":`+strconv.Itoa(idx)+`}`)); err != nil {
		t.Fatalf("点击失败: %v", err)
	}
}

var buttonOneRe = regexp.MustCompile(`\[(\d+)\] (?:AX)?Button "1"`)
