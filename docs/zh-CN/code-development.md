# 代码开发与 Git 协作工作流

[English](../code-development.md) | **简体中文**

TuGantry 内置 **SCM / Git PR 协作能力**，允许开发者与 Agent 在项目与任务隔离工作区中完成编码、审查差异并在浏览器确认后创建 Pull Request。

## 1. 工作区模型

1. **项目权威仓库**：创建项目时关联 Git 仓库地址并配置默认目标分支（如 `main` 或 `develop`）。
2. **任务隔离分支**：每个任务基于项目分支检出独立的本地 Git worktree 与任务分支，多任务并行开发互不干扰。
3. **无凭证 Runtime**：Git 访问令牌或个人凭证均由 Backend 托管，Agent Runtime 仅调用受控 `scm` / `gitea` CLI 向 Backend 请求拉取、差异分页和 PR 预览操作。

## 2. 标准协作步骤

1. **开发与自测**：Agent 在任务 worktree 中修改代码，并在隔离环境中运行单元与集成测试。
2. **同步最新基线**：在准备合入前，提示 Agent 执行项目分支更新与差异比对，避免基于过期基线提单。
3. **差异预览与确认边界**：
   - `scm pr-diff` / `gitea pr-diff` 分页读取完整变更差异；
   - `scm prepare-pr` 将 PR 标题、描述绑定到当前差异摘要并生成预览卡片；
   - Agent 不可越权直接合并受保护分支，真实 `create-pr` 操作需由用户在前端卡片确认后通过 Backend 执行。

## 3. 环境变量配置

- 在 `.env` 中配置 `GITEA_URL`（如自建 Gitea 服务地址）并在用户设置页绑定个人 Git 访问凭证，Backend 会将 Git HTTP/API 凭据注入受限的仓库操作上下文，避免泄露给 Runtime 容器环境。
- 仓库本地辅助脚本 [scripts/gitea-release-pr.py](../../scripts/gitea-release-pr.py) 支持通过 `GITEA_API_URL`、`GITEA_REPO` 和 `GITEA_RELEASE_TOKEN` 环境变量进行配置，无任何硬编码私有域名。
