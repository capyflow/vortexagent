package crawlertools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// noteHTML 是一个仿小红书 H5 页面：状态里带 undefined，正是真实页面会出现的情况。
const noteHTML = `<!doctype html><html><head><title>小红书</title></head><body>
<script>window.__INITIAL_STATE__={"noteData":{"data":{"noteData":{"noteId":"abc123","type":"normal","title":"Rust 版本的rpi 桌面端来了","desc":"#Pi[话题]# #rpi[话题]#","time":1797178050000,"user":{"userId":"u1","nickName":"Bigfish"},"tagList":[{"name":"Pi"},{"name":"rpi"}],"interactInfo":{"likedCount":"8","collectedCount":"13","commentCount":"1"},"imageList":[{"width":1440,"height":2400,"infoList":[{"imageScene":"H5_DTL","url":"https://img.example/1-big.jpg?sign=2"},{"imageScene":"H5_PRV","url":"https://img.example/1.jpg?sign=1"}]}]},"commentData":{"comments":[{"content":"漫游连接是怎么做出来的？","likeCount":"0","time":1797203246000,"user":{"nickname":"夏訦"}}]}}},"jsAssetsList":undefined,"noteData2":NaN}</script>
</body></html>`

func TestExtractPageStateSanitizesJSLiterals(t *testing.T) {
	state, err := extractPageState([]byte(noteHTML))
	if err != nil {
		t.Fatalf("解析页面状态失败: %v", err)
	}
	if _, ok := state["noteData"]; !ok {
		t.Fatalf("缺少 noteData: %+v", state)
	}
	if v, ok := state["jsAssetsList"]; !ok || v != nil {
		t.Errorf("undefined 应被替换为 null, got %#v (present=%v)", v, ok)
	}
	if v, ok := state["noteData2"]; !ok || v != nil {
		t.Errorf("NaN 应被替换为 null, got %#v (present=%v)", v, ok)
	}
}

func TestExtractPageStateKeepsQuotedUndefined(t *testing.T) {
	html := []byte(`<script>window.__INITIAL_STATE__={"a":"myundefinedvalue","b":undefined}</script>`)
	state, err := extractPageState(html)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if state["a"] != "myundefinedvalue" {
		t.Errorf("字符串内容被改坏: %#v", state["a"])
	}
	if state["b"] != nil {
		t.Errorf("裸 undefined 应变成 null: %#v", state["b"])
	}
}

func TestNormalizeNotePicksRichestNode(t *testing.T) {
	state, err := extractPageState([]byte(noteHTML))
	if err != nil {
		t.Fatal(err)
	}
	raw := findNote(state)
	if raw == nil {
		t.Fatal("没找到笔记对象")
	}
	note := normalizeNote(raw, "https://www.xiaohongshu.com/explore/abc123", 20)
	if note.NoteID != "abc123" {
		t.Errorf("NoteID = %q", note.NoteID)
	}
	if note.Title != "Rust 版本的rpi 桌面端来了" {
		t.Errorf("Title = %q", note.Title)
	}
	if note.Author.Nickname != "Bigfish" {
		t.Errorf("作者 = %q", note.Author.Nickname)
	}
	if len(note.Tags) != 2 || note.Tags[0] != "Pi" {
		t.Errorf("话题 = %v", note.Tags)
	}
	if note.Interact["liked"] != "8" || note.Interact["collected"] != "13" {
		t.Errorf("互动 = %v", note.Interact)
	}
	if len(note.Images) != 1 {
		t.Fatalf("图片数 = %d", len(note.Images))
	}
	if note.Images[0].URL != "https://img.example/1-big.jpg" {
		t.Errorf("应取最高分辨率且去掉查询串，实际 %q", note.Images[0].URL)
	}
	if !strings.HasSuffix(note.PublishedAt, "+08:00") {
		t.Errorf("发布时间应带 +08:00 时区: %q", note.PublishedAt)
	}

	comments := normalizeComments(findComments(state), 10)
	if len(comments) != 1 || comments[0].User != "夏訦" {
		t.Fatalf("评论 = %+v", comments)
	}
}

func TestFetchNoteHandler(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		if ua := r.Header.Get("User-Agent"); !strings.Contains(ua, "iPhone") {
			t.Errorf("fetch_note 应使用移动端 UA，实际 %q", ua)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, noteHTML)
	}))
	defer srv.Close()

	req := mcp.CallToolRequest{}
	req.Params.Name = "fetch_note"
	req.Params.Arguments = map[string]any{"url": srv.URL}

	res, err := handleFetchNote(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	if res.IsError {
		t.Fatalf("工具返回错误: %+v", res.Content)
	}
	text := textOf(t, res)
	for _, want := range []string{"标题: Rust 版本的rpi 桌面端来了", "作者: Bigfish", "图片: 1 张", "夏訦", "https://img.example/1-big.jpg"} {
		if !strings.Contains(text, want) {
			t.Errorf("输出缺少 %q，实际:\n%s", want, text)
		}
	}

	// json 格式应可直接解析
	req.Params.Arguments = map[string]any{"url": srv.URL, "format": "json"}
	res, err = handleFetchNote(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	text = textOf(t, res)
	_, payload, ok := strings.Cut(text, "---\n")
	if !ok {
		t.Fatalf("json 输出缺少分隔线:\n%s", text)
	}
	var note noteResult
	if err := json.Unmarshal([]byte(payload), &note); err != nil {
		t.Fatalf("json 输出解析失败: %v\n%s", err, payload)
	}
	if note.NoteID != "abc123" {
		t.Errorf("json NoteID = %q", note.NoteID)
	}
}

func TestFetchNoteRejectsLoginPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<html><body><div>登录后可查看更多内容</div><a href="/login?redirectPath=x">登录</a></body></html>`)
	}))
	defer srv.Close()

	req := mcp.CallToolRequest{}
	req.Params.Name = "fetch_note"
	req.Params.Arguments = map[string]any{"url": srv.URL}
	res, err := handleFetchNote(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	if !res.IsError {
		t.Fatal("登录页应返回错误")
	}
	if text := textOf(t, res); !strings.Contains(text, "登录") {
		t.Errorf("错误信息应提示登录: %q", text)
	}
}

// textOf 取出工具结果里的文本。
func textOf(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("结果没有内容")
	}
	content, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("结果不是文本: %T", res.Content[0])
	}
	return content.Text
}
