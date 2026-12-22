---
name: hunyuan-3d
description: 使用腾讯混元生 3D 根据文字描述或当前任务中的图片生成 3D 模型。仅当用户明确要求生成、制作或转换为 3D 模型/素材时使用；普通图片生成、识图、设计稿或视频任务不要调用。
---

# 混元生 3D

[English](SKILL.md) | **简体中文**

只使用预装的 `hunyuan-3d` CLI。凭证仅保存在 Backend（及可选 APISIX 出口网关），禁止安装 SDK、手写腾讯云请求、读取密钥或调用未开放的动作/UV/骨骼/拆件等 API。

## 工作流

1. 根据用户意图准备一次 Pro 生成。平台固定使用腾讯混元生 3D 的 OpenAI 兼容 API；该接口当前不支持 Rapid。

   ```bash
   hunyuan-3d prepare --prompt "一只戴旅行帽、手拿地图的卡通小牛" --mode pro
   hunyuan-3d prepare --image ./cow.png --mode pro --model 3.1 --generate-type Normal --pbr
   ```

   `--prompt` 与 `--image` 必须二选一。图片必须是当前任务目录内的 PNG/JPEG；不要发送公司敏感截图、员工身份信息或凭证。

2. `prepare` 返回后读取 Backend 提供的可信预览和付费风险，用普通聊天回复说明将生成什么、采用哪些参数，并直接询问用户是否继续。不要展示 `confirmationKey`，也不要在同一 Turn 自行确认。

3. 只有用户在下一条普通消息中明确确认本次生成后，才执行一次：

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   用户明确拒绝时执行对应的 `reject` 命令；回答含糊时继续询问。确认结果会返回 `operationId`。

4. 保存返回的 `operationId`。生成是异步的，等待一段时间后查询原操作，禁止重复提交：

   ```bash
   hunyuan-3d status --operation-id ID
   ```

5. 状态成功后立即保存结果（腾讯临时任务和文件链接仅保留 24 小时）：

   ```bash
   hunyuan-3d retrieve --operation-id ID
   ```

   一次成功任务的完整产物包括 OBJ（ZIP）、GLB 和预览图。腾讯响应把缩略图放在模型条目的 `previewImageUrl` 中，该地址指向临时 COS 对象；`retrieve` 必须在链接有效期内把所有模型和预览图一起保存到项目 `generated/hunyuan-3d/<operationId>/`，不能只保存 OBJ、GLB 而遗漏缩略图。CLI 会对重复的预览图地址去重，并分别返回模型 `file` artifact 与预览图 `image` artifact。

   最终回答应同时引用 CLI 返回的模型文件和预览图同源地址；不要输出腾讯临时 URL、COS 地址、`/workspace` 路径、Job ID 或凭证。如果 `retrieve` 未返回预览图 artifact，应明确报告产物不完整，不要声称已经完整保存。

## 约束

- Pro 允许 `--model 3.0|3.1`、`--generate-type Normal|Geometry|Sketch` 与 `--face-count 3000..1500000`。3.1 不支持 LowPoly。
- 不指定格式时由服务返回默认模型文件组；显式格式只支持 `STL`、`USDZ`、`FBX`。
- 默认产物应按 OBJ（ZIP）、GLB、预览图三类核对；预览图不是可选的展示文字，而是需要持久化的任务产物。
- `unknown`/`hunyuan_3d_result_unknown` 表示提交结果不明确，不得自动重试或换参数重提；应报告并请平台管理员核查。
- 若返回 `hunyuan_3d_not_authorized`，提示用户在 TuGantry `Skills → 混元生 3D → 授权配置` 中配置管理员默认或个人 API Key，不要在聊天中直接索取或发送 Key。
- 查询失败不得自动扩大能力范围，生成失败不得自行再次扣费。
