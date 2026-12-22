# Approved Read-Only Commands

**English** | [简体中文](read-commands.zh-CN.md)

Use `--help` or `--schema` first to fetch live service parameter schemas. The following command paths are statically vetted by TuGantry:

```bash
wecom-cli identity whoami
wecom-cli contact users search --json '{"keywords":["Alice"]}'
wecom-cli message aibot sessions list
wecom-cli doc search --json '{"keywords":["Weekly Report"],"limit":10}'
wecom-cli doc contents get --json '{"docid":"DOC_ID"}'
wecom-cli sheet get --json '{"docid":"DOC_ID"}'
wecom-cli sheet ranges get --json '{"docid":"DOC_ID","sheet_id":"SHEET_ID"}'
wecom-cli smartpage pages get --json '{"docid":"DOC_ID"}'
wecom-cli smartpage databases get --json '{"docid":"DOC_ID"}'
wecom-cli disk files list --json '{"limit":10}'
wecom-cli disk files search --json '{"keywords":["Quarterly Review"],"limit":10}'
wecom-cli disk files get --json '{"file_id":"FILE_ID"}'
wecom-cli todo list --json '{}'
wecom-cli todo get --json '{"todo_id":"TODO_ID"}'
wecom-cli meeting list --json '{}'
wecom-cli meeting search --json '{"keywords":["Project Review"],"limit":20}'
wecom-cli meeting get --json '{"meeting_ids":[{"meeting_id":"MEETING_ID"}]}'
wecom-cli meeting original get --json '{"meeting_id":"MEETING_ID","limit":100}'
wecom-cli calendar schedules list --json '{}'
wecom-cli calendar schedules search --json '{"keywords":["Project Review"]}'
wecom-cli calendar schedules get --json '{"schedule_id":"SCHEDULE_ID"}'
wecom-cli calendar schedules free list --json '{}'
wecom-cli meeting rooms buildings list --json '{}'
wecom-cli meeting rooms search --json '{}'
wecom-cli mail list --json '{}'
wecom-cli mail search --json '{}'
wecom-cli mail get --json '{}'
```

Server schemas evolve with WeCom API updates. Examples above show command structure only and do not guarantee every field is permitted for your enterprise or bot; always verify with online `--schema`.

`message aibot send` cannot be called directly from the Runtime. Text delivery must go through the main skill's `message prepare` workflow with explicit confirmation in chat. Sending current task files to your own WeCom DM is available only via `wecom-cli file send-self --file`, which validates, stages, uploads, and delivers via the Worker's single authenticated AIBot WebSocket session. Direct Runtime media upload and file delivery to other chats are blocked. Receiving `wecom_command_not_enabled` on generic `message` commands is expected policy and does not mean controlled file delivery is disabled.
