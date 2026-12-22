
## 在 TuGantry 任务中读取单聊与群聊图片

[English](tugantry-chat-images.md) | **简体中文**

用户要查看、识别或下载单聊、群聊、引用或转发图片时，先用查询命令读取消息元数据，再逐张调用本节的只读脚本。历史对话中出现过旧命令时，续聊和重试也使用此入口。员工登录由 TuGantry 授权页管理，任务内只使用已授权身份。

```bash
node /opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs --resource-id '<mediaId>' --message-id '<openMessageId>' --open-conversation-id '<openConversationId>' --output 'imgs/receipt.png'
```

使用消息返回的 `resourceRefs`。优先选择 `contentType=image`、`resourceIdType=mediaId` 且 `download.ready=true` 的引用，从它的 `download.arguments` 原样取三个 ID。同一图片还带有未标注内容类型的候选引用时，只使用明确的图片引用。较早的消息若只有未标注引用，应先核对消息类型和资源归属。引用、回复和转发使用子消息自身的消息 ID，缺少会话时才继承其所属会话。输出使用当前任务内的新相对文件名。

脚本通过官方 `dws chat +messages-resource-download` 取得链接并下载。查询时只取元数据，随后直接执行脚本，让它捕获 DWS 的真实退出码并过滤签名地址。`ok=true` 时按实际返回的 `localPath` 读取文件。用户要收取文件时，依照任务文件交付约定执行一次 `project-files publish <localPath>`。`resolve` 表示取得下载链接前失败，`download` 表示传输失败，`output` 表示保存或核验失败，`command` 表示命令失败且步骤未知。报告实际业务码和 `dwsExitCode`。退出码为 `null` 表示进程未正常退出。默认保留同名文件。

历史 `dws chat message download-media` 已由 TuGantry 入口接入同一下载实现。它只兼容 `mediaId`、资源三元组、任务内路径、JSON、单个 `--profile` 和正整数 `--timeout`；消息 ID 也接受 `--msg-id`、`--open-message-id`。不支持的用法会在下载前明确拒绝，可用 `--help` 查看范围。`--dry-run` 只返回预览，不能据此宣称图片已下载。新编写的任务继续使用上面的脚本，不依赖旧命令输出的签名链接。

仅在文件核验成功后执行 OCR。下载失败应注明下载阶段和实际原因，不推断未测试端口受阻，也不将未下载的图片统称为 OCR 服务不可用。保留已完成结果，按原消息资源逐项记录未处理项，再补充识别和表格。
