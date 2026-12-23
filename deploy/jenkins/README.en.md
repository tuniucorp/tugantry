# Jenkins Kaniko Image Release Pipeline

[简体中文](README.md) | **English**

The root [Jenkinsfile](../../Jenkinsfile) provides a parameterized Kubernetes + Kaniko pipeline for building and pushing TuGantry images directly to any OCI registry (such as Volcengine CR, Tencent Cloud TCR, Harbor, or GHCR) without local Docker builds.

## Components by `BUILD_SCOPE`

- `platform` (5 core images):
  - `tugantry-backend`
  - `tugantry-frontend`
  - `tugantry-runtime-pi`
  - `tugantry-runtime-codex`
  - `tugantry-browser`
- `workers` (8 modular workers by default; long-lived `tugantry-wecom-worker` requires `INCLUDE_WECOM_WORKER=true`):
  - `tugantry-markitdown-worker`
  - `tugantry-chart-worker`
  - `tugantry-media-worker`
  - `tugantry-ocr-adapter`
  - `tugantry-qichacha-worker`
  - `tugantry-gcx-worker`
  - `tugantry-video-index-worker`
  - `tugantry-xiaohongshu-worker`
- `all`: builds `platform` + `workers`.
- `custom`: builds only the comma-separated image names in `CUSTOM_COMPONENTS`.

## Usage with Volcengine VKE (`deploy/volcengine/vke/`)

1. Run infrastructure provisioning first so Volcengine CR and repositories exist:
   ```bash
   cd deploy/volcengine/vke
   ./deploy.sh --infra-only --yes
   ```
   Make sure `cr_public_endpoint_enabled = true` and `cr_public_endpoint_acl_cidrs` includes your Jenkins cluster outbound CIDR if Jenkins runs outside the VKE VPC.
2. Create a Jenkins **Username with password** credential (e.g. `volcengine-cr-publisher`) using `cr_registry_username` (`tofu output -raw cr_registry_username`) and your Volcengine CR password.
3. Import or point a Pipeline job at [tugantry-release-job.xml](tugantry-release-job.xml) (updating the Git URL/branch/mirrors as needed) and run with:
   - `REGISTRY_PREFIX`: `$(tofu output -raw cr_image_registry)`
   - `REGISTRY_CREDENTIALS_ID`: `volcengine-cr-publisher`
   - `IMAGE_TAG` / `WORKER_IMAGE_TAG`: matching `terraform.tfvars`
   - `BUILD_SCOPE`: `all`
   - `KANIKO_CACHE_REPO`: leave blank for Volcengine CR (unless you added cache repos via `cr_additional_repositories`)
4. Apply the Kubernetes manifests:
   ```bash
   ./deploy.sh --k8s-only
   ```
