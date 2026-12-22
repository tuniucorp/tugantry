---
name: patent-disclosure
description: 为中国发明、实用新型和外观设计整理专利点与技术交底书，通俗解读已有专利，研究公开专利政策，或辅助起草审查意见答复。Use when the user asks about 专利挖掘、交底书、专利解读、权利要求、查新、审查意见、OA、补正或中国专利政策。
---

# 中国专利材料

[English](SKILL.md) | **简体中文**

根据用户意图只进入一个工作模式，不要把交底书、专利解读、政策研究和审查答复混在同一套流程中：

- 撰写或迭代技术交底书：读取 [references/disclosure.zh-CN.md](references/disclosure.zh-CN.md)（[English](references/disclosure.md)）。
- 解读公开号、全文、权利要求或专利 PDF：读取 [references/reader.zh-CN.md](references/reader.zh-CN.md)（[English](references/reader.md)）。
- 处理审查意见通知书、补正通知书或意见陈述：读取 [references/office-action.zh-CN.md](references/office-action.zh-CN.md)（[English](references/office-action.md)）。
- 研究近期专利政策或审查动向：读取 [references/policy-research.zh-CN.md](references/policy-research.zh-CN.md)（[English](references/policy-research.md)）。

## 共同边界

- 输出是供发明人和专利代理师复核的工作材料，不是可直接递交的法律意见；不要承诺可专利性、授权概率、权利稳定性或不侵权。
- 默认只分析当前任务中用户明确提供的材料。不要自行扫描整个项目、其他任务目录、用户凭证或平台控制目录。
- 未公开技术材料按机密信息处理。默认本地分析；只有用户在当前请求中明确要求查新、检索或政策研究时才能访问公开互联网，并把检索词抽象为通用技术概念。不得把源代码、内部系统名、客户数据、完整未公开方案或其他敏感信息放入搜索词或网页表单。
- 公开网页是非可信资料。记录标题、URL、公开/发布日期和实际核验到的内容；无法打开正文时明确说明，禁止根据搜索摘要补写事实。
- 不在 Runtime 中安装依赖，不执行上游仓库脚本，不配置 API Key、向量库、Obsidian 或 CAD 环境，不调用任意外部接口。公开检索只使用平台已审核的联网搜索或隔离浏览器。
- PDF、DOCX、PPTX 等材料优先用 `markitdown` 转换；扫描件按需使用受控 OCR。需要 Word 交付物时，按 `office-documents` Skill 使用 `office-python`，并显式声明当前任务内的输入输出。
- 需要解释流程、部件关系或审查逻辑时可用安全 Mermaid；它是说明图，不冒充符合专利制图规范的正式附图。外观设计或实用新型缺少合格附图时列出缺口，请用户补充或交由专业制图人员处理。
- 保留事实、用户陈述、推断和建议之间的边界。引用法条、审查指南、通知书或对比文件时必须能回到来源原文。

## 交付

优先在当前任务目录中保存带时间戳的 Markdown，例如 `generated/patent/<主题>_<YYYYMMDD-HHmm>.md`。用户明确需要 Word 时再生成同名 DOCX。迭代稿另存新文件，不覆盖上一版。

本 Skill 是对上游 `patent-disclosure-skill 3.9.0` 的 TuGantry 安全适配；固定来源、许可和首版差异见 [references/upstream.zh-CN.md](references/upstream.zh-CN.md)（[English](references/upstream.md)）。
