---
name: acme-release-checklist
description: Internal release readiness standards and pre-deploy checklist (instruction-only Skill with references/ bundle, zero worker required).
---

# Acme Release Readiness Checklist

This is an instruction-only Skill (`"kind": "skill"` in `deploy/plugins.json`). TuGantry inlines this file together with `references/rollout-rules.md` into the Runtime without creating a CLI shim or needing an HTTP worker.

Before approving any production rollout, read `references/rollout-rules.md` in this Skill directory and verify:

1. Change ticket exists and has passed staging smoke checks (`acme-ticket`).
2. Rollout window avoids Friday afternoons unless marked emergency.
3. Monitoring owner and rollback command are explicitly stated.
