package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"denia/internal/host"
	"denia/internal/obs"
)

// Computer 把 host 的能力包成模型友好的工具。
//
// 关键约定：
//   - 元素编号只在上一次 computer_observe 内有效；
//   - 每次动作都带上观察序号，序号过期直接返回 STALE_OBSERVATION；
//   - 坐标一律是窗口截图归一化后的 0-1000，不接受屏幕像素。
type Computer struct {
	host host.Host

	lastObs *host.Observation
}

func NewComputer(h host.Host) *Computer { return &Computer{host: h} }

// Register 注册全部电脑操作工具。
func (c *Computer) Register(r *Registry) error {
	defs := []*Tool{
		{
			Name:        "computer_list_apps",
			Description: "列出当前可操作的应用（含窗口数量）。不确定应用标识时先调用它。",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
				apps, err := c.host.ListApps(ctx)
				if err != nil {
					return "", err
				}
				if len(apps) == 0 {
					return "当前没有可操作的应用窗口。", nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "运行中的可操作应用（%d）：\n", len(apps))
				for _, a := range apps {
					fmt.Fprintf(&b, "- %s\t%s\n", a.Name, a.ID)
				}
				return b.String(), nil
			},
		},
		{
			Name: "computer_observe",
			Description: "观察指定应用当前窗口，返回带编号的元素树。编号在同一个应用内保持稳定，" +
				"只有元素消失时才失效。需要看画面（图片控件、自绘界面）时可加 screenshot=true。",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"app":{"type":"string","description":"应用标识，如 com.apple.calculator"},
					"screenshot":{"type":"boolean","description":"是否同时截一张当前窗口的图"},
					"note":{"type":"string","description":"可选备注，仅用于日志"}
				}
			}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					App        string `json:"app"`
					Screenshot bool   `json:"screenshot"`
					Note       string `json:"note"`
				}
				_ = json.Unmarshal(raw, &args)
				o, err := c.host.Observe(ctx, args.App)
				if err != nil {
					return "", err
				}
				c.lastObs = o
				text := obs.Render(o)

				// AX 树稀疏（只有窗口/容器）说明是自绘界面：
				// 光有文本模型没法操作，自动补一张窗口截图，并提示改走坐标点击。
				nodes := countNodes(o.Root)
				sparse := nodes <= 3
				if sparse {
					text += "\n[提示] 这个窗口几乎读不到控件（" + itoa(nodes) +
						" 个节点），属于自绘界面。只能用截图 + 坐标点击：" +
						"坐标是相对窗口的 0-1000，[500,500] 是窗口中心。"
				}

				if args.Screenshot || sparse {
					shot, err := c.host.Capture(ctx)
					if err != nil {
						text += "\n[截图失败] " + err.Error()
					} else {
						text += "\n[screenshot] " + shot
					}
				}
				return text, nil
			},
		},
		{
			Name: "computer_click",
			Description: "点击元素或坐标。优先用元素编号；坐标是窗口截图归一化后的 0-1000。" +
				"编号必须来自最近一次 computer_observe。",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"index":{"type":"integer","description":"元素编号，来自最近一次观察"},
					"x":{"type":"integer","minimum":0,"maximum":1000},
					"y":{"type":"integer","minimum":0,"maximum":1000},
					"click_count":{"type":"integer","minimum":1,"maximum":2,"default":1}
				}
			}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Index *int `json:"index"`
					X     *int `json:"x"`
					Y     *int `json:"y"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return "", host.Errorf(host.CodeBadArgument, "参数不是合法 JSON: %v", err)
				}
				if args.Index == nil && (args.X == nil || args.Y == nil) {
					return "", host.Errorf(host.CodeBadArgument, "需要 index 或 (x,y)")
				}
				t := host.Target{}
				if args.Index != nil {
					t.Index = *args.Index
				} else {
					t.Point = &host.Point{X: *args.X, Y: *args.Y}
				}
				if c.lastObs != nil {
					t.Seq = c.lastObs.Seq
				}
				if err := c.host.Click(ctx, t); err != nil {
					return "", err
				}
				return fmt.Sprintf("已点击 %s。界面可能已变化，需要时可重新观察。", describeTarget(t)), nil
			},
		},
		{
			Name:        "computer_type",
			Description: "向当前焦点输入文本（不会自动选择输入框；必要时先点击目标）。",
			Schema:      json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Text string `json:"text"`
				}
				if err := json.Unmarshal(raw, &args); err != nil || args.Text == "" {
					return "", host.Errorf(host.CodeBadArgument, "text 不能为空")
				}
				if err := c.host.TypeText(ctx, args.Text); err != nil {
					return "", err
				}
				return "已输入文本。", nil
			},
		},
		{
			Name:        "computer_press",
			Description: "按一个按键，例如 return / escape / tab / delete / 数字或字母。",
			Schema:      json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Key string `json:"key"`
				}
				if err := json.Unmarshal(raw, &args); err != nil || args.Key == "" {
					return "", host.Errorf(host.CodeBadArgument, "key 不能为空")
				}
				if err := c.host.PressKey(ctx, args.Key); err != nil {
					return "", err
				}
				return "已按键 " + args.Key + "。", nil
			},
		},
		{
			Name:        "computer_scroll",
			Description: "滚动。可指定元素或坐标作为滚动基准，distance 单位为屏（默认 1）。",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"index":{"type":"integer"},
					"x":{"type":"integer","minimum":0,"maximum":1000},
					"y":{"type":"integer","minimum":0,"maximum":1000},
					"direction":{"type":"string","enum":["up","down","left","right"]},
					"distance":{"type":"integer","minimum":1,"default":1}
				},
				"required":["direction"]
			}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Index     *int   `json:"index"`
					X         *int   `json:"x"`
					Y         *int   `json:"y"`
					Direction string `json:"direction"`
					Distance  *int   `json:"distance"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return "", host.Errorf(host.CodeBadArgument, "参数不是合法 JSON: %v", err)
				}
				t := host.Target{}
				if args.Index != nil {
					t.Index = *args.Index
				} else if args.X != nil && args.Y != nil {
					t.Point = &host.Point{X: *args.X, Y: *args.Y}
				}
				if c.lastObs != nil {
					t.Seq = c.lastObs.Seq
				}
				d := 1
				if args.Distance != nil {
					d = *args.Distance
				}
				if err := c.host.Scroll(ctx, t, args.Direction, d); err != nil {
					return "", err
				}
				return "已滚动。", nil
			},
		},
		{
			Name: "computer_find_app",
			Description: "在**已安装**的应用里搜索（支持中文名、英文名、bundle id 片段）。" +
				"启动不确定的应用前，先用它确认标识，别猜 bundle id。",
			Schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"应用名或 id 片段，如 网易云 / chrome / netease"}},"required":["query"]}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Query string `json:"query"`
				}
				if err := json.Unmarshal(raw, &args); err != nil || args.Query == "" {
					return "", host.Errorf(host.CodeBadArgument, "query 不能为空")
				}
				apps, err := c.host.FindApps(ctx, args.Query)
				if err != nil {
					return "", err
				}
				if len(apps) == 0 {
					return "没有匹配的已安装应用。可以换关键词，或用 computer_list_apps 看正在运行的。", nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "找到 %d 个匹配：\n", len(apps))
				for _, a := range apps {
					state := "未运行"
					if a.Running {
						state = "运行中"
					}
					fmt.Fprintf(&b, "- %s\t%s\t%s\n", a.Name, a.ID, state)
				}
				return b.String(), nil
			},
		},
		{
			Name:        "computer_launch",
			Description: "启动或切换到指定应用。app 可以传 bundle id，也可以直接传应用名（中文也可以）。",
			Schema:      json.RawMessage(`{"type":"object","properties":{"app":{"type":"string"}},"required":["app"]}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					App string `json:"app"`
				}
				if err := json.Unmarshal(raw, &args); err != nil || args.App == "" {
					return "", host.Errorf(host.CodeBadArgument, "app 不能为空")
				}
				if launcher, ok := c.host.(interface {
					LaunchInfo(context.Context, string) (map[string]any, error)
				}); ok {
					info, err := launcher.LaunchInfo(ctx, args.App)
					if err != nil {
						return "", err
					}
					if note, ok := info["note"].(string); ok && note != "" {
						return note, nil
					}
					name := args.App
					if v, ok := info["name"].(string); ok && v != "" {
						name = v
					}
					if n, ok := info["windows"].(float64); ok && n > 0 {
						return fmt.Sprintf("已启动 %s（%d 个窗口）。", name, int(n)), nil
					}
					return "已启动 " + name + "。", nil
				}
				if err := c.host.Launch(ctx, args.App); err != nil {
					return "", err
				}
				return "已切换到 " + args.App + "，建议随后 observe 一次。", nil
			},
		},
	}

	for _, d := range defs {
		if err := r.Add(d); err != nil {
			return err
		}
	}
	return nil
}

func countNodes(n *host.Node) int {
	if n == nil {
		return 0
	}
	c := 1
	for _, ch := range n.Children {
		c += countNodes(ch)
	}
	return c
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func describeTarget(t host.Target) string {
	if t.Point != nil {
		return fmt.Sprintf("坐标(%d,%d)", t.Point.X, t.Point.Y)
	}
	return fmt.Sprintf("元素 #%d", t.Index)
}
