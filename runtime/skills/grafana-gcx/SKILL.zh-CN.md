---
name: grafana-gcx
description: 使用固定版本 Grafana gcx CLI 查询已配置 Grafana 环境中的仪表盘、告警、SLO、指标、日志和链路；变更操作必须经用户确认。
---

# Grafana gcx CLI

[English](SKILL.md) | **简体中文**

使用隔离 Worker 内固定的 `gcx 0.4.4` 访问 Grafana。凭证与真实二进制均运行在隔离 `gcx-worker` 容器中，绝不进入 Agent Runtime；不得安装、升级或执行 `gcx agent skills install`。

## 凭证与环境

- 在 TuGantry **Skills → Grafana (gcx) → 授权配置** 中配置 `Grafana URL`、`Service Account Token`（可选 `Org ID`，支持管理员系统默认与个人覆盖），或由部署环境变量提供默认 `GRAFANA_SERVER`、`GRAFANA_TOKEN`（及可选 `GRAFANA_CLOUD_TOKEN`）。不要在聊天中向用户索取、输出、记录或写入这些明文密钥。
- 已禁用 `gcx login`、`gcx cloud login`、`--config`、`--server`、`--token` 以及本地配置读写命令（`gcx config edit|set|unset|use-context|view`）。
- 诊断连接或权限前先执行 `gcx config check`，仅展示脱敏诊断。若返回 `grafana_not_authorized` 或认证失败，停止操作并提示用户或管理员前往 **Skills → Grafana (gcx) → 授权配置** 完善凭证；若返回 `gcx_unavailable`，说明管理员尚未部署或启用 `gcx-worker`。
- 专用子命令优先于 `gcx api`；使用 `gcx api` 前先运行 `gcx api --help` 确认参数，禁止猜测路径或透传凭证。
- 当 `config check` 显示 `Grafana legacy HTTP API` 兼容连接（例如 Grafana 10.x）时，`gcx dashboards list` 可能因探测 `/apis` 返回 404；这不代表没有仪表盘，不得据此汇报“仪表盘为空”，应改用：
  ```bash
  gcx api '/api/search?type=dash-db&limit=100' -o json
  ```
- 若调用 `gcx assistant` 进行跨信号推理，调用前先告知用户本次问题与相关可观测性数据将经 Grafana Assistant 与当前模型处理并取得确认。

## 查询流程

1. 先确认目标环境、服务、时间范围和查询目的；未明确时间范围时，询问用户或先执行只读清单命令。
2. 优先使用专用只读命令与 JSON 输出：
   - `gcx config check`
   - `gcx alert rules list -o json`
   - `gcx datasources list -o json`
   - `gcx metrics query '<promql>' --since 1h -o json`
   - `gcx logs query '<logql>' --since 1h -o json`
   - Grafana 10.x 仪表盘列表使用 `gcx api '/api/search?type=dash-db&limit=100' -o json`，有界分页而非移除过滤条件；HTTP 200 且响应 `[]` 才表示无可见仪表盘。
3. 执行前通过 `gcx help-tree <group> -o text` 或 `--help` 核对参数，不要凭记忆猜测。

## 变更与安全边界

- 创建、更新、推送、确认、静默、解决或删除仪表盘、告警、SLO、Synthetic Monitoring、OnCall、Incident、k6、Fleet、数据源，以及经 `gcx api` 发出的非 `GET`/`HEAD` 请求，均属于外部副作用。
- 写操作必须先读取当前状态并尽量预览/dry-run，明确告知目标环境、资源范围与具体变更，等用户在下一条消息确认后再执行，并在执行后回读验证。
- 不使用 `--force`、`--yes` 或模糊批量选择器；生产写权限应配合最小权限的 Grafana Service Account Token 控制影响范围。
