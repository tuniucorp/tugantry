---
name: readonly-subagent
description: Delegate broad read-only codebase exploration or independent code/document review into an isolated read-only subagent context without polluting the main conversation window.
---

# Constrained Read-Only Subagent (`readonly-subagent`)

Use `readonly-subagent` when you want to keep large intermediate searches out of your main context window or get an independent skeptical review without side effects.

## When to use

- **Use `--role explore`**: Tracing an unfamiliar module across 10+ files, finding all call sites/usages, or inspecting large logs/configs where intermediate output would bloat the main session.
- **Use `--role review`**: Independent read-only review of recent edits or `git diff` against edge cases, bugs, and security invariants without anchoring on your own reasoning.
- **Add `--background`** to dispatch long research non-blockingly and be **automatically woken up in this same session** once the summary is ready (do NOT busy-sleep).
- **Do NOT use `readonly-subagent`** for reading 1–2 known files (read them directly), waiting on shell commands (use `background-task`), or any task requiring edits/commits/integrations.

## Commands

```bash
# Synchronous read-only subagent (blocks until summary returns, default max-steps=8, timeout=90s)
readonly-subagent run --role explore --prompt "<specific research question>" [--scope subdir] [--max-steps 8] [--timeout 90]

# Independent read-only review
readonly-subagent run --role review --prompt "Review uncommitted changes in backend/ for edge cases and missing auth checks"

# Non-blocking background subagent (wakes current session when finished)
readonly-subagent run --role explore --background --prompt "<broad investigation>"
readonly-subagent list
readonly-subagent status --id <sub_id>
readonly-subagent cancel --id <sub_id>
```

## Security & Operational Guardrails

- **Strictly read-only & shell-free**: Subagents only expose `list_files`, `search_code`, `read_file`, and read-only `git_read` confined to the current task workspace. `.env*`, key/cert files, `.git/`, `.tugantry/` internals, writes, commits, external CLIs, and nested subagents (`depth > 1`) are blocked.
- **Bounded budget**: Max 2 concurrent subagents per task (4 per Pod), up to 14 steps / 30 tool calls. Owner-only (unavailable to collaborators).
- **Verify cited locations**: Always check key `file:line` references returned by a subagent before editing code or making high-stakes assertions.
