---
name: skill-creator
description: Use when the user explicitly asks to save a completed workflow, browser automation, or repetitive task as a personal Skill, or edit an existing personal Skill. Never auto-create Skills during ordinary one-off tasks.
---

# Create Personal Skills

**English** | [简体中文](SKILL.zh-CN.md)

First confirm the reusable goal, input parameters, and success criteria, distilling the shortest verified path from working steps in the current task (clearly flag unverified branches rather than generalizing a single run).

## Storage Location & Format

Save personal Skills inside the user PVC at `/workspace/.agents/skills/<name>/SKILL.md` (`PI_WORKSPACE/.agents/skills/<name>/SKILL.md` in local dev). Both Pi and Codex read this directory; read-only platform Skills remain immutable.

Directory names must match `name` in YAML frontmatter (lowercase letters, digits, hyphens, max 64 chars) without colliding with built-in platform Skills.

```markdown
---
name: export-weekly-report
version: "1.0.0"
description: "Use when the user asks to export the weekly report from an authenticated portal into the current task."
---

# Export Weekly Report

## Inputs & Prerequisites
Specify date ranges, target output formats, and required authorizations.

## Execution
Document verified commands and output checks using approved platform CLIs.

## Failure Handling
Prompt the user to re-authenticate on expired logins; stop on ambiguous writes without auto-retrying.
```

Frontmatter requires `name`, `description`, and `version` string fields (newer runtimes also support `license`, `compatibility`, and string key/value `metadata`, none of which grant permissions or install packages). Prefer simple double-quoted descriptions and strict SemVer `"MAJOR.MINOR.PATCH"` versions starting at `"1.0.0"` (bump patch for clarifications, minor for backward-compatible workflows, major for breaking input/behavior changes). Parameterize inputs rather than hardcoding specific users, orders, or task paths. Optional `references/`, `scripts/`, and `assets/` folders may be added up to **128** regular files (including `SKILL.md`), **256** total nodes, depth **5**, **240 UTF-8 bytes** per relative path, **5 MiB** total size, and **64 KiB** `SKILL.md` (`6 MiB` ZIP import max; symlinks forbidden).

Read existing files carefully before editing so manual user edits are preserved. Afterward run `personal-skills validate` to catch format errors and `personal-skills list` to confirm discovery (scanning files does not validate execution workflows). Inform the user they can manage Skills under **Skills -> My Skills**; new Skills take effect on subsequent Turns rather than hot-reloading mid-Turn.

## Browser Workflows

For browser automation Skills, build on `playwright-cli` by documenting page semantics, step ordering, and assertions rather than saving fragile element refs (`@eN`); always re-read live state, and never store auth sessions with a Skill.

## Boundaries

Personal Skills are user instructions, not security policies or grants—they never bypass CLI permissions, unified confirmation rules, or data boundaries. Never embed tokens, cookies, passwords, login state, raw page snapshots, customer PII, or sensitive task outputs inside a Skill, and never work around disabled Skills by manually reading their files.
