package crawlertools

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Config 配置工具集的数据目录；空字段取 DefaultConfig 的值。
//
// 目录默认相对进程启动目录（即仓库根）。作为库被其他项目引用时，
// 调用方应显式传入自己的目录。
type Config struct {
	LessonsDir string // 经验库目录（recall_lessons / remember_lesson）
	ImagesDir  string // download_images 的默认落盘目录
	VideosDir  string // download_video 的默认落盘目录
}

// DefaultConfig 返回仓库内使用时的默认目录。
func DefaultConfig() Config {
	return Config{
		LessonsDir: "agents/media-crawler/lessons",
		ImagesDir:  "agents/media-crawler/output/images",
		VideosDir:  "agents/media-crawler/output/videos",
	}
}

// withDefaults 用默认值补齐空字段。
func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.LessonsDir == "" {
		c.LessonsDir = d.LessonsDir
	}
	if c.ImagesDir == "" {
		c.ImagesDir = d.ImagesDir
	}
	if c.VideosDir == "" {
		c.VideosDir = d.VideosDir
	}
	return c
}

type configCtxKey struct{}

// withConfig 把本次 server 的 Config 注入 ctx，供各 handler 取默认目录。
func withConfig(cfg Config, h server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return h(context.WithValue(ctx, configCtxKey{}, cfg), req)
	}
}

// configFromContext 取当前 server 的 Config；未注入时退回默认值
// （直接调用 handler 的单元测试走这条路径）。
func configFromContext(ctx context.Context) Config {
	if c, ok := ctx.Value(configCtxKey{}).(Config); ok && c.LessonsDir != "" {
		return c
	}
	return DefaultConfig()
}
