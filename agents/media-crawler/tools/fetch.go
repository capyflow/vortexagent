// Package main 是爬虫 agent 专属的抓取工具集，通过 MCP stdio 暴露给框架。
//
// 这些工具只服务于 agents/media-crawler 这一个 agent：框架本身只提供最基础的能力，
// 具体策略（抓什么、怎么抓、抓不到时是否起浏览器）都留在 agent 自己目录里。
package crawlertools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html/charset"
)

const (
	// defaultTimeout 单次抓取的默认超时。
	defaultTimeout = 30 * time.Second
	// defaultMaxBytes 单次抓取读取正文的默认上限（2MiB）。
	defaultMaxBytes = 2 << 20
	// hardMaxBytes 无论调用方传什么，正文读取的硬上限（16MiB）。
	hardMaxBytes = 16 << 20
	// maxRedirects 跟随跳转的最大次数。
	maxRedirects = 10
	// defaultUserAgent 默认 UA，同时用作 robots.txt 的匹配 token。
	defaultUserAgent = "vortexagent-crawler/0.1 (+https://github.com/capyflow/vortexagent)"
	// uaToken robots.txt 里匹配本爬虫的 token。
	uaToken = "vortexagent-crawler"
)

// fetchOptions 是一次抓取的全部可调项。
type fetchOptions struct {
	Timeout      time.Duration     // 0 取 defaultTimeout
	MaxBytes     int64             // 0 取 defaultMaxBytes，超过 hardMaxBytes 按 hardMaxBytes
	Headers      map[string]string // 附加请求头，可覆盖 UA
	IgnoreRobots bool              // true 时跳过 robots.txt 检查
}

// fetchResult 是抓取结果。Body 已完成字符集解码，统一为 UTF-8。
type fetchResult struct {
	URL         string // 跟随跳转后的最终地址
	Status      int    // HTTP 状态码
	ContentType string // 响应 Content-Type 原始值
	Body        []byte // UTF-8 正文，可能被截断
	Truncated   bool   // 是否因 MaxBytes 被截断
	BytesRead   int64  // 实际读取的字节数（截断前）
}

// newClient 构造带超时与跳转上限的 HTTP client。
func newClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("跳转次数超过 %d 次", maxRedirects)
			}
			return nil
		},
	}
}

// normalizeURL 补全缺失的 scheme，并拒绝非 http/https 地址。
func normalizeURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("url 不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("解析 url 失败: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("只支持 http/https，收到 %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("url 缺少主机名")
	}
	return u, nil
}

// fetchRaw 执行一次 GET，处理超时、跳转、大小上限、字符集与 robots.txt。
func fetchRaw(ctx context.Context, rawURL string, opts fetchOptions) (*fetchResult, error) {
	target, err := normalizeURL(rawURL)
	if err != nil {
		return nil, err
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.MaxBytes > hardMaxBytes {
		opts.MaxBytes = hardMaxBytes
	}

	client := newClient(opts.Timeout)

	if !opts.IgnoreRobots {
		ok, reason := robotsAllowed(ctx, client, target, opts.Headers["User-Agent"])
		if !ok {
			return nil, fmt.Errorf("robots.txt 不允许抓取该地址（%s）；确认有权抓取后可用 ignoreRobots=true 跳过", reason)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	ua := defaultUserAgent
	if custom, ok := opts.Headers["User-Agent"]; ok && strings.TrimSpace(custom) != "" {
		ua = custom
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	for k, v := range opts.Headers {
		if strings.EqualFold(k, "User-Agent") {
			continue
		}
		req.Header.Set(k, v)
	}

	resp, err := doWithRetry(ctx, client, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, opts.MaxBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	bytesRead := int64(len(raw))
	truncated := bytesRead > opts.MaxBytes
	if truncated {
		raw = raw[:opts.MaxBytes]
	}

	contentType := resp.Header.Get("Content-Type")
	decoded, err := decodeBody(raw, contentType)
	if err != nil {
		return nil, err
	}

	final := target.String()
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	return &fetchResult{
		URL:         final,
		Status:      resp.StatusCode,
		ContentType: contentType,
		Body:        decoded,
		Truncated:   truncated,
		BytesRead:   bytesRead,
	}, nil
}

// decodeBody 按 Content-Type 与页面 meta 声明的字符集把正文转成 UTF-8。
// 抓 GBK/GB18030 等中文站点时这一步是必需的，否则正文是乱码。
func decodeBody(raw []byte, contentType string) ([]byte, error) {
	r, err := charset.NewReader(bytes.NewReader(raw), contentType)
	if err != nil {
		// 无法判定编码时按原样返回，避免因为编码声明错误直接失败。
		return raw, nil
	}
	decoded, err := io.ReadAll(r)
	if err != nil {
		return raw, nil
	}
	return decoded, nil
}

// maxFetchAttempts 瞬时失败（网络抖动、429、5xx）的最大尝试次数。
const maxFetchAttempts = 3

// retryableStatus 判断状态码是否值得重试。
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// doWithRetry 对瞬时失败做退避重试：429/5xx 与网络错误重试，
// 其余状态码立即返回。尊重 Retry-After（上限 5 秒）。
func doWithRetry(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	var lastErr error
	backoff := 300 * time.Millisecond
	for attempt := 1; attempt <= maxFetchAttempts; attempt++ {
		resp, err := client.Do(req)
		if err == nil && !retryableStatus(resp.StatusCode) {
			return resp, nil
		}
		wait := backoff
		if err != nil {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			lastErr = err
		} else {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
				if secs, convErr := strconv.Atoi(ra); convErr == nil && secs > 0 && secs <= 5 {
					wait = time.Duration(secs) * time.Second
				}
			}
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
		}
		if attempt == maxFetchAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		backoff *= 2
	}
	return nil, fmt.Errorf("请求失败（已重试 %d 次）: %w", maxFetchAttempts, lastErr)
}

// --- robots.txt ---

// robotsRules 是某个主机上对本爬虫生效的 robots 规则。
type robotsRules struct {
	allow    []string
	disallow []string
}

var robotsCache sync.Map // host -> robotsRules

// robotsAllowed 判断目标地址是否被 robots.txt 允许。
// 取不到 robots.txt 时一律放行（失败开放），避免因对端异常导致工具不可用。
func robotsAllowed(ctx context.Context, client *http.Client, target *url.URL, customUAValue string) (bool, string) {
	hostKey := target.Scheme + "://" + target.Host
	rules, cached := loadRobots(ctx, client, hostKey, customUAValue)
	if !cached {
		return true, ""
	}
	if robotsDecision(rules, target.RequestURI()) {
		return true, ""
	}
	return false, hostKey + "/robots.txt"
}

// loadRobots 取并缓存主机的 robots 规则；第二个返回值表示是否有可用规则。
func loadRobots(ctx context.Context, client *http.Client, hostKey, customUAValue string) (robotsRules, bool) {
	if v, ok := robotsCache.Load(hostKey); ok {
		if v == nil {
			return robotsRules{}, false
		}
		return v.(robotsRules), true
	}
	ua := defaultUserAgent
	if strings.TrimSpace(customUAValue) != "" {
		ua = customUAValue
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hostKey+"/robots.txt", nil)
	if err != nil {
		robotsCache.Store(hostKey, nil)
		return robotsRules{}, false
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		robotsCache.Store(hostKey, nil)
		return robotsRules{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		robotsCache.Store(hostKey, nil)
		return robotsRules{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		robotsCache.Store(hostKey, nil)
		return robotsRules{}, false
	}
	rules := parseRobots(string(body), uaToken)
	robotsCache.Store(hostKey, rules)
	return rules, true
}

// parseRobots 解析 robots.txt，收集对 * 或本爬虫生效的 Allow/Disallow 规则。
func parseRobots(body, token string) robotsRules {
	var (
		rules        robotsRules
		inGroup      bool // 当前组是否对本爬虫生效
		groupStarted bool // 当前组是否已出现过 User-agent
		sawAgent     bool
	)
	token = strings.ToLower(token)
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field = strings.ToLower(strings.TrimSpace(field))
		value = strings.TrimSpace(value)
		switch field {
		case "user-agent":
			if groupStarted && sawAgent {
				groupStarted = false
				inGroup = false
				sawAgent = false
			}
			groupStarted = true
			agent := strings.ToLower(value)
			if agent == "*" || strings.Contains(agent, token) {
				inGroup = true
			}
			sawAgent = true
		case "allow":
			if inGroup && value != "" {
				rules.allow = append(rules.allow, value)
			}
		case "disallow":
			if inGroup && value != "" {
				rules.disallow = append(rules.disallow, value)
			}
		}
	}
	return rules
}

// robotsDecision 按"最长匹配优先、同长 Allow 优先"判定路径是否允许。
func robotsDecision(rules robotsRules, path string) bool {
	if path == "" {
		path = "/"
	}
	bestLen := -1
	allowed := true
	consider := func(pattern string, allow bool) {
		if !robotsMatch(pattern, path) {
			return
		}
		if len(pattern) > bestLen || (len(pattern) == bestLen && allow) {
			bestLen = len(pattern)
			allowed = allow
		}
	}
	for _, p := range rules.disallow {
		consider(p, false)
	}
	for _, p := range rules.allow {
		consider(p, true)
	}
	return allowed
}

// robotsMatch 支持 robots.txt 的 * 通配与末尾 $ 锚定。
func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	if anchored {
		pattern = strings.TrimSuffix(pattern, "$")
	}
	return matchGlob(pattern, path, anchored)
}

// matchGlob 是带 * 通配的匹配；anchored 为真时要求整串匹配，
// 否则只要模式匹配到 s 的前缀即可（robots 的 Disallow: /private 语义）。
func matchGlob(pattern, s string, anchored bool) bool {
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		if pi == len(pattern) {
			return !anchored
		}
		switch {
		case pattern[pi] == '*':
			star = pi
			mark = si
			pi++
		case pattern[pi] == s[si]:
			pi++
			si++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
