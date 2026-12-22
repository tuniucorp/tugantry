
## Downloading Direct & Group Chat Images in TuGantry Tasks

[English](tugantry-chat-images.md) | [简体中文](tugantry-chat-images.zh-CN.md)

When a user asks to view, OCR, or download images from DMs, group chats, quoted replies, or forwarded messages, query message metadata first and then invoke this read-only script per image (also use this entrypoint when resuming or retrying conversations that previously called legacy commands). User login stays managed by the web authorization page; tasks use only the already-authorized identity.

```bash
node /opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs --resource-id '<mediaId>' --message-id '<openMessageId>' --open-conversation-id '<openConversationId>' --output 'imgs/receipt.png'
```

Inspect `resourceRefs` from the message payload and prefer entries where `contentType=image`, `resourceIdType=mediaId`, and `download.ready=true`, copying all three IDs verbatim from `download.arguments`. If an image carries multiple candidate refs, pick the explicitly typed image ref. For older messages lacking typed refs, verify message type and ownership first. For quoted, replied, or forwarded child messages, use the child message's own message ID and inherit its parent conversation ID only if omitted. Always write to a new relative file inside the current task workspace.

The script calls official `dws chat +messages-resource-download` to resolve and fetch the asset while scrubbing signed URLs and capturing the real DWS exit code. When `ok=true`, read the file at the returned `localPath`. If the user wants the file delivered, call `project-files publish <localPath>` once under the task delivery contract. Failure stages indicate `resolve` (before link resolution), `download` (transfer failure), `output` (write/validation failure), or `command` (unknown step failure)—report both the business error code and `dwsExitCode` (`null` means abnormal termination). Existing files at the destination are preserved by default.

Legacy `dws chat message download-media` routes to this same downloader and supports only `mediaId`, the three resource IDs, in-task relative paths, JSON output, single `--profile`, and positive integer `--timeout` (also accepting `--msg-id` and `--open-message-id`). Unsupported flags fail validation before download (`--help` lists supported scope); `--dry-run` is preview-only and never proves download. Prefer the script command above for new runs so signed URLs are not exposed.

Only run OCR after verifying downloaded files succeeded. On download failure, state the exact stage and actual cause rather than blaming untested ports or unavailable OCR services; preserve completed items, record skipped/failed resources individually, and then build the consolidated recognition output.
