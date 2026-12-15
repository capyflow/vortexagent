package crawlertools

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestSanitizeHost(t *testing.T) {
	cases := map[string]string{
		"https://www.XiaoHongShu.com/explore": "xiaohongshu.com_explore",
		"xiaohongshu.com":                     "xiaohongshu.com",
		"www.example.com":                     "example.com",
		"":                                    "unknown",
	}
	for in, want := range cases {
		if got := sanitizeHost(in); got != want {
			t.Errorf("sanitizeHost(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestRememberAndRecallLesson(t *testing.T) {
	dir := t.TempDir()

	req := mcp.CallToolRequest{}
	req.Params.Name = "remember_lesson"
	req.Params.Arguments = map[string]any{
		"host":     "example.com",
		"title":    "桌面端被重定向到登录页",
		"problem":  "fetch_page 返回 /login?redirectPath=...",
		"solution": "改用 fetch_note（移动端 UA + 解析 __INITIAL_STATE__）",
		"evidence": "2026-12-14 实测有效",
		"dir":      dir,
	}
	if res, err := handleRememberLesson(context.Background(), req); err != nil || res.IsError {
		t.Fatalf("remember 失败: %v %+v", err, res)
	}

	recall := mcp.CallToolRequest{}
	recall.Params.Name = "recall_lessons"
	recall.Params.Arguments = map[string]any{"host": "example.com", "dir": dir}
	res, err := handleRecallLessons(context.Background(), recall)
	if err != nil {
		t.Fatal(err)
	}
	text := textOf(t, res)
	for _, want := range []string{"桌面端被重定向到登录页", "fetch_note", "2026-12-14 实测有效"} {
		if !strings.Contains(text, want) {
			t.Errorf("经验内容缺少 %q:\n%s", want, text)
		}
	}

	// 同标题再写一次应覆盖，不是追加
	req.Params.Arguments = map[string]any{
		"host": "example.com", "title": "桌面端被重定向到登录页",
		"problem": "同上", "solution": "解法二：改用 playwright", "dir": dir,
	}
	if res, err := handleRememberLesson(context.Background(), req); err != nil || res.IsError {
		t.Fatalf("remember 覆盖失败: %v %+v", err, res)
	}
	res, _ = handleRecallLessons(context.Background(), recall)
	text = textOf(t, res)
	if strings.Count(text, "## ") > 1 {
		t.Errorf("同标题应覆盖而不是追加:\n%s", text)
	}
	if !strings.Contains(text, "playwright") {
		t.Errorf("应写入新解法:\n%s", text)
	}

	data, err := os.ReadFile(lessonsFilePath(dir, "example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# example.com") {
		t.Errorf("文件应带站点标题:\n%s", string(data))
	}
}

func TestRecallListsHosts(t *testing.T) {
	dir := t.TempDir()
	for _, host := range []string{"a.com", "b.com"} {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{
			"host": host, "title": "坑", "solution": "解法", "dir": dir,
		}
		if _, err := handleRememberLesson(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"dir": dir}
	res, err := handleRecallLessons(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "a.com") || !strings.Contains(text, "b.com") {
		t.Errorf("应列出两个站点:\n%s", text)
	}
}

func TestRememberLessonConcurrent(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := mcp.CallToolRequest{}
			req.Params.Arguments = map[string]any{
				"host":     "race.com",
				"title":    fmt.Sprintf("条目 %d", i),
				"problem":  "并发写入",
				"solution": "加锁 + 原子写",
				"dir":      dir,
			}
			if _, err := handleRememberLesson(context.Background(), req); err != nil {
				t.Errorf("并发写入失败: %v", err)
			}
		}(i)
	}
	wg.Wait()

	data, err := os.ReadFile(lessonsFilePath(dir, "race.com"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "## "); got != n {
		t.Errorf("并发写入应保留 %d 条，实际 %d 条", n, got)
	}
	if !strings.HasPrefix(string(data), "# race.com") {
		t.Errorf("文件头被破坏:\n%s", string(data))
	}
}

func TestRecallUnknownHostIsolated(t *testing.T) {
	dir := t.TempDir()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"host": "xiaohongshu.com", "title": "小红的坑", "solution": "小红的解法", "dir": dir,
	}
	if _, err := handleRememberLesson(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	recall := mcp.CallToolRequest{}
	recall.Params.Arguments = map[string]any{"host": "douyin.com", "dir": dir}
	res, err := handleRecallLessons(context.Background(), recall)
	if err != nil {
		t.Fatal(err)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "没有经验记录") {
		t.Errorf("应明确说明该站点没有经验:\n%s", text)
	}
	if !strings.Contains(text, "不要把其他站点的具体规则") {
		t.Errorf("应提示不要套用其他站点规则:\n%s", text)
	}
	if strings.Contains(text, "小红的解法") {
		t.Errorf("不应把其他站点的经验内容直接返回:\n%s", text)
	}
}

func TestRecallSubdomainFallsBackToParent(t *testing.T) {
	dir := t.TempDir()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"host": "example.com", "title": "子域也用得上", "solution": "父域经验", "dir": dir,
	}
	if _, err := handleRememberLesson(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	recall := mcp.CallToolRequest{}
	// 注意 www. 会被归一化掉，这里用真正的子域前缀验证父域回退
	recall.Params.Arguments = map[string]any{"host": "m.example.com", "dir": dir}
	res, err := handleRecallLessons(context.Background(), recall)
	if err != nil {
		t.Fatal(err)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "父域经验") {
		t.Errorf("子域应回退到父域经验:\n%s", text)
	}
	if !strings.Contains(text, "沿用父域名") {
		t.Errorf("应说明经验来自父域:\n%s", text)
	}
}

func TestRecallIncludesGeneralLayer(t *testing.T) {
	dir := t.TempDir()
	write := func(host, title, solution string) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{
			"host": host, "title": title, "solution": solution, "dir": dir,
		}
		if _, err := handleRememberLesson(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	write(generalLessonHost, "通用：先找接口", "通用解法G")
	write("example.com", "本站：登录墙", "本站解法S")

	recall := mcp.CallToolRequest{}
	recall.Params.Arguments = map[string]any{"host": "example.com", "dir": dir}
	res, err := handleRecallLessons(context.Background(), recall)
	if err != nil {
		t.Fatal(err)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "本站解法S") {
		t.Errorf("缺少本站经验:\n%s", text)
	}
	if !strings.Contains(text, "通用解法G") || !strings.Contains(text, "通用经验") {
		t.Errorf("应附带通用层:\n%s", text)
	}
	// 本站经验应排在通用层之前
	if strings.Index(text, "本站解法S") > strings.Index(text, "通用解法G") {
		t.Errorf("本站经验应优先展示:\n%s", text)
	}

	// 未知站点：隔离提示 + 通用层都要有
	recall.Params.Arguments = map[string]any{"host": "other.com", "dir": dir}
	res, _ = handleRecallLessons(context.Background(), recall)
	text = textOf(t, res)
	if !strings.Contains(text, "没有经验记录") || !strings.Contains(text, "通用解法G") {
		t.Errorf("未知站点应给隔离提示并附通用层:\n%s", text)
	}
	if strings.Contains(text, "本站解法S") {
		t.Errorf("未知站点不应返回其他站点经验:\n%s", text)
	}

	// 站点列表不应把 _general 当站点
	list := mcp.CallToolRequest{}
	list.Params.Arguments = map[string]any{"dir": dir}
	res, _ = handleRecallLessons(context.Background(), list)
	text = textOf(t, res)
	if strings.Contains(text, "_general") {
		t.Errorf("_general 不应出现在站点列表:\n%s", text)
	}
	if !strings.Contains(text, "example.com") {
		t.Errorf("站点列表应包含 example.com:\n%s", text)
	}
}
