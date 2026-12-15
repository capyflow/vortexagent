package crawlertools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

const (
	bilibiliHomeURL   = "https://www.bilibili.com/"
	bilibiliSearchURL = "https://api.bilibili.com/x/web-interface/search/type"
	bilibiliViewURL   = "https://api.bilibili.com/x/web-interface/view"
	bilibiliPlayURL   = "https://api.bilibili.com/x/player/playurl"
	// bilibiliDesktopUA 接口只认桌面 UA，配合 Referer 与首页 cookie 才不 412。
	bilibiliDesktopUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// biliCookies 缓存首页下发的 cookie（buvid3 / b_nut）。
// 搜索接口匿名直连会 412，带上这两个就正常返回 200。
var (
	biliCookiesMu sync.Mutex
	biliCookies   string
)

// biliClient 返回带超时的 HTTP client。
func biliClient() *http.Client { return &http.Client{Timeout: 25 * time.Second} }

// ensureBiliCookies 取一次首页 cookie 并缓存。
func ensureBiliCookies(ctx context.Context, client *http.Client) (string, error) {
	biliCookiesMu.Lock()
	defer biliCookiesMu.Unlock()
	if biliCookies != "" {
		return biliCookies, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bilibiliHomeURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", bilibiliDesktopUA)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("取首页 cookie 失败: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	var parts []string
	for _, c := range resp.Cookies() {
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("首页没有下发任何 cookie（可能被风控）")
	}
	biliCookies = strings.Join(parts, "; ")
	return biliCookies, nil
}

// biliGetJSON 发一次带 UA/Referer/cookie 的 GET 并解析为 map。
func biliGetJSON(ctx context.Context, client *http.Client, rawURL, referer, cookie string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", bilibiliDesktopUA)
	req.Header.Set("Referer", referer)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateText(string(body), 120))
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("响应不是 JSON: %w", err)
	}
	if code, ok := out["code"].(float64); ok && int(code) != 0 {
		return nil, fmt.Errorf("接口返回 code=%d: %s", int(code), stringValue(out, "message"))
	}
	return out, nil
}

var emTagRe = regexp.MustCompile("</?em[^>]*>")

// stripEm 去掉搜索标题里的高亮标签。
func stripEm(s string) string { return strings.TrimSpace(emTagRe.ReplaceAllString(s, "")) }

// biliSearchItem 是搜索+解析后的单条结果。
type biliSearchItem struct {
	BVID        string `json:"bvid"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	MID         int64  `json:"mid"`
	Play        int64  `json:"play"`
	DurationSec int    `json:"durationSeconds"`
	Pubdate     int64  `json:"pubdate"`
	Cover       string `json:"cover"`
	Desc        string `json:"desc"`
	CID         int64  `json:"cid"`
	PlayURL     string `json:"playUrl"`
	Size        int64  `json:"sizeBytes"`
	Quality     int    `json:"quality"`
}

// parseBiliDuration 把 "14:17" / "1:02:03" 转成秒。
func parseBiliDuration(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	total := 0
	for _, p := range parts {
		var n int
		fmt.Sscanf(p, "%d", &n)
		total = total*60 + n
	}
	return total
}

// parseBiliSearch 解析搜索接口响应，抽视频结果（过滤无 bvid 的广告/课程条目）。
func parseBiliSearch(body []byte, limit int) ([]biliSearchItem, error) {
	var resp struct {
		Data struct {
			Result []map[string]any `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	var out []biliSearchItem
	for _, r := range resp.Data.Result {
		bvid := stringValue(r, "bvid")
		if bvid == "" {
			continue
		}
		item := biliSearchItem{
			BVID:        bvid,
			Title:       stripEm(stringValue(r, "title")),
			Author:      stringValue(r, "author"),
			MID:         int64(intValue(r, "mid")),
			Play:        int64(intValue(r, "play")),
			DurationSec: parseBiliDuration(stringValue(r, "duration")),
			Pubdate:     int64(intValue(r, "pubdate")),
			Cover:       stringValue(r, "pic"),
			Desc:        truncateText(stringValue(r, "description"), 160),
		}
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// handleBilibiliSearch 处理 bilibili_search：搜索并（默认）解析出每条可下载的 720P 直链。
func handleBilibiliSearch(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	keyword := strings.TrimSpace(req.GetString("keyword", ""))
	if keyword == "" {
		return mcp.NewToolResultError("keyword 必填"), nil
	}
	limit := req.GetInt("limit", 10)
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	resolve := req.GetBool("resolve", true)
	ignoreRobots := req.GetBool("ignoreRobots", false)

	client := biliClient()

	// robots 约定与其他工具一致：默认检查，用户明确要求才跳过。
	if !ignoreRobots {
		target, _ := url.Parse(bilibiliSearchURL)
		if ok, _ := robotsAllowed(ctx, client, target, bilibiliDesktopUA); !ok {
			return mcp.NewToolResultError("api.bilibili.com 的 robots.txt 不允许抓取；用户明确要求时传 ignoreRobots=true"), nil
		}
	}

	cookie, err := ensureBiliCookies(ctx, client)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	searchURL := fmt.Sprintf("%s?search_type=video&keyword=%s&page=1", bilibiliSearchURL, url.QueryEscape(keyword))
	searchResp, err := biliGetJSON(ctx, client, searchURL, "https://search.bilibili.com/", cookie)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("搜索失败: %v（若为 412/风控，稍后再试或换关键词）", err)), nil
	}
	raw, _ := json.Marshal(searchResp)
	items, err := parseBiliSearch(raw, limit)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("解析搜索结果失败: %v", err)), nil
	}
	if len(items) == 0 {
		return mcp.NewToolResultText(fmt.Sprintf("关键词 %q 没有搜到视频", keyword)), nil
	}

	if resolve {
		for i := range items {
			item := &items[i]
			if item.CID == 0 {
				viewURL := fmt.Sprintf("%s?bvid=%s", bilibiliViewURL, item.BVID)
				view, err := biliGetJSON(ctx, client, viewURL, "https://www.bilibili.com/video/"+item.BVID+"/", "")
				if err != nil {
					continue
				}
				data, _ := view["data"].(map[string]any)
				item.CID = int64(intValue(data, "cid"))
				if d := intValue(data, "duration"); d > 0 {
					item.DurationSec = d
				}
				if strings.TrimSpace(item.Desc) == "" {
					item.Desc = truncateText(stringValue(data, "desc"), 160)
				}
			}
			if item.CID == 0 || item.PlayURL != "" {
				continue
			}
			// fnval=0 走 durl 合并 mp4（720P，音视频一体）；DASH 需合并、未登录只有 480P。
			playURL := fmt.Sprintf("%s?bvid=%s&cid=%d&qn=64&fnval=0", bilibiliPlayURL, item.BVID, item.CID)
			play, err := biliGetJSON(ctx, client, playURL, "https://www.bilibili.com/video/"+item.BVID+"/", "")
			if err != nil {
				continue
			}
			data, _ := play["data"].(map[string]any)
			item.Quality = intValue(data, "quality")
			if durl, ok := data["durl"].([]any); ok && len(durl) > 0 {
				if first, ok := durl[0].(map[string]any); ok {
					item.PlayURL = stringValue(first, "url")
					item.Size = int64(intValue(first, "size"))
				}
			}
		}
	}

	payload, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("序列化失败: %v", err)), nil
	}
	header := fmt.Sprintf("关键词: %s\n命中: %d 条（已解析 %v）\n---\n", keyword, len(items), resolve)
	return mcp.NewToolResultText(header + string(payload)), nil
}
