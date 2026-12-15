package crawlertools

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// extractLinks 抽取页面里的超链接，按解析后的绝对地址去重并保持出现顺序。
// 相对地址以 <base href> 为准，没有则用页面自身地址解析。
func extractLinks(doc *html.Node, pageURL *url.URL) []link {
	base := pageURL
	if n := findFirstTag(doc, "base"); n != nil {
		if href := strings.TrimSpace(attrValue(n, "href")); href != "" && pageURL != nil {
			if resolved, err := pageURL.Parse(href); err == nil {
				base = resolved
			}
		}
	}

	var out []link
	seen := make(map[string]bool)
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			href := strings.TrimSpace(attrValue(n, "href"))
			if href == "" || strings.HasPrefix(href, "#") {
				return
			}
			lower := strings.ToLower(href)
			if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
				return
			}
			absolute := href
			if base != nil {
				if resolved, err := base.Parse(href); err == nil {
					absolute = resolved.String()
				}
			}
			if seen[absolute] {
				return
			}
			seen[absolute] = true
			out = append(out, link{Text: strings.TrimSpace(collapseSpaces(elementText(n))), Href: absolute})
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}
