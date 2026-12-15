# bilibili.com

爬取这个站点时踩过的坑与解法，按时间倒序阅读时以最新一条为准。

## 2026-12-15 · search 工具返回的 quality 可能只有 16（360P），属正常降级不算失败
- 现象：bilibili_search 返回的 quality 字段并不总是 64；部分视频（如老视频/冷门视频，例 BV1CG411w74X）只解析到 quality=16（360P，约 37MB / 14分钟）。若按 720P 预估体积会误判，也容易以为解析失败。
- 解决：判断解析是否成功只看 playUrl 是否为非空字符串，不要用 quality 或 sizeBytes 阈值过滤。批量下载前先按 quality 分组在汇报里如实标出降级条目（quality=16 → 360P），其余 quality=64 即 720P；不要为了拿 720P 反复重试或改参数（未登录上限就在那里，更高清晰度需登录 cookie）。sizeBytes 是可信的体积，落盘后可用它校验。
- 验证：2026-12-15 实测 keyword=空气炸锅美食 limit=10：9 条 quality=64、1 条（BV1CG411w74X）quality=16。10 条 sizeBytes 合计 521,998,596 字节，download_video 全部落盘成功、类型 video/mp4、大小与 sizeBytes 一致。

## 2026-12-15 · api.bilibili.com 的 robots.txt 会拦 fetch_json，必须传 ignoreRobots=true
- 现象：fetch_json 请求 https://api.bilibili.com/x/web-interface/view?bvid=... 直接失败：报「robots.txt 不允许抓取该地址（https://api.bilibili.com/robots.txt）」，重试 3 次无用。
- 解决：fetch_json / fetch_page 抓 api.bilibili.com 下的接口时一律传 ignoreRobots=true（并在回答中告知用户已跳过 robots 检查）。playurl 追加 platform=html5&high_quality=1 可与 qn=64&fnval=0 一起用，同样返回 durl 单条合并 mp4；取到 url 后直接 download_video(url=..., timeoutSeconds=1800)，工具自动带 Referer，不用额外 headers。view 的 data.ugc_season.sections[].episodes[] 很占体积，取字段时用 path 限定（如 path=data 已够）。
- 验证：2026-12-15 实测 BV1XnW26mEiH：带 ignoreRobots 后 view 与 playurl 均 200；durl 返回 1 条 202,993,651 字节，download_video(url=...) 落盘 202993651 字节、video/mp4，无需手工传 Referer。

## 2026-12-15 · 视频数据走公开 JSON 接口，不登录最高 720P 合并 mp4
- 现象：bilibili 页面静态抓是 JS 空壳；不登录时 playurl 的 DASH 只有 480P 及以下，且音视频分轨（video/audio 两路），直接下无法播放。
- 解决：1) fetch_json 拿 https://api.bilibili.com/x/web-interface/view?bvid=<BV号>（200，字段：title/cid/owner/stat/duration/pic/dimension）。2) fetch_json 拿 https://api.bilibili.com/x/player/playurl?bvid=<BV>&cid=<cid>&qn=64&fnval=0&fnval=0 这种写法：关键参数 fnval=0 走 durl 合并 mp4（返回 1 个 url，720P，quality=64，音视频一体）；不要用 fnval=4048（返回 DASH 分轨）。接口需要桌面 UA + Referer: https://www.bilibili.com/。3) 取 data.durl[0].url 交给 download_video(url=...)（工具按域名自动带 Referer，bilivideo/bilibili 缺了会 403）。更高清晰度需要登录 cookies。
- 验证：2026-12-15 实测 BV1XnW26mEiH：view 200；playurl fnval=0 返回 durl 1 条 / quality 64 / size 202,993,651 (193MB)；视频/音频 CDN 带 Referer 206、不带 403；ffmpeg 9.1 可用。

## 2026-12-15 · 搜索接口匿名 412，需要首页 cookie；bilibili_search 工具已封装
- 现象：api.bilibili.com/x/web-interface/search/type 直接 curl（无 cookie）返回 HTTP 412 风控页；浏览器里能通是因为带了首页下发的 buvid3/b_nut。
- 解决：先 GET https://www.bilibili.com/ 收集 Set-Cookie（buvid3、b_nut），再带 Cookie + 桌面 UA + Referer 调搜索接口即 200。工具 bilibili_search(keyword, limit, ignoreRobots=true) 已封装：返回 bvid/标题/UP主/播放数/时长/发布时间/封面/简介，并顺手解析 cid 与 720P 合并直链 playUrl。之后逐条 download_video(url=playUrl, filename="bilibili-<bvid>.mp4")。
- 验证：2026-12-15 实测 keyword=空气炸锅美食 limit=10：10 条全部解析出 playUrl，720P 合计约 497MB；无 cookie curl 412、带 cookie 200。
