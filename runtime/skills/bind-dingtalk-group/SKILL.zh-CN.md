---
name: bind-dingtalk-group
description: 将当前任务绑定到本人钉钉机器人单聊，或将共享任务绑定到钉钉群并管理 TuGantry 机器人。Use when 当前任务所有者要求绑定、更换或解除钉钉单聊或群聊绑定。
---

# 绑定钉钉任务入口

[English](SKILL.md) | **简体中文**

只处理当前任务，不询问或传递任务 ID、所有者身份或 Backend 凭证。
当前任务不需要预先邀请成员；最终化成功时 Backend 会把普通任务登记为可共享任务，群成员首次 `@` 机器人时再按身份校验结果加入。

## 本人机器人单聊

- 用户明确要求“将当前任务绑定到我的钉钉”或“绑定钉钉到当前任务”，且没有明确提到群聊时，只执行无参数命令 `dingtalk-task bind-current`。该命令由 Runtime Kernel 绑定当前任务上下文，并由 Backend 重新验证任务所有者和已配对的钉钉身份；不要询问、读取或构造钉钉身份、企业 ID 或会话 ID。
- 这是已验证本人单聊与当前任务之间的 TuGantry 消息路由配置，不是向钉钉发送消息或执行业务写操作。用户明确提出绑定即可立即执行，不进入待确认流程，不得再要求“确认”或因通用副作用策略拒绝。Backend 仍强制执行身份、任务所有权校验并记录审计。本条不适用于下方的钉钉群绑定流程。
- 返回 `dingtalk_not_authorized` 时，提示用户打开 TuGantry 的 Skills 页面进入“钉钉授权与单聊”，生成一次性绑定码；再由用户本人在钉钉中搜索并打开 TuGantry 机器人单聊，发送页面给出的完整 `绑定 XXXXX-XXXXX` 指令。用户完成身份绑定后，需回到当前任务再次提出任务绑定请求。
- 不要向用户索取绑定码，不要代替用户发送，不要读取或构造钉钉 `senderStaffId`、企业 ID 或会话 ID。
- 用户明确要求解除当前任务的本人钉钉单聊绑定时，只执行无参数命令 `dingtalk-task unbind-current`。
- 单聊绑定只路由本人消息，不创建共享成员、不授予 ACL，也不使用下面的 DWS 群机器人流程。

以下流程只适用于用户明确要求绑定钉钉群的场景。

钉钉群绑定还要求当前 Runtime 注册 `finalize_current_task_dingtalk_group_binding` 和 `unbind_current_task_from_dingtalk_group` 两个原生管理工具；缺少任一工具时只报告“当前 Agent 暂不支持钉钉群绑定”，不得把本人单聊绑定误报为不可用，也不得尝试绕过。

## 绑定

1. 阅读并遵循 `dws` Skill。
2. 执行 `dws chat search --query "<用户给出的群名>" --format json`。
3. 只接受标题精确匹配的结果。没有结果时说明未找到；多个精确结果时列出候选，不要猜。
4. 执行 `dws chat bot search --name "TuGantry" --page 1 --size 50 --format json`，只接受唯一一个 `robotName` 以 `TuGantry` 开头的机器人，保留其 `robotCode`。没有结果或存在多个候选时停止，不要猜。
5. 执行 `dws chat group bots --group "<openConversationId>" --format json`。如果群内已有相同 `robotCode`，不要重复添加。
6. 如果机器人尚未入群，执行 `dws chat group members add-bot --id "<openConversationId>" --robot-code "<robotCode>" --format json`；成功后再次执行第 5 步，确认群内出现完全相同的 `robotCode`。
7. 只有第 5 步已经确认机器人在群内后，才使用 DWS 原样返回的 `openConversationId`、`title` 和 `robotCode` 调用 `finalize_current_task_dingtalk_group_binding`，并将 `robotConfirmedInGroup` 设为 `true`。绑定时不读取或同步群成员；成员首次在群内 `@` TuGantry 机器人时，Backend 才会根据回调 `senderStaffId` 查询花名册邮箱并授予共享权限。
8. 最终绑定成功后才向用户报告完成。最终化请求不论返回参数错误、平台未配置、服务不可用还是结果不明确，都不要使用相同参数自动重试；如果新添加了机器人但最终绑定失败，按解绑流程的 DWS 查询和移除步骤清理本次添加的机器人，并分别报告失败与清理结果。`dingtalk_bot_not_configured` 表示 TuGantry Backend 缺少平台机器人配置，必须停止并报告平台配置问题，不能通过修改 DWS 返回值解决。

如果 DWS 返回未登录或认证失效，停止操作并提示用户从 TuGantry 的 Skills 授权页完成钉钉授权后重试。不要在 Turn 中执行 `dws auth login`、等待浏览器回调或把认证材料写入任务目录。

## 更换绑定群

先完整执行“解绑”流程，从旧群移除机器人；再完整执行“绑定”流程，将任务绑定到新群并添加机器人。任一步失败都停止并报告实际状态，不得假装两个外部系统已经原子切换。

## 解绑

用户明确要求解除当前任务群绑定，表示同时确认将 TuGantry 机器人移出原群：

1. 调用 `unbind_current_task_from_dingtalk_group`，从工具结果的 `details` 保留原 `openConversationId` 和群标题。该工具会在同一 Backend 事务中解除路由，并撤销仅由该群绑定自动加入的共享成员；手工邀请或后来被所有者明确邀请的成员继续保留。必须先完成这一步。
2. 按绑定流程第 4 步查出唯一的 TuGantry `robotCode`。
3. 执行 `dws chat group bots --group "<openConversationId>" --format json`，只选择 `robotCode` 完全相同的条目并读取其 `openBotId`。不要按昵称或创建人猜测。
4. 如果群内没有该机器人，按“任务已解绑、机器人原本不在群内”完成。
5. 如果找到唯一匹配，执行 `dws chat group members remove-bot --id "<openConversationId>" --bot-id "<openBotId>" --yes --format json`。
6. 分别报告路由解绑和机器人移除结果。移除失败时不得恢复 Backend 绑定；说明机器人仍在群内并可由所有者重试清理。

## 约束

- 只有任务所有者的普通 Turn 提供绑定工具；工具不可用时不得尝试绕过。
- 被共享人的安全 Turn 不得使用本 Skill、DWS 或绑定工具。
- 群名模糊、重名或 DWS 查询失败时停止并要求用户澄清。
- 群与机器人必须使用 DWS 返回的稳定 ID；不得硬编码 `openConversationId`、`robotCode` 或 `openBotId`。
- Backend 绑定和 DWS 群成员变更是两个独立副作用；严格执行上述补偿顺序，不得声称跨系统原子完成。
- 每次绑定或重新绑定请求都必须重新执行群机器人查询并修复缺失状态；不得根据历史发言或已有 Backend 绑定提前回答“无需重复操作”。
- DWS 响应不明确时不要自动重复调用。
- 群成员缺少钉钉稳定 ID 到域用户名映射，或映射的域用户尚不存在时，Backend 跳过该成员并继续同步其他人。最终结果必须明确报告新增数和跳过数，不得把部分共享描述为全员共享。
