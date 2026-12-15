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

func TestPickBestVideoPrefersH264ThenResolution(t *testing.T) {
	note := map[string]any{
		"video": map[string]any{
			"consumer": map[string]any{"originVideoKey": "KEY123"},
			"media": map[string]any{
				"video": map[string]any{"md5": "aad2879bad4c927f42182b18225d44cd"},
				"stream": map[string]any{
					"h264": []any{
						map[string]any{"masterUrl": "https://v/720.mp4", "width": 720, "height": 1280, "size": 5000000, "qualityType": "HD", "videoDuration": 28000},
						map[string]any{"masterUrl": "https://v/1080.mp4", "width": 1080, "height": 1920, "size": 9000000, "qualityType": "FHD", "videoDuration": 28000},
					},
					"h265": []any{
						map[string]any{"masterUrl": "https://v/4k.mp4", "width": 2160, "height": 3840, "size": 30000000},
					},
				},
			},
		},
	}
	got := pickBestVideo(note)
	if got == nil {
		t.Fatal("没解析出视频")
	}
	if got.URL != "https://v/1080.mp4" {
		t.Errorf("应优先 h264 且分辨率最高，实际 %q", got.URL)
	}
	if got.Codec != "h264" || got.Duration != 28 {
		t.Errorf("字段不对: %+v", got)
	}
	if got.OriginalURL != "https://sns-video-bd.xhscdn.com/KEY123" {
		t.Errorf("原片地址应来自 originVideoKey，实际 %q", got.OriginalURL)
	}
	if got.MD5 != "aad2879bad4c927f42182b18225d44cd" {
		t.Errorf("md5 应解析自 media.video.md5，实际 %q", got.MD5)
	}

	// h264 为空时降级到 h265
	note["video"].(map[string]any)["media"].(map[string]any)["stream"].(map[string]any)["h264"] = []any{}
	if got := pickBestVideo(note); got == nil || got.Codec != "h265" {
		t.Errorf("h264 无货时应降级到 h265，实际 %+v", got)
	}

	// 没有 video 字段的图文笔记
	if got := pickBestVideo(map[string]any{"noteId": "x"}); got != nil {
		t.Errorf("图文笔记不该有视频，实际 %+v", got)
	}
}

const videoNoteHTML = `<html><head><title>小红书</title></head><body>
<script>window.__INITIAL_STATE__={"noteData":{"data":{"noteData":{"noteId":"vid001","type":"video","title":"","desc":"方言","imageList":[],"video":{"media":{"videoId":1,"stream":{"h264":[{"masterUrl":"ABS_URL/v.mp4","width":720,"height":1280,"size":5185493,"qualityType":"HD","videoDuration":27966,"format":"mp4","videoCodec":"h264"}]}}}}}}}</script>
</body></html>`

func TestDownloadVideoFromNote(t *testing.T) {
	payload := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/robots.txt":
			http.NotFound(w, r)
		case r.URL.Path == "/note":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, strings.ReplaceAll(videoNoteHTML, "ABS_URL", srv.URL))
		case r.URL.Path == "/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	req := mcp.CallToolRequest{}
	req.Params.Name = "download_video"
	// 笔记状态里的 masterUrl 是相对路径，测试里换成绝对地址
	req.Params.Arguments = map[string]any{"noteUrl": srv.URL + "/note", "dir": dir}

	// 走"解析笔记页 → 取 masterUrl → 下载"的完整链路
	res, err := handleDownloadVideo(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	if res.IsError {
		t.Fatalf("工具返回错误: %+v", res.Content)
	}
	text := textOf(t, res)
	if !strings.Contains(text, "video/mp4") {
		t.Errorf("输出应含类型:\n%s", text)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("应落盘 1 个文件，实际 %v", entries)
	}
	if !strings.HasSuffix(entries[0].Name(), ".mp4") {
		t.Errorf("文件名应带 mp4 后缀: %q", entries[0].Name())
	}
	info, err := os.Stat(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(payload)) {
		t.Errorf("大小 = %d, 期望 %d", info.Size(), len(payload))
	}
}

func TestDownloadVideoRequiresInput(t *testing.T) {
	req := mcp.CallToolRequest{}
	req.Params.Name = "download_video"
	req.Params.Arguments = map[string]any{}
	res, err := handleDownloadVideo(context.Background(), req)
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	if !res.IsError {
		t.Fatal("没有输入时应报错")
	}
}

func TestRefererFor(t *testing.T) {
	cases := map[string]string{
		"https://v26-web.douyinvod.com/abc/video.mp4":    "https://www.douyin.com/",
		"https://sns-img-qc.xhscdn.com/notes_pre_post/x": "https://www.xiaohongshu.com/",
		"https://example.com/a.jpg":                      "",
	}
	for url, want := range cases {
		if got := refererFor(url); got != want {
			t.Errorf("refererFor(%q) = %q, 期望 %q", url, got, want)
		}
	}
}
