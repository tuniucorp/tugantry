---
name: mermaid-diagrams
description: 在流程图、时序图、状态机、数据关系、类关系或甘特图明显比纯文字更清晰时，直接在回复中生成精炼的 Mermaid 图表，并在工作区中内联渲染。
---

# Mermaid 图表

[English](SKILL.md) | **简体中文**

仅在图表明显比短段落或列表更直观时使用 Mermaid，并保留即使无法渲染也能读懂的配套文字说明。

在最终回答中使用带语言标记的 `mermaid` 代码块输出源码：

````markdown
```mermaid
flowchart LR
  A(Receive request) --> B(Prepare result)
  B --> C{Approved?}
  C -->|Yes| D(Complete)
  C -->|Revise| B
```
````

仅使用经过审核的以下图表家族：

- `flowchart` 或 `graph`
- `sequenceDiagram`
- `stateDiagram` 或 `stateDiagram-v2`
- `classDiagram`
- `erDiagram`
- `gantt`

优先使用简短标签、稳定节点 ID、简洁样式以及正常宽度可读的布局；超大图表请拆分为多个聚焦的小图。

工作区会自带源码切换和复制按钮渲染 `mermaid` 代码块：每张图只输出一次，不要附带第二份重复源码，也不要逐节点复述除非用户要求；修改图表时直接返回更新后的完整图并至多附一句变更说明。

短业务流优先采用从左到右（`LR`）布局、圆角流程节点 `A(步骤)` 与菱形判断节点 `B{决策}`（`A[步骤]` 会渲染为直角矩形）；“演示流程”等标题放在图外，勿作为相连节点拉长版面。

禁止包含 Mermaid frontmatter、`%%{init...}%%` 指令、`click`、`callback`、`link`、HTML 标签、外部 URL、外部图片、脚本或交互指令，也不要在思考过程或工具输出中释放源码。如需可下载的 PNG/SVG 或定量数据图表，请使用专用的图表生成 Skill（`flint-chart`）。
