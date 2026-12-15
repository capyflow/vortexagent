# douyin.com

爬取这个站点时踩过的坑与解法，按时间倒序阅读时以最新一条为准。

## 2026-12-15 · 图文作品走 /note/<aweme_id>：detail 接口 images 数组取图，原图用 ~noop.jpeg 模板
- 现象：短链跳转后是 /note/<aweme_id> 图文作品页（不是 /video/<id>），静态抓取同样是 _$jsvmprt 空壳；之前经验只覆盖视频，没记图文怎么取多图与原图
- 解决：1) v.douyin.com 短链先 fetch_page 拿跳转地址，得到 /note/<aweme_id>；2) browser_navigate 到该地址一次（1~2s），页面正常的 data-e2e 键含 note-detail / player-container / video-player-digg / feed-comment-icon / video-player-collect / video-player-share / user-info；注意 feed-active-video 在图文页里装的是相关推荐+评论区，文案/作者要从 note-detail 文本里取（首行互动数、第二行昵称）；3) 同页内 fetch /aweme/v1/web/aweme/detail/?aweme_id=<id>&device_platform=webapp&aid=6383&channel=channel_pc_web（credentials include）返回 200，图文作品看 aweme_detail.images 数组（每项 width/height/uri/url_list/download_url_list），images 长度为 1 就是单图图文，别被页面里 20+ 张 img（相关推荐封面、表情、头像）误判成多图；4) 原图：把 uri 拼 https://p{3,9}-pc-sign.douyinpic.com/<uri>~noop.jpeg?...（页面 SEO 封面 img 就是这个模板，带签名，可直接下）比 detail 的 ~tplv-dy-aweme-images:q75.webp 更清晰；download_url_list 是 ~tplv-dy-water-v2 带水印版本，不要用；5) 签名 URL 有时效，拿到就立刻 download_images，建议传 dir 分目录、prefix 用 aweme_id。
- 验证：2026-12-15 实测 https://v.douyin.com/NvW9UMx4iS8/ → https://www.douyin.com/note/7702809641147041510：状态 200 完整 JSON，取到 desc、author、statistics(digg1462/comment707/collect57/share313)、images[0] 2160x2880；~noop.jpeg 下载 377KB，~tplv-dy-aweme-images:q75.webp 141KB

## 2026-12-15 · play_addr 是高画质转码档，不是上传原件
- 现象：detail 里的 play_addr 看起来像原片，其实 url_key 形如 ..._h264_1080p_3710757，是 CDN 转码产物；download_addr 更低（720p）且带 logo（has_download_suffix_logo_addr=true）。
- 解决：要最高画质就取 play_addr.url_list[0]（bit_rate 里 normal_1080_0 通常是最高的 q=1 档，逐档比较 br/分辨率）；不要用 download_addr。字段判据：file_hash 与本地 md5 比对验证完整性；has_watermark 为平台标记（true 时不能承诺无水印）；url_key 末尾的 h264_<分辨率>_<码率> 说明是哪个转码档。抖音不对外暴露上传原件。
- 验证：2026-12-15 实测本条：play_addr 8,012,918 字节 / md5 9a06bf4e6483e2a9d0d7333a21e36331 与 file_hash 一致 / 1920x1080 / 3.71Mbps；download_addr 720x720；has_watermark=true；is_h265=0 无 h265 版。

## 2026-12-14 · 批量抓取：一次导航 + 页内循环取数（不要逐条 navigate）
- 现象：逐条 browser_navigate 抓视频，导航次数多、间隔短，最容易触发验证码中间页；每次导航还会重建页面上下文，接口请求的 cookies 也跟着抖动。
- 解决：只导航一次到站点根路径建立会话，然后全程在页面内用 browser_evaluate 串行 fetch aweme/detail 接口，每条之间 sleep 1000~1500ms，遇到 Blocked/非 JSON 立刻 break 整批。把下面片段里的 ids 换掉直接用：
- 验证：2026-12-14：单次 detail 请求已验证 200/118KB（无需 a_bogus），片段通过 node --check 语法校验；批量整轮未复测——当前该指纹已被抖音判为可疑，返回验证码中间页，需先人工过一次再验证。

## 2026-12-14 · 视频下载：detail 接口取 play_addr 再直连
- 现象：页面播放器走 DASH，network 里是 media-video-hvc1 + media-audio-mp4a 分段，video.currentSrc 是 blob:，无法直接下载；静态页是 JS 挑战页，也没有播放地址。
- 解决：playwright 打开站点（建立 cookies）后，在页面上下文执行 fetch('/aweme/v1/web/aweme/detail/?aweme_id=<id>&device_platform=webapp&aid=6383&channel=channel_pc_web', {credentials:'include'})——不需要 a_bogus，实测 200。取 aweme_detail.video.play_addr.url_list[0]（渐进式 mp4），再用 download_video(url=...) 下载；必须带 Referer: https://www.douyin.com/（缺了 403）。地址带时间签名，取到后立刻下。
- 验证：2026-12-14 实测：detail 200 / 118KB；play_addr 直连（Referer+移动 UA）返回 206 video/mp4；目标视频 333,552,992 字节≈318MB。

## 2026-12-14 · 精选页 modal_id 用 playwright 读 data-e2e 字段
- 现象：静态抓 https://www.douyin.com/jingxuan?modal_id=<id> 返回 73KB 的 JS 混淆挑战页（_$jsvmprt、body 为空），没有 __INITIAL_STATE__/_ROUTER_DATA，fetch_note 也解析不到。
- 解决：playwright：browser_navigate 到该地址 → 等 3~5 秒 → browser_evaluate 遍历 document.querySelectorAll('[data-e2e]') 收集 innerText 映射。关键键：video-desc（文案）、feed-video-nickname（作者）、video-player-digg（赞）、feed-comment-icon（评论）、video-player-collect（收藏）、video-player-share（分享）、video-info（作者+日期+文案）。不要解 a_bogus 或直连 aweme/detail。
- 验证：2026-12-14 实测：文案「别因害怕告别，就拒绝去爱与被爱」、作者 @秦笙、赞 1.4万、评 263、藏 2087、转 905。

## 2026-12-14 · modal 容器会预加载相邻视频，必须用 data-e2e-vid 锚定目标
- 现象：精选页 jingxuan?modal_id=<id> 的 [data-e2e="modal-video-container"] innerText 会把当前视频和下一条预加载视频（feed-item）混在一起，形如「1.4万 263 2087 905 @秦笙 · 11月23日 文案 / 1.6万 317 3045 788 @小时电影 文案」。若直接对 [data-e2e=...] 全量取第一个值，互动数、作者、文案都可能张冠李戴。
- 解决：playwright 渲染后先定位 [data-e2e="feed-active-video"]，它自身带 data-e2e-vid="<aweme_id>"，与 URL 的 modal_id 比对确认是目标；再把查询范围收窄到该元素内部取 feed-video-nickname / video-desc / video-info / video-player-digg / feed-comment-icon / video-player-collect / video-player-share。视频走 MSE，video.currentSrc 是 blob: 地址不能直接下载；封面取 feed-active-video 内 ~tplv-dy-360p.jpeg 的 douyinpic 签名 URL（含 x-expires 时效），时长用 video.duration。
- 验证：2026-12-14 实测 modal_id=7711318004490865983：容器内混有 7707284884179471616，用 feed-active-video 收窄后取到 @秦笙「别因害怕告别，就拒绝去爱与被爱」、赞1.4万/评263/藏2087/转905、时长 2827.9s、视频 1166x720，与 URL 一致。

## 2026-12-14 · 频繁探测会触发验证码中间页
- 现象：短时间多次 navigate 与接口请求后，页面变成「验证码中间页」，detail 接口返回 Blocked by。
- 解决：降低请求频率，不要并发刷新；用持久化 profile（agents/media-crawler/.browser）复用 cookies/ttwid；一旦出现验证码，立刻停下让用户在可见浏览器里过一次，不要连续重试。
- 验证：2026-12-14 19:14 连续探测约 10 分钟后触发。

## 2026-12-14 · /video/&lt;aweme_id&gt; 详情页用 playwright 读 data-e2e，比 modal 页更干净
- 现象：静态 fetch_page 该地址返回 73KB 空壳（_$jsvmprt 混淆脚本、body 为空、无 title），是 JS 挑战页。而经验里只记了 jingxuan?modal_id 一条路，未覆盖 /video/<id> 详情页。
- 解决：v.douyin.com 短链先用 fetch_page 拿跳转后的完整地址，取出 /video/<aweme_id> 的 id；再 browser_navigate 到 https://www.douyin.com/video/<aweme_id>（一次即可，等 1~2 秒），之后 browser_evaluate 查询 document.querySelectorAll('[data-e2e]') 的 innerText 映射。详情页字段很干净、没有相邻视频串味（此处无 feed-active-video）：detail-video-info=文案+四个互动数+发布时间、detail-video-publish-time=「发布时间：YYYY-MM-DD HH:MM」、video-player-digg/feed-comment-icon/video-player-collect/video-player-share、user-info=昵称+粉丝+获赞、comment-list 含热门评论、related-video 是推荐列表（别混进来）。时长取 document.querySelector('video').duration（秒，本页 17.275）+ 分辨率 videoWidth/videoHeight；话题标签取 detail-video-info 内 a 元素文本或按 # 切分。作者归属若 user-info 结构可疑，用其中 a[href*="/user/"] 的文字与 user-info 文本比对确认。
- 验证：2026-12-14 实测 https://v.douyin.com/KbO8QGZa5jM/ → 跳转 https://www.douyin.com/video/7717988401634669466；一次 navigate + 一次 evaluate 即取到文案、作者、赞2.0万/评226/藏770/转3605、时长 17.275s、发布时间 2026-12-11 18:16。

## 2026-12-15 · 没有原始上传文件入口；别被 suffix_scene 的大体积骗了
- 现象：detail 的 video 里有一堆地址（play_addr/play_addr_265/download_addr/download_suffix_logo_addr/misc_download_addrs.suffix_scene/bit_rate 10 档），全部指向同一个 uri 的不同加工版本；其中 suffix_scene 有 9.6MB 比 play_addr 的 8.0MB 还大，但实测是 720p + 3 秒片尾。
- 解决：按 url_key/分辨率/大小比，不要按体积选：最高画质是 play_addr（H.264 1080p，8.01MB，md5 与 file_hash 一致）；play_addr_265 是 H.265 1080p（5.88MB）；download_addr / suffix_logo / suffix_scene 都是 720p 且带片尾/logo。没有任何 origin/raw/上传原件字段（is_source_HDR=0，无 2K/4K），抖音不对外暴露原片；旧 iteminfo 接口返回 200 空体已下线。
- 验证：2026-12-15 实测 aweme 7717988401634669466：suffix_scene 9,625,225 B = 1280x720 h264 20.29s（play_addr 为 17.27s，多出的 3s 是片尾）；其余档位均 ≤8,012,918 B。
