package crawlertools

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestImageURLPrefersDetailScene(t *testing.T) {
	// 真实页面里 DTL 与 PRV 顺序不定，必须按 imageScene 挑，不能靠位置。
	image := map[string]any{
		"infoList": []any{
			map[string]any{"imageScene": "H5_PRV", "url": "https://img.example/prev.jpg!style_x"},
			map[string]any{"imageScene": "H5_DTL", "url": "https://img.example/detail.jpg?x=1"},
		},
	}
	if got := imageURL(image); got != "https://img.example/detail.jpg" {
		t.Errorf("应选 H5_DTL，实际 %q", got)
	}

	// 没有 imageScene 时退到第一档
	plain := map[string]any{
		"infoList": []any{
			map[string]any{"url": "https://img.example/first.jpg"},
			map[string]any{"url": "https://img.example/second.jpg"},
		},
	}
	if got := imageURL(plain); got != "https://img.example/first.jpg" {
		t.Errorf("无 scene 时应取第一档，实际 %q", got)
	}

	// 完全没有 infoList 时用顶层 url
	top := map[string]any{"url": "https://img.example/top.jpg?a=1"}
	if got := imageURL(top); got != "https://img.example/top.jpg" {
		t.Errorf("应退回顶层 url，实际 %q", got)
	}
}

func TestSplitURLList(t *testing.T) {
	got := splitURLList("https://a/1.jpg\nhttps://a/2.jpg, https://a/3.jpg\nnot-a-url")
	if len(got) != 3 {
		t.Fatalf("应解析出 3 个地址，实际 %v", got)
	}
}

func TestDownloadImagesHandler(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(jpeg)
		case "/b.txt":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "not an image")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	req := mcp.CallToolRequest{}
	req.Params.Name = "download_images"
	req.Params.Arguments = map[string]any{
		"urls":   srv.URL + "/a.jpg\n" + srv.URL + "/b.txt",
		"dir":    dir,
		"prefix": "test",
	}
	res, err := handleDownloadImages(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "成功 1 张，失败 1 张") {
		t.Errorf("统计不符合预期:\n%s", text)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("应只落盘 1 个文件，实际 %d: %v", len(entries), entries)
	}
	if entries[0].Name() != "test-01.jpg" {
		t.Errorf("文件名 = %q", entries[0].Name())
	}
	info, err := os.Stat(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(jpeg)) {
		t.Errorf("文件大小 = %d, 期望 %d", info.Size(), len(jpeg))
	}
}

func TestDownloadImagesRequiresInput(t *testing.T) {
	req := mcp.CallToolRequest{}
	req.Params.Name = "download_images"
	req.Params.Arguments = map[string]any{}
	res, err := handleDownloadImages(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	if !res.IsError {
		t.Fatal("没有输入时应报错")
	}
}

func TestImageCandidatesPrefersOriginal(t *testing.T) {
	// notes_pre_post 存储：能构造原图地址，且排在最后的是调用方给的派生图
	modern := "http://sns-webpic-qc.xhscdn.com/202612141816/e03abcee/notes_pre_post/1040g3k0abc!h5_1080jpg"
	cands := imageCandidates(modern)
	if len(cands) != 3 {
		t.Fatalf("应给出 3 个候选，实际 %v", cands)
	}
	if cands[0] != "https://sns-img-qc.xhscdn.com/1040g3k0abc" {
		t.Errorf("首候选应为无路径原图，实际 %q", cands[0])
	}
	if !strings.Contains(cands[1], "/notes_pre_post/1040g3k0abc") {
		t.Errorf("次候选应保留 notes_pre_post 段，实际 %q", cands[1])
	}
	if cands[len(cands)-1] != modern {
		t.Errorf("末候选应回退到派生图，实际 %q", cands[len(cands)-1])
	}

	// 非小红书域名不应被改写
	foreign := imageCandidates("https://example.com/a.jpg")
	if len(foreign) != 1 || foreign[0] != "https://example.com/a.jpg" {
		t.Errorf("非 xhscdn 地址应原样返回，实际 %v", foreign)
	}

	// 哈希签名路径：没有原图可构造，只剩给定地址
	legacy := "http://sns-webpic-qc.xhscdn.com/202612141810/451b398e/1040g2sgxyz!h5_1080jpg"
	legacyCands := imageCandidates(legacy)
	if len(legacyCands) != 3 {
		t.Fatalf("老路径也应尝试无路径原图，实际 %v", legacyCands)
	}
	if legacyCands[0] != "https://sns-img-qc.xhscdn.com/1040g2sgxyz" {
		t.Errorf("老路径首候选应为无路径原图，实际 %q", legacyCands[0])
	}
	if legacyCands[len(legacyCands)-1] != legacy {
		t.Errorf("末候选应回退原地址，实际 %q", legacyCands[len(legacyCands)-1])
	}
}
