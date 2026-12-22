# 已开放只读命令

[English](read-commands.md) | **简体中文**

先用 `--help` 或 `--schema` 获取当前服务动态下发的参数定义。以下命令路径已经过 TuGantry 静态审核：

```bash
wecom-cli identity whoami
wecom-cli contact users search --json '{"keywords":["张三"]}'
wecom-cli message aibot sessions list
wecom-cli doc search --json '{"keywords":["项目周报"],"limit":10}'
wecom-cli doc contents get --json '{"docid":"DOC_ID"}'
wecom-cli sheet get --json '{"docid":"DOC_ID"}'
wecom-cli sheet ranges get --json '{"docid":"DOC_ID","sheet_id":"SHEET_ID"}'
wecom-cli smartpage pages get --json '{"docid":"DOC_ID"}'
wecom-cli smartpage databases get --json '{"docid":"DOC_ID"}'
wecom-cli disk files list --json '{"limit":10}'
wecom-cli disk files search --json '{"keywords":["季度汇报"],"limit":10}'
wecom-cli disk files get --json '{"file_id":"FILE_ID"}'
wecom-cli todo list --json '{}'
wecom-cli todo get --json '{"todo_id":"TODO_ID"}'
wecom-cli meeting list --json '{}'
wecom-cli meeting search --json '{"keywords":["项目评审"],"limit":20}'
wecom-cli meeting get --json '{"meeting_ids":[{"meeting_id":"MEETING_ID"}]}'
wecom-cli meeting original get --json '{"meeting_id":"MEETING_ID","limit":100}'
wecom-cli calendar schedules list --json '{}'
wecom-cli calendar schedules search --json '{"keywords":["项目评审"]}'
wecom-cli calendar schedules get --json '{"schedule_id":"SCHEDULE_ID"}'
wecom-cli calendar schedules free list --json '{}'
wecom-cli meeting rooms buildings list --json '{}'
wecom-cli meeting rooms search --json '{}'
wecom-cli mail list --json '{}'
wecom-cli mail search --json '{}'
wecom-cli mail get --json '{}'
```

服务端 Schema 会随企业微信能力更新而变化。示例只说明命令形态，不代表每个字段在当前企业或机器人权限下均可用；实际调用前以在线 `--schema` 为准。

`message aibot send` 不是 Runtime 直连命令。发送文本必须回到主 Skill 的 `message prepare` 流程，并在普通聊天中取得用户对本次预览的明确确认。发送当前任务文件给本人只能使用主 Skill 的 `wecom-cli file send-self --file`；用户明确要求发送后，该命令由 Backend/Worker 在一次调用中通过 Worker 同一已认证的企微 AIBot WebSocket 会话上传并发送文件。Runtime 不能直接上传媒体，也不能向其他会话发送文件。通用消息命令返回 `wecom_command_not_enabled` 是预期策略，不代表受控文件发送链路未启用。
