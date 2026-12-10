package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"denia/internal/host"
)

// sparseHost 模拟"自绘界面"：只有一个窗口节点，没有子元素。
type sparseHost struct {
	host.Mock
	shot string
}

func (s *sparseHost) Observe(_ context.Context, app string) (*host.Observation, error) {
	root := &host.Node{Role: "AXWindow", Title: "", Enabled: true}
	return host.NewObservation(1, "com.netease.163music", 1, "", root), nil
}

func (s *sparseHost) Capture(context.Context) (string, error) {
	f, err := os.CreateTemp("", "sparse-*.png")
	if err != nil {
		return "", err
	}
	defer f.Close()
	f.Write([]byte("\x89PNG\r\n\x1a\nfake"))
	return f.Name(), nil
}

func TestSparseTreeAutoScreenshot(t *testing.T) {
	h := &sparseHost{}
	reg := NewRegistry()
	if err := NewComputer(h).Register(reg); err != nil {
		t.Fatal(err)
	}

	out, err := reg.Call(context.Background(), "computer_observe",
		json.RawMessage(`{"app":"com.netease.163music"}`))
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	if !strings.Contains(out, "几乎读不到控件") {
		t.Fatalf("应该提示是自绘界面:\n%s", out)
	}
	if !shotLineRe.MatchString(out) {
		t.Fatalf("应该自动附截图:\n%s", out)
	}
}

// 节点够多时不应该自动截图（省 token）
func TestDenseTreeNoAutoScreenshot(t *testing.T) {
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
		t.Fatalf("元素充足时不该自动截图:\n%s", out)
	}
}
