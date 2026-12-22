# Runtime Skill 来源

[English](UPSTREAM.md) | **简体中文**

| Skill | 来源 | 固定 SHA-256 | 集成方式 |
|---|---|---|---|
| `dws` | `dingtalk-workspace-cli@1.0.63` 官方 npm 包 | npm integrity `sha512-esR8RYeICcy1jtN81AmAAOzw4sl5P0omCjCFE3AUCmgmlaKA7uQC2OaFh1EDY7axeJy7YweAvk8ToDZd/bxgdQ==` | npm 包内 mono Skill 和官方二进制 |
| `wecom-cli` | 企业微信官方 `@wecom/cli@1.1.0`；源码审查 commit `1d9e74026455a85d8d10a917b4d453ed4b9a829e`；npm 二进制自报 commit `889c555` | npm integrity `sha512-voZ7WgF/ccIQyJdcR8IOCXJL50CFzoXoTNT98ifErCqiq9G8qLazdToXYdPy+jKXe0t7JHxh6tDpfx1pkzcsTw==` | 官方 CLI 只安装在隔离 Worker；Runtime 使用无凭证代理和只读适配 Skill，Backend 与 Worker 双重静态校验命令 |
| `dreamina-cli` | 即梦 CLI `1.4.11`（commit `7fddbed`）官方发布页与上游 Skill | Linux amd64 `1b82dcdc...91db`；arm64 `916e70bb...eb7`；上游 Skill `869f6a1e...30a9` | 官方二进制按架构校验；平台 Skill 按确认、日志与凭证边界适配后只读发布 |
| `grafana-gcx` | Grafana 官方 `grafana/gcx` `v0.4.4` GitHub Release 产物 | Linux amd64 `3c502999...79f1`；arm64 `455a9df7...1c5` | 固定二进制只安装在隔离 `gcx-worker` 并使用一次性 HOME；Runtime 仅含无凭证 `gcx` 代理与双重策略校验 |
