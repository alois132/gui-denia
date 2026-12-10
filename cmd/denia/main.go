// Command denia 是一个最小可跑的 PC 客户端 Agent 骨架。
//
//	go run ./cmd/denia                 # mock 模型 + mock 电脑，零配置
//	DENIA_API_KEY=xxx go run ./cmd/denia -model ep-xxxx
//
// 分层：模型只负责决策，工具层负责观察/动作，动作失败带稳定错误码，
// 上层据此重新观察或放弃。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"denia/internal/config"
	"denia/internal/host"
	"denia/internal/llm"
	"denia/internal/mcp"
	"denia/internal/obs"
	"denia/internal/server"
	"denia/internal/store"
	"denia/internal/tools"
)

type mcpConfig struct {
	Servers map[string]struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	} `json:"mcpServers"`
}

func main() {
	// 先定位配置文件，再让 flag 的默认值来自"环境变量 > 配置文件 > 内置默认"
	cfgPath := prescanConfigPath()
	cfg, cfgFound, cfgErr := config.Load(cfgPath)
	if cfgErr != nil {
		log.Printf("%v", cfgErr)
	}

	var (
		addr          = flag.String("addr", pick("DENIA_ADDR", cfg.Addr, "127.0.0.1:8770"), "本地监听地址")
		useMock       = flag.Bool("mock", false, "强制使用 mock 模型（不联网）")
		baseURL       = flag.String("base-url", pick("DENIA_BASE_URL", cfg.BaseURL, ""), "OpenAI 兼容 base url")
		apiKey        = flag.String("api-key", pick("DENIA_API_KEY", cfg.APIKey, ""), "API key（建议只放配置文件或环境变量）")
		model         = flag.String("model", pick("DENIA_MODEL", cfg.Model, ""), "模型名/接入点 ID")
		mcpConfigPath = flag.String("mcp-config", pick("DENIA_MCP_CONFIG", cfg.MCPServers, defaultMCPConfig()), "MCP server 配置文件（JSON）")
		hostMode      = flag.String("host", pick("DENIA_HOST", cfg.Host, "mock"), "被操作端：mock | macos")
		helperPath    = flag.String("helper", pick("DENIA_HELPER", cfg.Helper, ""), "axhelper 路径（默认自动查找 ./bin/axhelper）")
		probe         = flag.Bool("probe", false, "只做一次观察并打印后退出（验证权限与链路）")
		dryRun        = flag.Bool("dry-run", cfg.DryRun, "只观察不操作：拦截点击/输入/按键/滚动")
		dataDir       = flag.String("data-dir", pick("DENIA_DATA_DIR", cfg.DataDir, defaultDataDir()), "会话持久化目录（空字符串表示不落盘）")
		configPath    = flag.String("config", cfgPath, "配置文件路径")
		logFile       = flag.String("log-file", pick("DENIA_LOG_FILE", cfg.LogFile, defaultLogPath()), "日志文件（空字符串表示只打终端）")
		saveConfig    = flag.Bool("save-config", false, "把当前参数写入配置文件后退出")
	)
	flag.Parse()

	if *logFile != "" {
		if err := os.MkdirAll(filepath.Dir(*logFile), 0o700); err == nil {
			if f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				log.SetOutput(io.MultiWriter(os.Stderr, f))
				log.Printf("日志：%s", *logFile)
			} else {
				log.Printf("日志文件不可写（%v），只输出到终端", err)
			}
		}
	}

	if cfgFound {
		log.Printf("配置：%s", cfgPath)
	} else if cfgPath != "" {
		log.Printf("配置：%s（还没有，可先跑一次 -save-config）", cfgPath)
	}

	if *saveConfig {
		err := config.Save(*configPath, config.Config{
			BaseURL: *baseURL, APIKey: *apiKey, Model: *model,
			Host: *hostMode, Helper: *helperPath, DataDir: *dataDir,
			Addr: *addr, DryRun: *dryRun, MCPServers: *mcpConfigPath, LogFile: *logFile,
		})
		if err != nil {
			log.Fatalf("写配置失败: %v", err)
		}
		log.Printf("已写入 %s（权限 0600）", *configPath)
		return
	}

	// 统一的 provider 构建逻辑：mock 还是真模型，只取决于 key+model
	buildProvider := func(c config.Config) (llm.Provider, error) {
		if c.APIKey == "" || c.Model == "" {
			return llm.NewMock(), nil
		}
		base := strings.TrimSpace(c.BaseURL)
		if base == "" {
			return nil, fmt.Errorf("还没有配置接口地址（base_url）")
		}
		return llm.NewOpenAI(base, c.APIKey, c.Model), nil
	}

	// 1) 模型：没有 key/model 就进 mock，保证开箱即跑
	var provider llm.Provider
	if *useMock || *apiKey == "" || *model == "" {
		provider = llm.NewMock()
		log.Printf("模型：mock（没有可用的 API Key 或模型名）")
		log.Printf("  → 想用真模型：在 %s 里填 base_url / api_key / model", *configPath)
		log.Printf("    或者设置环境变量 DENIA_BASE_URL / DENIA_API_KEY / DENIA_MODEL")
	} else {
		provider = llm.NewOpenAI(*baseURL, *apiKey, *model)
		log.Printf("模型：%s @ %s", *model, *baseURL)
	}

	// 2) 被操作端：mock 计算器，或真实 macOS（Swift helper + AX）
	var h host.Host = host.NewMock()
	switch *hostMode {
	case "macos":
		path := *helperPath
		if path == "" {
			path = findHelper()
		}
		if path == "" {
			log.Printf("找不到 axhelper，先执行 make helper；本次回退到 mock")
			break
		}
		m, err := host.StartMacOS(path)
		if err != nil {
			log.Printf("启动 axhelper 失败：%v；回退到 mock", err)
			break
		}
		defer m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		axTrusted, screenTrusted, perr := m.Ping(ctx)
		cancel()
		if perr != nil {
			log.Printf("axhelper 探测失败：%v", perr)
		} else if !axTrusted {
			log.Printf("⚠️ 未获得辅助功能权限：系统设置 → 隐私与安全性 → 辅助功能，" +
				"把运行本程序的终端（或打包后的 App）加进去，然后重启本程序")
		} else if !screenTrusted {
			log.Printf("提示：未获得屏幕录制权限，截图/画面观察会不可用（文本观察不受影响）")
		}
		h = m
	default:
		if *hostMode != "mock" {
			log.Printf("未知的 -host=%q，使用 mock", *hostMode)
		}
	}
	if *dryRun {
		h = &host.DryRun{Inner: h}
		log.Printf("dry-run 已开启：只观察，不点击不输入")
	}
	log.Printf("被操作端：%s", h.Name())

	// 2.5) 探针模式：不启服务，只打一次观察，方便排查权限
	if *probe {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if apps, err := h.ListApps(ctx); err == nil {
			fmt.Printf("可操作应用 %d 个\n", len(apps))
		}
		o, err := h.Observe(ctx, "")
		if err != nil {
			log.Fatalf("observe 失败：%v", err)
		}
		fmt.Println(obs.Render(o))
		return
	}

	// 3) MCP：按配置启动本地 server，把工具挂进同一张注册表
	clients := startMCP(*mcpConfigPath)
	defer func() {
		for _, c := range clients {
			_ = c.client.Close()
		}
	}()

	extra := func(r *tools.Registry) error {
		for _, c := range clients {
			n, err := tools.RegisterMCP(r, c.name, c.client, c.tools)
			if err != nil {
				return err
			}
			log.Printf("MCP %s：注册 %d 个工具", c.name, n)
		}
		return nil
	}

	// 4) 本地服务
	var st *store.Store
	if *dataDir != "" {
		if opened, err := store.Open(*dataDir); err != nil {
			log.Printf("会话目录不可用（%v），本次不落盘", err)
		} else {
			st = opened
			log.Printf("会话目录：%s", *dataDir)
		}
	}

	var shotDirs []string
	if sd, ok := h.(host.ShotDirProvider); ok {
		shotDirs = append(shotDirs, sd.ShotsDir())
	}

	// 前端"模型配置"面板写回的运行时配置
	effective := config.Config{
		BaseURL: *baseURL, APIKey: *apiKey, Model: *model,
		Host: *hostMode, Helper: *helperPath, DataDir: *dataDir,
		Addr: *addr, DryRun: *dryRun, MCPServers: *mcpConfigPath, LogFile: *logFile,
	}

	srv := server.New(server.Options{
		Provider:      provider,
		Host:          h,
		Model:         displayModel(provider, *model),
		ExtraTools:    extra,
		ShotDirs:      shotDirs,
		Store:         st,
		ConfigPath:    *configPath,
		Config:        effective,
		BuildProvider: buildProvider,
	})

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("打开 http://%s", *addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

type mcpHandle struct {
	name   string
	client *mcp.Client
	tools  []mcp.ToolInfo
}

func startMCP(path string) []mcpHandle {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("读取 MCP 配置失败：%v", err)
		}
		return nil
	}
	var cfg mcpConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		log.Printf("解析 MCP 配置失败：%v", err)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var out []mcpHandle
	for name, s := range cfg.Servers {
		client, err := mcp.Start(ctx, name, mcp.Config{Command: s.Command, Args: s.Args, Env: s.Env})
		if err != nil {
			log.Printf("启动 MCP %s 失败：%v", name, err)
			continue
		}
		list, err := client.ListTools(ctx)
		if err != nil {
			log.Printf("MCP %s tools/list 失败：%v", name, err)
			_ = client.Close()
			continue
		}
		out = append(out, mcpHandle{name: name, client: client, tools: list})
	}
	return out
}

// pick 实现"环境变量 > 配置文件 > 默认值"的优先级。
func pick(envKey, cfgVal, def string) string {
	if envKey != "" {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(cfgVal); v != "" {
		return v
	}
	return def
}

// prescanConfigPath 在 flag.Parse 之前把 -config 捞出来，因为它的值会决定其它 flag 的默认值。
func prescanConfigPath() string {
	for i, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-config=") {
			return strings.TrimPrefix(a, "-config=")
		}
		if a == "-config" && i+2 < len(os.Args) {
			return os.Args[i+2]
		}
	}
	if v := strings.TrimSpace(os.Getenv("DENIA_CONFIG")); v != "" {
		return v
	}
	return config.DefaultPath()
}

func defaultLogPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Logs", "denia.log")
}

func defaultDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "denia", "sessions")
}

func defaultMCPConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "denia", "mcp.json")
}

// findHelper 依次在 ./bin、可执行文件同级 bin、PATH 里找 axhelper。
func findHelper() string {
	candidates := []string{"bin/axhelper"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "bin", "axhelper"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath("axhelper"); err == nil {
		return p
	}
	return ""
}

func displayModel(p llm.Provider, model string) string {
	if model != "" {
		return model
	}
	return p.Name()
}
