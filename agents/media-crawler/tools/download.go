package main

import (
	"context"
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
	// maxImageBytes 单张图片的下载上限。
	maxImageBytes = 32 << 20
	// defaultImageDir 图片落盘的默认目录：与 agent 的文件沙箱一致，
	// 避免同一份任务的结果一半在 agents/media-crawler/output、一半在仓库根 output。
	defaultImageDir = "agents/media-crawler/output/images"
)

// imageCandidates 给出同一张图的地址候选，按"原图优先"排序。
//
// 小红书两种存储：
//   - /notes_pre_post/<fileId>：不带宽高后缀的地址返回原图（实测与页面元数据一致）；
//   - 哈希签名路径（老数据）：去掉后缀即 403，只暴露 !h5_1080jpg 这类带水印派生图。
//
// 所以能构造原图地址时先试原图，失败再退回调用方给的地址。
func imageCandidates(rawURL string) []string {
	base := strings.Split(rawURL, "?")[0]
	fileID := base
	if i := strings.LastIndex(base, "/"); i >= 0 {
		fileID = base[i+1:]
	}
	if i := strings.Index(fileID, "!"); i >= 0 {
		fileID = fileID[:i]
	}

	// 只有小红书 CDN 的地址才改写成原图候选；其它站点（或测试里的
	// 本地服务）原样返回，避免把无关 URL 的末段当成 fileId 拼到别人 CDN 上。
	if fileID == "" || !strings.Contains(base, "xhscdn.com") {
		return []string{rawURL}
	}

	var out []string
	if fileID != "" {
		// 最通用的一档：域名 + fileId，不带任何路径段。
		// 实测对 /notes_pre_post/ 与哈希签名两种存储都返回原图。
		out = append(out, "https://sns-img-qc.xhscdn.com/"+fileID)
		if strings.Contains(base, "/notes_pre_post/") {
			out = append(out, "https://sns-img-bd.xhscdn.com/notes_pre_post/"+fileID)
		} else {
			out = append(out, "https://sns-img-bd.xhscdn.com/"+fileID)
		}
	}
	out = append(out, rawURL)
	return out
}

// downloadImage 下载一张图片并写入 path，返回字节数与内容类型。
//
// 图片是二进制，不能走 fetchRaw（那里会做字符集转换），这里单独实现。
func downloadImage(ctx context.Context, rawURL, path string, timeout time.Duration) (int64, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, "", fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", mobileUserAgent)
	// CDN 校验 Referer，缺了会 403；按域名给对。
	req.Header.Set("Referer", refererFor(rawURL))
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType != "" && !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return 0, contentType, fmt.Errorf("返回的不是图片（%s）", contentType)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, contentType, fmt.Errorf("创建目录失败: %w", err)
	}
	file, err := os.Create(path)
	if err != nil {
		return 0, contentType, fmt.Errorf("创建文件失败: %w", err)
	}
	defer file.Close()

	written, err := io.Copy(file, io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		return written, contentType, fmt.Errorf("写入失败: %w", err)
	}
	if written == 0 {
		return 0, contentType, fmt.Errorf("响应为空")
	}
	return written, contentType, nil
}

// imageExt 按内容类型推断扩展名。
func imageExt(contentType string) string {
	switch {
	case strings.Contains(contentType, "png"):
		return ".png"
	case strings.Contains(contentType, "webp"):
		return ".webp"
	case strings.Contains(contentType, "gif"):
		return ".gif"
	case strings.Contains(contentType, "avif"):
		return ".avif"
	default:
		return ".jpg"
	}
}

// splitURLList 把多行/逗号/空格分隔的地址串拆成列表。
func splitURLList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t'
	})
	var out []string
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
			out = append(out, f)
		}
	}
	return out
}

// handleDownloadImages 处理 download_images：把图片抓到本地目录。
//
// 两种用法：给 noteUrl 让工具自己从笔记里取全部图片；或直接给 urls 列表。
func handleDownloadImages(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	dir := strings.TrimSpace(req.GetString("dir", ""))
	if dir == "" {
		dir = defaultImageDir
	}
	prefix := strings.TrimSpace(req.GetString("prefix", ""))
	maxImages := req.GetInt("maxImages", 50)
	if maxImages <= 0 {
		maxImages = 50
	}
	if maxImages > 200 {
		maxImages = 200
	}
	timeout := time.Duration(req.GetInt("timeoutSeconds", 60)) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	var urls []string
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
			return mcp.NewToolResultError("页面状态里没有笔记对象，无法取图"), nil
		}
		note := normalizeNote(rawNote, res.URL, maxImages)
		for _, img := range note.Images {
			if img.URL != "" {
				urls = append(urls, img.URL)
			}
		}
		if prefix == "" {
			prefix = note.NoteID
		}
	}
	urls = append(urls, splitURLList(req.GetString("urls", ""))...)
	if len(urls) == 0 {
		return mcp.NewToolResultError("需要 noteUrl 或 urls 至少提供一个"), nil
	}
	if len(urls) > maxImages {
		urls = urls[:maxImages]
	}
	if prefix == "" {
		prefix = time.Now().Format("20060102-150405")
	}
	prefix = strings.ReplaceAll(strings.ReplaceAll(prefix, "/", "_"), " ", "_")

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析目录失败: %v", err)), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "目录: %s\n共 %d 张\n---\n", absDir, len(urls))
	saved, failed := 0, 0
	var total int64
	for i, u := range urls {
		name := fmt.Sprintf("%s-%02d%s", prefix, i+1, ".jpg")
		path := filepath.Join(absDir, name)

		// 依次尝试候选地址（原图 → 派生图），第一个成功的即为结果。
		var (
			written     int64
			contentType string
			savedFrom   string
			lastErr     error
		)
		candidates := imageCandidates(u)
		for _, candidate := range candidates {
			written, contentType, lastErr = downloadImage(ctx, candidate, path, timeout)
			if lastErr == nil {
				savedFrom = candidate
				break
			}
			os.Remove(path)
		}
		if lastErr != nil {
			failed++
			fmt.Fprintf(&b, "%d. 失败 %s（%v）\n", i+1, u, lastErr)
			os.Remove(path)
			continue
		}
		// 内容类型可能与扩展名不符，按实际类型改名。
		if ext := imageExt(contentType); ext != ".jpg" {
			newPath := strings.TrimSuffix(path, ".jpg") + ext
			if err := os.Rename(path, newPath); err == nil {
				path = newPath
			}
		}
		saved++
		total += written
		// 带 ! 后缀的是 CDN 加工过的派生图；无后缀即原始文件。
		variant := "派生图"
		if !strings.Contains(savedFrom, "!") {
			variant = "原图"
		}
		fmt.Fprintf(&b, "%d. %s（%d 字节, %s, %s）\n", i+1, path, written, contentType, variant)
	}
	fmt.Fprintf(&b, "---\n成功 %d 张，失败 %d 张，合计 %.1f KB", saved, failed, float64(total)/1024)
	return mcp.NewToolResultText(b.String()), nil
}
