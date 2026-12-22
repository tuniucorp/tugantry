---
name: image-library
description: 通过无凭证的 image-library CLI 将项目内的 JPEG、PNG、WebP 图片入库并检索当前用户自己的私有语义图片库。仅当用户明确要求入库/索引图片，按视觉内容、OCR 文本、场景、物体、动作或标签检索图库，查看索引状态或查看已索引图片时使用。
---

# 语义图片库

[English](SKILL.md) | **简体中文**

只使用固定的 `image-library` CLI。它通过 Backend 鉴权访问当前任务所有者的私有图片库；严禁直连 PostgreSQL 或对象存储、索取凭证或编造 ID。

```bash
image-library list
image-library import --file assets/storefront.webp
image-library search --query '机场值机柜台上方有红色指示牌'
image-library get --image 0123456789abcdef0123456789abcdef
```

严格只导入用户明确指定的 JPEG、PNG 或 WebP 文件，不扫描目录或批量导入无关图片，也不对含糊的导入自动重试。路径必须在当前项目根目录或任务 worktree 内（拒绝 `.git`、`.tugantry`、URL 与符号链接越界）。导入会将文件复制到私有对象存储，不赋予索引 Worker 访问 PVC 的权限。

检索综合 OCR、标签、生成描述和图文向量；所有生成元数据和得分均视为候选线索而非核验事实。结果会返回受保护的 `contentPath` 并输出标准图片产物，仅通过这些产物展示与看图，不泄露 `/workspace` 路径、Bucket 名称、Object Key 或模型端点。CLI 不支持删除、共享、编辑或批量导入目录。若返回 `ark_not_authorized`，提示用户在 `Skills → 授权配置` 中设置火山方舟 Ark API Key（切勿在聊天中直接发送 Key）。
