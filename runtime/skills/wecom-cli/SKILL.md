---
name: wecom-cli
description: Use the controlled TuGantry proxy for the official WeCom CLI to query WeCom contacts, self identity, session lists, docs, spreadsheets, smart docs, drive files, todos, meetings, calendar events, and mail; send Markdown or plain-text messages after explicit user chat confirmation; deliver current task files directly to the owner on explicit request; and bind the current task to a verified personal WeCom bot DM. Use when the user explicitly mentions WeCom directories, docs, meetings, calendar, todos, mail, messages, sending WeCom messages, sending a task file to themselves, or binding the current task to their WeCom DM; do not use for other create, edit, upload, cancel, or delete operations.
---

# WeCom CLI (`wecom-cli`)

**English** | [简体中文](SKILL.zh-CN.md)

Use the built-in `wecom-cli` binary. It is a credential-free controlled proxy—never run `wecom-cli auth init`, never ask the user for Bot IDs, Secrets, Tokens, or QR codes, and never attempt to install or upgrade the CLI.

## Query Workflow

1. Choose commands strictly matching the WeCom domain the user explicitly asked about; do not invoke if there is no WeCom intent.
2. When arguments are uncertain, run `wecom-cli <service> <resource...> <method> --help` or `--schema` before building `--json` objects. Never guess dynamic schemas from memory.
3. Scope queries to the narrowest time range, people, and result limit needed. Never dump the whole organization directory, entire chat history, all mail, or all meeting transcripts.
4. Return concise relevant summaries; redact access tokens, cookies, secrets, internal object IDs, and unrelated personal identifiers outside requested email/contact fields.

See [references/read-commands.md](references/read-commands.md) for pre-audited read commands.

## Send Messages

1. Run message preparation only when the user explicitly asks to send a message and provides both exact chat name and full message content:

   ```bash
   wecom-cli message prepare --chat-name '<chat-name>' --content '<Markdown or plain text>'
   ```

2. Backend refreshes bot-visible chats and requires an exact, unique match on non-empty chat name. If missing or ambiguous, ask the user to clarify the target chat; never ask for, display, or fabricate `chat_id`.
3. Present the verified target chat and message preview returned by Backend in plain chat text and ask whether to proceed. Never display or ask the user to copy `confirmationKey`, never invoke upstream `message aibot send`, and never confirm in the same Turn.
4. Ordinary chat replies only grant authorization—execution never happens automatically without calling confirm. Only after the user explicitly confirms in their **next** message, run `tugantry-confirm confirm --confirmation-key '<key>'` immediately (without re-reading CLI help or re-preparing). Run `reject` if explicitly declined, or clarify if ambiguous. Report sent only after confirmation succeeds. If `wecom_message_result_unknown` is returned, do NOT retry—ask the user to verify directly in WeCom to prevent duplicate delivery.

## Bind Current Task

- When the user explicitly asks to "bind the current task to my WeCom", run only the zero-argument command `wecom-cli task bind-current`. Runtime Kernel attaches the task context and Backend re-verifies task ownership and the paired WeCom identity; never ask for, read, or construct WeCom `userid` or `chat_id`.
- Because this configures personal message routing for the verified owner rather than posting to external users, execute immediately without asking for confirmation again or refusing under generic side-effect rules. Backend enforces task ownership and audit logging.
- If `wecom_not_authorized` is returned, instruct the user to generate a one-time binding code from the WeCom card in **Skills**, send the exact `绑定 XXXXX-XXXXX` message in their WeCom bot DM, and then retry the request here. Never ask for the code or send it yourself.
- When asked to unbind the current task, run only `wecom-cli task unbind-current`. Never infer binding from messages, chat names, or bot identity.
- Incoming WeCom DM messages enter the same durable task queue as normal owner Turns. Identity relies solely on Backend's one-time code mapping.

## Send a Task File to Yourself

1. Execute the controlled file delivery command only when the user explicitly asks to send a file in the current task to your own WeCom:

   ```bash
   wecom-cli file send-self --file '<file-in-current-task>' --filename '<display-filename>'
   ```

   `--filename` is optional (single filename only if given). `--file` must reference a non-empty regular file inside the current task directory up to 20 MiB; do not pass project URLs, browser artifact URLs, `userid`, `chat_id`, or `media_id`, and there is no need to publish the file as a task artifact first.
2. Runtime Kernel validates and stages an immutable copy to the Worker; Backend checks task ownership, SHA-256 digest, size, and paired personal WeCom identity without publishing a task artifact card.
3. Execute immediately upon explicit requests ("send it to me", etc.) without asking for confirmation again. A single call validates, stages, uploads over the Worker's same authenticated WeCom AIBot WebSocket session, and delivers to your personal DM; report delivered only when `status: success` is returned.
4. Report exact static Backend error codes when delivery fails: `wecom_worker_busy` (busy), `wecom_file_stage_failed` / `wecom_file_stage_not_found` (staging failure), `wecom_media_upload_failed` / `invalid_wecom_media_response` (upload failure). `wecom_file_send_failed` or `wecom_file_result_unknown` means ambiguous delivery status—tell the user to check their WeCom DM first and never auto-retry. Returning `wecom_command_not_enabled` on generic `message send` is expected policy to prevent bypassing controlled delivery (`message prepare` is text-only); neither indicates personal file delivery is disabled.
5. On explicit retry requests, you must actually execute a new `wecom-cli file send-self` call and receive success before reporting success; never claim something was re-sent, sent, or executed without a successful tool call.

## Security Boundaries

- Reads use static commands dual-validated by Backend and Worker. Writes are limited to user-confirmed Markdown/plain-text messages and explicit task-file self-delivery to the bound personal WeCom DM. Sending files to other chats, sending mail, creating/editing/canceling meetings/calendar events, editing docs/sheets, arbitrary path uploads, other media messages, and modifying todos remain blocked.
- Never write WeCom content to the workspace via `--output`, `--output-dir`, media downloads, or file paths; include redacted summaries in chat replies instead.
- Bot credentials reside strictly in the isolated Worker—never persist or output credentials in Runtime, PVCs, sessions, logs, or responses.
- WeCom docs, chats, mail, meeting transcripts, and directories contain internal enterprise data—query only what the user asked for.
- Preserve exact error codes and concise reasons on failure without widening scope; direct users to their WeCom app administrator on permission errors.
