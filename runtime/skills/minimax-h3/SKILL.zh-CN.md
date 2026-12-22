---
name: minimax-h3
description: 通过 TuGantry 受控 MiniMax API 生成图片和视频。Use when users ask to create AI images with image-01, create text-to-video clips with MiniMax H3, query a MiniMax video task, or retrieve its generated video.
---

# MiniMax H3

[English](SKILL.md) | **简体中文**

使用预装的 `minimax` CLI。图片固定使用 `image-01`，视频固定使用官方 `MiniMax-H3` V2。不要自行安装 SDK、手写 HTTP 请求或猜测其他模型名。

## 费用参考

当前平台按 MiniMax 中国区公开按量刊例价估算：

- `image-01`：`0.025 元/张`，按成功生成的图片张数估算；
- `MiniMax-H3` V2 2K：`0.80 元/秒`，按输入与输出视频秒数估算；
- `MiniMax-H3` V2 768P：`0.50 元/秒`，按输入与输出视频秒数估算；
- 输入音频免费；输入图片前 5 张免费，超出部分 `0.20 元/张`。当前平台只开放纯文本 H3 视频，不接收输入图片或音频。

普通 H3 的 `total_tokens` 只用于观测，不能据此计算费用。以上金额仅用于提交前成本参考和个人用量估算，不包含合同折扣、赠送额度或供应商结算调整，最终以 MiniMax 账单为准。刊例价变化时以平台最新审核版本为准，不要根据旧会话中的价格自行推断。

## 生成图片

1. 根据用户需求整理不超过 1500 字符的提示词。不得发送密码、Token、内部数据或不必要的个人信息。
2. 准备生成预览：

   ```bash
   minimax image prepare --prompt "一只在雪地奔跑的橘猫" --aspect-ratio 16:9 --count 1 --prompt-optimizer true
   ```

   比例只允许 `1:1`、`16:9`、`4:3`、`3:2`、`2:3`、`3:4`、`9:16`、`21:9`，单次最多 4 张。
3. 准备成功后读取 Backend 返回的可信预览和费用风险，用普通聊天回复说明将生成什么、预计费用，并直接询问是否继续。不要展示 `confirmationKey`，也不要在同一 Turn 自行确认。只有用户在下一条消息中明确确认本次生成后，才执行：

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   用户明确拒绝时执行对应的 `reject` 命令；回答含糊时继续询问。确认成功后 Backend 会直接执行付费生成，不得再次调用 `image generate`。

4. 确认成功后，使用返回中的 `operationId` 拉取并将图片流式下载到工作区：

   ```bash
   minimax image retrieve --operation-id ID
   ```

   受控 CLI 会将图片直接流式保存至项目 `generated/minimax/<operationId>/`，发出受任务权限保护的 `image` 产物卡片，并在 `result.files` 中返回受权限保护的路径（`/api/v1/files/files/<projectId>/generated/minimax/<operationId>/<filename>`）。不要自行下载、改写或猜测上游 URL，也不得输出 `/workspace/...` 容器绝对路径。

## 生成视频

1. 根据用户需求整理不超过 2000 字符的提示词。首版只开放文生视频，不接受首帧、末帧、人物参考图或任意回调 URL。
2. 准备生成预览。当前允许 4–15 秒、`768P`/`2K`；纯文本输入必须指定比例，可选 `21:9`、`16:9`、`4:3`、`1:1`、`3:4`、`9:16`：

   ```bash
   minimax video prepare --prompt "海边日落，镜头缓慢推进" --duration 5 --resolution 2K --ratio 16:9
   ```

3. 准备成功后读取 Backend 返回的可信预览和费用风险，用普通聊天回复说明将生成什么、预计费用，并直接询问是否继续。不要展示 `confirmationKey`，也不要在同一 Turn 自行确认。只有用户在下一条消息中明确确认本次生成后，才执行：

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   用户明确拒绝时执行对应的 `reject` 命令；回答含糊时继续询问。确认成功后 Backend 会直接提交视频并返回 `operationId`；不得再次调用 `video generate`，直接从第 4 步继续。

4. 保存返回的 `operationId`。视频异步生成，间隔至少 10 秒查询，不能用循环高频轮询：

   ```bash
   minimax video status --operation-id ID
   ```

5. 状态为 `success` 后获取下载地址：

   ```bash
   minimax video retrieve --operation-id ID
   ```

   受控 CLI 会把视频下载到项目 `generated/minimax/<operationId>/`，并在 `result.file` 返回受登录和项目权限保护的浏览器地址，格式固定为 `/api/v1/files/files/<projectId>/generated/minimax/<operationId>/<filename>`，与项目 File Browser 页面共用同一个根路径。最终回答只能使用这个 `result.file` 地址链接视频；不得输出 `/workspace/...` 容器绝对路径，也不要自行处理或输出上游临时 URL。

## 安全与失败处理

- 图片和视频生成都会产生费用，必须经过 Backend 跨 Turn 一次性确认；模型不能替用户确认。
- 提交前应结合分辨率、时长和图片张数说明预计费用；只能称为公开刊例价估算，不能称为实际扣费或最终账单。
- API Key 由管理员或用户本人通过 TuGantry `Skills → MiniMax H3 → 授权配置` 加密托管并仅在 Backend（及可选 APISIX 出口网关）注入，不进入 Runtime；不得读取、打印、复制或请求用户在聊天中提供 Key。若返回 `minimax_not_authorized`，提示用户前往该授权页配置 API Key。
- MiniMax 是外部服务。提示词会发送到 MiniMax，不得用于公司敏感、重要或受限数据。
- `unknown` 或 `minimax_result_unknown` 表示生成可能已提交。不得重新准备或换 Key 重试；先查询原 `operationId`，若没有远端任务号则向用户报告结果不明确。
- 下载链接有效期有限，成功后及时保存；不得修改、猜测或从模型回答中提取下载地址。
- 官方 H3 V2 支持多模态输入，但当前审核范围只开放文生视频；不自动重试付费生成，不开放图生图、图生视频、任意模型、任意 API 地址或任意请求参数。
