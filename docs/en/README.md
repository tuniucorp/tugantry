# TuGantry Documentation Index

[简体中文](../README.md) | **English**

This directory contains the architecture overview, deployment guides, local development workflows, and API/plugin documentation for **TuGantry**.

## Core Guides

- [System Architecture](architecture.md) — Control plane, isolated agent runtimes, workspace persistence, LLM routing, and security boundaries
- [Deployment & Operations](deployment.md) — Environment variables, built-in/OIDC auth, Kubernetes overview, and container builds
- [Kubernetes Multi-Tenant & Enterprise Stack](kubernetes-deployment.md) — Priority guide: multi-tenant per-user PVC/StatefulSet deployment and step-by-step PostgreSQL, Harbor, OIDC SSO, S3/OSS/MinIO, and APISIX integration
- [Development & Testing](development.md) — Local hybrid workflows (`make dev*`), automated test suites, and repository invariant checks
- [Plugins & Custom ToolWorkers](plugins.md) — Declarative JSON plugin manifests (`TUGANTRY_PLUGINS_FILE`) for connecting enterprise CLIs and HTTP workers without core code changes
- [Chat Channels: DingTalk & WeCom](channels.md) — Isolated Stream/WebSocket channel workers (`dingtalk-worker`, `wecom-worker`), `dws` OAuth, and single-chat/group task binding
- [Automation API Reference](automation-api.md) — Scoped Bearer automation tokens, idempotent endpoints, SSE streaming, and attachment upload contracts
- [Code Development & Git Workflow](code-development.md) — Task branch isolation, diff inspection, and browser-confirmed PR creation via `scm` / `gitea` CLI
- [Help Center & Skill Examples](help-tutorials.md) — Structure and maintenance workflow for frontend help content and `skill-examples.mjs`
