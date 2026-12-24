# 协同通道接入指南：钉钉与企业微信

**简体中文** | [English](en/channels.md)

TuGantry 原生支持**钉钉**与**企业微信（WeCom）**企业协同通道接入，并坚持严格的凭据隔离与身份核验边界：

- **Runtime 零机器人密钥**：钉钉与企微的 Stream 密钥（`DINGTALK_BOT_CLIENT_SECRET`、`WECOM_BOT_SECRET`）仅保存在独立通道 Worker（`tugantry-dingtalk-worker` 与 `tugantry-wecom-worker`）中，既不进入 `tugantry-backend`，也绝不进入员工 Agent Runtime Pod。
- **显式一次性绑定码配对**：单聊对话前必须由已登录 TuGantry 的用户在 Web 端生成一次性绑定码（`绑定 XXXXX-XXXXX`），外部成员标识基于 `SESSION_SECRET`（至少 32 位）经 AES-256-GCM 加密与 HMAC 盲索引存储在 Backend 数据库中。
- **受控执行与人工确认**：企微外发消息必须经 Web 端人工确认后才实际发送；`wecom-cli` 只读查询经由 Backend 策略校验后转发给隔离的 `wecom-worker` 执行。

---

## 1. 钉钉接入

钉钉能力分为两个相互独立的模块，均在 Web 端 **SKILLS -> 钉钉授权与单聊** 页面管理：

### 1.1 钉钉工作空间 CLI（`dws`）—— 个人设备授权

Runtime 镜像（`runtime/Dockerfile`）已内置官方 `dws` CLI（`dingtalk-workspace-cli`）与 `dws` Skill：

1. 在 Web 端打开 **SKILLS -> 钉钉工作空间 (`dws`) -> 钉钉授权与单聊**。
2. 点击 **开始授权**，触发官方设备流（`dws auth login --device --no-browser`）。
3. 在新窗口打开官方 `dingtalk.com` 授权页，使用本人钉钉扫码/确认后，页面会自动更新为 **已完成工作授权**。
4. 在 Kubernetes 生产模式（`RUNTIME_MODE=kubernetes`）下，每位用户拥有独立 Pod 与加密 K8s Secret 持久化；在共享单容器 `RUNTIME_MODE=bridge`（`RESOURCE_KEY="*"`）模式下，`dws` 共用本地 Runtime 主目录，多人隔离场景请使用 Kubernetes 独立 Pod 部署。

### 1.2 钉钉机器人单聊与群聊（`dingtalk-worker`）

独立的 `/dingtalk-worker` 可执行文件已随 `tugantry-backend` 镜像一同构建（源码位于 `backend/cmd/dingtalk-worker`）。

**钉钉开放平台前置准备：**
1. 创建**企业内部应用**，添加**机器人**能力。
2. 消息接收模式选择 **Stream 模式**（通过出向长连接收发消息，无需暴露公网回调端口）。
3. 获取应用的 **Client ID（AppKey）** 与 **Client Secret（AppSecret）**。
4. *（可选）*如需流式 Markdown 卡片回复，创建 AI 卡片模板并获取 `CardTemplateID`。

**环境变量配置：**
- `tugantry-backend`：
  - `SESSION_SECRET`：强随机密钥（至少 32 位）
  - `DINGTALK_BOT_CLIENT_ID`：钉钉应用 Client ID
  - `DINGTALK_WORKER_TOKEN`：Backend 与 Worker 间共享鉴权 Token（至少 32 位随机串）
- `tugantry-dingtalk-worker`：
  - `BACKEND_URL`：集群/内网 Backend 地址（如 `http://tugantry-backend:8080`）
  - `DINGTALK_WORKER_TOKEN`：与 Backend 一致的 32 位以上共享 Token
  - `DINGTALK_BOT_CLIENT_ID`：钉钉应用 Client ID
  - `DINGTALK_BOT_CLIENT_SECRET`：钉钉应用 Client Secret
  - `DINGTALK_BOT_CARD_TEMPLATE_ID`：*（可选）*AI 卡片模板 ID

**用户绑定与任务接入：**
1. 打开 Web 端 **钉钉授权与单聊 -> 机器人单聊**，点击 **生成一次性绑定码**。
2. 在钉钉中向该机器人私聊发送 `绑定 XXXXX-XXXXX`。
3. 回到任意 TuGantry 任务，输入 **“将当前任务绑定到我的钉钉”**（调用 `dingtalk-task bind-current`），即可通过钉钉单聊持续推进任务；也可配合 `bind-dingtalk-group` Skill 绑定共享钉钉群。

---

## 2. 企业微信接入

企业微信通过独立隔离的 `workers/wecom-worker`（`tugantry-wecom-worker`）接入，负责维护企微智能机器人 WebSocket 长连接并执行固定版本 `wecom-cli`（`1.1.0`）。

**企业微信管理后台前置准备：**
1. 创建支持 **WebSocket 长连接模式** 的**智能机器人（AIBot）**（无需公网回调 URL）。
2. 获取 **Bot ID** 与 **Bot Secret**。

**环境变量配置：**
- `tugantry-backend`：
  - `SESSION_SECRET`：强随机密钥（至少 32 位）
  - `WECOM_WORKER_URL`：内部 Worker 地址（如 `http://tugantry-wecom-worker:8805`）
  - `WECOM_WORKER_TOKEN`：Backend 与 Worker 间共享鉴权 Token（至少 32 位随机串）
- `tugantry-wecom-worker`：
  - `PORT`：`8805`
  - `WECOM_STREAM_TRANSPORT`：`direct`
  - `WECOM_BACKEND_URL`：内部 Backend 地址（如 `http://tugantry-backend:8080`）
  - `WECOM_WORKER_TOKEN`：与 Backend 一致的 32 位以上共享 Token
  - `WECOM_BOT_ID`：企微智能机器人 Bot ID
  - `WECOM_BOT_SECRET`：企微智能机器人 Secret

**用户绑定与任务接入：**
1. 打开 Web 端 **SKILLS -> 企业微信 (`wecom-cli`) -> 企业微信绑定**，点击 **生成一次性绑定码**。
2. 在企业微信中向该机器人私聊发送 `绑定 XXXXX-XXXXX`。
3. 在任意 TuGantry 任务中输入 **“将当前任务绑定到我的企微”**（调用 `wecom-cli task bind-current`），即可从企微单聊接续当前任务、查询授权资料、准备待确认消息或把任务产物文件发给本人。

---

## 3. Kubernetes 生产部署（`deploy/k8s/channels/`）

1. 构建或拉取 `tugantry-backend`（已含 `/dingtalk-worker`）与 `tugantry-wecom-worker` 镜像：

```bash
docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-wecom-worker:${TAG} -f workers/wecom-worker/Dockerfile . --push
```

2. 基于 `deploy/k8s/channels/secret.example.yaml` 在仓库外创建真实 Secret 并下发（严禁提交实密）：

```bash
cp deploy/k8s/channels/secret.example.yaml /tmp/tugantry-channels-secret.yaml
# 填入真实机器人凭据与 32 位以上随机 worker-token
kubectl -n tugantry apply -f /tmp/tugantry-channels-secret.yaml
rm -f /tmp/tugantry-channels-secret.yaml
```

3. 在你的 Kustomize overlay 中引入 `deploy/k8s/channels/`（如仅启用单一通道，可只引用 `dingtalk-worker.yaml` + `backend-dingtalk-patch.yaml` 或 `wecom-worker.yaml` + `backend-wecom-patch.yaml`）：

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: tugantry
resources:
  - ../base
  - ../base/channels
patches:
  - path: ../base/channels/backend-env-patch.yaml
```

4. *（可选）*应用通道 Worker 的最小权限网络策略：

```bash
kubectl apply -f deploy/k8s/channels/network-policy.yaml
```

5. 检查就绪状态（上游 Stream 鉴权成功后 `/readyz` 自动转为 `200`）：

```bash
kubectl -n tugantry get pods -l 'app in (tugantry-dingtalk-worker,tugantry-wecom-worker)'
```

---

## 4. 本地混合开发调试（`docker-compose.pi.yml`）

1. 在 `.env.local` 中配置 `SESSION_SECRET`（至少 32 位）以及对应的 `DINGTALK_*` / `WECOM_*` 变量（完整列表见 `.env.example`）。
2. 本地启用企微时，设置 `WECOM_WORKER_URL=http://127.0.0.1:8807`（与 `docker-compose.pi.yml` 默认宿主机端口一致）。
3. 启动本地环境（`make dev-pi`）后，按需拉起通道 Worker：

```bash
# 同时启动钉钉与企微 Worker
docker compose --env-file .env.local -f docker-compose.pi.yml --profile channels up -d --build

# 或单独启动某一通道
docker compose --env-file .env.local -f docker-compose.pi.yml --profile dingtalk up -d --build
docker compose --env-file .env.local -f docker-compose.pi.yml --profile wecom up -d --build
```
