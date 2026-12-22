# Help Center & Skill Examples Guide

**English** | [简体中文](zh-CN/help-tutorials.md)

This guide explains how frontend Help Center pages and reusable Skill example templates are structured and maintained in TuGantry.

## 1. Source Files

- `frontend/app/help-content.mjs`: General platform usage documentation, built-in Skill descriptions, prerequisites, and guardrails.
- `frontend/app/skill-examples.mjs`: Per-Skill task examples rendered with one-click copyable prompt templates.
- `frontend/app/skill-examples.d.mts`: TypeScript definitions consumed by the Help Center document components.
- `frontend/app/workflow-cases.mjs`: Multi-Skill workflow examples combining multiple capabilities.
- `backend/internal/runtime/skill-catalog.json`: Authoritative Backend platform skill catalog.

## 2. Example Schema

Each example entry contains:

| Field | Description |
| --- | --- |
| `id` | Unique short English identifier within the Skill for stable page anchors |
| `title`, `description` | User goal and applicable scenario summary |
| `preparation` | Required inputs, permissions, or model prerequisites |
| `steps` | Ordered instructions including required confirmations |
| `prompt` | Copyable natural-language template using clear placeholders |
| `followUps` | Common follow-up prompts within the same task |
| `expectedResult` | Expected deliverables and boundary notes |

## 3. Maintenance & Verification

- When adding or modifying built-in skills, keep `backend/internal/runtime/skill-catalog.json`, `runtime/skill-catalog.json`, and `frontend/app/help-content.mjs` in sync.
- Always use synthetic placeholder data in examples—never include real production credentials, private URLs, or sensitive identifiers.
- Run `npm test` and `npm run build` under `frontend/` after updating help content to validate consistency and TypeScript types.
