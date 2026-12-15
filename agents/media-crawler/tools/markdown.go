package crawlertools

import (
	"bytes"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// pageMeta 是从文档里提取的元信息。
type pageMeta struct {
	Title       string
	Description string
	Canonical   string
	Lang        string
}

// link 是页面里的一个超链接。
type link struct {
	Text string
	Href string
}

// blockTags 是需要单独成段的标签。
var blockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"header": true, "footer": true, "aside": true, "nav": true, "form": true,
	"figure": true, "figcaption": true, "address": true, "fieldset": true,
	"dl": true, "dt": true, "dd": true, "hgroup": true, "center": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "li": true, "blockquote": true, "pre": true,
	"table": true, "tr": true, "td": true, "th": true, "hr": true, "br": true,
}

// skipTags 的内容直接丢弃（脚本、样式、嵌入对象等）。
var skipTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "svg": true, "iframe": true,
	"head": true, "template": true, "canvas": true, "video": true, "audio": true,
	"object": true, "embed": true, "math": true, "map": true, "area": true,
}

// navigationTags 在按"正文模式"提取时整块跳过的导航类结构。
var navigationTags = map[string]bool{
	"nav": true, "aside": true, "footer": true, "header": true, "form": true,
}

// parseHTML 解析 HTML 正文。
func parseHTML(body []byte) (*html.Node, error) {
	return html.Parse(bytes.NewReader(body))
}

// elementText 收集节点下的纯文本（跳过脚本样式等）。
func elementText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type != html.ElementNode {
			for c := node.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			return
		}
		if skipTags[node.Data] {
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// attrValue 读取元素属性。
func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// findFirstTag 按深度优先找第一个指定标签。
func findFirstTag(n *html.Node, tags ...string) *html.Node {
	want := make(map[string]bool, len(tags))
	for _, t := range tags {
		want[t] = true
	}
	var found *html.Node
	var walk func(*html.Node) bool
	walk = func(node *html.Node) bool {
		if node.Type == html.ElementNode && want[node.Data] {
			found = node
			return true
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(n)
	return found
}

// extractMeta 提取标题、描述、canonical 与语言。
func extractMeta(doc *html.Node) pageMeta {
	var meta pageMeta
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "html":
				if lang := attrValue(n, "lang"); lang != "" && meta.Lang == "" {
					meta.Lang = lang
				}
			case "title":
				if meta.Title == "" {
					meta.Title = strings.TrimSpace(elementText(n))
				}
			case "meta":
				name := strings.ToLower(attrValue(n, "name"))
				prop := strings.ToLower(attrValue(n, "property"))
				content := strings.TrimSpace(attrValue(n, "content"))
				if content == "" {
					break
				}
				switch {
				case name == "description" && meta.Description == "":
					meta.Description = content
				case name == "og:title" && meta.Title == "":
					meta.Title = content
				case prop == "og:description" && meta.Description == "":
					meta.Description = content
				}
			case "link":
				if strings.EqualFold(attrValue(n, "rel"), "canonical") && meta.Canonical == "" {
					meta.Canonical = strings.TrimSpace(attrValue(n, "href"))
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return meta
}

// contentRoot 选择正文根节点：优先 article，其次 main，最后 body。
// mainOnly 为 false 时直接用 body（用于不想丢侧栏信息的场景）。
func contentRoot(doc *html.Node, mainOnly bool) *html.Node {
	if mainOnly {
		if n := findFirstTag(doc, "article"); n != nil {
			return n
		}
		if n := findFirstTag(doc, "main"); n != nil {
			return n
		}
	}
	if n := findFirstTag(doc, "body"); n != nil {
		return n
	}
	return doc
}

// --- Markdown 渲染 ---

const brPlaceholder = "\x00"

// renderMarkdown 把正文根节点渲染为 Markdown。
func renderMarkdown(root *html.Node, mainOnly bool) string {
	blocks := renderBlocks(root, 0, mainOnly)
	out := strings.Join(blocks, "\n\n")
	return normalizeBlocks(out)
}

// renderBlocks 把节点渲染成若干独立段落。
func renderBlocks(n *html.Node, depth int, mainOnly bool) []string {
	if n == nil {
		return nil
	}
	if n.Type == html.TextNode {
		if s := strings.TrimSpace(collapseSpaces(n.Data)); s != "" {
			return []string{s}
		}
		return nil
	}
	if n.Type != html.ElementNode || skipTags[n.Data] {
		return nil
	}
	if mainOnly && navigationTags[n.Data] {
		return nil
	}

	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		text := strings.TrimSpace(collapseSpaces(elementText(n)))
		if text == "" {
			return nil
		}
		return []string{strings.Repeat("#", level) + " " + text}
	case "ul", "ol":
		items := renderList(n, depth, mainOnly)
		if len(items) == 0 {
			return nil
		}
		return []string{strings.Join(items, "\n")}
	case "blockquote":
		inner := strings.Join(renderBlocksOf(n, depth, mainOnly), "\n\n")
		if strings.TrimSpace(inner) == "" {
			return nil
		}
		lines := strings.Split(inner, "\n")
		for i, line := range lines {
			if line == "" {
				lines[i] = ">"
			} else {
				lines[i] = "> " + line
			}
		}
		return []string{strings.Join(lines, "\n")}
	case "pre":
		text := strings.TrimRight(elementText(n), "\n")
		if strings.TrimSpace(text) == "" {
			return nil
		}
		lang := codeLanguage(n)
		return []string{"```" + lang + "\n" + text + "\n```"}
	case "hr":
		return []string{"---"}
	case "table":
		if t := renderTable(n, depth); t != "" {
			return []string{t}
		}
		return nil
	case "br":
		return []string{""}
	}

	// 其余块级容器：把子节点按"行内 / 块级"分别累积。
	var out []string
	var inline strings.Builder
	flush := func() {
		if s := strings.TrimSpace(collapseSpaces(inline.String())); s != "" {
			out = append(out, s)
		}
		inline.Reset()
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			inline.WriteString(c.Data)
			continue
		}
		if c.Type != html.ElementNode {
			continue
		}
		if skipTags[c.Data] {
			continue
		}
		if blockTags[c.Data] {
			flush()
			out = append(out, renderBlocks(c, depth, mainOnly)...)
			continue
		}
		inline.WriteString(renderInline(c))
	}
	flush()
	return out
}

// renderBlocksOf 渲染容器的所有子段落。
func renderBlocksOf(n *html.Node, depth int, mainOnly bool) []string {
	var out []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, renderBlocks(c, depth, mainOnly)...)
	}
	return out
}

// renderList 渲染有序/无序列表。
func renderList(list *html.Node, depth int, mainOnly bool) []string {
	ordered := list.Data == "ol"
	indent := strings.Repeat("  ", depth)
	index := 0
	var items []string
	for c := list.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "li" {
			continue
		}
		index++
		marker := "- "
		if ordered {
			marker = strconv.Itoa(index) + ". "
		}
		body := strings.Join(renderBlocksOf(c, depth+1, mainOnly), "\n\n")
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		lines := strings.Split(body, "\n")
		var b strings.Builder
		b.WriteString(indent + marker + lines[0])
		pad := indent + strings.Repeat(" ", len(marker))
		for _, line := range lines[1:] {
			if line == "" {
				b.WriteString("\n")
				continue
			}
			b.WriteString("\n" + pad + line)
		}
		items = append(items, b.String())
	}
	return items
}

// codeLanguage 从 pre>code 的 class 里推断代码语言。
func codeLanguage(pre *html.Node) string {
	code := findFirstTag(pre, "code")
	if code == nil {
		return ""
	}
	for _, class := range strings.Fields(attrValue(code, "class")) {
		if strings.HasPrefix(class, "language-") {
			return strings.TrimPrefix(class, "language-")
		}
		if strings.HasPrefix(class, "lang-") {
			return strings.TrimPrefix(class, "lang-")
		}
	}
	return ""
}

// renderTable 渲染 Markdown 表格（首行作为表头）。
func renderTable(table *html.Node, depth int) string {
	var rows [][]string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "tr" {
			var cells []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
					cells = append(cells, strings.ReplaceAll(strings.TrimSpace(collapseSpaces(elementText(c))), "|", "\\|"))
				}
			}
			if len(cells) > 0 {
				rows = append(rows, cells)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(table)
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		if len(r) > width {
			width = len(r)
		}
	}
	var b strings.Builder
	for i, r := range rows {
		for len(r) < width {
			r = append(r, "")
		}
		b.WriteString("| " + strings.Join(r, " | ") + " |\n")
		if i == 0 {
			sep := make([]string, width)
			for j := range sep {
				sep[j] = "---"
			}
			b.WriteString("| " + strings.Join(sep, " | ") + " |\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// renderInline 渲染行内节点。
func renderInline(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.Type != html.ElementNode || skipTags[n.Data] {
		return ""
	}
	text := func() string { return strings.TrimSpace(collapseSpaces(elementText(n))) }
	switch n.Data {
	case "br":
		return brPlaceholder
	case "strong", "b":
		if t := text(); t != "" {
			return "**" + t + "**"
		}
		return ""
	case "em", "i":
		if t := text(); t != "" {
			return "*" + t + "*"
		}
		return ""
	case "del", "s", "strike":
		if t := text(); t != "" {
			return "~~" + t + "~~"
		}
		return ""
	case "code":
		if t := strings.TrimSpace(elementText(n)); t != "" {
			return "`" + t + "`"
		}
		return ""
	case "img":
		src := attrValue(n, "src")
		if src == "" {
			src = attrValue(n, "data-src")
		}
		if src == "" {
			return ""
		}
		alt := strings.TrimSpace(attrValue(n, "alt"))
		return "![" + alt + "](" + src + ")"
	case "a":
		href := strings.TrimSpace(attrValue(n, "href"))
		t := text()
		if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			return t
		}
		if t == "" {
			return href
		}
		return "[" + t + "](" + href + ")"
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(renderInline(c))
	}
	return b.String()
}

// collapseSpaces 把连续空白压成单个空格，但保留换行占位符。
func collapseSpaces(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0':
			space = true
		default:
			if space {
				b.WriteByte(' ')
				space = false
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// normalizeBlocks 规整空行与换行占位符。
func normalizeBlocks(s string) string {
	s = strings.ReplaceAll(s, brPlaceholder, "\n")
	lines := strings.Split(s, "\n")
	var out []string
	blank := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " ")
		if strings.TrimSpace(line) == "" {
			blank++
			if blank > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// renderPlainText 渲染纯文本：块级换行，链接附上目标地址。
func renderPlainText(root *html.Node, mainOnly bool) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode || skipTags[n.Data] {
			return
		}
		if mainOnly && navigationTags[n.Data] {
			return
		}
		if n.Data == "a" {
			text := strings.TrimSpace(collapseSpaces(elementText(n)))
			href := strings.TrimSpace(attrValue(n, "href"))
			if text != "" {
				b.WriteString(text)
			}
			if href != "" && !strings.HasPrefix(strings.ToLower(href), "javascript:") {
				b.WriteString(" (" + href + ")")
			}
			return
		}
		isBlock := blockTags[n.Data]
		if isBlock {
			b.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if isBlock {
			b.WriteString("\n")
		}
	}
	walk(root)
	var lines []string
	for _, line := range strings.Split(b.String(), "\n") {
		if line = strings.TrimSpace(collapseSpaces(line)); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}
