// Command crawler-mcp 以 stdio 方式运行流媒体爬虫机器人的工具集 MCP server。
//
// 仓库内由 agents/media-crawler/agent.json 的 mcpServers 拉起；其他项目也可以
// 直接用 go run ./agents/media-crawler/cmd/crawler-mcp 或编译成二进制接入。
package main

import (
	"fmt"
	"os"

	"github.com/mark3labs/mcp-go/server"

	crawlertools "github.com/capyflow/vortexagent/agents/media-crawler/tools"
)

func main() {
	srv := crawlertools.NewMCPServer(crawlertools.DefaultConfig())
	if err := server.ServeStdio(srv); err != nil {
		fmt.Fprintf(os.Stderr, "crawler tools serve stdio: %v\n", err)
	}
}
