# Contributing to TuGantry

[简体中文](CONTRIBUTING.md) | **English**

Thank you for your interest in contributing to **TuGantry**.

## 1. Contributor License Agreement (CLA)

All contributions to TuGantry are governed by [CLA.en.md](CLA.en.md) and licensed under [LICENSE](LICENSE) (Apache License 2.0). By opening a Pull Request or submitting a patch, you confirm acceptance of the terms in `CLA.en.md`.

## 2. Development Workflow

1. Fork the repository and create a scoped feature branch from `develop`. Never push directly to `develop` or `main`.
2. Keep changes focused, preserve existing comments and docstrings, and keep internal credentials, proprietary fonts, or organization-specific endpoints out of the codebase.
3. Run the verification suite locally before submitting your PR:

```bash
make test
```

If you changed Kubernetes, Volcengine VKE, or Tencent Cloud TKE templates under `deploy/`, also verify:

```bash
kubectl kustomize deploy/k8s/ >/dev/null
kubectl kustomize deploy/volcengine/vke/k8s/ >/dev/null
bash -n deploy/volcengine/vke/deploy.sh
tofu -chdir=deploy/volcengine/vke fmt -check -recursive
tofu -chdir=deploy/volcengine/vke validate
kubectl kustomize deploy/tencentcloud/tke/k8s/ >/dev/null
bash -n deploy/tencentcloud/tke/deploy.sh
tofu -chdir=deploy/tencentcloud/tke fmt -check -recursive
tofu -chdir=deploy/tencentcloud/tke validate
```

## 3. Documentation Guidelines

- Keep [README.md](README.md), [README.en.md](README.en.md), and guides under [docs/](docs/en/README.md) aligned with actual code and manifest behavior.
- Any changes under `docs/` must continue passing `python3 scripts/update-doc-index.py --check`.

## 4. Opening a Pull Request

- Describe the motivation, behavioral change, and verification commands run.
- Ensure CI checks pass cleanly with no skipped security/RBAC invariant checks.
