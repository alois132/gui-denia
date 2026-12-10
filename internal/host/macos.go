package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// MacOS 通过子进程 axhelper（Swift）操作真实屏幕。
//
// 为什么不用 cgo 直接调 AX：AXUIElement 的 CF 内存管理、非线程安全、
// 以及 TCC 权限都要求「签名过的 App」。把它隔离成一个小 helper，
// Go 侧只处理 JSON，跨平台与可测试性都更好。
type MacOS struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan []byte
	errb  *bytes.Buffer

	mu       sync.Mutex
	shotsDir string
}

type axRequest struct {
	Op         string `json:"op"`
	App        string `json:"app,omitempty"`
	Seq        int    `json:"seq,omitempty"`
	Index      int    `json:"index,omitempty"`
	X          *int   `json:"x,omitempty"`
	Y          *int   `json:"y,omitempty"`
	Text       string `json:"text,omitempty"`
	Key        string `json:"key,omitempty"`
	Direction  string `json:"direction,omitempty"`
	Distance   int    `json:"distance,omitempty"`
	Path       string `json:"path,omitempty"`
	ClickCount int    `json:"click_count,omitempty"`
}

type axResponse struct {
	OK      bool            `json:"ok"`
	Result  json.RawMessage `json:"result"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

type axNode struct {
	Index    int      `json:"index"`
	Role     string   `json:"role"`
	Title    string   `json:"title"`
	Value    string   `json:"value"`
	Desc     string   `json:"desc"`
	Enabled  bool     `json:"enabled"`
	Focused  bool     `json:"focused"`
	Actions  []string `json:"actions"`
	Children []axNode `json:"children"`
}

type axObserve struct {
	Seq    int    `json:"seq"`
	App    string `json:"app"`
	PID    int    `json:"pid"`
	Window string `json:"window"`
	Tree   axNode `json:"tree"`
}

type axApp struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
	Path    string   `json:"path"`
	Running bool     `json:"running"`
	Windows int      `json:"windows"`
}

// StartMacOS 启动 helper 进程。
func StartMacOS(helperPath string) (*MacOS, error) {
	cmd := exec.Command(helperPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errb := &bytes.Buffer{}
	cmd.Stderr = errb

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 axhelper 失败（%s）：%w", helperPath, err)
	}

	shotsDir, err := os.MkdirTemp("", "denia-shots-")
	if err != nil {
		shotsDir = os.TempDir()
	}
	m := &MacOS{cmd: cmd, stdin: stdin, lines: make(chan []byte, 8), errb: errb, shotsDir: shotsDir}
	go func() {
		defer close(m.lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			m.lines <- append([]byte(nil), line...)
		}
	}()
	return m, nil
}

func (m *MacOS) Name() string { return "macos(axhelper)" }

func (m *MacOS) call(ctx context.Context, req axRequest) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := m.stdin.Write(append(b, '\n')); err != nil {
		return nil, fmt.Errorf("axhelper 已退出：%w", err)
	}

	select {
	case line, ok := <-m.lines:
		if !ok {
			return nil, fmt.Errorf("axhelper 无响应：%s", m.stderrTail())
		}
		var resp axResponse
		if err := json.Unmarshal(line, &resp); err != nil {
			return nil, fmt.Errorf("axhelper 返回非法 JSON: %s", string(line[:min(len(line), 200)]))
		}
		if !resp.OK {
			return nil, &Error{Code: resp.Code, Message: resp.Message}
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *MacOS) stderrTail() string {
	s := m.errb.String()
	if len(s) > 600 {
		s = s[len(s)-600:]
	}
	return s
}

// Ping 检查版本与权限状态。
func (m *MacOS) Ping(ctx context.Context) (axTrusted, screenTrusted bool, err error) {
	raw, err := m.call(ctx, axRequest{Op: "ping"})
	if err != nil {
		return false, false, err
	}
	var out struct {
		AXTrusted     bool `json:"ax_trusted"`
		ScreenTrusted bool `json:"screen_trusted"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, false, err
	}
	return out.AXTrusted, out.ScreenTrusted, nil
}

// PromptPermission 弹出系统授权提示。
func (m *MacOS) PromptPermission(ctx context.Context) error {
	_, err := m.call(ctx, axRequest{Op: "prompt_permission"})
	return err
}

func (m *MacOS) ListApps(ctx context.Context) ([]AppInfo, error) {
	raw, err := m.call(ctx, axRequest{Op: "list_apps"})
	if err != nil {
		return nil, err
	}
	var out struct {
		Apps []axApp `json:"apps"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	apps := make([]AppInfo, 0, len(out.Apps))
	for _, a := range out.Apps {
		apps = append(apps, AppInfo{
			ID: a.ID, Name: a.Name, Aliases: a.Aliases,
			Path: a.Path, Running: a.Running, Windows: a.Windows,
		})
	}
	return apps, nil
}

// FindApps 在已安装应用里搜索。
func (m *MacOS) FindApps(ctx context.Context, query string) ([]AppInfo, error) {
	raw, err := m.call(ctx, axRequest{Op: "find_app", App: query})
	if err != nil {
		return nil, err
	}
	var out struct {
		Matches []axApp `json:"matches"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	apps := make([]AppInfo, 0, len(out.Matches))
	for _, a := range out.Matches {
		apps = append(apps, AppInfo{
			ID: a.ID, Name: a.Name, Aliases: a.Aliases,
			Path: a.Path, Running: a.Running, Windows: a.Windows,
		})
	}
	return apps, nil
}

// LaunchResult 保留 launch 的附加信息（窗口数/提示）。
func (m *MacOS) LaunchInfo(ctx context.Context, app string) (map[string]any, error) {
	raw, err := m.call(ctx, axRequest{Op: "launch", App: app})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *MacOS) Observe(ctx context.Context, app string) (*Observation, error) {
	raw, err := m.call(ctx, axRequest{Op: "observe", App: app})
	if err != nil {
		return nil, err
	}
	var out axObserve
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	root := toNode(&out.Tree)
	return NewObservation(out.Seq, out.App, out.PID, out.Window, root), nil
}

func toNode(n *axNode) *Node {
	out := &Node{
		Role:    n.Role,
		Title:   n.Title,
		Value:   n.Value,
		Desc:    n.Desc,
		Enabled: n.Enabled,
		Focused: n.Focused,
		Actions: n.Actions,
	}
	for i := range n.Children {
		out.Children = append(out.Children, toNode(&n.Children[i]))
	}
	return out
}

func (m *MacOS) Click(ctx context.Context, t Target) error {
	req := axRequest{Op: "click", Seq: t.Seq, Index: t.Index}
	if t.Point != nil {
		x, y := t.Point.X, t.Point.Y
		req.X, req.Y = &x, &y
	}
	_, err := m.call(ctx, req)
	return err
}

func (m *MacOS) TypeText(ctx context.Context, text string) error {
	_, err := m.call(ctx, axRequest{Op: "type", Text: text})
	return err
}

func (m *MacOS) PressKey(ctx context.Context, key string) error {
	_, err := m.call(ctx, axRequest{Op: "press", Key: key})
	return err
}

func (m *MacOS) Scroll(ctx context.Context, t Target, direction string, distance int) error {
	_, err := m.call(ctx, axRequest{
		Op: "scroll", Seq: t.Seq, Index: t.Index,
		Direction: direction, Distance: distance,
	})
	return err
}

// ShotsDir 返回截图临时目录。
func (m *MacOS) ShotsDir() string { return m.shotsDir }

// Capture 只截当前窗口。
func (m *MacOS) Capture(ctx context.Context) (string, error) {
	path := filepath.Join(m.shotsDir, fmt.Sprintf("shot-%d.png", time.Now().UnixNano()))
	raw, err := m.call(ctx, axRequest{Op: "screenshot", Path: path})
	if err != nil {
		return "", err
	}
	var out struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return out.Path, nil
}

// Launch 实现 Host 接口（只关心成功/失败）。
func (m *MacOS) Launch(ctx context.Context, app string) error {
	_, err := m.LaunchInfo(ctx, app)
	return err
}

// Close 关闭 helper，并清掉本次运行产生的截图。
func (m *MacOS) Close() error {
	if m.shotsDir != "" && strings.HasPrefix(m.shotsDir, os.TempDir()) {
		_ = os.RemoveAll(m.shotsDir)
	}
	_ = m.stdin.Close()
	done := make(chan error, 1)
	go func() { done <- m.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = m.cmd.Process.Kill()
		<-done
	}
	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
