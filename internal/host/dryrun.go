package host

import "context"

// DryRun 包住一个真实 Host，只放行"只读"操作，拦下所有会改动界面的动作。
//
// 用途：接一个新模型时，先把它的计划和工具选择看清楚，再决定要不要真放手。
// observe / list_apps 正常放行（否则模型看不到任何东西），
// launch 也放行（只是把应用叫到前台），click / type / press / scroll 一律拦截。
type DryRun struct {
	Inner Host
}

func (d *DryRun) Name() string { return d.Inner.Name() + "+dry-run" }

func (d *DryRun) Observe(ctx context.Context, app string) (*Observation, error) {
	return d.Inner.Observe(ctx, app)
}

func (d *DryRun) ListApps(ctx context.Context) ([]AppInfo, error) {
	return d.Inner.ListApps(ctx)
}

// Capture 是只读操作，放行。
func (d *DryRun) Capture(ctx context.Context) (string, error) {
	return d.Inner.Capture(ctx)
}

func (d *DryRun) FindApps(ctx context.Context, query string) ([]AppInfo, error) {
	return d.Inner.FindApps(ctx, query)
}

func (d *DryRun) Launch(ctx context.Context, app string) error {
	return d.Inner.Launch(ctx, app)
}

func (d *DryRun) Click(_ context.Context, t Target) error {
	return Errorf(CodeDryRun, "dry-run 模式拦截了点击（目标 %s）；如需真实执行请去掉 -dry-run", targetDesc(t))
}

func (d *DryRun) TypeText(_ context.Context, text string) error {
	return Errorf(CodeDryRun, "dry-run 模式拦截了输入（%d 字符）", len([]rune(text)))
}

func (d *DryRun) PressKey(_ context.Context, key string) error {
	return Errorf(CodeDryRun, "dry-run 模式拦截了按键 %q", key)
}

func (d *DryRun) Scroll(_ context.Context, t Target, dir string, n int) error {
	return Errorf(CodeDryRun, "dry-run 模式拦截了滚动（%s %d）", dir, n)
}

func targetDesc(t Target) string {
	if t.Point != nil {
		return "坐标"
	}
	return "元素编号"
}
