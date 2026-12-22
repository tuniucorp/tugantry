---
name: markitdown
description: 使用固定版本 Microsoft MarkItDown 将当前工作区中的 PDF、Word、PowerPoint、Excel、Outlook、HTML 和文本类文件转换为 Markdown，便于 Agent 阅读与分析。
---

# MarkItDown 文档转换

[English](SKILL.md) | **简体中文**

通过镜像内受限代理调用共享 Worker 中固定的 `markitdown 0.1.6`。不得安装、升级 MarkItDown 或启用第三方插件。

## 使用范围

- 适用于 PDF、DOCX、PPTX、XLSX、XLS、Outlook 消息、HTML、CSV、JSON、XML 等本地文件。
- 只处理当前任务目录中的文件；代理会拒绝其他任务、项目或符号链接越界。
- 当前集成不提供 OCR、音频转写、YouTube、Azure Document Intelligence 或 Azure Content Understanding。扫描版 PDF 或仅含图片的文档可能无法提取正文，应如实说明。
- MarkItDown 输出面向 LLM 文本分析，不能替代保真版式转换。需要检查视觉布局、批注、页眉页脚或复杂表格时，仍应使用合适的渲染工具核验原文件。

## 命令

先用 `markitdown --help` 确认参数。常用方式：

```bash
markitdown ./report.pdf -o ./report.md
```

不带 `-o` 时 Markdown 写到标准输出：

```bash
markitdown ./report.docx
```

## 安全与结果处理

- 输入和输出必须位于当前任务目录，输入必须是普通文件且不超过 100 MiB。代理会解析符号链接并拒绝越界路径。
- 只调用上游 `convert_local()`，第三方插件固定禁用；不要把 URL、stdin、Azure endpoint、模型 Key 或远程资源交给 MarkItDown。
- 默认把结果写到同一项目的明确路径。覆盖已有文件前先确认它确实是用户指定的目标；不要覆盖原文件。
- 转换失败时不要循环重试或改用远程服务上传文档。说明文件类型、错误摘要和可行的本地替代方案。
- 结果用于回答前，抽查标题、表格、页数/工作表等关键结构；若提取明显不完整，必须提示限制，不能把缺失内容推断为原文结论。
