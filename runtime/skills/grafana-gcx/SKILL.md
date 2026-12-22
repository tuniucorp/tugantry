---
name: grafana-gcx
description: Query and inspect configured Grafana environments (dashboards, alert rules, SLOs, Prometheus metrics, Loki logs, traces, datasources) using the pinned Grafana gcx CLI. Any mutating action requires explicit user confirmation.
---

# Grafana gcx CLI

**English** | [简体中文](SKILL.zh-CN.md)

Use the pinned `gcx 0.4.4` proxy CLI to interact with Grafana. Upstream CLI execution runs inside TuGantry's isolated `gcx-worker`, keeping Grafana tokens and server credentials out of the Agent Runtime. Do not install, upgrade, or run `gcx agent skills install`.

## Credentials & Environment

- Configure Grafana access (`Grafana URL`, `Service Account Token`, and optional `Org ID`) under **Skills -> Grafana (gcx) -> Authorization** (as Admin platform default or personal override) or via worker defaults (`GRAFANA_SERVER`, `GRAFANA_TOKEN`, optional `GRAFANA_CLOUD_TOKEN`). Never ask users to paste tokens in chat, and never print or write secret values.
- `gcx login`, `gcx cloud login`, `--config`, `--server`, `--token`, and local config modification (`gcx config edit|set|unset|use-context|view`) are disabled by policy.
- Run `gcx config check` before querying when diagnosing connectivity or permissions; show only sanitized diagnostics. If `grafana_not_authorized` or HTTP 401/403 occurs, stop and ask the user or administrator to update credentials in **Skills -> Grafana (gcx) -> Authorization**. If `gcx_unavailable` occurs, report that `gcx-worker` is not deployed or enabled yet.
- Prefer dedicated subcommands before falling back to `gcx api`. When using `gcx api`, run `gcx api --help` first to verify flags and output format instead of guessing endpoints.
- When `gcx config check` reports `Grafana legacy HTTP API` compatibility (e.g., Grafana 10.x), `gcx dashboards list` may return 404 probing `/apis`. Do NOT interpret that 404 as "empty dashboards"; list dashboards with:
  ```bash
  gcx api '/api/search?type=dash-db&limit=100' -o json
  ```
- If invoking `gcx assistant` (Grafana Assistant), inform the user before running that the prompt and observability context will be processed by Grafana Assistant (and potentially the configured chat LLM) and confirm first.

## Read Workflow

1. Clarify the target Grafana environment/folder, service, time window, and goal first; if no time window is specified, either confirm with the user or inspect metadata with read-only list commands.
2. Prefer dedicated read-only subcommands with JSON output:
   - `gcx config check`
   - `gcx alert rules list -o json`
   - `gcx datasources list -o json`
   - `gcx metrics query '<promql>' --since 1h -o json`
   - `gcx logs query '<logql>' --since 1h -o json`
   - Legacy Grafana 10.x dashboard listing: `gcx api '/api/search?type=dash-db&limit=100' -o json` (page or increase `limit` conservatively rather than removing type filters).
3. Use `gcx help-tree <group> -o text` or `<command> --help` to confirm flags rather than guessing syntax.

## Writes & Boundaries

- Creating, updating, pushing, silencing, resolving, or deleting dashboards, alerts, SLOs, Synthetic Monitoring checks, OnCall schedules, Incidents, k6 tests, Fleet pipelines, or datasources — as well as non-`GET`/`HEAD` requests via `gcx api` — are external side effects.
- Perform write operations only after reading current state, showing the exact target, scope, and diff/dry-run where supported, and receiving explicit user confirmation in the next message.
- Never pass `--force`, `--yes`, or bulk wildcard selectors unless explicitly confirmed for exact scope. Production write blast radius should additionally be constrained by least-privilege Grafana Service Account RBAC.
