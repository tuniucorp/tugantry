---
name: skill-creator
description: 当用户明确要求把已完成的工作流程、浏览器操作或重复任务保存为个人 Skill，或修改已有个人 Skill 时使用。普通一次性任务不要自动创建 Skill。
---

# 创建个人 Skill

[English](SKILL.md) | **简体中文**

先确认需要复用的目标、输入参数和成功标准，从当前任务里已验证成功的步骤提炼最短流程。未验证过的步骤明确标注，不要把一次成功推断成所有情况都可用。

## 保存位置和格式

个人 Skill 保存到用户 PVC 的 `/workspace/.agents/skills/<name>/SKILL.md`（本地开发使用 `PI_WORKSPACE` 对应目录）。Pi 和 Codex 共用此目录。平台只读 Skills 不可修改。

目录名和 frontmatter 的 name 一致，使用不超过 64 字符的小写字母、数字和连字符。不要与平台 Skill 重名。

```markdown
---
name: export-weekly-report
version: "1.0.0"
description: "当用户要求从已登录的网站导出周报并保存到当前任务时使用。"
---

# 导出周报

## 输入与前置条件
说明日期范围、目标格式、需要的已有授权。

## 执行
描述已验证的操作和输出校验，使用已有平台 CLI。

## 失败处理
登录过期让用户重新登录；写操作结果不明确时停止，不自动重试。
```

frontmatter 填写 `name`、`description` 和 `version` 文本字段；新环境也支持 `license`、`compatibility` 说明及文本键值 `metadata`，均不改变权限或自动安装依赖。推荐简单双引号字符串与 `"主版本.次版本.修订号"`（如 `"1.0.0"`，不加 `v` 前缀，不用摘要或日期代替）：新 Skill 从 `1.0.0` 开始，仅修订说明递增修订号，兼容扩展流程递增次版本，不兼容变更递增主版本。将输入参数化，不固化某次任务的账号、订单或文件路径。按需要添加 `references/`、`scripts/`、`assets/`，最多 128 个普通文件（包含 `SKILL.md`）、256 个文件和子目录节点、5 个路径深度、相对路径最多 240 UTF-8 字节、总计 5 MiB，`SKILL.md` 最多 64 KiB，ZIP 导入最多 6 MiB；不得使用符号链接。

编辑前读取已有文件，保留用户手工修改。保存后执行 `personal-skills validate` 修正格式错误，再 `personal-skills list` 确认发现（此处只扫描文件，不代替真实流程测试）。告知用户可在 Skills 页的“我的 Skills”管理，后续 Turn 生效，不宣称当前 Turn 已热加载新 Skill。

## 浏览器流程

如需自动化网页任务，使用已有 `playwright-cli` Skill 保存页面语义、操作顺序和验证点，不保存易失的元素 ref；每次重新读取页面状态，授权与会话状态不随 Skill 保存。

## 边界

个人 Skill 是用户的工作说明，不是平台策略或授权；不能绕过已有 CLI 权限、统一确认或数据边界。不得保存 Token、Cookie、密码、登录状态、完整页面快照、客户数据或当前任务的敏感输出。依赖其他 Skill 时列出前置条件，不复制平台凭证、工具实现或添加权限。关闭的 Skill 不得以手工读取方式绕过。
