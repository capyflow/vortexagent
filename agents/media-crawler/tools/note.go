package crawlertools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// mobileUserAgent 是以移动端身份访问内容型站点用的 UA。
//
// 小红书这类站点对桌面端未登录请求直接 302 到 /login，而移动端 H5 页面
// 会把笔记数据内嵌在 window.__INITIAL_STATE__ 里，拿到即可解析。
const mobileUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"

// noteAuthor 是笔记作者。
type noteAuthor struct {
	Nickname string `json:"nickname"`
	UserID   string `json:"userId"`
}

// noteImage 是笔记里的一张图。
type noteImage struct {
	Index  int    `json:"index"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}

// noteComment 是一条评论。
type noteComment struct {
	User    string `json:"user"`
	Content string `json:"content"`
	Likes   string `json:"likes"`
	At      string `json:"at"`
}

// noteResult 是从页面状态里归一化出来的笔记数据。
type noteResult struct {
	NoteID      string            `json:"noteId"`
	Type        string            `json:"type"`
	Title       string            `json:"title"`
	Desc        string            `json:"desc"`
	Tags        []string          `json:"tags"`
	PublishedAt string            `json:"publishedAt"`
	Author      noteAuthor        `json:"author"`
	Interact    map[string]string `json:"interact"`
	Images      []noteImage       `json:"images"`
	Comments    []noteComment     `json:"comments"`
	Video       *noteVideo        `json:"video,omitempty"`
	SourceURL   string            `json:"sourceURL"`
}

// extractPageState 从 HTML 里取出 window.__INITIAL_STATE__ 的 JSON 对象。
//
// 这些页面状态是 JS 字面量，里面可能出现 undefined / NaN 这类 JSON 非法值，
// 解析前统一替换成 null。
func extractPageState(body []byte) (map[string]any, error) {
	marker := []byte("__INITIAL_STATE__")
	idx := bytes.Index(body, marker)
	if idx < 0 {
		return nil, errors.New("页面里没有 window.__INITIAL_STATE__")
	}
	rest := body[idx:]
	eq := bytes.IndexByte(rest, '=')
	if eq < 0 {
		return nil, errors.New("页面状态缺少赋值符号")
	}
	rest = rest[eq+1:]
	if end := bytes.Index(rest, []byte("</script>")); end >= 0 {
		rest = rest[:end]
	}
	text := strings.TrimSpace(string(rest))
	text = strings.TrimSuffix(text, ";")
	// 兜底：截到最外层大括号，避免前缀还有 JSON.parse( 之类的包装。
	if start := strings.IndexByte(text, '{'); start > 0 {
		text = text[start:]
	}
	if end := strings.LastIndexByte(text, '}'); end >= 0 && end < len(text)-1 {
		text = text[:end+1]
	}
	text = sanitizeStateJSON(text)

	var state map[string]any
	if err := json.Unmarshal([]byte(text), &state); err != nil {
		return nil, fmt.Errorf("解析页面状态失败: %w", err)
	}
	return state, nil
}

// sanitizeStateJSON 把 JS 专有的 undefined / NaN / Infinity 换成 null。
func sanitizeStateJSON(text string) string {
	replacer := func(token string) {
		var b strings.Builder
		for i := 0; i < len(text); {
			if strings.HasPrefix(text[i:], token) && isBareToken(text, i, len(token)) {
				b.WriteString("null")
				i += len(token)
				continue
			}
			b.WriteByte(text[i])
			i++
		}
		text = b.String()
	}
	replacer("undefined")
	replacer("NaN")
	replacer("Infinity")
	return text
}

// isBareToken 判断 text[i:i+n] 是否是独立的字面量（前后不是标识符字符），
// 避免把 "myundefinedvalue" 这类字符串内容改坏。
func isBareToken(text string, i, n int) bool {
	before := byte(0)
	if i > 0 {
		before = text[i-1]
	}
	after := byte(0)
	if i+n < len(text) {
		after = text[i+n]
	}
	isIdent := func(c byte) bool {
		return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	if isIdent(before) || isIdent(after) {
		return false
	}
	// 字符串里的 may 也存在，但状态 JSON 里裸 token 只出现在值位置；
	// 用引号数量做粗校验：引号未闭合时不动。
	return strings.Count(text[:i], "\"")%2 == 0
}

// findNote 在页面状态里找出笔记对象。
//
// 不同端（H5 / 桌面 / 预载数据）路径不一致，这里按"含 noteId 且字段最多"
// 打分挑选，比写死路径更能扛改版。
func findNote(state any) map[string]any {
	var best map[string]any
	bestScore := 0
	var walk func(any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if _, ok := node["noteId"]; ok {
				score := 0
				for _, key := range []string{"title", "desc", "imageList", "user", "interactInfo", "tagList", "time", "type"} {
					if _, ok := node[key]; ok {
						score++
					}
				}
				if score > bestScore {
					best, bestScore = node, score
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(state)
	return best
}

// findComments 找到评论数组（元素带 content 的列表里最长的那组）。
func findComments(state any) []any {
	var best []any
	var walk func(any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			for _, child := range node {
				walk(child)
			}
		case []any:
			if len(node) > len(best) {
				if first, ok := node[0].(map[string]any); ok {
					if _, hasContent := first["content"]; hasContent {
						if _, hasUser := first["user"]; hasUser {
							best = node
						}
					}
				}
			}
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(state)
	return best
}

// stringValue 取 map 里第一个存在的字符串字段。
func stringValue(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			switch typed := v.(type) {
			case string:
				return typed
			case float64:
				return fmt.Sprintf("%g", typed)
			case map[string]any:
				// 小红书有的字段是 {"name": "..."} 形式
				if name, ok := typed["name"].(string); ok {
					return name
				}
			}
		}
	}
	return ""
}

// intValue 取 map 里的整数值。JSON 解出来是 float64，
// 但同一份结构在测试或内部构造时可能是 int / int64 / json.Number。
func intValue(m map[string]any, keys ...string) int {
	for _, key := range keys {
		v, ok := m[key]
		if !ok {
			continue
		}
		switch typed := v.(type) {
		case float64:
			return int(typed)
		case float32:
			return int(typed)
		case int:
			return typed
		case int64:
			return int(typed)
		case json.Number:
			if n, err := typed.Int64(); err == nil {
				return int(n)
			}
		}
	}
	return 0
}

// timeValue 取毫秒时间戳并格式化为 +08:00。
func timeValue(m map[string]any) string {
	ms := intValue(m, "time", "createTime", "timestamp")
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(int64(ms)).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05 -07:00")
}

// normalizeNote 把原始对象转成固定字段的 noteResult。
func normalizeNote(raw map[string]any, sourceURL string, maxImages int) noteResult {
	note := noteResult{
		NoteID:      stringValue(raw, "noteId", "note_id", "id"),
		Type:        stringValue(raw, "type"),
		Title:       stringValue(raw, "title"),
		Desc:        stringValue(raw, "desc", "description"),
		PublishedAt: timeValue(raw),
		SourceURL:   sourceURL,
	}

	if user, ok := raw["user"].(map[string]any); ok {
		note.Author = noteAuthor{
			Nickname: stringValue(user, "nickName", "nickname", "name"),
			UserID:   stringValue(user, "userId", "user_id", "id"),
		}
	}

	if tags, ok := raw["tagList"].([]any); ok {
		for _, tag := range tags {
			if m, ok := tag.(map[string]any); ok {
				if name := stringValue(m, "name"); name != "" {
					note.Tags = append(note.Tags, name)
				}
			}
		}
	}

	if interact, ok := raw["interactInfo"].(map[string]any); ok {
		note.Interact = map[string]string{
			"liked":     stringValue(interact, "likedCount", "liked"),
			"collected": stringValue(interact, "collectedCount", "collected"),
			"comments":  stringValue(interact, "commentCount", "comments"),
			"shared":    stringValue(interact, "shareCount", "shared"),
		}
	}

	note.Video = pickBestVideo(raw)

	if images, ok := raw["imageList"].([]any); ok {
		for i, item := range images {
			if maxImages > 0 && len(note.Images) >= maxImages {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			url := imageURL(m)
			if url == "" {
				continue
			}
			note.Images = append(note.Images, noteImage{
				Index:  i + 1,
				Width:  intValue(m, "width"),
				Height: intValue(m, "height"),
				URL:    url,
			})
		}
	}
	return note
}

// imageURL 取图片地址。
//
// infoList 里通常有两档：H5_DTL（详情图，1080 宽）与 H5_PRV（预览图，240 宽）。
// 必须挑 DTL，取 PRV 会得到几十 KB 的缩略图。没有 infoList 时退回顶层 url。
func imageURL(m map[string]any) string {
	if list, ok := m["infoList"].([]any); ok {
		var detail, first string
		for i, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			url := strings.Split(stringValue(entry, "url"), "?")[0]
			if url == "" {
				continue
			}
			if i == 0 && first == "" {
				first = url
			}
			scene := strings.ToUpper(stringValue(entry, "imageScene"))
			if strings.Contains(scene, "DTL") || strings.Contains(scene, "DETAIL") {
				detail = url
				break
			}
		}
		if detail != "" {
			return detail
		}
		if first != "" {
			return first
		}
	}
	return strings.Split(stringValue(m, "urlDefault", "url", "urlPre"), "?")[0]
}

// normalizeComments 归一化评论。
func normalizeComments(list []any, limit int) []noteComment {
	var out []noteComment
	for _, item := range list {
		if limit > 0 && len(out) >= limit {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		comment := noteComment{
			Content: stringValue(m, "content"),
			Likes:   stringValue(m, "likeCount"),
			At:      timeValue(m),
		}
		if user, ok := m["user"].(map[string]any); ok {
			comment.User = stringValue(user, "nickname", "nickName", "name")
		} else if user, ok := m["userInfo"].(map[string]any); ok {
			comment.User = stringValue(user, "nickname", "nickName", "name")
		}
		if comment.Content == "" {
			continue
		}
		out = append(out, comment)
	}
	return out
}

// hasHeader 判断请求头里是否已有某个 key（大小写不敏感）。
func hasHeader(headers map[string]string, key string) bool {
	for k := range headers {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// formatNoteText 把笔记渲染成人可读文本。
func formatNoteText(note noteResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "笔记ID: %s\n", note.NoteID)
	if note.Type != "" {
		fmt.Fprintf(&b, "类型: %s\n", note.Type)
	}
	fmt.Fprintf(&b, "标题: %s\n", note.Title)
	if note.Author.Nickname != "" {
		fmt.Fprintf(&b, "作者: %s（%s）\n", note.Author.Nickname, note.Author.UserID)
	}
	if note.PublishedAt != "" {
		fmt.Fprintf(&b, "发布: %s\n", note.PublishedAt)
	}
	if len(note.Tags) > 0 {
		fmt.Fprintf(&b, "话题: %s\n", strings.Join(note.Tags, "、"))
	}
	if note.Interact != nil {
		fmt.Fprintf(&b, "互动: 赞 %s · 收藏 %s · 评论 %s · 分享 %s\n",
			note.Interact["liked"], note.Interact["collected"], note.Interact["comments"], note.Interact["shared"])
	}
	fmt.Fprintf(&b, "图片: %d 张\n评论: %d 条\n", len(note.Images), len(note.Comments))
	if note.Video != nil {
		line := fmt.Sprintf("视频: %dx%d, %d 秒", note.Video.Width, note.Video.Height, note.Video.Duration)
		if note.Video.Quality != "" {
			line += "（" + note.Video.Quality + "/" + note.Video.Codec + "）"
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("---\n正文:\n")
	if strings.TrimSpace(note.Desc) == "" {
		b.WriteString("（无文字正文）\n")
	} else {
		b.WriteString(note.Desc + "\n")
	}
	if len(note.Images) > 0 {
		b.WriteString("\n图片:\n")
		for _, img := range note.Images {
			if img.Width > 0 {
				fmt.Fprintf(&b, "%d. %dx%d %s\n", img.Index, img.Width, img.Height, img.URL)
			} else {
				fmt.Fprintf(&b, "%d. %s\n", img.Index, img.URL)
			}
		}
	}
	if len(note.Comments) > 0 {
		b.WriteString("\n评论:\n")
		for _, c := range note.Comments {
			fmt.Fprintf(&b, "- %s: %s（%s 赞, %s）\n", c.User, c.Content, c.Likes, c.At)
		}
	}
	return b.String()
}

// handleFetchNote 处理 fetch_note：以移动端身份抓内容型站点的 H5 页面，
// 解析页面内嵌状态，输出笔记字段。
func handleFetchNote(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rawURL := strings.TrimSpace(req.GetString("url", ""))
	if rawURL == "" {
		return mcp.NewToolResultError("url 必填"), nil
	}
	opts := optionsFromRequest(req)
	if opts.Headers == nil {
		opts.Headers = map[string]string{}
	}
	if !hasHeader(opts.Headers, "User-Agent") {
		opts.Headers["User-Agent"] = mobileUserAgent
	}

	res, err := fetchRaw(ctx, rawURL, opts)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if !isHTMLContent(res.ContentType, res.Body) {
		return mcp.NewToolResultError(fmt.Sprintf("返回的不是 HTML（%s），这不是内容页；改用 fetch_page 或 fetch_json", res.ContentType)), nil
	}

	state, err := extractPageState(res.Body)
	if err != nil {
		body := string(res.Body)
		if strings.Contains(body, "/login?redirectPath") || strings.Contains(body, "登录") {
			return mcp.NewToolResultError(fmt.Sprintf("%v；页面看起来是登录页——该内容需要登录态，请用 playwright 打开原地址，在浏览器里登录后再抓", err)), nil
		}
		return mcp.NewToolResultError(fmt.Sprintf("%v；可改用 fetch_page format=html 自行查看结构", err)), nil
	}

	rawNote := findNote(state)
	if rawNote == nil {
		return mcp.NewToolResultError("页面状态里没有笔记对象（可能未登录或页面改版）；请用 fetch_page format=html 查看结构"), nil
	}

	maxImages := req.GetInt("maxImages", 20)
	if maxImages <= 0 {
		maxImages = 20
	}
	if maxImages > 100 {
		maxImages = 100
	}
	note := normalizeNote(rawNote, res.URL, maxImages)
	if req.GetBool("includeComments", true) {
		limit := 50
		note.Comments = normalizeComments(findComments(state), limit)
	}

	header := fmt.Sprintf("地址: %s\n状态: %d\n大小: %d 字节\n", res.URL, res.Status, res.BytesRead)

	if strings.EqualFold(req.GetString("format", "text"), "json") {
		payload, err := json.MarshalIndent(note, "", "  ")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("序列化失败: %v", err)), nil
		}
		return mcp.NewToolResultText(header + "---\n" + string(payload)), nil
	}
	return mcp.NewToolResultText(header + "---\n" + formatNoteText(note)), nil
}
