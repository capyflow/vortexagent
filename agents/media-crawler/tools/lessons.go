package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

const (
	// defaultLessonsDir 是经验库默认目录（相对启动目录，即项目根）。
	defaultLessonsDir = "agents/media-crawler/lessons"
	// maxRecallBytes 单次读回经验的上限，避免把上下文撑爆。
	maxRecallBytes = 32 << 10
	// generalLessonHost 是跨站通用经验层，recall 时总是附带。
	generalLessonHost = "_general"
)

// lessonsMu 保护经验文件的读-改-写。
//
// MCP 会并发处理工具调用（agent 常把多个 remember_lesson 放在同一批），
// 没有锁时多个 goroutine 会互相覆盖，写出半截内容。
var lessonsMu sync.Mutex

// lesson 是一条爬虫经验。
type lesson struct {
	Date     string
	Title    string
	Problem  string
	Solution string
	Evidence string
}

// sanitizeHost 把域名变成安全的文件名。
func sanitizeHost(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	// 先去 scheme 与路径分隔符，再脱掉 www.（顺序反了 www. 会脱不掉）
	replacer := strings.NewReplacer("https://", "", "http://", "", "/", "_", ":", "_", "?", "_", "&", "_", "*", "_")
	host = replacer.Replace(host)
	host = strings.TrimPrefix(host, "www.")
	if host == "" {
		host = "unknown"
	}
	return host
}

// lessonLookupHosts 给出经验查找顺序：先精确域名，再逐级父域。
//
// 这样 v.douyin.com / www.douyin.com 都能命中 douyin.com 的经验，
// 但不会跨站点串用（只有同域父级才回退）。
func lessonLookupHosts(host string) []string {
	normalized := sanitizeHost(host)
	parts := strings.Split(normalized, ".")
	hosts := []string{normalized}
	for i := 1; i < len(parts)-1; i++ {
		hosts = append(hosts, strings.Join(parts[i:], "."))
	}
	return hosts
}

// lessonsFilePath 返回某个站点经验文件的路径。
func lessonsFilePath(dir, host string) string {
	return filepath.Join(dir, sanitizeHost(host)+".md")
}

// parseLessons 解析经验文件：以 "## " 开头切块。
func parseLessons(content string) []lesson {
	var out []lesson
	for _, block := range strings.Split(content, "\n## ") {
		block = strings.TrimSpace(strings.TrimPrefix(block, "## "))
		if block == "" || !strings.Contains(block, "·") {
			continue
		}
		lines := strings.Split(block, "\n")
		heading := strings.TrimSpace(lines[0])
		date, title, _ := strings.Cut(heading, "·")
		l := lesson{Date: strings.TrimSpace(date), Title: strings.TrimSpace(title)}
		for _, line := range lines[1:] {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
			switch {
			case strings.HasPrefix(line, "现象："):
				l.Problem = strings.TrimPrefix(line, "现象：")
			case strings.HasPrefix(line, "原因："):
				if l.Problem == "" {
					l.Problem = strings.TrimPrefix(line, "原因：")
				}
			case strings.HasPrefix(line, "解决："):
				l.Solution = strings.TrimPrefix(line, "解决：")
			case strings.HasPrefix(line, "验证："):
				l.Evidence = strings.TrimPrefix(line, "验证：")
			}
		}
		out = append(out, l)
	}
	return out
}

// renderLesson 把一条经验渲染成 Markdown 块。
func renderLesson(l lesson) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s · %s\n", l.Date, l.Title)
	fmt.Fprintf(&b, "- 现象：%s\n", l.Problem)
	fmt.Fprintf(&b, "- 解决：%s\n", l.Solution)
	if l.Evidence != "" {
		fmt.Fprintf(&b, "- 验证：%s\n", l.Evidence)
	}
	return b.String()
}

// handleRememberLesson 追加/更新一条经验。
//
// 同一站点下标题相同视为同一条经验，直接覆盖，避免越积越乱。
func handleRememberLesson(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	host := strings.TrimSpace(req.GetString("host", ""))
	title := strings.TrimSpace(req.GetString("title", ""))
	problem := strings.TrimSpace(req.GetString("problem", ""))
	solution := strings.TrimSpace(req.GetString("solution", ""))
	evidence := strings.TrimSpace(req.GetString("evidence", ""))
	if host == "" || title == "" || solution == "" {
		return mcp.NewToolResultError("host、title、solution 必填"), nil
	}

	dir := strings.TrimSpace(req.GetString("dir", ""))
	if dir == "" {
		dir = defaultLessonsDir
	}
	path := lessonsFilePath(dir, host)

	// 读-改-写整体加锁，避免并发调用互相覆盖。
	lessonsMu.Lock()
	defer lessonsMu.Unlock()

	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	}

	newLesson := lesson{
		Date:     time.Now().Format("2006-01-02"),
		Title:    title,
		Problem:  problem,
		Solution: solution,
		Evidence: evidence,
	}

	lessons := parseLessons(existing)
	replaced := false
	for i, l := range lessons {
		if strings.EqualFold(l.Title, title) {
			lessons[i] = newLesson
			replaced = true
			break
		}
	}
	if !replaced {
		lessons = append(lessons, newLesson)
	}

	description := "爬取这个站点时踩过的坑与解法，按时间倒序阅读时以最新一条为准。"
	if sanitizeHost(host) == generalLessonHost {
		description = "跨站通用的爬虫经验，适用于所有站点；与某个站点的经验冲突时以站点经验为准。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n", sanitizeHost(host), description)
	for i := len(lessons) - 1; i >= 0; i-- {
		b.WriteString("\n" + renderLesson(lessons[i]))
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("创建目录失败: %v", err)), nil
	}
	// 先写临时文件再 rename，保证读到的永远是完整文件。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("写入失败: %v", err)), nil
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return mcp.NewToolResultError(fmt.Sprintf("落盘失败: %v", err)), nil
	}

	action := "新增"
	if replaced {
		action = "更新"
	}
	return mcp.NewToolResultText(fmt.Sprintf("%s经验: %s\n站点: %s\n标题: %s\n当前该站点共 %d 条", action, path, sanitizeHost(host), title, len(lessons))), nil
}

// handleRecallLessons 读回经验：给 host 返回该站点全部经验，不给则列出已有站点。
func handleRecallLessons(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	dir := strings.TrimSpace(req.GetString("dir", ""))
	if dir == "" {
		dir = defaultLessonsDir
	}
	host := strings.TrimSpace(req.GetString("host", ""))

	if host == "" {
		return listLessonHosts(dir), nil
	}

	// 精确域名优先，其次父域名（v.douyin.com → douyin.com）。
	var (
		data     []byte
		hitHost  string
		readErr  error
		exactHit bool
	)
	for i, candidate := range lessonLookupHosts(host) {
		content, err := os.ReadFile(lessonsFilePath(dir, candidate))
		if err == nil {
			data, hitHost, exactHit = content, candidate, i == 0
			break
		}
		if !os.IsNotExist(err) {
			readErr = err
		}
	}
	if readErr != nil && data == nil {
		return mcp.NewToolResultError(fmt.Sprintf("读取失败: %v", readErr)), nil
	}

	var b strings.Builder
	if data == nil {
		b.WriteString(noLessonsNote(dir, host))
	} else {
		if !exactHit {
			fmt.Fprintf(&b, "（%s 没有单独记录，以下沿用父域名 %s 的经验）\n\n", sanitizeHost(host), hitHost)
		}
		b.WriteString(strings.TrimSpace(string(data)))
		b.WriteString("\n")
	}

	// 通用层总是附带：站点经验优先，冲突时以本站为准。
	if general, err := os.ReadFile(lessonsFilePath(dir, generalLessonHost)); err == nil {
		body := stripFirstHeading(string(general))
		if body != "" {
			b.WriteString("\n## 通用经验（跨站适用；与上方本站经验冲突时以本站为准）\n\n")
			b.WriteString(body)
		}
	}

	out := b.String()
	if len(out) > maxRecallBytes {
		out = out[:maxRecallBytes] + "\n\n…（经验内容过大，已截断）"
	}
	return mcp.NewToolResultText(out), nil
}

// stripFirstHeading 去掉文件开头的 "# 标题" 行，便于嵌进别的章节。
func stripFirstHeading(content string) string {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "# ") {
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			return strings.TrimSpace(trimmed[idx+1:])
		}
		return ""
	}
	return trimmed
}

// noLessonsForHost 在目标站点没有经验时返回隔离提示。
//
// 不能只丢一句"看已有站点"——那会诱导 agent 套用别的站点的具体规则
// （不同站点的 URL 拼接方式、字段名、接口路径完全不同）。
func noLessonsNote(dir, host string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s 没有经验记录。\n\n", sanitizeHost(host))
	b.WriteString("按新站点处理：经验按站点隔离，不要把其他站点的具体规则（URL 拼接、字段名、接口路径、某个 CDN 的域名规律）套过来。\n")
	b.WriteString("可以迁移的只有通用方法论（见下方通用经验）：接口优先、移动端 UA、分页校验、去重、失败归因、限速重试。\n")

	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		var names []string
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			if strings.HasPrefix(entry.Name(), "_") {
				continue // 内部层（_general）不算站点
			}
			names = append(names, strings.TrimSuffix(entry.Name(), ".md"))
		}
		if len(names) > 0 {
			sort.Strings(names)
			fmt.Fprintf(&b, "\n其他站点已有经验（仅作方法论参考，勿照搬参数）：%s\n", strings.Join(names, "、"))
		}
	}
	return b.String()
}

// listLessonHosts 列出已积累经验的站点。
func listLessonHosts(dir string) *mcp.CallToolResult {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return mcp.NewToolResultText("（还没有任何经验记录；抓取遇到问题并解决后，用 remember_lesson 记下来）")
	}
	type info struct {
		name  string
		count int
		mtime time.Time
	}
	var list []info
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		// 下划线开头是内部层（如 _general），不作为站点展示
		if strings.HasPrefix(entry.Name(), "_") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		stat, _ := entry.Info()
		list = append(list, info{
			name:  strings.TrimSuffix(entry.Name(), ".md"),
			count: len(parseLessons(string(data))),
			mtime: stat.ModTime(),
		})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mtime.After(list[j].mtime) })

	var b strings.Builder
	fmt.Fprintf(&b, "已积累经验的站点（共 %d 个）：\n", len(list))
	for _, item := range list {
		fmt.Fprintf(&b, "- %s（%d 条，更新于 %s）\n", item.name, item.count, item.mtime.Format("2006-01-02 15:04"))
	}
	b.WriteString("\n要看某个站点的经验：recall_lessons 带 host 参数。")
	return mcp.NewToolResultText(b.String())
}
