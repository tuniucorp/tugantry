---
name: xiaohongshu-cli
description: Search, inspect, and manage the user's own Xiaohongshu content through the pinned xhs CLI; login is handled via QR authorization in the Skills/account menu.
---

# Xiaohongshu CLI (`xhs`)

**English** | [简体中文](SKILL.zh-CN.md)

Invoke the controlled `xhs` CLI and check authentication status first:

```bash
xhs status --json
```

Common read-only commands:

```bash
xhs search "keyword" --json
xhs read <note-id-or-url> --json
xhs comments <note-id-or-url> --json
xhs user <user-id> --json
xhs user-posts <user-id> --json
xhs feed --json
xhs hot --json
xhs whoami --json
```

If not signed in, instruct the user to complete QR authorization in **Skills -> Xiaohongshu**; never run `xhs login` inside an agent Turn, and never request, read, or print cookies.

Likes, favorites, follows, comments, replies, deletions, and posts alter external platform state—always summarize the target account, object, and action and obtain explicit user confirmation before executing, and never auto-retry. Never copy login cookies or caches into the workspace, Pi sessions, logs, or responses.

When posting images, reference only JPEG, PNG, or WebP files inside the current task directory:

```bash
xhs post --title "Title" --body "Body text" --images ./cover.jpg --json
```

The proxy validates file paths, types, and sizes before forwarding image payloads to the shared Worker—never reference other tasks' directories or external URLs.
