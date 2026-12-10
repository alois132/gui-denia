# Denia

**一个能真正操作 macOS 界面的 AI 客户端骨架。** 读窗口、点按钮、输入文字，失败了能自己退回来重试。

Go 写主进程（agent 循环 / 工具 / 流式接口），Swift 写系统能力（Accessibility + CGEvent），
前端是一个 `go:embed` 进二进制的单页。**零第三方 Go 依赖**。

只做一件事：把「看屏幕 → 决策 → 动手 → 核对」这条闭环跑通，不做文档、会议、IM。

---

## 特性

- **观察**：把 AX 树压成带稳定编号的紧凑文本；自绘界面读不到控件时自动补一张窗口截图
- **动作**：点击 / 输入 / 按键 / 滚动 / 启动应用；坐标统一为窗口内 0–1000，换分辨率不用改逻辑
- **恢复**：稳定错误码（`STALE_OBSERVATION` / `APP_NOT_SURFACE` / `ELEMENT_NOT_FOUND`）+ 元素存活探测
- **模型**：任意 OpenAI 兼容端点，支持流式、`reasoning_content`、图片；界面里可改配置并**热切换**
- **工具**：8 个内置 `computer_*` + MCP 客户端（stdio，工具自动挂进同一张表）
- **界面**：单页零构建，Markdown 渲染、工具轨迹、滚动边缘溶解
- **安全**：`-dry-run` 只观察不动手；API Key 存 `0600` 文件，接口只回脱敏值

## 快速开始

需要 macOS 12+、Go 1.24+、Xcode Command Line Tools。

```bash
git clone <repo> && cd denia
make helper        # 编译 Swift helper（bin/axhelper，约 15s）
make probe         # 只观察一次前台窗口，验证权限与链路
make run-macos     # 启动，浏览器打开 http://127.0.0.1:8770
```

首次运行要在 **系统设置 → 隐私与安全性 → 辅助功能** 里，把运行它的终端（或打包后的 App）加进去。
`make probe` 能打印出元素树就说明通了。

不想给权限也可以先玩 mock 模式（假模型 + 假计算器，不联网）：

```bash
make mock
```

## 配置模型

界面上点右上角 **模型配置**（或 `⌘K`），填 `接口地址 / 模型名 / 密钥`，点**测试连接**再保存。
保存后立即生效，不用重启。

也可以直接写文件：

```bash
mkdir -p ~/.config/denia
cat > ~/.config/denia/config.json <<'EOF'
{
  "base_url": "https://api.openai.com/v1",
  "api_key": "sk-...",
  "model": "gpt-4o-mini"
}
EOF
chmod 600 ~/.config/denia/config.json
```

优先级：**命令行参数 > 环境变量 > 配置文件 > 内置默认**。
临时切换：`DENIA_MODEL=xxx make run-macos`。

## 用法

直接用自然语言说出要做什么，例如：

- 「帮我看看当前浏览器在访问哪个页面」
- 「在计算器里算 12+34」
- 「打开备忘录，写一句今天的待办」

想看它打算怎么做而不真的动手：

```bash
make run-macos ARGS="-dry-run"
```

## 架构

```
     浏览器单页
         │ HTTP / SSE
   Go 主进程（agent 循环 · 工具注册表 · 会话）
         │ stdin/stdout，一行一个 JSON
   axhelper（Swift，约 700 行）
         │ AXUIElement / CGEvent
     真实应用
```

这样切分的原因：macOS 的辅助功能接口全是 ObjC，且权限绑定在签名过的程序上。
把系统调用隔离成小子进程后，Go 侧只处理 JSON，跨平台替换和单元测试都容易。

## 目录

```
cmd/denia/          组装：配置 → 模型 → 被操作端 → MCP → HTTP
internal/agent/     主循环、系统提示、结果截断
internal/llm/       Provider 抽象、OpenAI 兼容流式、mock 模型
internal/tools/     工具注册表、computer_*、MCP 桥接
internal/host/      被操作端抽象 + mock / macOS / dry-run 三种实现
internal/obs/       元素树 → 紧凑文本
internal/mcp/       最小 MCP 客户端（stdio JSON-RPC）
internal/server/    HTTP + SSE + 单页（go:embed）
internal/store/     会话 JSONL 持久化
internal/vision/    截图 → data URL（缩放 + 压缩）
internal/config/    配置文件读写
helper/axhelper.swift   系统能力：观察、点击、输入、截图
```

## 内置工具

| 工具 | 作用 |
|---|---|
| `computer_observe` | 观察窗口，返回带编号的元素树；`screenshot=true` 时附图 |
| `computer_click` | 点元素编号或归一化坐标 |
| `computer_type` | 输入文本（走剪贴板，自动还原） |
| `computer_press` | 按键（return / escape / tab / 方向键…） |
| `computer_scroll` | 滚动 |
| `computer_launch` | 启动或切换应用，支持中文名 |
| `computer_find_app` | 在已安装应用里搜索（找不到时给候选） |
| `computer_list_apps` | 列出正在运行的应用 |

## 设计要点

**编号不是数组下标。** 每个元素按结构路径（父 key + 角色 + 同名兄弟序号 + 标题）哈希成固定编号，
同一个应用生命周期内不变。这样界面局部变化（多一行历史记录、列表刷新）不会让后面的元素全部错位。

**观察要压缩。** 只保留角色 / 标题 / 值 / 可用性 / 动作，超过 400 行截断并告知模型；
单次观察还有 1.5 秒时间预算，避免在 Electron 类应用上枚举到卡死。

**动作要能被解释。** 所有失败都带稳定错误码，模型据此决定"重新观察"还是"放弃"，
而不是猜一句自然语言。

**坐标与截图同一坐标系。** 都是窗口内 0–1000 / 窗口级截图，点哪和看哪永远一致。

## 开发

```bash
make test        # go test ./...
make fmt         # gofmt
make helper      # 重编 Swift helper
make build       # 产出 bin/denia
```

改前端时不用真跑一轮对话：

- `?demo=1` 渲染一段样例对话（含失败态）
- `&open=1` 保持工具轨迹展开
- `&scroll=140` 定位滚动位置

日志在 `~/Library/Logs/denia.log`，每次工具调用一行（含耗时与错误码）。

## 已知限制

- **自绘界面读不到控件**：部分应用（如某些 Electron 播放器）AX 子节点为空，只能截图 + 坐标点击
- **多窗口应用**：目前取焦点窗口，尚未做窗口选择
- **未签名公证**：直接 `go build` 的二进制无法获得 TCC 权限，需要打包成 `.app` 并签名
- **仅支持 macOS**：`host.Host` 接口已抽象好，Windows 需要另写一份 UIAutomation 实现

## 说明

本项目是一个用于学习「GUI Agent 如何工程化」的骨架：重点在观察表征、动作抽象、失败恢复与
工具编排，而不是 UI 复刻。请仅在你拥有权限的设备和应用上使用。

## License

[MIT](LICENSE) © 2026 aloiswang
