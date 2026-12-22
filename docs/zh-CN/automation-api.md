# TuGantry Automation API

[English](../automation-api.md) | **简体中文**

TuGantry Automation API 允许已认证用户面向自己的项目与任务执行可重复的自动化集成工作流与定时调度。它是严格按当前用户授权的接口，不是管理员冒充接口，也不独立于网页端的调度器，而是直接复用网页相同的权限校验、Runtime 状态门、等待队列与日志记录链路。

## 获取与使用 Token

在 `APP_ENV` 为 `local`、`test` 或 `vat` 时，用户可在 **设置 → 个人自动化 Token** 中创建个人 Token。明文 Token（前缀为 `np_vat_`）仅展示一次，有效期 14 天，Backend 仅保存 SHA-256 哈希，并与创建者身份绑定。

定时任务的最短间隔由 Backend 配置 `SCHEDULED_TASK_MIN_INTERVAL` 控制（默认 `15m`，可选 `10m`）。到达触发时间时若同任务已有活动 Turn，系统会等待其自然执行完毕后再运行，多次错过的周期仅保留最新一条待执行调度，不会并发补跑。

```bash
export TUGANTRY_URL=https://tugantry.example.com
export TUGANTRY_TOKEN="replace-with-personal-automation-token"
curl -sS -H "Authorization: Bearer $TUGANTRY_TOKEN" "$TUGANTRY_URL/api/v1/automation/capabilities"
```

建议将 Token 存放在仓库外部、权限为 `0600` 的文件中（例如 `~/.config/tugantry/automation-token`），切勿提交到 Git、粘贴进提示词或聊天消息中。退出网页登录不会自动吊销个人 Token，如需停用请在设置页显式撤销。

## 契约与能力发现

- `GET /api/v1/automation/capabilities`：返回当前环境启用的能力开关、已授权 scope 与 API 版本；
- `GET /api/v1/automation/openapi.json`：返回 OpenAPI 3.1 规范；
- 所有响应包含 `X-Request-ID` 与 `X-TuGantry-Trace-ID`；
- `v1` 接口保持向后兼容，不静默破坏已有字段语义。

## 接口列表

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/v1/automation/runtime` | 读取当前用户 Runtime 状态 |
| `POST` | `/api/v1/automation/runtime/warm` | 异步启动或恢复 Runtime |
| `GET` | `/api/v1/automation/projects` | 读取当前用户项目和任务 |
| `POST` | `/api/v1/automation/projects` | 创建项目（复用网页校验与 Runtime 链路） |
| `PATCH` / `POST` | `/api/v1/automation/projects/{projectID}`、`.../archive` | 重命名或归档项目 |
| `POST` | `/api/v1/automation/projects/{projectID}/tasks` | 创建任务 |
| `PATCH` / `POST` | `/api/v1/automation/tasks/{taskID}`、`.../archive` | 重命名或归档任务 |
| `GET` | `/api/v1/automation/archives` | 查询已归档项目与任务 |
| `POST` / `DELETE` | `/api/v1/automation/archived-{projects,tasks}/...` | 恢复或永久删除归档 |
| `GET` | `/api/v1/automation/tasks/{taskID}/history?limit=6` | 分页读取任务对话历史 |
| `POST` | `/api/v1/automation/tasks/{taskID}/turns` | 发起 Turn 并以 SSE 返回实时事件流 |
| `GET` | `/api/v1/automation/tasks/{taskID}/active-run` | 查询任务当前活动 Run |
| `GET` | `/api/v1/automation/tasks/{taskID}/runs/{runID}/events?after=0` | 从 Runtime journal 断点续传 SSE 事件 |
| `POST` | `/api/v1/automation/tasks/{taskID}/runs/{runID}/cancel` | 定向取消当前活动 Run |
| `GET` | `/api/v1/automation/tasks/{taskID}/queue` | 读取显式等待队列 |
| `POST` | `/api/v1/automation/tasks/{taskID}/queue` | 在任务忙时加入等待队列 |
| `PUT` / `DELETE` | `/api/v1/automation/tasks/{taskID}/queue/...` | 调整队列顺序或取消等待项 |
| `POST` | `/api/v1/automation/tasks/{taskID}/guidance/{queueID}` | 将指定等待项注入当前运行中的 Turn |
| `POST` / `GET` / `DELETE` | `/api/v1/automation/tasks/{taskID}/attachments/...` | 上传、读取和删除图片及文档附件 |
| `GET` | `/api/v1/automation/tasks/{taskID}/charts/{chartID}` | 读取 PNG 或 ECharts artifact |
| `GET` / `PUT` | `/api/v1/automation/skills/...` | 查询与启停已审核 Skill（不暴露明文凭证） |
| `GET` / `POST` | `/api/v1/automation/scheduled-tasks/...` | 查询计划及执行历史，准备创建（`cron` 或一次性 `runAt`）、暂停、恢复或删除计划 |
| `GET` / `POST` | `/api/v1/automation/confirmations/...` | 查询并确认或拒绝统一确认项 |
| `GET` | `/api/v1/automation/shared-*`、`.../participants`、`.../members` | 共享协作只读视图 |

建议调用方为 Turn 请求生成稳定的 32 位小写十六进制 `runId`：

```bash
curl -N "$TUGANTRY_URL/api/v1/automation/tasks/$TASK_ID/turns" \
  -H "Authorization: Bearer $TUGANTRY_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"runId":"0123456789abcdef0123456789abcdef","message":"Run non-destructive regression checks"}'
```

若省略 `runId`，Backend 会自动生成并通过响应头 `X-TuGantry-Run-ID` 返回。SSE 事件与网页完全一致，包含 `turn_started`、Thinking、工具状态更新、`user_guidance`、artifact、正文、`done` 与 `error`。

依赖用户 Runtime / PVC 的接口可能返回 `425 runtime_initializing`；调用方应检查 `state` 与 `progress` 待就绪后再重试。对于结果不明确的变更型请求或中断流，切勿盲目自动重放。

## Scope 与幂等性

Token 支持不可变 Scope：`runtime:read`、`runtime:warm`、`workspace:read`、`workspace:write`、`turn:execute`、`artifact:read`、`attachment:write`、`confirmation:read`、`confirmation:decide`、`collaboration:read`。Scope 仅限制接口入口，不能替代资源所有权校验。

创建项目、创建任务、提交等待项、上传附件及准备创建定时任务必须携带 8–128 字符的 `Idempotency-Key` 请求头。Backend 将摘要与响应保留 24 小时：相同请求原样返回并附带 `X-TuGantry-Idempotent-Replay: true`，不同载荷复用同一 Key 返回 `409 idempotency_key_conflict`。

## 安全边界

- 仅当 `APP_ENV` 为 `local`、`test` 或 `vat` 时启用（其他生产公网环境默认返回 `404`）。
- Token 严格绑定创建者身份；项目、共享任务、附件、模型和队列继续执行完整后端授权。
- 历史与 SSE 中的 Artifact URL 均转换到 Automation 域下，读取时逐次校验用户和任务权限。
- 审计日志只记录 Token ID、Subject、HTTP 方法、路由模板、状态码与时间，不记录 Token 明文、提示词或工具返回。
- 若某些扩展需要用户 OIDC 委托令牌，仍要求对应用户网页 Session 有效；Automation Token 不代存或替代 OIDC refresh token。

## 附件策略与兼容说明

`GET /api/v1/automation/tasks/{taskID}/attachment-policy` 需要 `attachment:write`，用于查询当前生效配额（`legacy`、`enhanced` 或 `unconfirmed`），查询本身不会启动 Runtime Pod。

启用增强上传策略后，请求头附带 `X-TuGantry-Attachment-Policy: 2` 时每条消息支持最多 10 个附件、单个文档 50 MiB、单张图片 15 MiB（单次请求体最大 51 MiB，全副本并发 5 路、Automation 子上限 2 路、单用户 2 路）。`GET .../attachments/{attachmentID}?metadata=1` 返回授权元数据；当 Runtime 在模型推理前拒绝无效附件时，终态 `error` 事件会携带受控错误码与可选 `inputRejected: true`，便于前端保留草稿供用户修正重试。
