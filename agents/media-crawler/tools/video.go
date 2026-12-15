package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

const (
	// maxVideoBytes 单个视频的下载上限（1GB）。
	maxVideoBytes = 1 << 30
	// defaultVideoDir 视频落盘的默认目录（与 agent 文件沙箱一致）。
	defaultVideoDir = "agents/media-crawler/output/videos"
)

// refererFor 按目标域名给 Referer。
//
// 抖音（douyinvod）与小红书（xhscdn）的 CDN 都会校验 Referer，
// 缺了或给错域名直接 403。
func refererFor(rawURL string) string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, "douyin") || strings.Contains(lower, "douyinpic"):
		return "https://www.douyin.com/"
	case strings.Contains(lower, "xhscdn"):
		return "https://www.xiaohongshu.com/"
	case strings.Contains(lower, "bilivideo") || strings.Contains(lower, "hdslb") || strings.Contains(lower, "bilibili"):
		return "https://www.bilibili.com/"
	}
	return ""
}

// noteVideo 是笔记里的视频信息。URL 带时效签名，过期需重新解析笔记页。
type noteVideo struct {
	URL         string `json:"url"`         // 最优转码流（720p 之类，通常带水印）
	OriginalURL string `json:"originalUrl"` // 原片：https://sns-video-bd.xhscdn.com/<originVideoKey>
	MD5         string `json:"md5"`         // 原片 md5，可用于完整性校验
	Duration    int    `json:"durationSeconds"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Size        int64  `json:"sizeBytes"`
	Quality     string `json:"quality"`
	Format      string `json:"format"`
	Codec       string `json:"codec"`
}

// pickBestVideo 从笔记对象里挑一路视频。
//
// 结构是 video.media.stream.{h264,h265,av1}[]，每项带 masterUrl、分辨率、体积。
// 优先 h264（兼容性最好），同编码内取分辨率最高、其次体积最大的那路。
func pickBestVideo(note map[string]any) *noteVideo {
	video, ok := note["video"].(map[string]any)
	if !ok {
		return nil
	}
	media, ok := video["media"].(map[string]any)
	if !ok {
		return nil
	}
	stream, ok := media["stream"].(map[string]any)
	if !ok {
		return nil
	}

	// 原片：状态里的 originVideoKey 拼到视频 CDN 上就是上传的原始文件，
	// 实测 44.9MB / md5 与 media.video.md5 一致，而转码流只有 5.2MB 且带水印。
	var originalURL, md5sum string
	if consumer, ok := video["consumer"].(map[string]any); ok {
		if key := stringValue(consumer, "originVideoKey"); key != "" {
			originalURL = "https://sns-video-bd.xhscdn.com/" + key
		}
	}
	if meta, ok := media["video"].(map[string]any); ok {
		md5sum = stringValue(meta, "md5")
	}

	var best *noteVideo
	for _, codec := range []string{"h264", "h265", "av1"} {
		list, ok := stream[codec].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			url := stringValue(entry, "masterUrl")
			if url == "" {
				continue
			}
			candidate := &noteVideo{
				URL:         url,
				OriginalURL: originalURL,
				MD5:         md5sum,
				Duration:    intValue(entry, "videoDuration") / 1000,
				Width:       intValue(entry, "width"),
				Height:      intValue(entry, "height"),
				Size:        int64(intValue(entry, "size")),
				Quality:     stringValue(entry, "qualityType"),
				Format:      stringValue(entry, "format"),
				Codec:       codec,
			}
			if best == nil || betterVideo(candidate, best) {
				best = candidate
			}
		}
		if best != nil {
			// h264 有货就不再降级到 h265/av1
			break
		}
	}
	return best
}

// betterVideo 判断 a 是否比 b 更适合作为默认下载源。
func betterVideo(a, b *noteVideo) bool {
	areaA, areaB := a.Width*a.Height, b.Width*b.Height
	if areaA != areaB {
		return areaA > areaB
	}
	return a.Size > b.Size
}

// downloadVideoFile 把视频流式写入 path，返回字节数、内容类型与 md5。
func downloadVideoFile(ctx context.Context, rawURL, path string, timeout time.Duration) (int64, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, "", "", fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", mobileUserAgent)
	// 抖音与小红书 CDN 都校验 Referer，缺了直接 403，必须按域名给对。
	req.Header.Set("Referer", refererFor(rawURL))

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	contentType := resp.Header.Get("Content-Type")
	if contentType != "" && !strings.HasPrefix(strings.ToLower(contentType), "video/") &&
		!strings.HasPrefix(strings.ToLower(contentType), "application/octet-stream") {
		return 0, contentType, "", fmt.Errorf("返回的不是视频（%s）", contentType)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, contentType, "", fmt.Errorf("创建目录失败: %w", err)
	}
	file, err := os.Create(path)
	if err != nil {
		return 0, contentType, "", fmt.Errorf("创建文件失败: %w", err)
	}
	defer file.Close()

	hasher := md5.New()
	written, err := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(resp.Body, maxVideoBytes))
	if err != nil {
		return written, contentType, "", fmt.Errorf("写入失败: %w", err)
	}
	if written == 0 {
		return 0, contentType, "", fmt.Errorf("响应为空")
	}
	return written, contentType, hex.EncodeToString(hasher.Sum(nil)), nil
}

// handleDownloadVideo 处理 download_video：解析笔记页的视频地址并下载到本地。
func handleDownloadVideo(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	dir := strings.TrimSpace(req.GetString("dir", ""))
	if dir == "" {
		dir = defaultVideoDir
	}
	timeout := time.Duration(req.GetInt("timeoutSeconds", 300)) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}

	var (
		video   *noteVideo
		noteID  string
		pageURL string
	)
	noteURL := strings.TrimSpace(req.GetString("noteUrl", ""))
	if noteURL != "" {
		opts := optionsFromRequest(req)
		if opts.Headers == nil {
			opts.Headers = map[string]string{}
		}
		if !hasHeader(opts.Headers, "User-Agent") {
			opts.Headers["User-Agent"] = mobileUserAgent
		}
		res, err := fetchRaw(ctx, noteURL, opts)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("抓笔记页失败: %v", err)), nil
		}
		state, err := extractPageState(res.Body)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("解析页面状态失败: %v", err)), nil
		}
		rawNote := findNote(state)
		if rawNote == nil {
			return mcp.NewToolResultError("页面状态里没有笔记对象，无法取视频"), nil
		}
		note := normalizeNote(rawNote, res.URL, 0)
		noteID, pageURL = note.NoteID, res.URL
		video = note.Video
		if video == nil {
			return mcp.NewToolResultError("这条笔记没有视频（可能是图文笔记，请用 download_images）"), nil
		}
	}

	if direct := strings.TrimSpace(req.GetString("url", "")); direct != "" && video == nil {
		video = &noteVideo{URL: direct}
	}
	if video == nil || video.URL == "" {
		return mcp.NewToolResultError("需要 noteUrl（笔记地址）或 url（视频直链）"), nil
	}

	filename := strings.TrimSpace(req.GetString("filename", ""))
	if filename == "" {
		if noteID != "" {
			filename = noteID + ".mp4"
		} else {
			filename = time.Now().Format("20060102-150405") + ".mp4"
		}
	}
	if !strings.HasSuffix(strings.ToLower(filename), ".mp4") {
		filename += ".mp4"
	}
	filename = strings.ReplaceAll(strings.ReplaceAll(filename, "/", "_"), " ", "_")

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析目录失败: %v", err)), nil
	}
	path := filepath.Join(absDir, filename)

	type videoSource struct {
		url   string
		label string
	}
	var sources []videoSource
	if video.OriginalURL != "" {
		sources = append(sources, videoSource{video.OriginalURL, "原视频"})
	}
	if video.URL != "" {
		sources = append(sources, videoSource{video.URL, "转码流"})
	}
	if len(sources) == 0 {
		return mcp.NewToolResultError("没解析到可下载的视频地址"), nil
	}

	var (
		written     int64
		contentType string
		gotMD5      string
		used        videoSource
		lastErr     error
	)
	for _, source := range sources {
		written, contentType, gotMD5, lastErr = downloadVideoFile(ctx, source.url, path, timeout)
		if lastErr == nil {
			used = source
			break
		}
		os.Remove(path)
	}
	if lastErr != nil {
		return mcp.NewToolResultError(fmt.Sprintf("下载失败: %v（视频地址带时效签名，可能已过期；重新给一次笔记地址即可）", lastErr)), nil
	}

	// 原片才能校验 md5：页面 media.video.md5 记录的就是原文件的摘要。
	md5Status := ""
	if video.MD5 != "" && used.label == "原视频" {
		if strings.EqualFold(gotMD5, video.MD5) {
			md5Status = "md5 校验通过（与页面记录一致）"
		} else {
			md5Status = fmt.Sprintf("md5 不一致：实际 %s，页面记录 %s", gotMD5, video.MD5)
		}
	}

	var b strings.Builder
	if pageURL != "" {
		fmt.Fprintf(&b, "笔记: %s\n", pageURL)
	}
	fmt.Fprintf(&b, "文件: %s\n", path)
	fmt.Fprintf(&b, "来源: %s\n", used.label)
	fmt.Fprintf(&b, "大小: %d 字节（%.1f MB）\n", written, float64(written)/1024/1024)
	fmt.Fprintf(&b, "类型: %s\n", contentType)
	if video.Duration > 0 {
		fmt.Fprintf(&b, "时长: %d 秒\n", video.Duration)
	}
	if used.label == "原视频" {
		// 原片是上传的原始文件，编码与分辨率常与转码流不同
		// （例如本工具实测：转码流 720x1280 h264，原片 1080x1920 hevc），
		// 不要拿转码流的元数据冒充原片参数。
		b.WriteString("编码/分辨率: 以文件为准（原片为原始上传编码，通常高于转码流）\n")
	} else {
		if video.Width > 0 {
			fmt.Fprintf(&b, "分辨率: %dx%d\n", video.Width, video.Height)
		}
		if video.Quality != "" || video.Codec != "" {
			fmt.Fprintf(&b, "清晰度: %s（%s）\n", video.Quality, video.Codec)
		}
	}
	if md5Status != "" {
		b.WriteString("校验: " + md5Status + "\n")
	}
	b.WriteString("说明: 原视频来自 originVideoKey（无转码、无水印）；转码流是 CDN 压缩版，通常带水印。地址带时效签名，过期需重新解析。")
	return mcp.NewToolResultText(b.String()), nil
}

// marshalVideo 便于在 fetch_note 的 JSON 输出里序列化。
func marshalVideo(v *noteVideo) string {
	if v == nil {
		return ""
	}
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}
