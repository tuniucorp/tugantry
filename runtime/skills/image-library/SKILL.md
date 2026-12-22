---
name: image-library
description: Import JPEG, PNG, or WebP project images into and search the current user's private semantic image library through the credential-free image-library CLI. Use only when the user explicitly asks to add/index project images, search their private image collection by visual content, OCR text, scene, object, action, or labels, inspect indexing status, or view an indexed image.
---

# Semantic Image Library

**English** | [简体中文](SKILL.zh-CN.md)

Use only the fixed `image-library` CLI. It accesses the current task owner's private library through Backend authorization; never query PostgreSQL or object storage directly, request credentials, or invent IDs.

```bash
image-library list
image-library import --file assets/storefront.webp
image-library search --query 'red directional sign above airport check-in counter'
image-library get --image 0123456789abcdef0123456789abcdef
```

Import exactly the JPEG, PNG, or WebP file explicitly requested by the user. Do not scan directories, bulk-import nearby files, or retry an ambiguous import automatically. Paths must remain inside the current project root or task worktree; `.git`, `.tugantry`, URLs and symlink escapes are rejected. Import copies the file to private object storage and never grants the index Worker PVC access.

Search uses reviewed OCR, labels, generated descriptions, and visual/text vectors. Treat all generated metadata and scores as candidates, not verified facts. Results include a protected `contentPath` and emit standard image artifacts; use those artifacts for viewing and never expose or reconstruct project paths, `/workspace` paths, Bucket names, Object Keys, credentials, or model endpoints. Deleting, sharing, editing and bulk directory import are not supported. If `ark_not_authorized` is returned, ask the user to configure the shared Volcengine Ark API Key under **Skills -> Authorization** (`Skills → 授权配置`, never ask for API keys in chat).
