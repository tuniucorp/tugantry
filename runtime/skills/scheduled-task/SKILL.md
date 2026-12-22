---
name: scheduled-task
description: Use when the user explicitly asks to create, view, pause, resume, or delete scheduled execution for the current task (supporting recurring cron schedules or one-time execution on a specific date and time).
---

# Scheduled Tasks

**English** | [简体中文](SKILL.zh-CN.md)

Use this skill only when the user expresses direct scheduling intent ("schedule", "remind me at", "run on YYYY-MM-DD at HH:MM", "every day", "every week", "recurring", "cron"). Schedules are persisted and scheduled by the TuGantry Backend; the Runtime holds no timers or credentials, and triggers execute as ordinary, resumable Turns in the current task.

- `scheduled-task list`: List active, paused, and recently completed one-time schedules for the current task.
- `scheduled-task runs --schedule-id '<id>'`: Inspect recent run history.
- `scheduled-task create --name '<name>' --at 'YYYY-MM-DD HH:MM' --prompt '<full instructions at trigger time>'`: Prepare a **one-time** schedule (fires once and auto-completes without repeating).
- `scheduled-task create --name '<name>' --cron '<5-field cron>' --prompt '<full instructions at trigger time>'`: Prepare a **recurring** cron schedule.
- `scheduled-task pause|resume|delete --schedule-id '<id>'`: Prepare pausing, resuming, or deleting a schedule.

**Mode selection & date safeguards**:
- Whenever the user gives a specific year/month/day (such as `2027-01-07 09:00`), a one-time relative date ("tomorrow at 9am", "next Friday at 15:00", "send once on Dec 22"), or explicitly states "once / only one time", you **must use `--at 'YYYY-MM-DD HH:MM'`** to create a one-time schedule; never rewrite a calendar date into a fixed day/month `--cron` (which would repeat yearly).
- Use `--cron` only when the user explicitly states recurring intent ("every day", "every week", "monthly", "weekdays", "periodic"). `--at` and `--cron` are strictly mutually exclusive—never pass both.
- If a date/year provided by the user is already in the past (e.g., year rollover typo), never guess a future year or switch to `--cron`; either clarify the date directly or submit as given so Backend returns `scheduled_run_at_in_past` for user confirmation.

The timezone is fixed to `Asia/Shanghai`. One-time timestamps use minute precision (`YYYY-MM-DD HH:MM`), must be strictly later than current Beijing time and within 5 years, are exempt from recurring minimum-interval limits, auto-complete after running once, and do not consume active quota after completion. Recurring cron expressions use 5 standard fields ("minute hour day-of-month month day-of-week", e.g., `0 9 * * 1-5` for weekdays at 09:00) with no seconds or year field and must meet the Backend minimum interval (15 minutes by default, configurable on the server). Limits: up to 20 active/paused schedules per task and 100 per user. Triggered occurrences are queued FIFO while the task is busy, and Backend retains only the latest unstarted occurrence per recurring schedule without duplicating work already picked up by the Runtime.

All `create`, `pause`, `resume`, and `delete` commands prepare a pending action only. Once prepared, inspect the trusted preview returned by Backend, present the schedule name, type (one-time or recurring), run time / cron, next fire time, and prompt (noting "one-time only, auto-completes after trigger" when applicable) in a plain chat reply, and ask the user directly whether to proceed—never display `confirmationKey` and never self-confirm in the same Turn. Only after the user explicitly confirms in the next message should you run `tugantry-confirm confirm --confirmation-key '<key>'` (`reject` if declined; clarify if ambiguous). Completed one-time schedules cannot be paused/resumed, and expired one-time schedules cannot be resumed once paused; users can also pause, resume, or delete schedules directly in the **Scheduled Tasks** panel. Triggered Turns may perform read-only work automatically, while any downstream writes remain gated by their own confirmation boundaries. Triggered Turns do not load this skill and cannot recursively schedule new tasks.
