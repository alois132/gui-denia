// Package host 定义"操作这台电脑"的抽象。
//
// 设计要点：
//  1. 观察结果是一棵带编号的元素树，编号只在本次观察内有效；
//  2. 动作只吃「元素编号」或「归一化坐标（0-1000）」，不吃屏幕像素；
//  3. 所有失败都有稳定的错误码，供上层做恢复决策。
//
// 真实实现（macOS）应当由 Swift helper 提供 AX/CGEvent/ScreenCaptureKit，
// 再通过 JSON-RPC 接到这里；Windows 用 UIAutomation。
package host

import (
	"context"
	"fmt"
)

// Node 是观察树上的一个元素。
type Node struct {
	Index    int
	Role     string // Button / TextField / StaticText / Window / Group ...
	Title    string
	Value    string
	Desc     string
	Enabled  bool
	Focused  bool
	Actions  []string
	Children []*Node
}

// Observation 是一次观察的快照。
type Observation struct {
	Seq    int // 观察序号：动作必须带上它，防止用过期编号操作
	App    string
	PID    int
	Window string
	Root   *Node

	index map[int]*Node
}

// NewObservation 给树分配编号（DFS 前序），并建立编号索引。
func NewObservation(seq int, app string, pid int, window string, root *Node) *Observation {
	o := &Observation{Seq: seq, App: app, PID: pid, Window: window, Root: root, index: map[int]*Node{}}
	next := 1
	var walk func(n *Node)
	walk = func(n *Node) {
		n.Index = next
		o.index[next] = n
		next++
		for _, c := range n.Children {
			walk(c)
		}
	}
	if root != nil {
		walk(root)
	}
	return o
}

// Lookup 按编号取元素。
func (o *Observation) Lookup(i int) (*Node, bool) {
	n, ok := o.index[i]
	return n, ok
}

// Point 是归一化坐标：以窗口截图为基准，每轴 0-1000。
type Point struct {
	X int
	Y int
}

// Target 指明动作目标：要么是元素编号，要么是一个点。
type Target struct {
	Seq   int // 目标编号所属的观察序号
	Index int
	Point *Point
}

// AppInfo 是一个应用（可能是运行中的，也可能是已安装未运行的）。
type AppInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Path    string   `json:"path,omitempty"`
	Running bool     `json:"running"`
	Windows int      `json:"windows"`
}

// Host 是"被操作的那台电脑"。
type Host interface {
	Name() string
	Observe(ctx context.Context, app string) (*Observation, error)
	Click(ctx context.Context, t Target) error
	TypeText(ctx context.Context, text string) error
	PressKey(ctx context.Context, key string) error
	Scroll(ctx context.Context, t Target, direction string, distance int) error
	Launch(ctx context.Context, app string) error
	ListApps(ctx context.Context) ([]AppInfo, error)
	// FindApps 在"已安装"的应用里搜索（支持中英文名、bundle id 片段）。
	FindApps(ctx context.Context, query string) ([]AppInfo, error)
	// Capture 截当前窗口，返回本地图片路径（png/jpg）。
	Capture(ctx context.Context) (string, error)
}

// ShotDirProvider 暴露截图目录，供本地 HTTP 服务只读地展示图片。
type ShotDirProvider interface {
	ShotsDir() string
}

// 稳定错误码：上层据此决定"重新观察"还是"放弃"。
const (
	CodeStaleObservation = "STALE_OBSERVATION"
	CodeElementNotFound  = "ELEMENT_NOT_FOUND"
	CodeNotActionable    = "ELEMENT_NOT_ACTIONABLE"
	CodeAppNotSurface    = "APP_NOT_SURFACE"
	CodeUnsupported      = "UNSUPPORTED_CAPABILITY"
	CodeBadArgument      = "INVALID_ARGUMENT"
	CodeDryRun           = "DRY_RUN"
)

// Error 是带错误码的错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errorf 构造带错误码的错误。
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
