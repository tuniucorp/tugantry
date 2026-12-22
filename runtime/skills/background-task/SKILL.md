---
name: background-task
description: Run supervised long-running shell commands in the background and schedule delayed one-shot wakeup reminders inside the current TuGantry session without blocking or busy-sleeping.
---

# Session Background Tasks & Wakeup Timers (`background-task`)

Use `background-task` when a command or wait will take minutes (builds, test suites, deployments, polling external jobs) so you can return a quick progress update to the user and be **automatically woken up in this same conversation** when the background command finishes or the delayed timer fires.

## When to use `background-task` vs `scheduled-task`

- Use `background-task` for **in-session background shell commands and short autonomous polling/delayed wakeups** (30s–24h, internal to the current session, no user confirmation required, not shown in the top-level Scheduled Tasks list; platform guardrails cap consecutive auto-wakeups at 10 per human message).
- Use `scheduled-task` for **user-facing recurring Cron schedules (`--cron`) AND user-requested one-shot date/time schedules (`--at 'YYYY-MM-DD HH:MM'`)** (such as "remind/send once on 2027-01-07 at 09:00" or "tomorrow 9am", up to 5 years ahead, with explicit user confirmation preview and visibility in the Scheduled Tasks page).

## Commands

### 1. Run a background shell command
```bash
background-task run --command "<shell command>" [--label "<short name>"] [--timeout 1800] [--notify-after 300]
```
- Starts the command detached in the current task workspace (owner-only, secrets stripped, 64 KiB tail ring buffer, max 3 running per task).
- When the command exits or times out, TuGantry automatically enqueues a wakeup Turn in this same session with the exit code and recent output tail.
- Optional `--notify-after SEC` emits a `still_running` wakeup if the command has not finished after `SEC` seconds.
- **Do NOT loop with `sleep`** after calling `background-task run`. Report the started task ID and end your Turn; the platform will wake you automatically.

### 2. Inspect, feed input to, or stop background tasks
```bash
background-task list [--all]
background-task status --id <bg_id> [--tail-bytes 8192]
background-task send-input --id <bg_id> --input "<text>" [--newline]
background-task kill --id <bg_id>
```
- `list` shows both active/recent background processes (including `interrupted_by_pod_restart` if the Pod restarted) and pending wakeup timers plus remaining auto-wakeup budget.
- `kill` terminates the entire process group and suppresses its completion wakeup.

### 3. Schedule a delayed one-shot wakeup timer (persisted in Backend)
```bash
background-task schedule --delay <30..86400> --prompt "<what to check when woken>" [--cancel-on never|any|user_message|background_task:<bg_id>]
background-task cancel-timer --timer-id <timer_id>
```
- Timers are persisted in Backend PostgreSQL/SQLite and survive Pod restarts or idle scale-to-zero.
- Use `--cancel-on background_task:<bg_id>` when pairing a fallback timer with a background process, or `--cancel-on user_message` when a human reply supersedes the reminder.

## Guardrails

- Owner-only: unavailable in collaborator sessions.
- Delay range: `30` to `86400` seconds; max `5` pending timers per task (`25` per user).
- Auto-wakeup chain cap: at most `10` consecutive autonomous wakeups without a real user message. If the budget is reached, summarize current status clearly and ask the user whether to continue.
