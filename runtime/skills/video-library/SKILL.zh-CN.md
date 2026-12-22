---
name: video-library
description: 通过无凭证的 video-library CLI 将项目内的视频文件入库并检索当前用户自己的私有语义视频库。适用于明确要求索引或添加 MP4/MOV/WebM 视频，查找特定画面、口播、屏幕文字、动作、标签或时间片段，或查询视频索引状态与分段详情。
---

# 语义视频库

[English](SKILL.md) | **简体中文**

使用固定的 `video-library` CLI。它仅通过 Backend 鉴权访问当前任务所有者的私有视频库；严禁直连数据库或对象存储、索取存储或模型凭证、调用浏览器接口或编造视频 ID。

当前任务上下文由 Runtime 自动注入；不要检索 `TUGANTRY_TASK_ID` 或在参数中传递身份信息。

## 常用命令

```bash
video-library list
video-library import --file generated/minimax/OPERATION_ID/video.mp4
video-library search --query '机场柜台办理行李托运'
video-library get --video 0123456789abcdef0123456789abcdef
```

- `list`：返回已上传视频、索引状态及受 Backend 保护的私有对象存储 `contentPath`。
- `import`：将当前项目根目录或任务 worktree 内的单个 MP4、MOV、WebM 复制至私有对象存储并触发语义索引。仅当用户明确要求导入或索引时调用，禁止批量扫描项目或对失败导入自动重试。
- `search`：结合语义、语音转写、OCR 与标签返回最多 20 段连续匹配片段，每项均附带稳定的 `contentPath`（刻意不返回原 PVC 路径）。
- `get`：返回单个视频的元数据、`contentPath` 及索引分段。

生成的标签与相似度仅供参考而非核验事实；请配合 `contentPath` 与 `startMs`/`endMs` 引用结果（`filename` 仅作显示）。不得泄露 `/workspace/...` 路径、Bucket 或原始 Object Key；即使 PVC 源文件删除，`contentPath` 仍可持久播放。CLI 不支持删除、共享或修改视频。若返回 `ark_not_authorized`，提示用户在 `Skills → 授权配置` 中设置火山方舟 Ark API Key（切勿在聊天中直接索取或发送 Key）。
