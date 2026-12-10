package host

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Mock 是一个假的"电脑"：里面只有一个计算器。
// 用来在没有 macOS 权限、没有真模型的情况下跑通整条链路。
type Mock struct {
	mu      sync.Mutex
	seq     int
	expr    string
	display string
	last    *Observation
}

func NewMock() *Mock {
	return &Mock{display: "0"}
}

func (m *Mock) Name() string { return "mock(Calculator)" }

func (m *Mock) ListApps(context.Context) ([]AppInfo, error) {
	return []AppInfo{{ID: "com.apple.calculator", Name: "Calculator", Windows: 1}}, nil
}

func (m *Mock) FindApps(_ context.Context, query string) ([]AppInfo, error) {
	q := strings.ToLower(query)
	if q == "" || strings.Contains("calculator计算器", q) || strings.Contains(q, "calc") {
		return []AppInfo{{ID: "com.apple.calculator", Name: "Calculator",
			Aliases: []string{"计算器"}, Running: true, Windows: 1}}, nil
	}
	return nil, nil
}

func (m *Mock) Launch(_ context.Context, app string) error {
	if app != "com.apple.calculator" && app != "Calculator" {
		return Errorf(CodeAppNotSurface, "%q 不存在（mock 环境里只有 Calculator）", app)
	}
	return nil
}

func (m *Mock) Observe(_ context.Context, _ string) (*Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.seq++
	display := m.display
	if m.expr != "" {
		display = m.expr
	}

	buttons := []string{"C", "7", "8", "9", "/", "4", "5", "6", "*", "1", "2", "3", "-", "0", ".", "=", "+"}
	var children []*Node
	children = append(children, &Node{
		Role: "StaticText", Title: "display", Value: display, Enabled: true,
	})
	for _, b := range buttons {
		children = append(children, &Node{
			Role: "Button", Title: b, Enabled: true, Actions: []string{"AXPress"},
		})
	}
	root := &Node{Role: "Window", Title: "Calculator", Enabled: true, Children: children}

	obs := NewObservation(m.seq, "com.apple.calculator", 4242, "Calculator", root)
	m.last = obs
	return obs, nil
}

func (m *Mock) Click(_ context.Context, t Target) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil {
		return Errorf(CodeStaleObservation, "还没有任何观察结果，请先调用 computer_observe")
	}
	if t.Point != nil {
		return Errorf(CodeUnsupported, "mock 环境不支持坐标点击，请用元素编号")
	}
	if t.Seq != m.last.Seq {
		return Errorf(CodeStaleObservation, "编号来自第 %d 次观察，当前是第 %d 次，请重新观察",
			t.Seq, m.last.Seq)
	}
	node, ok := m.last.Lookup(t.Index)
	if !ok {
		return Errorf(CodeElementNotFound, "编号 %d 不在本次观察结果里", t.Index)
	}
	if node.Role != "Button" {
		return Errorf(CodeNotActionable, "元素 #%d 是 %s，不可点击", t.Index, node.Role)
	}

	switch node.Title {
	case "C":
		m.expr = ""
		m.display = "0"
	case "=":
		if m.expr == "" {
			m.display = "0"
			return nil
		}
		v, err := evalExpr(m.expr)
		if err != nil {
			m.display = "Error"
			m.expr = ""
			return nil
		}
		m.display = v
		m.expr = ""
	default:
		m.expr += node.Title
	}
	return nil
}

func (m *Mock) TypeText(_ context.Context, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range text {
		if strings.ContainsRune("0123456789.+-*/", r) {
			m.expr += string(r)
		}
	}
	return nil
}

func (m *Mock) PressKey(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch strings.ToLower(key) {
	case "return", "enter":
		if m.expr != "" {
			if v, err := evalExpr(m.expr); err == nil {
				m.display = v
				m.expr = ""
			}
		}
	case "delete", "backspace":
		if n := len(m.expr); n > 0 {
			m.expr = m.expr[:n-1]
		}
	default:
		if len(key) == 1 && strings.ContainsAny(key, "0123456789.+-*/") {
			m.expr += key
		}
	}
	return nil
}

func (m *Mock) Scroll(context.Context, Target, string, int) error { return nil }

// Capture 生成一张占位图，方便在没有真机的情况下验证"截图通道"。
func (m *Mock) Capture(context.Context) (string, error) {
	dir := filepath.Join(os.TempDir(), "denia-shots-mock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "mock-calculator.png")

	img := image.NewRGBA(image.Rect(0, 0, 460, 816))
	bg := color.RGBA{0x1b, 0x1e, 0x26, 0xff}
	for y := 0; y < 816; y++ {
		for x := 0; x < 460; x++ {
			img.Set(x, y, bg)
		}
	}
	// 画一个"显示屏"和几个"按键"的示意块
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1 && y < 816; y++ {
			for x := x0; x < x1 && x < 460; x++ {
				img.Set(x, y, c)
			}
		}
	}
	fill(20, 40, 440, 200, color.RGBA{0x0e, 0x10, 0x16, 0xff})
	for i := 0; i < 12; i++ {
		cx := 20 + (i%4)*110
		cy := 240 + (i/4)*120
		fill(cx, cy, cx+95, cy+95, color.RGBA{0x2a, 0x2f, 0x3d, 0xff})
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return "", err
	}
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return "", err
	}
	return path, nil
}

// ShotsDir 兼容 ShotDirProvider。
func (m *Mock) ShotsDir() string {
	return filepath.Join(os.TempDir(), "denia-shots-mock")
}

func evalExpr(expr string) (string, error) {
	prec := func(c byte) int {
		switch c {
		case '+', '-':
			return 1
		case '*', '/':
			return 2
		}
		return 0
	}

	var nums []float64
	var ops []byte

	apply := func() bool {
		if len(nums) < 2 || len(ops) == 0 {
			return false
		}
		b := nums[len(nums)-1]
		a := nums[len(nums)-2]
		nums = nums[:len(nums)-2]
		op := ops[len(ops)-1]
		ops = ops[:len(ops)-1]
		var v float64
		switch op {
		case '+':
			v = a + b
		case '-':
			v = a - b
		case '*':
			v = a * b
		case '/':
			if b == 0 {
				return false
			}
			v = a / b
		default:
			return false
		}
		nums = append(nums, v)
		return true
	}

	i := 0
	expectNum := true
	for i < len(expr) {
		c := expr[i]
		if c == ' ' {
			i++
			continue
		}
		if expectNum {
			sign := 1.0
			if c == '-' {
				sign = -1
				i++
			}
			start := i
			for i < len(expr) && (expr[i] >= '0' && expr[i] <= '9' || expr[i] == '.') {
				i++
			}
			if start == i {
				return "", fmt.Errorf("表达式非法: %q", expr)
			}
			f, err := strconv.ParseFloat(expr[start:i], 64)
			if err != nil {
				return "", err
			}
			nums = append(nums, sign*f)
			expectNum = false
			continue
		}
		if prec(c) == 0 {
			return "", fmt.Errorf("不支持的字符 %q", string(c))
		}
		for len(ops) > 0 && prec(ops[len(ops)-1]) >= prec(c) {
			if !apply() {
				return "", fmt.Errorf("表达式非法: %q", expr)
			}
		}
		ops = append(ops, c)
		i++
		expectNum = true
	}
	for len(ops) > 0 {
		if !apply() {
			return "", fmt.Errorf("表达式非法: %q", expr)
		}
	}
	if len(nums) != 1 {
		return "", fmt.Errorf("表达式非法: %q", expr)
	}
	return fmtNum(nums[0]), nil
}

func fmtNum(f float64) string {
	if math.Abs(f-math.Round(f)) < 1e-9 {
		return strconv.FormatInt(int64(math.Round(f)), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
