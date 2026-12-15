package mediacrawler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/capyflow/vortexagent/agent/sessionstore"
	crawlertools "github.com/capyflow/vortexagent/agents/media-crawler/tools"
	"github.com/capyflow/vortexagent/llm"
	"github.com/capyflow/vortexagent/tools/mcp"
)

// stubProvider 是只回一句固定文本的假 provider，用于不访问网络地验证构造器。
type stubProvider struct{}

func (stubProvider) Name() string       { return "stub" }
func (stubProvider) ContextWindow() int { return 8192 }
func (stubProvider) Chat(ctx context.Context, req *llm.ChatRequest, onDelta func(llm.Delta) error) (*llm.ChatResponse, error) {
	if onDelta != nil {
		_ = onDelta(llm.Delta{Text: "ok"})
	}
	return &llm.ChatResponse{
		Message:      llm.NewTextMessage(llm.RoleAssistant, "ok"),
		FinishReason: "stop",
	}, nil
}

func TestSpecLoadsEmbeddedAgentJSON(t *testing.T) {
	prompt, maxIter, err := Spec()
	if err != nil {
		t.Fatalf("Spec 失败: %v", err)
	}
	if !strings.Contains(prompt, "流媒体爬虫机器人") {
		t.Errorf("内嵌提示词里没有机器人名称: %.60q", prompt)
	}
	if maxIter != 24 {
		t.Errorf("maxIterations = %d, 期望 24", maxIter)
	}
}

func TestInProcessToolsAndConfigInjection(t *testing.T) {
	dir := t.TempDir()
	srv := crawlertools.NewMCPServer(crawlertools.Config{LessonsDir: dir})
	client, err := mcp.ConnectInProcess(context.Background(), "media", srv)
	if err != nil {
		t.Fatalf("ConnectInProcess 失败: %v", err)
	}
	defer client.Close()

	byName := map[string]*mcp.Tool{}
	for _, tl := range client.Tools() {
		byName[tl.Name()] = tl
	}
	want := []string{
		"mcp__media__fetch_page", "mcp__media__fetch_json", "mcp__media__list_links",
		"mcp__media__fetch_note", "mcp__media__download_images", "mcp__media__download_video",
		"mcp__media__recall_lessons", "mcp__media__remember_lesson", "mcp__media__bilibili_search",
	}
	for _, name := range want {
		if byName[name] == nil {
			t.Errorf("缺少工具 %s", name)
		}
	}
	if len(client.Tools()) != len(want) {
		t.Errorf("工具数 = %d, 期望 %d", len(client.Tools()), len(want))
	}

	// 通过进程内客户端调用 remember_lesson：写入的目录应是 Config 注入的 dir，
	// 而不是仓库默认路径。
	out, err := byName["mcp__media__remember_lesson"].Call(context.Background(), map[string]any{
		"host": "example.com", "title": "测试条目", "problem": "p", "solution": "s",
	})
	if err != nil {
		t.Fatalf("remember_lesson 调用失败: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "example.com.md")); err != nil {
		t.Errorf("经验文件未写入注入目录 %s: %v", dir, err)
	}
}

func TestNewBuildsAgentAndAsks(t *testing.T) {
	dir := t.TempDir()
	ag, err := New(context.Background(), Options{
		Provider:   stubProvider{},
		LessonsDir: dir,
		OutputDir:  dir,
		Model:      "stub-model",
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	if ag.Agent == nil {
		t.Fatal("New 返回的 Agent 为空")
	}
	sess := sessionstore.NewSession("stub-model")
	ans, err := ag.Ask(context.Background(), sess, "你好")
	if err != nil {
		t.Fatalf("Ask 失败: %v", err)
	}
	if strings.TrimSpace(ans) == "" {
		t.Error("Ask 返回空回答")
	}
	if err := ag.Close(); err != nil {
		t.Errorf("Close 失败: %v", err)
	}
	if err := ag.Close(); err != nil {
		t.Errorf("重复 Close 失败: %v", err)
	}
}

func TestNewRequiresProvider(t *testing.T) {
	if _, err := New(context.Background(), Options{}); err == nil {
		t.Fatal("未传 Provider 时应报错")
	}
}
