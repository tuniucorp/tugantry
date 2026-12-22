---
name: acme-ticket
description: Query and create internal AcmeDock engineering tickets through the isolated acme-ticket-worker service. Reads run immediately; write actions require cross-turn confirmation via tugantry-confirm.
---

# Acme Ticket Helper

Use the controlled `ticket` CLI (`TUGANTRY_PLUGINS` shim) to interact with AcmeDock's internal ticketing system. Never attempt to access worker URLs, API tokens, or Kubernetes secrets directly.

## Subcommands

- `ticket list [--status open|closed]` — List active internal tickets.
- `ticket get <ticket-id>` — Inspect details of one ticket.
- `ticket create <title> [--priority p1|p2|p3]` — Submit a new ticket (**requires user confirmation in the next turn**).

## Authorization & Approval Rules

1. If `ticket` returns `plugin_not_authorized`, direct the user to **Skills -> Acme Ticket -> 授权配置** to configure their `apiToken` (or ask an admin to configure the platform default or `ACME_TICKET_DEFAULT_TOKEN`).
2. `ticket create` is guarded by `confirmSubcommands`: calling it in Turn N returns `pendingConfirmation: true` and a `tugantry-confirm confirm --confirmation-key <key>` command.
3. Summarize the planned ticket title and priority clearly, wait for explicit user approval in Turn N+1, and only then run `tugantry-confirm`.
