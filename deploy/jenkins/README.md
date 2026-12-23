# Jenkins Kaniko 镜像发布流水线

**简体中文** | [English](README.en.md)

仓库根目录的 [Jenkinsfile](../../Jenkinsfile) 提供了一套参数化 Kubernetes + Kaniko 构建流水线，无需本地 Docker 守护进程，即可直接将 TuGantry 镜像构建并推送至任意 OCI 镜像仓库（如火山引擎 CR、腾讯云 TCR、Harbor 或 GHCR）。

## 按 `BUILD_SCOPE` 划分组件

- `platform`（5 个核心镜像）：
  - `tugantry-backend`
  - `tugantry-frontend`
  - `tugantry-runtime-pi`
  - `tugantry-runtime-codex`
  - `tugantry-browser`
- `workers`（默认包含 8 个模块化 Worker；长连接型 `tugantry-wecom-worker` 需开启 `INCLUDE_WECOM_WORKER=true`）：
  - `tugantry-markitdown-worker`
  - `tugantry-chart-worker`
  - `tugantry-media-worker`
  - `tugantry-ocr-adapter`
  - `tugantry-qichacha-worker`
  - `tugantry-gcx-worker`
  - `tugantry-video-index-worker`
  - `tugantry-xiaohongshu-worker`
- `all`：构建 `platform` + `workers`。
- `custom`：仅构建 `CUSTOM_COMPONENTS` 中以逗号分隔指定的镜像名。

## 配合火山引擎 VKE（`deploy/volcengine/vke/`）使用

1. 先拉起基础设施以初始化火山 CR 与对应镜像仓库：
   ```bash
   cd deploy/volcengine/vke
   ./deploy.sh --infra-only --yes
   ```
   若 Jenkins 运行在 VKE VPC 之外，请确保开启 `cr_public_endpoint_enabled = true` 并将 Jenkins 出口 CIDR 加入 `cr_public_endpoint_acl_cidrs`。
2. 在 Jenkins 创建 **Username with password** 凭据（例如 `volcengine-cr-publisher`），填入 `cr_registry_username`（通过 `tofu output -raw cr_registry_username` 查看）及火山 CR 密码。
3. 导入或指向 [tugantry-release-job.xml](tugantry-release-job.xml) 创建流水线任务（按需修改 Git 地址/分支/镜像加速参数），按以下参数触发：
   - `REGISTRY_PREFIX`：`$(tofu output -raw cr_image_registry)`
   - `REGISTRY_CREDENTIALS_ID`：`volcengine-cr-publisher`
   - `IMAGE_TAG` / `WORKER_IMAGE_TAG`：与 `terraform.tfvars` 保持一致
   - `BUILD_SCOPE`：`all`
   - `KANIKO_CACHE_REPO`：在火山 CR 场景保持留空（除非已通过 `cr_additional_repositories` 预先创建缓存仓库）
4. 部署或更新 Kubernetes 工作负载：
   ```bash
   ./deploy.sh --k8s-only
   ```
