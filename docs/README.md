# TuGantry 文档导航

**简体中文** | [English](en/README.md)

本目录收录 **TuGantry** 开源版本的系统架构、部署指南、本地开发规范与扩展接口文档。

## 核心文档

- [系统架构说明](architecture.md) — 控制面、隔离 Runtime、工作区持久化、模型网关与安全信任边界
- [部署与运维指南](deployment.md) — 环境变量、Built-in / OIDC 认证、Kubernetes 概览与镜像构建
- [Kubernetes 多租户 PVC 与开源组件接入](kubernetes-deployment.md) — **最高优先级**：多租户独立 PVC 跑通与 PostgreSQL、Harbor、OIDC SSO、OSS/MinIO、APISIX 逐步接入指南
- [开发与测试指南](development.md) — 本地混合开发模式 (`make dev*`)、前后端 / Runtime 自动化测试与工程不变量检查
- [插件与自定义 Worker 指南](plugins.md) — 使用 `TUGANTRY_PLUGINS_FILE` 零代码接入企业内部 CLI 与隔离 HTTP ToolWorker
- [协同通道接入：钉钉与企业微信](channels.md) — 独立隔离的钉钉 Stream 与企微长连接 Worker、`dws` 授权及单聊/群聊任务绑定
- [Automation API 参考](automation-api.md) — 个人自动化 Token 授权、幂等接口、SSE 事件流与附件上传契约
- [代码开发与 Git 协作工作流](code-development.md) — 基于 `scm` / `gitea` CLI 的任务分支隔离、差异审查与 PR 确认流
- [帮助中心与 Skill 样例维护](help-tutorials.md) — 帮助文档结构与 `skill-examples.mjs` 内容编写规范
