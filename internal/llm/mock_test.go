package llm

import "testing"

// TestButtonParsing 用真实 macOS 计算器的渲染文本校验按钮识别。
// 注意真实环境里按钮只有 desc，没有 title，运算符还是中文。
func TestButtonParsing(t *testing.T) {
	text := `app=com.apple.calculator pid=83363 window="计算器" obs=1
[1] AXWindow "计算器" actions=AXRaise
  [11] AXButton desc="全部清除" actions=AXPress
  [13] AXButton desc="除" actions=AXPress
  [14] AXButton desc="7" actions=AXPress
  [18] AXButton desc="4" actions=AXPress
  [25] AXButton desc="加" actions=AXPress
  [28] AXButton desc="点" actions=AXPress
  [29] AXButton desc="等于" actions=AXPress
  [31] Button "9" actions=AXPress`

	buttons := map[string]int{}
	for _, mt := range buttonRe.FindAllStringSubmatch(text, -1) {
		var idx int
		_, _ = fmtSscan(mt[1], &idx)
		label := mt[2]
		if label == "" {
			label = mt[3]
		}
		buttons[normLabel(label)] = idx
	}

	want := map[string]int{"C": 11, "/": 13, "7": 14, "4": 18, "+": 25, ".": 28, "=": 29, "9": 31}
	for k, v := range want {
		if buttons[k] != v {
			t.Fatalf("按钮 %q 应该是 %d，实际 %d（全部: %v）", k, v, buttons[k], buttons)
		}
	}
}

func TestNormLabel(t *testing.T) {
	cases := map[string]string{
		"加": "+", "减": "-", "乘": "*", "除": "/",
		"等于": "=", "点": ".", "全部清除": "C",
		"7": "7", "AXPress": "AXPress",
	}
	for in, want := range cases {
		if got := normLabel(in); got != want {
			t.Fatalf("normLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLastValueStripsInvisible(t *testing.T) {
	text := `[7] AXStaticText value="\u200e864,000,000\u200e÷\u200e3,600"
[9] AXStaticText value="\u200e46"`
	if got := lastValue(text); got != "46" {
		t.Fatalf("lastValue = %q, want 46", got)
	}
}

// fmtSscan 是 fmt.Sscanf 的极简替代，避免测试里再引入依赖。
func fmtSscan(s string, out *int) (int, error) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	*out = n
	return 1, nil
}
