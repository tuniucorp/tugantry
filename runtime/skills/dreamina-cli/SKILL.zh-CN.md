---
name: dreamina-cli
description: 使用固定版本 dreamina CLI 完成即梦登录、积分查询、会话管理以及图片或视频生成和异步结果查询。
---

# 即梦 CLI

[English](SKILL.md) | **简体中文**

当用户要求使用即梦生成或处理图片、视频，或管理即梦任务时使用本 Skill。精确参数以 `dreamina -h` 和 `dreamina <subcommand> -h` 为准，不凭记忆猜测模型或参数。

## 工作流

1. 先运行目标子命令的 `-h`，确认当前固定版本支持的参数。平台代理参数统一使用 `--name=value`，例如 `dreamina text2image --prompt="一只猫" --ratio=1:1`；不要使用 `--prompt "一只猫"` 这种分隔写法。
2. 托管环境通过平台共享账号适配服务登录，禁止运行 `dreamina login`、`logout` 或 `relogin`；本地没有配置平台代理时仍可由开发者执行 Device Flow。
3. 生成前运行 `dreamina user_credit` 检查账号与积分，并提醒生成会消耗平台权益。为本次生成创建一个随机请求 ID，并以 `--tugantry-request-id=<UUID>` 传给 `dreamina`。首次提交 `text2image` 或 `text2video` 只返回 Backend 生成的可信预览和 `confirmationKey`，不会调用即梦。用普通聊天回复说明生成内容和权益风险，并直接询问用户是否继续；不要展示 `confirmationKey`，也不要在同一 Turn 自行确认。
4. 只有用户在下一条普通消息中明确确认本次生成后，才执行 `tugantry-confirm confirm --confirmation-key '<key>'`，随后使用完全相同的参数和 `--tugantry-request-id` 重放原生成命令一次。用户明确拒绝时执行对应的 `reject` 命令；回答含糊时继续询问。结果未知时只允许使用同一个请求 ID 查询原请求，不得换 ID 重新提交。
5. 当前平台代理首版只开放 `text2image`、`text2video`、`user_credit`、`list_task` 和不带下载目录的 `query_result`。图生图、图生视频、放大和多模态输入在受控文件传输完成前不可用，不得绕过代理调用真实二进制或手写即梦 HTTP 请求。
6. 异步提交必须保存 `submit_id`。只有返回 `submit_id` 且 `gen_status` 为 `querying` 或 `success` 才算提交成功；之后用 `query_result --submit_id=<id>` 查询。平台代理下不得传 `--download_dir`。项目输出根目录由受信任命令环境提供为 `TUGANTRY_DREAMINA_OUTPUT_ROOT`；不要读取或打印变量值，直接使用 `"$TUGANTRY_DREAMINA_OUTPUT_ROOT/<submit_id>"` 创建目标目录，并只下载查询结果明确返回的媒体 URL。变量缺失时停止，不得改存任务 worktree。

## 安全约束

- 积分、帮助和结果查询属于只读操作；生成会消耗权益，必须由用户在后续普通聊天消息中明确确认。
- 不自动重试结果未知的生成请求，避免重复扣费。
- 不读取、复制、输出或写入 `/workspace` 中的 OAuth 登录态；认证只由 CLI 在 Runtime 临时 HOME 中维护。
- 不运行安装或升级命令。CLI 与 Skill 由 TuGantry 镜像固定发布。
- 下载的媒体只写入 `"$TUGANTRY_DREAMINA_OUTPUT_ROOT/<submit_id>"`，不写入任务 worktree；回复用户时引用明确的文件路径。
- 记录提交命令摘要、`submit_id` 和最终状态，但不记录认证材料或完整敏感提示词。
- 若返回 `dreamina_not_authorized`，提示用户在 TuGantry `Skills → 即梦 → 授权配置` 中填写管理员默认或个人 Session ID，不要在聊天中直接索取或发送凭证。
