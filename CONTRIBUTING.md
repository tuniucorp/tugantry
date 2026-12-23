# 参与贡献 TuGantry

**简体中文** | [English](CONTRIBUTING.en.md)

感谢你对 **TuGantry** 的关注与支持。

## 1. 贡献者许可协议（CLA）

向 TuGantry 提交的所有贡献均受 [CLA.md](CLA.md) 约束，并依据 [LICENSE](LICENSE)（Apache License 2.0）进行开源许可。发起 Pull Request 或提交补丁即视为确认接受 `CLA.md` 条款。

## 2. 开发工作流

1. Fork 本仓库并从 `develop` 创建作用域清晰的独立特性分支；切勿直接向 `develop` 或 `main` 推送代码。
2. 保持修改聚焦，保留无关代码原有注释与文档字符串，严禁在代码中包含内部凭证、专有字体或特定组织内部域名。
3. 提交 PR 前请在本地运行完整校验套件：

```bash
make test
```

如果修改了 `deploy/` 下的 Kubernetes、火山引擎 VKE 或腾讯云 TKE 编排模板，请一并执行以下校验：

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

## 3. 文档规范

- 请保持 [README.md](README.md)、[README.en.md](README.en.md) 以及 [docs/](docs/README.md) 下的指南与实际代码及部署清单行为一致。
- 涉及 `docs/` 的任意修改均须通过 `python3 scripts/update-doc-index.py --check`。

## 4. 发起 Pull Request

- 清晰说明变更动机、行为变化及本地已运行的验证命令。
- 确保全部 CI 检查通过，不得跳过任何安全或 RBAC 不变量门禁。
