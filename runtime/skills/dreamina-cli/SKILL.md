---
name: dreamina-cli
description: Manage Dreamina login status, credits, sessions, image/video generation, and async task polling through the pinned dreamina CLI.
---

# Dreamina CLI

**English** | [简体中文](SKILL.zh-CN.md)

Use this skill when the user asks to generate images/videos or manage tasks via Dreamina. Always inspect exact flags via `dreamina -h` and `dreamina <subcommand> -h` rather than guessing parameters from memory.

## Workflow

1. Run `<subcommand> -h` first to check supported flags for this pinned version. All proxy flags require `--name=value` syntax (e.g. `dreamina text2image --prompt="A cat" --ratio=1:1`, never `--prompt "A cat"`).
2. Managed deployments authenticate via the shared adapter service; never run `dreamina login`, `logout`, or `relogin` when using the platform adapter (in standalone local mode without a proxy, developers can authorize via Device Flow).
3. Run `dreamina user_credit` beforehand to inspect credits and warn that generation consumes credits. Create a fresh random UUID per generation and pass `--tugantry-request-id=<UUID>`. Initial `text2image` / `text2video` submissions return a Backend preview + `confirmationKey` without calling Dreamina; present the preview and credit notice in plain chat and ask whether to proceed (never show `confirmationKey`, never self-confirm in the same Turn).
4. Only after the user explicitly confirms in their next chat message should you execute `tugantry-confirm confirm --confirmation-key '<key>'` and then replay the exact same generation command and `--tugantry-request-id` once (`reject` if declined). On ambiguous results, query using the same request ID rather than generating a new request ID.
5. Supported proxy actions are currently limited to `text2image`, `text2video`, `user_credit`, `list_task`, and `query_result` without `--download_dir`. Image-to-image, image-to-video, upscaling, and multimodal inputs are unavailable; never invoke upstream binaries or direct Dreamina HTTP endpoints.
6. Save `submit_id` whenever `gen_status` is `querying` or `success`, then poll via `query_result --submit_id=<id>` (never pass `--download_dir`). Write downloaded media strictly inside `"$TUGANTRY_DREAMINA_OUTPUT_ROOT/<submit_id>"` (never read or print the env var value; stop if unset, and never fall back to saving inside the task worktree).

## Security Constraints

- Credits, help, and task queries are read-only; image/video generation spends credits and requires cross-Turn user confirmation.
- Never auto-retry ambiguous generation requests to avoid double billing.
- Never read, copy, print, or persist OAuth credentials inside `/workspace`; ephemeral auth lives solely in the Runtime's temporary `HOME`.
- Never run install or upgrade commands; CLI and skill versions are pinned in the runtime image.
- Store downloaded assets exclusively under `"$TUGANTRY_DREAMINA_OUTPUT_ROOT/<submit_id>"`—never move or fall back into the task worktree—and cite concrete output paths in replies.
- Log submission summary, `submit_id`, and terminal status without secrets or sensitive prompt contents.
- When `dreamina_not_authorized` occurs, instruct the user to set an Admin default or personal Session ID under TuGantry **Skills -> Dreamina -> Authorization** rather than pasting credentials in chat.
