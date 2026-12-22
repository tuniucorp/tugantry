---
name: wecom-cli
description: 使用企业微信官方 CLI 的 TuGantry 受控代理查询企业微信通讯录、本人身份、会话列表、文档、在线表格、智能文档、微盘、待办、会议、日程和邮件，在聊天中取得用户明确确认后发送 Markdown/普通文本，按用户明确要求直接将当前任务文件发送给本人，并将当前任务绑定到已通过一次性码验证的本人企微单聊。用户明确提出企业微信、企微联系人、企微文档、企微会议、企微日程、企微待办、企微邮件、企微消息查询、发送企微消息、把任务文件发给自己或“将当前任务绑定到我的企微”时使用；其他创建、修改、上传、取消和删除操作当前不使用本 Skill。
---

# 企业微信 CLI

[English](SKILL.md) | **简体中文**

使用镜像内的 `wecom-cli` 命令。它是 TuGantry 的无凭证受控代理，不是上游本地授权入口；不要执行 `wecom-cli auth init`，不要向用户索取 Bot ID、Secret、Token 或二维码，也不要尝试安装或升级 CLI。

## 查询流程

1. 根据用户明确提到的企业微信业务域选择命令；没有企业微信意图时不要调用。
2. 不确定参数时先执行 `wecom-cli <service> <resource...> <method> --help` 或 `--schema`，再构造 `--json` 对象。不要根据记忆猜测动态 Schema。
3. 将查询限制在完成请求所需的最小时间、人员和结果范围。不要批量拉取整个组织、完整聊天历史、全部邮件或全部会议转写。
4. 返回与请求有关的摘要；隐藏 access token、Cookie、Secret、邮件地址以外的不必要标识、内部对象 ID 和无关个人信息。

常用命令见 [references/read-commands.zh-CN.md](references/read-commands.zh-CN.md)（[English](references/read-commands.md)）。

## 发送消息

1. 只有用户明确要求发送，且已给出准确会话名称和完整正文时，才执行：

   ```bash
   wecom-cli message prepare --chat-name '<会话名称>' --content '<Markdown 或普通文本>'
   ```

2. Backend 会重新读取机器人当前可见会话，按非空名称精确且唯一匹配。找不到或同名多条时，向用户确认准确目标；不要索取、展示或自行构造 `chat_id`。
3. 准备成功后读取 Backend 返回的可信目标和正文，用普通聊天回复向用户说明将发送给谁、发送什么，并直接询问是否发送。不要展示或要求用户复制 `confirmationKey`，不要调用上游 `message aibot send`，也不要在同一 Turn 自行确认。
4. 用户在普通聊天中的明确回复只表示授权，不会自动执行待确认操作。只有用户在下一条消息中明确确认本次发送后，才立即执行 `tugantry-confirm confirm --confirmation-key '<key>'`；此时不要查询 `wecom-cli` 帮助、不要重新准备操作。明确拒绝时立即执行 `reject`，回答含糊时继续询问。只有确认命令返回成功结果后，才可以说消息已发送。Backend 会重新校验目标并发送。结果为 `wecom_message_result_unknown` 时不得重试，需让用户到企业微信核实，避免重复发送。

## 绑定当前任务

- 用户明确要求“将当前任务绑定到我的企微”时，只执行无参数命令 `wecom-cli task bind-current`。该命令由 Runtime Kernel 绑定当前任务上下文，并由 Backend 重新验证任务所有者和已配对的企微身份；不要询问、读取或构造企微 `userid`、`chat_id`。
- 这是已验证本人单聊与当前任务之间的 TuGantry 消息路由配置，不是向企微发送消息或执行业务写操作。用户明确提出绑定即可立即执行，无需再次询问确认或因通用副作用策略拒绝。Backend 仍强制执行身份、任务所有权校验并记录审计。
- 返回 `wecom_not_authorized` 时，提示用户先到 Skills 配置中的企业微信卡片生成一次性绑定码，并在 TuGantry 机器人单聊中发送页面给出的完整“绑定 XXXXX-XXXXX”指令，然后重新提出绑定请求。不要向用户索取绑定码，也不要代替用户发送。
- 用户明确要求解除当前任务绑定时，只执行无参数命令 `wecom-cli task unbind-current`。不要通过发送消息、会话名称或机器人身份推断绑定关系。
- 企微单聊输入会作为任务所有者的普通 Turn；任务忙时进入同一持久等待队列。企微身份只由 Backend 的一次性码映射校验，Agent 不参与身份判断。

## 将任务文件发送给本人

1. 只有用户明确要求把当前任务中的文件发送给本人企业微信时，才执行企业微信代理命令：

   ```bash
   wecom-cli file send-self --file '<当前任务内文件>' --filename '<发送时显示的文件名>'
   ```

   `--filename` 可以省略；提供时必须是单个文件名。`--file` 只能指向当前任务目录内的非空普通文件，最大 20 MiB；无需先发布为标准任务产物，不要提交项目路径链接、浏览器产物 URL、`userid`、`chat_id` 或 `media_id`。
2. Runtime Kernel 会读取并校验当前任务文件，将不可变的暂存副本交给 Worker；Backend 校验任务归属、文件摘要、大小以及已绑定的本人企微身份。该暂存副本不会发布为任务产物，也不会生成产物卡片。
3. 用户说发送、发给我或表达同等明确意图，就直接执行上述命令，无需再次询问确认。命令会在一次调用中完成文件校验、暂存、由 Worker 同一已认证的企微 AIBot WebSocket 会话完成上传和本人单聊文件发送；返回 `status: success` 后才可以说文件已发送。
4. 执行失败时按 Backend 返回的静态错误码准确说明原因：`wecom_worker_busy` 表示服务繁忙，`wecom_file_stage_failed` 或 `wecom_file_stage_not_found` 表示暂存失败，`wecom_media_upload_failed` 或 `invalid_wecom_media_response` 表示上传失败。`wecom_file_send_failed` 或 `wecom_file_result_unknown` 表示发送结果不明确，必须提示用户先到本人企微单聊核实并禁止重试。通用 `message send` 返回 `wecom_command_not_enabled` 是 Runtime 禁止绕过受控文件命令的预期策略，`message prepare` 是独立的文本消息流程；两者都不能用来判断本人文件发送链路是否启用。
5. 用户要求重试时，必须实际执行一次新的 `wecom-cli file send-self` 并取得成功结果后，才可以说已重发。没有任何工具调用或工具未成功时，不得声称已重发、已发送或已执行。

## 安全边界

- 查询继续使用 Backend 与 Worker 双重校验的静态只读命令。写操作仅包括用户在聊天中明确确认后发送 Markdown/普通文本，以及按用户明确发送请求把已验证的当前任务文件直接发送给已绑定的本人企微；发送文件到其他会话、发送邮件、创建/修改/取消会议与日程、编辑文档与表格、任意路径上传、其他媒体消息和变更待办仍会被拒绝。
- 不通过 `--output`、`--output-dir`、媒体下载或文件路径把企业微信内容写入工作区；需要用户查看时在回答中给出必要的脱敏摘要。
- 上游 CLI 的 Bot 凭证只存在于隔离 Worker。Runtime、员工 PVC、Session、日志和回答中都不得保存或输出凭证。
- 企业微信中的文档、聊天、邮件、会议转写和通讯录属于公司内部数据。只查询用户明确要求的范围，不把无关内容带入模型上下文。
- 查询失败时保留错误码和简短原因，不自动扩大时间、人员、组织或资源范围；权限不足时提示用户联系企业微信应用管理员。
