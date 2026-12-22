# 上游来源与适配范围

[English](upstream.md) | **简体中文**

- 项目：`handsomestWei/patent-disclosure-skill`
- 上游版本：`3.9.0`
- 固定提交：`ecd62fdb45b9792bb5fb2ebe8dc61157e04faab0`
- 来源：https://github.com/handsomestWei/patent-disclosure-skill
- 许可：MIT；完整文本见同目录的 [LICENSE.upstream](LICENSE.upstream)。

TuGantry `1.0.0` 适配保留交底书、专利解读、公开政策研究和审查意见答复的核心方法，并改用现有 MarkItDown、Office Documents、Mermaid、OCR、联网搜索和隔离浏览器能力。

首版不打包或执行上游 Python/浏览器脚本，不引入 CNIPA 爬虫、Obsidian Vault、CAD/STEP、外部图片生成、OA 向量案例库、第三方嵌入凭证、技能自进化或运行时依赖安装。它们需要分别完成供应链、数据授权、凭证、网络、审计和 Worker 边界评审后才能考虑启用。
