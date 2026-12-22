---
name: xiaohongshu-cli
description: 使用固定版本 xhs CLI 搜索、阅读和管理用户本人小红书内容；登录由界面中的二维码授权完成。
---

# 小红书 CLI

[English](SKILL.md) | **简体中文**

通过命令 `xhs` 调用。执行前先检查登录状态：

```bash
xhs status --json
```

常用只读命令：

```bash
xhs search "关键词" --json
xhs read <笔记 ID 或 URL> --json
xhs comments <笔记 ID 或 URL> --json
xhs user <用户 ID> --json
xhs user-posts <用户 ID> --json
xhs feed --json
xhs hot --json
xhs whoami --json
```

如果尚未登录，请提示用户在 **SKILLS 配置 → 小红书**（或扫码授权入口）完成二维码登录；不要在 Agent Turn 中执行 `xhs login`，不要索取、读取或输出 Cookie。

点赞、取消点赞、收藏、取消收藏、关注、取关、评论、回复、删除和发布均会改变外部平台状态。执行前必须向用户说明具体账号、对象和操作并取得明确确认；不得自动重试。登录 Cookie 和缓存不得复制到工作区、Pi session、日志或回答中。

发布图片时只引用当前任务目录中的 JPEG、PNG 或 WebP 文件，例如：

```bash
xhs post --title "标题" --body "正文" --images ./cover.jpg --json
```

代理会验证图片路径、类型和大小并把内容作为请求附件发送给共享 Worker；不要尝试引用其他任务目录或远程 URL。
