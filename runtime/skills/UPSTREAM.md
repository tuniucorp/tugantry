# Runtime Skill Provenance

**English** | [简体中文](UPSTREAM.zh-CN.md)

| Skill | Upstream Source | Pinned Integrity / Digest | Integration Model |
|---|---|---|---|
| `dws` | Official `dingtalk-workspace-cli@1.0.63` npm package | npm integrity `sha512-esR8RYeICcy1jtN81AmAAOzw4sl5P0omCjCFE3AUCmgmlaKA7uQC2OaFh1EDY7axeJy7YweAvk8ToDZd/bxgdQ==` | Official binary and bundled monorepo skill |
| `wecom-cli` | Official WeCom `@wecom/cli@1.1.0`; audited source commit `1d9e74026455a85d8d10a917b4d453ed4b9a829e`; npm binary reports commit `889c555` | npm integrity `sha512-voZ7WgF/ccIQyJdcR8IOCXJL50CFzoXoTNT98ifErCqiq9G8qLazdToXYdPy+jKXe0t7JHxh6tDpfx1pkzcsTw==` | Official CLI runs only in isolated worker; Runtime uses credential-free proxy and read-only adapted skill with dual Backend + Worker static validation |
| `dreamina-cli` | Official Dreamina CLI `1.4.11` (commit `7fddbed`) release artifacts & upstream skill | Linux amd64 `1b82dcdc...91db`; arm64 `916e70bb...eb7`; upstream skill `869f6a1e...30a9` | Architecture-verified binary in isolated adapter; platform skill adapted for explicit confirmation, structured logging, and credential isolation |
| `grafana-gcx` | Official Grafana `grafana/gcx` `v0.4.4` GitHub release artifacts | Linux amd64 `3c502999...79f1`; arm64 `455a9df7...1c5` | Pinned binary runs only in isolated `gcx-worker` with ephemeral HOME; Runtime uses credential-free `gcx` proxy and dual-validated policy |
