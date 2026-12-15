package crawlertools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// 本文件是 agents/media-crawler 的专属工具集入口：以 MCP server（stdio）形式
// 由框架拉起。框架本身不带任何抓取能力，抓取策略完全属于这个 agent。
// NewMCPServer 构造带全部工具的 MCP server。
//
// 既可以作为独立 stdio server 运行（cmd/crawler-mcp），也可以被
// 其他项目通过 tools/mcp.ConnectInProcess 进程内接入。工具的数据目录由
// cfg 决定（空字段取 DefaultConfig）。
func NewMCPServer(cfg Config) *server.MCPServer {
	cfg = cfg.withDefaults()
	srv := server.NewMCPServer("crawler-tools", "0.1.0")

	srv.AddTool(
		mcp.NewTool("fetch_page",
			mcp.WithDescription("抓取一个网页，返回正文（默认转成 Markdown）、标题与元信息。遇到需要 JS 渲染或被反爬拦截的站点时，改用 playwright 的 browser_navigate + browser_snapshot。"),
			mcp.WithString("url", mcp.Required(), mcp.Description("要抓取的地址，可省略 https://")),
			mcp.WithString("format", mcp.Description("返回格式：markdown（默认）/ text / html")),
			mcp.WithBoolean("mainContent", mcp.Description("是否只取正文区域（article/main，默认 true）；false 时返回整个 body")),
			mcp.WithBoolean("includeLinks", mcp.Description("是否在结尾附上页面内全部链接（默认 false）")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("跳过 robots.txt 检查（默认 false）；确认有权抓取时才用")),
			mcp.WithNumber("maxBytes", mcp.Description("正文读取上限（字节），默认 2MiB，最大 16MiB")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("请求超时（秒），默认 30")),
			mcp.WithString("headers", mcp.Description("附加请求头，每行一个，形如 Cookie: a=1；可覆盖 User-Agent")),
		),
		withConfig(cfg, handleFetchPage),
	)

	srv.AddTool(
		mcp.NewTool("fetch_json",
			mcp.WithDescription("抓取 JSON 接口并按路径取值，用于抓站点背后的数据接口。路径形如 data.items[0].name，留空返回完整 JSON。"),
			mcp.WithString("url", mcp.Required(), mcp.Description("接口地址")),
			mcp.WithString("path", mcp.Description("取值路径，如 data.list[0].title；留空返回完整 JSON")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("请求超时（秒），默认 30")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("跳过 robots.txt 检查（默认 false）")),
			mcp.WithString("headers", mcp.Description("附加请求头，每行一个，形如 Authorization: Bearer xxx")),
		),
		withConfig(cfg, handleFetchJSON),
	)

	srv.AddTool(
		mcp.NewTool("list_links",
			mcp.WithDescription("列出一个页面上的链接，可按关键字过滤，用于先摸清列表页结构再逐条抓详情。"),
			mcp.WithString("url", mcp.Required(), mcp.Description("页面地址")),
			mcp.WithString("filter", mcp.Description("只保留地址或文字包含该关键字的链接")),
			mcp.WithBoolean("sameOrigin", mcp.Description("只保留与页面同源的链接（默认 true）")),
			mcp.WithNumber("limit", mcp.Description("最多返回多少条，默认 100")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("请求超时（秒），默认 30")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("跳过 robots.txt 检查（默认 false）")),
			mcp.WithString("headers", mcp.Description("附加请求头，每行一个")),
		),
		withConfig(cfg, handleListLinks),
	)

	srv.AddTool(
		mcp.NewTool("fetch_note",
			mcp.WithDescription("抓内容型站点（小红书、微博等）的 H5 页面并解析页面内嵌状态，直接返回结构化笔记：标题、正文、作者、发布时间、话题、互动数、图片地址、评论。桌面端会被 302 到登录页的站点优先用它——本工具自动以移动端 UA 访问。"),
			mcp.WithString("url", mcp.Required(), mcp.Description("笔记/内容页地址")),
			mcp.WithBoolean("includeComments", mcp.Description("是否解析评论（默认 true）")),
			mcp.WithNumber("maxImages", mcp.Description("最多返回多少张图，默认 20，上限 100")),
			mcp.WithString("format", mcp.Description("输出格式：text（默认，人读）/ json（结构化）")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("跳过 robots.txt 检查（默认 false）；用户明确要求抓这一页时才置 true")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("请求超时（秒），默认 30")),
			mcp.WithString("headers", mcp.Description("附加请求头，每行一个；默认已带移动端 UA")),
		),
		withConfig(cfg, handleFetchNote),
	)

	srv.AddTool(
		mcp.NewTool("download_images",
			mcp.WithDescription("把图片下载到本地目录。给 noteUrl 会自动从笔记页取出全部图片（含小红书高清原图）；也可以直接给 urls。用于把正文之外的内容真正落到磁盘。"),
			mcp.WithString("noteUrl", mcp.Description("笔记地址：自动解析并下载该笔记的全部图片")),
			mcp.WithString("urls", mcp.Description("图片地址列表，每行一个；可与 noteUrl 叠加")),
			mcp.WithString("dir", mcp.Description("保存目录，默认 output/images；可传绝对路径（如 /tmp/xhs-xxx）")),
			mcp.WithString("prefix", mcp.Description("文件名前缀，默认用笔记 ID")),
			mcp.WithNumber("maxImages", mcp.Description("最多下载多少张，默认 50，上限 200")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("抓笔记页时跳过 robots 检查（默认 false）")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("单张图片下载超时（秒），默认 60")),
		),
		withConfig(cfg, handleDownloadImages),
	)

	srv.AddTool(
		mcp.NewTool("download_video",
			mcp.WithDescription("把笔记里的视频下载到本地。给 noteUrl 会自动解析出最优的一路 mp4（优先 h264、分辨率最高）；视频地址带时效签名，必须解析后立即下载。"),
			mcp.WithString("noteUrl", mcp.Description("笔记地址：自动解析视频地址并下载")),
			mcp.WithString("url", mcp.Description("视频直链（与 noteUrl 二选一）")),
			mcp.WithString("dir", mcp.Description("保存目录，默认 output/videos；可传绝对路径")),
			mcp.WithString("filename", mcp.Description("文件名，默认用笔记 ID.mp4")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("抓笔记页时跳过 robots 检查（默认 false）")),
			mcp.WithNumber("timeoutSeconds", mcp.Description("下载超时（秒），默认 300")),
		),
		withConfig(cfg, handleDownloadVideo),
	)

	srv.AddTool(
		mcp.NewTool("recall_lessons",
			mcp.WithDescription("读取爬虫经验。返回两层：本站经验（该域名积累的具体解法，如哪个地址要移动端 UA、哪里会被登录墙拦）＋ 通用经验（跨站方法论，总是附带）。两者冲突时以本站为准。开始抓新站点前先调用；不带 host 时列出已有经验的站点。"),
			mcp.WithString("host", mcp.Description("站点域名，如 xiaohongshu.com；留空列出所有已有经验的站点")),
			mcp.WithString("dir", mcp.Description("经验库目录，默认 agents/media-crawler/lessons")),
		),
		withConfig(cfg, handleRecallLessons),
	)

	srv.AddTool(
		mcp.NewTool("remember_lesson",
			mcp.WithDescription("把这次踩到的坑与解法写进经验库，下次直接复用。同一站点下标题相同会覆盖旧条目（改进了就重写）。只有验证有效的解法才记，别记猜测。跨站通用结论写 host=_general（要求至少两个站点验证过）。"),
			mcp.WithString("host", mcp.Required(), mcp.Description("站点域名，如 xiaohongshu.com；跨站通用经验传 _general")),
			mcp.WithString("title", mcp.Required(), mcp.Description("一句话概括，如「桌面端被重定向到登录页」")),
			mcp.WithString("problem", mcp.Description("现象或原因：什么地址、返回什么")),
			mcp.WithString("solution", mcp.Required(), mcp.Description("可复用的解法：用什么工具、什么参数、什么顺序")),
			mcp.WithString("evidence", mcp.Description("验证情况：什么时候实测有效、拿到什么结果")),
			mcp.WithString("dir", mcp.Description("经验库目录，默认 agents/media-crawler/lessons")),
		),
		withConfig(cfg, handleRememberLesson),
	)

	srv.AddTool(
		mcp.NewTool("bilibili_search",
			mcp.WithDescription("B 站视频搜索（返回 bvid/标题/UP主/播放数/时长/发布时间/封面/简介），默认顺手解析出每条视频的 720P 合并 mp4 直链（playUrl）与体积（sizeBytes），可直接交给 download_video(url=...)。只支持不登录时的 720P 档。"),
			mcp.WithString("keyword", mcp.Required(), mcp.Description("搜索关键词，如 空气炸锅美食")),
			mcp.WithNumber("limit", mcp.Description("返回多少条，默认 10，最多 20")),
			mcp.WithBoolean("resolve", mcp.Description("是否解析每条视频的 cid 与可下载直链，默认 true；只想要清单可设 false")),
			mcp.WithBoolean("ignoreRobots", mcp.Description("跳过 robots.txt 检查（默认 false）；用户明确要求时传 true")),
		),
		withConfig(cfg, handleBilibiliSearch),
	)

	return srv
}

// optionsFromRequest 把工具参数里的通用抓取项转成 fetchOptions。
func optionsFromRequest(req mcp.CallToolRequest) fetchOptions {
	return fetchOptions{
		Timeout:      time.Duration(req.GetInt("timeoutSeconds", 30)) * time.Second,
		MaxBytes:     int64(req.GetInt("maxBytes", 0)),
		Headers:      parseHeaderLines(req.GetString("headers", "")),
		IgnoreRobots: req.GetBool("ignoreRobots", false),
	}
}

// parseHeaderLines 解析 "K: V" 多行请求头。
func parseHeaderLines(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	headers := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		headers[key] = strings.TrimSpace(value)
	}
	return headers
}

// resultHeader 生成抓取结果的元信息抬头。
func resultHeader(res *fetchResult, meta pageMeta, isHTML bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "地址: %s\n", res.URL)
	fmt.Fprintf(&b, "状态: %d\n", res.Status)
	if res.ContentType != "" {
		fmt.Fprintf(&b, "类型: %s\n", res.ContentType)
	}
	if res.Truncated {
		fmt.Fprintf(&b, "大小: 已读取 %d 字节（按 maxBytes 截断）\n", res.BytesRead)
	} else {
		fmt.Fprintf(&b, "大小: %d 字节\n", res.BytesRead)
	}
	if isHTML {
		if meta.Title != "" {
			fmt.Fprintf(&b, "标题: %s\n", meta.Title)
		}
		if meta.Description != "" {
			fmt.Fprintf(&b, "描述: %s\n", meta.Description)
		}
		if meta.Canonical != "" {
			fmt.Fprintf(&b, "规范链接: %s\n", meta.Canonical)
		}
		if meta.Lang != "" {
			fmt.Fprintf(&b, "语言: %s\n", meta.Lang)
		}
	}
	return b.String()
}

// isHTMLContent 判断响应是否按 HTML 处理。
func isHTMLContent(contentType string, body []byte) bool {
	if ct := strings.ToLower(contentType); ct != "" {
		return strings.Contains(ct, "html") || strings.Contains(ct, "xml")
	}
	head := strings.ToLower(string(body[:min(len(body), 512)]))
	return strings.Contains(head, "<html") || strings.Contains(head, "<!doctype")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// handleFetchPage 处理 fetch_page。
func handleFetchPage(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rawURL := strings.TrimSpace(req.GetString("url", ""))
	if rawURL == "" {
		return mcp.NewToolResultError("url 必填"), nil
	}
	format := strings.ToLower(strings.TrimSpace(req.GetString("format", "markdown")))
	switch format {
	case "", "markdown", "md":
		format = "markdown"
	case "text", "plain":
		format = "text"
	case "html", "raw":
		format = "html"
	default:
		return mcp.NewToolResultError(fmt.Sprintf("不支持的 format %q，可选 markdown / text / html", format)), nil
	}

	res, err := fetchRaw(ctx, rawURL, optionsFromRequest(req))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	if !isHTMLContent(res.ContentType, res.Body) {
		body := string(res.Body)
		if format == "html" {
			return mcp.NewToolResultText(resultHeader(res, pageMeta{}, false) + "\n---\n" + body), nil
		}
		return mcp.NewToolResultText(resultHeader(res, pageMeta{}, false) + "\n---\n（非 HTML 内容，按原文返回）\n" + truncateText(body, 200000)), nil
	}

	doc, perr := parseHTML(res.Body)
	if perr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析 HTML 失败: %v", perr)), nil
	}
	meta := extractMeta(doc)

	body := ""
	switch format {
	case "html":
		body = string(res.Body)
	case "text":
		body = renderPlainText(contentRoot(doc, req.GetBool("mainContent", true)), req.GetBool("mainContent", true))
	default:
		body = renderMarkdown(contentRoot(doc, req.GetBool("mainContent", true)), req.GetBool("mainContent", true))
	}
	body = strings.TrimSpace(body)
	if body == "" {
		body = "（未提取到正文；可尝试 format=html 查看原始结构，或改用 playwright 渲染）"
	}

	out := resultHeader(res, meta, true) + "\n---\n" + body

	if req.GetBool("includeLinks", false) {
		if pageURL, err := url.Parse(res.URL); err == nil {
			links := extractLinks(doc, pageURL)
			if len(links) > 0 {
				var b strings.Builder
				b.WriteString("\n\n## 页面链接\n")
				for i, l := range links {
					if i >= 200 {
						b.WriteString("\n（其余链接已省略）")
						break
					}
					if l.Text == "" {
						b.WriteString("\n- " + l.Href)
						continue
					}
					b.WriteString("\n- " + l.Text + " — " + l.Href)
				}
				out += b.String()
			}
		}
	}
	return mcp.NewToolResultText(out), nil
}

// handleFetchJSON 处理 fetch_json。
func handleFetchJSON(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rawURL := strings.TrimSpace(req.GetString("url", ""))
	if rawURL == "" {
		return mcp.NewToolResultError("url 必填"), nil
	}
	res, err := fetchRaw(ctx, rawURL, optionsFromRequest(req))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	var payload any
	if err := json.Unmarshal(res.Body, &payload); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("响应不是合法 JSON（状态 %d，类型 %s）：%v\n内容开头: %s",
			res.Status, res.ContentType, err, truncateText(string(res.Body), 300))), nil
	}

	path := strings.TrimSpace(req.GetString("path", ""))
	selected := payload
	if path != "" {
		value, err := extractJSONPath(payload, path)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("按路径 %q 取值失败: %v；顶层字段: %s", path, err, jsonTopLevelKeys(payload))), nil
		}
		selected = value
	}

	pretty, err := json.MarshalIndent(selected, "", "  ")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("序列化结果失败: %v", err)), nil
	}
	header := fmt.Sprintf("地址: %s\n状态: %d\n", res.URL, res.Status)
	if path != "" {
		header += fmt.Sprintf("路径: %s\n", path)
	}
	return mcp.NewToolResultText(header + "---\n" + truncateText(string(pretty), 200000)), nil
}

// handleListLinks 处理 list_links。
func handleListLinks(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rawURL := strings.TrimSpace(req.GetString("url", ""))
	if rawURL == "" {
		return mcp.NewToolResultError("url 必填"), nil
	}
	res, err := fetchRaw(ctx, rawURL, optionsFromRequest(req))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	doc, perr := parseHTML(res.Body)
	if perr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析 HTML 失败: %v", perr)), nil
	}
	pageURL, err := url.Parse(res.URL)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析页面地址失败: %v", err)), nil
	}

	links := extractLinks(doc, pageURL)
	filter := strings.ToLower(strings.TrimSpace(req.GetString("filter", "")))
	sameOrigin := req.GetBool("sameOrigin", true)
	limit := req.GetInt("limit", 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	var b strings.Builder
	fmt.Fprintf(&b, "页面: %s\n共发现 %d 个链接\n---\n", res.URL, len(links))
	count := 0
	for _, l := range links {
		if sameOrigin && !sameHost(pageURL, l.Href) {
			continue
		}
		if filter != "" {
			lowerText := strings.ToLower(l.Text)
			lowerHref := strings.ToLower(l.Href)
			if !strings.Contains(lowerText, filter) && !strings.Contains(lowerHref, filter) {
				continue
			}
		}
		count++
		if count > limit {
			fmt.Fprintf(&b, "（超过 limit=%d，已截断）\n", limit)
			break
		}
		if l.Text == "" {
			b.WriteString(l.Href + "\n")
			continue
		}
		b.WriteString(l.Text + "\t" + l.Href + "\n")
	}
	if count == 0 {
		b.WriteString("（没有符合条件的链接）\n")
	}
	return mcp.NewToolResultText(b.String()), nil
}

// sameHost 判断链接是否与页面同源。
func sameHost(page *url.URL, href string) bool {
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, page.Host)
}

// extractJSONPath 按 a.b[0].c 形式的路径从 JSON 取值。
func extractJSONPath(root any, path string) (any, error) {
	cur := root
	for _, segment := range strings.Split(path, ".") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		name := segment
		index := -1
		if i := strings.Index(segment, "["); i >= 0 {
			name = segment[:i]
			rest := segment[i+1:]
			if !strings.HasSuffix(rest, "]") {
				return nil, fmt.Errorf("数组下标缺少 ]")
			}
			n, err := strconv.Atoi(strings.TrimSuffix(rest, "]"))
			if err != nil {
				return nil, fmt.Errorf("数组下标 %q 不是整数", rest)
			}
			index = n
		}
		if name != "" {
			obj, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("路径 %q 处不是对象", name)
			}
			value, ok := obj[name]
			if !ok {
				return nil, fmt.Errorf("字段 %q 不存在", name)
			}
			cur = value
		}
		if index >= 0 {
			arr, ok := cur.([]any)
			if !ok {
				return nil, fmt.Errorf("路径 %q 处不是数组", segment)
			}
			if index >= len(arr) {
				return nil, fmt.Errorf("下标 %d 越界（长度 %d）", index, len(arr))
			}
			cur = arr[index]
		}
	}
	return cur, nil
}

// jsonTopLevelKeys 列出 JSON 顶层字段，便于 agent 自行纠正路径。
func jsonTopLevelKeys(payload any) string {
	obj, ok := payload.(map[string]any)
	if !ok {
		return "（顶层不是对象）"
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	return strings.Join(keys, ", ")
}

// truncateText 按字符截断，避免超长内容污染会话。
func truncateText(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	return s[:limit] + fmt.Sprintf("\n…（已截断，原文 %d 字节）", len(s))
}
