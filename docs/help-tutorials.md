# Help Center 与 Skill 样例维护说明

**简体中文** | [English](en/help-tutorials.md)

本文件说明 TuGantry Web 端帮助中心页面与可复用 Skill 使用样例的数据组织及维护规则。

## 1. 数据位置

- `frontend/app/help-content.mjs`：平台通用使用说明、内置 Skill 介绍、适用条件与注意事项。
- `frontend/app/skill-examples.mjs`：按 Skill ID 分组的任务示例，用于在界面中展示可一键复制的提示词模板。
- `frontend/app/skill-examples.d.mts`：样例数据结构类型定义，由前端 help 文档组件统一渲染。
- `frontend/app/workflow-cases.mjs`：组合多个 Skill 完成复杂任务的工作流示例。
- `backend/internal/runtime/skill-catalog.json`：后端平台能力目录权威来源。

## 2. 样例字段结构

每条样例包含以下字段：

| 字段 | 说明 |
| --- | --- |
| `id` | Skill 内唯一的英文短标识，用于页面稳定锚点 |
| `title`、`description` | 任务目标与适用场景说明 |
| `preparation` | 需提前准备的材料、授权或模型前提 |
| `steps` | 用户操作与关键确认步骤 |
| `prompt` | 可直接复制的自然语言模板（占位符使用清晰占位符） |
| `followUps` | 任务推进中的常用追问模板 |
| `expectedResult` | 预期交付成果与结果边界 |

## 3. 维护与验证

- 增删内置 Skill 或修改能力边界时，请同步更新 `backend/internal/runtime/skill-catalog.json`、`runtime/skill-catalog.json` 与 `frontend/app/help-content.mjs`。
- 样例中的演示参数应使用虚构脱敏数据，避免包含真实生产凭证、域名或内部敏感标识。
- 修改帮助文档内容后，请在 `frontend/` 目录运行 `npm test` 与 `npm run build` 校验完整性与类型一致性。
