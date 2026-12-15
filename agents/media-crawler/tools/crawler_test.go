package crawlertools

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func mustParseDoc(t *testing.T, body string) *html.Node {
	t.Helper()
	doc, err := parseHTML([]byte(body))
	if err != nil {
		t.Fatalf("parseHTML 失败: %v", err)
	}
	return doc
}

func TestRenderMarkdownAndMeta(t *testing.T) {
	body := "<!doctype html><html lang=\"zh-CN\"><head><title>示例标题</title>" +
		"<meta name=\"description\" content=\"示例描述\">" +
		"<link rel=\"canonical\" href=\"https://example.com/canon\"></head>" +
		"<body><nav>导航区</nav><article>" +
		"<h1>大标题</h1><p>正文 <strong>加粗</strong> 与 <a href=\"/x\">链接</a></p>" +
		"<ul><li>第一条</li><li>第二条</li></ul>" +
		"<pre><code class=\"language-go\">fmt.Println(1)</code></pre>" +
		"</article></body></html>"

	doc := mustParseDoc(t, body)
	meta := extractMeta(doc)
	if meta.Title != "示例标题" {
		t.Errorf("Title = %q", meta.Title)
	}
	if meta.Description != "示例描述" {
		t.Errorf("Description = %q", meta.Description)
	}
	if meta.Canonical != "https://example.com/canon" {
		t.Errorf("Canonical = %q", meta.Canonical)
	}
	if meta.Lang != "zh-CN" {
		t.Errorf("Lang = %q", meta.Lang)
	}

	md := renderMarkdown(contentRoot(doc, true), true)
	for _, want := range []string{"# 大标题", "**加粗**", "[链接](/x)", "- 第一条", "- 第二条", "```go", "fmt.Println(1)"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 缺少 %q，实际内容:\n%s", want, md)
		}
	}
	if strings.Contains(md, "导航区") {
		t.Errorf("正文模式不应包含导航区，实际内容:\n%s", md)
	}

	full := renderMarkdown(contentRoot(doc, false), false)
	if !strings.Contains(full, "导航区") {
		t.Errorf("非正文模式应保留导航区，实际内容:\n%s", full)
	}
}

func TestRenderPlainTextKeepsHref(t *testing.T) {
	doc := mustParseDoc(t, "<body><p>看 <a href=\"https://e.com/a\">这里</a></p></body>")
	text := renderPlainText(contentRoot(doc, true), true)
	if !strings.Contains(text, "这里 (https://e.com/a)") {
		t.Errorf("纯文本应附带链接地址，实际: %q", text)
	}
}

func TestExtractLinksResolvesAndDedupes(t *testing.T) {
	doc := mustParseDoc(t, "<html><body>"+
		"<a href=\"/a\">A</a>"+
		"<a href=\"/a\">A2</a>"+
		"<a href=\"javascript:void(0)\">X</a>"+
		"<a href=\"#frag\">F</a>"+
		"</body></html>")
	page, err := url.Parse("https://example.com/p/1")
	if err != nil {
		t.Fatal(err)
	}
	links := extractLinks(doc, page)
	if len(links) != 1 {
		t.Fatalf("期望去重后 1 条链接，实际 %d: %+v", len(links), links)
	}
	if links[0].Href != "https://example.com/a" {
		t.Errorf("相对地址未解析: %q", links[0].Href)
	}
	if links[0].Text != "A" {
		t.Errorf("链接文本 = %q", links[0].Text)
	}
}

func TestFetchRawBasicsAndTruncation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<html><body><p>hello crawler</p></body></html>")
	}))
	defer srv.Close()

	res, err := fetchRaw(context.Background(), srv.URL, fetchOptions{})
	if err != nil {
		t.Fatalf("fetchRaw 失败: %v", err)
	}
	if res.Status != http.StatusOK {
		t.Errorf("状态码 = %d", res.Status)
	}
	if !strings.Contains(string(res.Body), "hello crawler") {
		t.Errorf("正文 = %q", string(res.Body))
	}
	if res.Truncated {
		t.Error("不应被截断")
	}

	truncatedRes, err := fetchRaw(context.Background(), srv.URL, fetchOptions{MaxBytes: 10})
	if err != nil {
		t.Fatalf("截断抓取失败: %v", err)
	}
	if !truncatedRes.Truncated || len(truncatedRes.Body) != 10 {
		t.Fatalf("截断不符合预期: truncated=%v len=%d", truncatedRes.Truncated, len(truncatedRes.Body))
	}
}

func TestFetchRawDecodesGBK(t *testing.T) {
	sample := "<html><head><meta charset=\"gbk\"><title>中文标题</title></head><body>中文正文</body></html>"
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(sample))
	if err != nil {
		t.Fatalf("GBK 编码失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		w.Write(encoded)
	}))
	defer srv.Close()

	res, err := fetchRaw(context.Background(), srv.URL, fetchOptions{})
	if err != nil {
		t.Fatalf("fetchRaw 失败: %v", err)
	}
	if !strings.Contains(string(res.Body), "中文正文") {
		t.Fatalf("GBK 未解码为 UTF-8: %q", string(res.Body))
	}
}

func TestFetchRawRespectsRobots(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "User-agent: *\nDisallow: /private\n")
			return
		}
		io.WriteString(w, "<html><body>secret</body></html>")
	}))
	defer srv.Close()

	if _, err := fetchRaw(context.Background(), srv.URL+"/private/page", fetchOptions{}); err == nil {
		t.Fatal("期望被 robots.txt 拦截")
	} else if !strings.Contains(err.Error(), "robots") {
		t.Errorf("错误信息应说明 robots: %v", err)
	}
	if _, err := fetchRaw(context.Background(), srv.URL+"/private/page", fetchOptions{IgnoreRobots: true}); err != nil {
		t.Fatalf("ignoreRobots 应放行: %v", err)
	}
	if _, err := fetchRaw(context.Background(), srv.URL+"/public/page", fetchOptions{}); err != nil {
		t.Fatalf("非受限路径应放行: %v", err)
	}
}

func TestRobotsDecisionLongestMatch(t *testing.T) {
	rules := robotsRules{
		disallow: []string{"/", "/tmp"},
		allow:    []string{"/public"},
	}
	cases := []struct {
		path string
		want bool
	}{
		{"/public/a", true},
		{"/other", false},
		{"/tmp/x", false},
	}
	for _, c := range cases {
		if got := robotsDecision(rules, c.path); got != c.want {
			t.Errorf("robotsDecision(%q) = %v, 期望 %v", c.path, got, c.want)
		}
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern  string
		s        string
		anchored bool
		want     bool
	}{
		{"/private", "/private/page", false, true},
		{"/private", "/public", false, false},
		{"/*.pdf", "/a.pdf", true, true},
		{"/*.pdf", "/a.pdf?x=1", true, false},
		{"/", "/anything", false, true},
	}
	for _, c := range cases {
		if got := matchGlob(c.pattern, c.s, c.anchored); got != c.want {
			t.Errorf("matchGlob(%q, %q, %v) = %v, 期望 %v", c.pattern, c.s, c.anchored, got, c.want)
		}
	}
}

func TestExtractJSONPath(t *testing.T) {
	payload := map[string]any{
		"data": map[string]any{
			"list": []any{
				map[string]any{"title": "A"},
				map[string]any{"title": "B"},
			},
		},
	}
	value, err := extractJSONPath(payload, "data.list[1].title")
	if err != nil {
		t.Fatalf("取值失败: %v", err)
	}
	if value != "B" {
		t.Errorf("取值 = %v, 期望 B", value)
	}
	if _, err := extractJSONPath(payload, "data.list[5].title"); err == nil {
		t.Error("越界下标应报错")
	}
	if _, err := extractJSONPath(payload, "missing.field"); err == nil {
		t.Error("不存在的字段应报错")
	}
}

func TestParseHeaderLines(t *testing.T) {
	headers := parseHeaderLines("Content-Type: application/json\nCookie: a=1\n# 注释\n非法行")
	if headers["Content-Type"] != "application/json" {
		t.Errorf("Content-Type = %q", headers["Content-Type"])
	}
	if headers["Cookie"] != "a=1" {
		t.Errorf("Cookie = %q", headers["Cookie"])
	}
	if len(headers) != 2 {
		t.Errorf("应只解析 2 个头，实际 %+v", headers)
	}
}
