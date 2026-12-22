---
name: flint-chart
description: 使用 TuGantry Flint Chart CLI 基于结构化数据生成可交互 ECharts 可视化图表与受保护 PNG 备选图。适用于用户要求生成图表、走势图、排行、分布、对比、构成、关系、层级、流向、甘特进度、KPI、金融 K 线或数据汇总图的场景，支持 37 个精选 Flint ECharts 模板、分面、语义格式化及可编辑 SVG 导出。
---

# Flint 图表绘制

[English](SKILL.md) | **简体中文**

使用固定的 `flint-chart` CLI，通过无凭证共享 Worker 基于 Microsoft Flint Chart 0.4.1 与 ECharts 渲染。生成 PNG 时会同步生成受保护的交互式 ECharts 资源；当交互不可用时浏览器自动回退至 PNG 快照。严禁自行安装图表包或直连 Worker HTTP 接口。

## 支持能力

- 对比与排行：柱状图、分组/堆叠柱状图、棒棒糖图、区间点图、金字塔图、子弹图、瀑布图。
- 时间变化：折线图、面积图、区间面积图、Bump 排序变化图、斜率图、连接散点图、河流图、日历热力图、甘特图、K 线图。
- 分布与关系：散点图、回归拟合、Strip 图、箱线图、直方图、密度图、ECDF、热力图、平行坐标图。
- 构成、层级与流向：饼/环图、漏斗图、矩形树图、旭日图、树图、桑基图、网络关系图、雷达图、玫瑰图。
- 有界 KPI 仪表盘，以及分面小图（`column` / `row`，最多 12 格）、自然月份/季度排序与语义数字格式。

各模板与字段通道详见 [chart-types.zh-CN.md](references/chart-types.zh-CN.md)，数据整形与语义类型详见 [data-and-encodings.zh-CN.md](references/data-and-encodings.zh-CN.md)，常见分析套路见 [advanced-recipes.zh-CN.md](references/advanced-recipes.zh-CN.md)。

## 工作流程

1. 清理与检查源数据，绝不凭空补充缺失值。
2. 根据要回答的分析问题选择最紧凑且清晰的模板。
3. 先用代码或表格算出推导指标（Top N、“其他”合并、占比、累计值、均值、同比环比），再交由 `flint-chart` 装配渲染。
4. 在当前任务目录编写配置 JSON，路径一律使用相对当前任务的裸路径（如 `chart.json`、`chart.png`），严禁传递 `/workspace/...`、`file://...` 或 `data.url`。
5. 默认导出高分 PNG（同时生成可交互 ECharts 产物）：

```bash
flint-chart render --spec chart.json --output chart.png --format png --scale 2 --alt "月度收入趋势"
```

6. Runtime 会自动转发产物卡片；最终回复中**不要**插入 `[图表](chart.png)` 或 `![图表](chart.png)` 等失效本地链接，仅用标题文字引用并写明数据口径（筛选、聚合、单位、时区、量级或样本限制）。需要矢量文件时改用 `--format svg`。
7. 多张图表应**串行渲染**（并发可能触发 `chart_busy`）；不要传 `--task-id` 或探测环境变量。

## 约束边界

- 单次最多 10,000 行数据、2 MiB 请求 JSON；画布宽高 `160–2000 px`，`scale` 取 `1` 或 `2`。
- 严禁传入远程 URL、脚本、HTML、原始 ECharts Option 或自定义 Formatter 函数。
- 普通柱状图保持零基线；避免将单价、比率或 ID 做 `sum` 聚合。
- 协作者安全 Turn 不开放本 Skill；超时或结果不明确时不要自动并发重试，报告用户决定。
