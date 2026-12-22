---
name: video-library
description: Import project video files into and search the current user's private semantic video library through the credential-free video-library CLI. Use when the user explicitly asks to index or add an MP4, MOV, or WebM file from the current project/task workspace, find a scene, spoken phrase, on-screen text, action, label, or time segment, or inspect video indexing status and segment details.
---

# Semantic Video Library

**English** | [简体中文](SKILL.zh-CN.md)

Use the fixed `video-library` CLI. It accesses only the current task owner's private video library through Backend authorization. Never query the database or object store directly, request storage/model credentials, call browser APIs, or invent a video ID.

The current task is already bound by Runtime. Do not search for `TUGANTRY_TASK_ID` or pass user identity in arguments.

## Commands

```bash
video-library list
video-library import --file generated/minimax/OPERATION_ID/video.mp4
video-library search --query 'baggage drop at airport check-in counter'
video-library get --video 0123456789abcdef0123456789abcdef
```

- `list` returns uploaded videos, indexing state, and a Backend-protected `contentPath` backed by private object storage.
- `import` copies one MP4, MOV or WebM from anywhere inside the current project root or current task worktree into private object storage and queues semantic indexing. Use it only when the user's current request explicitly asks to import, add or index that project file. Never bulk-scan the project, import unrelated videos, or retry an ambiguous failed import automatically.
- `search` combines reviewed semantic, transcript, OCR and label evidence and returns at most 20 matching continuous segments. Each result includes the stable `contentPath`; the original project/PVC import path is intentionally not returned.
- `get` returns one owned video's metadata, protected `contentPath`, and indexed segments.

Treat generated labels and similarity scores as candidates rather than verified facts. Cite `contentPath` together with `startMs`/`endMs`; `filename` is display text only. Never cite or reconstruct the original project/PVC import path, a `/workspace/...` path, Bucket name, or raw object key. `contentPath` is the only durable playback reference and remains valid after the source file is removed from the PVC.

The import path may be relative to the current task cwd or an absolute path inside the current project/task worktree. Paths outside those roots, URLs, unsupported formats, empty files and platform metadata directories are rejected. Import copies the source rather than granting the index Worker PVC access; the original project file remains unchanged. Deleting, sharing and changing a video are not supported by the CLI. If `ark_not_authorized` is returned, instruct the user to configure the shared Volcengine Ark API Key under **Skills -> Authorization** (`Skills → 授权配置`, never ask for API keys in chat).
