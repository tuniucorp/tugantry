# Code Development & Git Workflow

[简体中文](../code-development.md) | **English**

TuGantry provides an integrated **SCM / Git Pull Request workflow** so developers and agents can iterate inside task-isolated worktrees, inspect diffs, and open Pull Requests only after explicit user confirmation.

## 1. Workspace Model

1. **Authoritative Project Repository**: Each project links to a Git repository URL and a configured target branch (such as `main` or `develop`).
2. **Task-Isolated Branches**: Every task checks out its own local Git worktree and task branch, allowing parallel tasks without cross-contamination.
3. **Credential-Free Runtime**: Git tokens remain inside Backend. Inside Agent pods, controlled `scm` / `gitea` CLI proxies fetch updates, paginate diffs, and bind PR previews without exposing raw credentials.

## 2. Standard Workflow

1. **Implement & Verify**: The agent edits files and runs project test suites inside its task worktree.
2. **Sync Baseline**: Before preparing a PR, sync updates from the project's base branch and resolve any conflicts.
3. **Diff Review & Confirmation Boundary**:
   - `scm pr-diff` / `gitea pr-diff` paginates full repository changes;
   - `scm prepare-pr` binds the PR title and description to the exact reviewed diff digest and emits a preview card;
   - Agents cannot merge protected target branches directly; actual `create-pr` execution happens in Backend only after user confirmation on the UI card.

## 3. Environment Configuration

- Set `GITEA_URL` in `.env` (pointing to your self-hosted Gitea or compatible Git host) and store personal Git credentials in UI Settings so Backend injects authenticated context strictly for allowed repository actions.
- The local helper script [scripts/gitea-release-pr.py](../../scripts/gitea-release-pr.py) reads `GITEA_API_URL`, `GITEA_REPO`, and `GITEA_RELEASE_TOKEN` from environment variables with zero hardcoded private hostnames.
