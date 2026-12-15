# agents 开发指南

本目录放「自带工具与策略的 agent」。每个 agent 一个目录，既可以用 CLI 跑，也可以作为 Go 库被其他项目 import。

## 目录结构（新增 agent 照此来）

```
agents/
  README.md                  # 本文件：开发流程与约定
  <name>/                    # 一个 agent 一个目录，kebab-case，如 media-crawler
    agent.json               # 配置：provider、mcpServers、systemPrompt、permissions、maxIterations
    agent.go                 # 可选：库入口（package <name去掉连字符>），导出 New / Options / Agent
    agent_test.go
    tools/                   # 本 agent 的专属工具：MCP server 的**库包**（不能是 package main）
      main.go                #   NewMCPServer(cfg Config) *server.MCPServer，注册全部工具
      config.go              #   Config（数据目录）+ ctx 注入，handler 通过 configFromContext(ctx) 取默认目录
      <tool>.go / <tool>_test.go
    cmd/<name>-mcp/main.go   # stdio 入口：只调 NewMCPServer(DefaultConfig()) + server.ServeStdio
    lessons/                 # 经验库：_general.md（跨站）+ <域名>.md（本站），见下文
    output/                  # 运行产物（不进 git）
    .browser/                # 浏览器持久 profile（不进 git）
    login.sh                 # 可选：需要登录态时的引导脚本
    README.md                # 该 agent 的使用说明
```

## 两种使用方式

**1. CLI（仓库内）**

```bash
go run ./cmd/vortex -config agents/<name>/agent.json
```

必须在仓库根目录运行：`agent.json` 里的 `mcpServers` 用相对路径（`go run ./agents/<name>/cmd/<name>-mcp`），默认目录也是相对路径。

**2. 作为 Go 库（其他项目引入）**

```go
import (
    "github.com/capyflow/vortexagent/agents/media-crawler"
    "github.com/capyflow/vortexagent/llm"
)

p, _ := llm.NewProvider(llm.ProviderConfig{Name: "openai", APIKey: ..., Model: ...})
ag, err := mediacrawler.New(ctx, mediacrawler.Options{
    Provider:   p,
    LessonsDir: "/path/to/my/lessons",   // 空则 agents/media-crawler/lessons
    OutputDir:  "/path/to/my/output",    // 空则 agents/media-crawler/output
    Playwright: &mediacrawler.PlaywrightOptions{ProfileDir: "/path/to/profile"},
})
defer ag.Close()
ans, err := ag.Ask(ctx, session, "去 b 站拉取 10 条跟空气炸锅美食相关的视频")
```

库入口的约定：`//go:embed agent.json` 复用同一份 systemPrompt 与 maxIterations（CLI/库同一条策略，不重复维护）；工具在进程内用 MCP 协议接入（`tools/mcp.ConnectInProcess`），不起子进程；`Options` 覆盖 Provider/目录/轮数/权限/Playwright；`Close()` 释放 MCP 连接。

## 开发流程（checklist）

1. **建目录**：`agents/<name>/`，kebab-case。
2. **写工具（库包）**：`tools/` 声明 `package <tools>`（不能是 `package main`），导出 `NewMCPServer(cfg Config) *server.MCPServer`；全部 handler 用 `withConfig(cfg, handleX)` 包一层，默认目录从 `configFromContext(ctx)` 取（不要写死相对路径常量）。
3. **stdio 入口**：`cmd/<name>-mcp/main.go` 只做 `NewMCPServer(DefaultConfig())` + `server.ServeStdio`。
4. **写 agent.json**：`provider`、`mcpServers`（`command: go`，`args: [run, ./agents/<name>/cmd/<name>-mcp]`）、`systemPrompt`、`permissions`、`maxIterations`（多步任务建议 24+）、`tools.filesystem.root` 指向 `./agents/<name>/output`。
5. **写提示词**：必须包含经验闭环——开局 `recall_lessons(host)`；任务结束把新踩的坑 `remember_lesson`；经验分两层（本站优先、通用兜底）；robots 默认遵守、只有用户明确要求才 `ignoreRobots=true` 并在回答里声明。
6. **经验库**：`lessons/_general.md` 只放跨站方法论（至少两个站点验证过，或属于工具已实现的机制）；站点特有规律放 `lessons/<域名>.md`；不要预填未经实测的猜测。
7. **写库入口（可选但推荐）**：`agent.go` 里 `//go:embed agent.json`，`New(ctx, Options)` 组装 registry + 进程内 MCP + 可选 Playwright + `agent.New`；返回内嵌 `*agent.Agent` 的 `*Agent`，提供 `Close()`。
8. **测试**：工具 handler 直接测（httptest 本地服务，不访问真实网络）；构造器用假 Provider + `Ask` 冒烟 + 重复 `Close`；`go test ./agents/<name>/... -race`。
9. **README**：写清运行方式、工具表、策略、边界与已知限制。
10. **忽略规则**：在根 `.gitignore` 加 `/agents/<name>/output/`、`/agents/<name>/.browser/`。
11. **提交**：`gofmt` / `go vet ./agents/<name>/...` / `go test ./agents/<name>/...` 全绿后再提交，不要把 `.env`、profile、产物带进仓库。

## 约定（重要）

- **工具命名**：MCP 工具在模型侧暴露为 `mcp__<serverName>__<tool>`；`agent.json` 里的 server `name` 决定前缀（如 `media` → `mcp__media__fetch_page`）。
- **默认目录**：`Config{LessonsDir, ImagesDir, VideosDir}` 控制；CLI 用 `DefaultConfig()`（`agents/<name>/...` 相对仓库根），库调用方显式传自己的目录。
- **robots 约定**：所有抓取工具默认检查 robots.txt；只有参数 `ignoreRobots=true` 才跳过，且提示词要求 agent 在回答里说明。
- **媒体下载**：CDN 直链必须按域名带 Referer（抖音 douyin.com、小红书 xiaohongshu.com、B 站 bilibili.com），否则 403——统一走 `refererFor(url)`。
- **经验库**：两层文件、同站点同 title 覆盖旧条目、读改写加互斥锁 + 临时文件 rename 原子替换（MCP 并发调用下不能写坏）。
- **不要做的事**：不要在 `tools/` 里写 `package main`；不要把默认目录写死成依赖调用方 cwd 的奇怪位置；不要解混淆/逆向签名接口/绕验证码；不要把真实抓取产物提交进仓库。

## 参考实现

`media-crawler/` 是完整的参考样例：库包工具集（`tools/` + `cmd/`）、`agent.go` 库入口、`agent.json`、两层经验库（`_general.md` + `xiaohongshu.com.md` / `douyin.com.md` / `bilibili.com.md`）、`README.md`。
