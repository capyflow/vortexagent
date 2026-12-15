# xiaohongshu.com

爬取这个站点时踩过的坑与解法，按时间倒序阅读时以最新一条为准。

## 2026-12-14 · 视频要用 originVideoKey 的原片，转码流带水印
- 现象：note.video.media.stream.h264[].masterUrl 下的是 CDN 转码流，实测 720x1280 h264 / 5.2MB，画面带水印，不是原视频。
- 解决：取 note.video.consumer.originVideoKey，拼 https://sns-video-bd.xhscdn.com/<originVideoKey> 即原始文件（qc/v4 域名 403）。download_video 已优先下原片并用 media.video.md5 校验。
- 验证：2026-12-14 实测：原片 44.85MB / 1080x1920 HEVC / 27.97s，md5 aad2879bad4c927f42182b18225d44cd 与页面记录一致；转码流 5.18MB / 720x1280。

## 2026-12-14 · 视频地址带时效签名
- 现象：视频 mp4 在 note.video.media.stream.h264[].masterUrl，带 sign/t/trid，过期即失败。
- 解决：用 download_video 给 noteUrl，让它解析笔记页后立即下载，不要缓存或复用 masterUrl；优先 h264。
- 验证：2026-12-14 实测 720x1280 / 27.97s / 5.18MB，ffprobe 校验通过。

## 2026-12-14 · robots.txt 全站禁止抓取
- 现象：https://www.xiaohongshu.com/robots.txt 全站 Disallow，默认会被工具自己的 robots 检查拦下。
- 解决：只有用户明确给出链接并要求抓这一页时才传 ignoreRobots=true，并在回答里写明已跳过检查；不要默认开启。
- 验证：2026-12-14 多次实测：不传该参数直接返回 robots 拒绝。

## 2026-12-14 · 带水印的 1080 派生图 vs 原图
- 现象：noteData 里的图片地址形如 sns-webpic-qc.xhscdn.com/<时间戳>/<hash>/<fileId>!h5_1080jpg，是 CDN 加水印并缩到 1080 宽的派生图（实测 1080×1441）。!style_* 是 240x320 缩略图。留着后缀或留着时间戳/hash 段都只能拿到派生图，且地址带时效。
- 解决：取原图：抽出 URL 最后一段的 fileId（! 前），拼成 https://sns-img-qc.xhscdn.com/<fileId>（无后缀、不要时间戳和 hash）。这条对含 /notes_pre_post/ 和不含该路径的两种地址都有效——含 /notes_pre_post/ 时域名后要保留 notes_pre_post/ 段。文件名改一位即 404，可作校验。download_images 给 noteUrl 默认落派生图，要原图就自己拼 URL 列表再传 urls。视频仍用 download_video(noteUrl) 即时解析。
- 验证：2026-12-14 实测笔记 6b0d56be000000002b02b539（9 图，URL 走 sns-webpic-qc 带 hash 与 !h5_1080jpg 后缀，路径中不含 /notes_pre_post/）：按 https://sns-img-qc.xhscdn.com/<fileId> 无后缀取到 9/9 张，单张 243KB~347KB、浏览器显示 1280×1708，与 noteData 里图片宽高一致；同一 fileId 的 !h5_1080jpg 派生图仅 118KB~215KB、1080×1441。

## 2026-12-14 · 桌面端被重定向到登录页
- 现象：fetch_page 用桌面 UA 抓 /explore/<id> 会 302 到 /login?redirectPath=...，返回登录页 HTML，正文为空。
- 解决：改用 fetch_note：自动带移动端 UA，页面落到 /discovery/item/<id> 并在 window.__INITIAL_STATE__ 里带完整 noteData；工具已处理状态里的 undefined/NaN。
- 验证：2026-12-14 实测 3 条笔记均成功，标题/正文/作者/互动/评论齐全。
