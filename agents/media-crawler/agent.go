// Package mediacrawler 是「流媒体爬虫机器人」的程序化入口。
//
// 两种用法等价：
//
//   - CLI：go run ./cmd/vortex -config agents/media-crawler/agent.json
//   - 库：import "github.com/capyflow/vortexagent/agents/media-crawler"
//     ag, err := mediacrawler.New(ctx, mediacrawler.Options{Provider: p})
//
// 系统提示词与默认轮数来自同目录的 agent.json（编译时内嵌），保证 CLI 与库
// 两种用法跑的是同一条策略；工具集在进程内以 MCP 协议接入，不起子进程。
package mediacrawler

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/capyflow/vortexagent/agent"
	"github.com/capyflow/vortexagent/agent/sessionstore"
	"github.com/capyflow/vortexagent/ctxengine"
	"github.com/capyflow/vortexagent/llm"
	"github.com/capyflow/vortexagent/tools/mcp"

	crawlertools "github.com/capyflow/vortexagent/agents/media-crawler/tools"
)

//go:embed agent.json
var agentJSON []byte

// agentSpec 是 agent.json 中库模式用得上的字段。
type agentSpec struct {
	SystemPrompt  string `json:"systemPrompt"`
	MaxIterations int    `json:"maxIterations"`
}

// Options 配置流媒体爬虫机器人。
type Options struct {
	// Provider 必填：模型提供方（用 llm.NewProvider 构造）。
	Provider  llm.Provider
	Model     string
	Thinking  bool
	MaxTokens int

	// MaxIterations 单次提问的最大工具调用轮数；0 取 agent.json 的 maxIterations。
	MaxIterations int
	// SystemPrompt 为空时使用 agent.json 内嵌的提示词。
	SystemPrompt string

	// LessonsDir 经验库目录；为空时用 agents/media-crawler/lessons。
	LessonsDir string
	// OutputDir 抓取产物目录；为空时用 agents/media-crawler/output。
	// 图片落在 OutputDir/images，视频落在 OutputDir/videos。
	OutputDir string

	// Playwright 非空时额外接入 Playwright MCP（浏览器渲染，用于 JS 挑战页站点）。
	Playwright *PlaywrightOptions

	// ExtraTools 调用方额外注册的工具（如框架内置的 read_file/write_file 等，
	// 或自己的业务工具）。New 会在自带工具集之后注册它们。
	ExtraTools []agent.Tool

	OnDelta       func(llm.Delta)
	Hooks         *agent.Hooks
	Store         sessionstore.Store
	ContextEngine *ctxengine.Engine
	Permissions   agent.PermissionChecker
	ParallelTools bool
	MaxRetries    int
}

// PlaywrightOptions 配置外挂的 Playwright MCP server（npx 拉起）。
type PlaywrightOptions struct {
	Command    string   // 默认 npx
	Args       []string // 默认 ["-y", "@playwright/mcp@latest", "--user-data-dir", ProfileDir]
	ProfileDir string   // 浏览器持久化 profile 目录（用于复用登录态/cookies）
	Env        map[string]string
}

// Agent 是构造结果：内嵌 *agent.Agent，并持有需要关闭的 MCP 客户端。
type Agent struct {
	*agent.Agent
	clients []*mcp.Client
}

// Close 关闭所有 MCP 客户端（进程内客户端 + Playwright 子进程）。
func (a *Agent) Close() error {
	var firstErr error
	for _, c := range a.clients {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Spec 返回内嵌 agent.json 里的系统提示词与默认轮数（便于调用方检查配置）。
func Spec() (systemPrompt string, maxIterations int, err error) {
	var spec agentSpec
	if err := json.Unmarshal(agentJSON, &spec); err != nil {
		return "", 0, fmt.Errorf("解析内嵌 agent.json 失败: %w", err)
	}
	return spec.SystemPrompt, spec.MaxIterations, nil
}

// New 组装一个流媒体爬虫机器人。
//
// 每一步都可在 Options 里覆盖；不传的项用 agent.json / 仓库内默认值。
// 返回的 *Agent 必须在使用完毕后 Close() 释放 MCP 连接。
func New(ctx context.Context, opts Options) (*Agent, error) {
	if opts.Provider == nil {
		return nil, fmt.Errorf("mediacrawler: Options.Provider 必填")
	}
	specPrompt, specMaxIter, err := Spec()
	if err != nil {
		return nil, err
	}

	cfg := crawlertools.DefaultConfig()
	if opts.LessonsDir != "" {
		cfg.LessonsDir = opts.LessonsDir
	}
	if opts.OutputDir != "" {
		cfg.ImagesDir = filepath.Join(opts.OutputDir, "images")
		cfg.VideosDir = filepath.Join(opts.OutputDir, "videos")
	}

	registry := agent.NewRegistry()
	var clients []*mcp.Client

	// 进程内接入自带工具集（不起子进程）。
	mediaSrv := crawlertools.NewMCPServer(cfg)
	mediaClient, err := mcp.ConnectInProcess(ctx, "media", mediaSrv)
	if err != nil {
		return nil, fmt.Errorf("mediacrawler: 接入工具集失败: %w", err)
	}
	clients = append(clients, mediaClient)
	for _, t := range mediaClient.Tools() {
		if err := registry.Add(t); err != nil {
			closeAll(clients)
			return nil, fmt.Errorf("mediacrawler: 注册工具 %s 失败: %w", t.Name(), err)
		}
	}

	// 可选：Playwright MCP（浏览器渲染）。
	if opts.Playwright != nil {
		pw := opts.Playwright
		command := pw.Command
		if command == "" {
			command = "npx"
		}
		args := pw.Args
		if len(args) == 0 {
			args = []string{"-y", "@playwright/mcp@latest"}
			if pw.ProfileDir != "" {
				args = append(args, "--user-data-dir", pw.ProfileDir)
			}
		}
		pwClient, err := mcp.Connect(ctx, mcp.ServerConfig{
			Name: "playwright", Command: command, Args: args, Env: pw.Env,
		})
		if err != nil {
			closeAll(clients)
			return nil, fmt.Errorf("mediacrawler: 接入 Playwright MCP 失败: %w", err)
		}
		clients = append(clients, pwClient)
		for _, t := range pwClient.Tools() {
			if err := registry.Add(t); err != nil {
				closeAll(clients)
				return nil, fmt.Errorf("mediacrawler: 注册工具 %s 失败: %w", t.Name(), err)
			}
		}
	}

	for _, t := range opts.ExtraTools {
		if t == nil {
			continue
		}
		if err := registry.Add(t); err != nil {
			closeAll(clients)
			return nil, fmt.Errorf("mediacrawler: 注册额外工具 %s 失败: %w", t.Name(), err)
		}
	}

	systemPrompt := opts.SystemPrompt
	if systemPrompt == "" {
		systemPrompt = specPrompt
	}
	maxIterations := opts.MaxIterations
	if maxIterations <= 0 {
		maxIterations = specMaxIter
	}

	ag := agent.New(agent.Options{
		Provider:      opts.Provider,
		Registry:      registry,
		Model:         opts.Model,
		Thinking:      opts.Thinking,
		MaxTokens:     opts.MaxTokens,
		MaxIterations: maxIterations,
		SystemPrompt:  systemPrompt,
		OnDelta:       opts.OnDelta,
		Hooks:         opts.Hooks,
		Store:         opts.Store,
		ContextEngine: opts.ContextEngine,
		Permissions:   opts.Permissions,
		ParallelTools: opts.ParallelTools,
		MaxRetries:    opts.MaxRetries,
	})
	return &Agent{Agent: ag, clients: clients}, nil
}

// closeAll 出错回滚时关闭已建立的 MCP 客户端。
func closeAll(clients []*mcp.Client) {
	for _, c := range clients {
		_ = c.Close()
	}
}
