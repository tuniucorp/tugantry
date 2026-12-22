# ECharts 图表模板目录

[English](chart-types.md) | **简体中文**

本目录列出 Flint Chart `0.4.1` 在 TuGantry 中开放的全部 37 个精选模板、必需通道与支持属性（模板名称区分大小写）。

## 快速选型

- **对比与排行**：`Bar Chart`、`Grouped Bar Chart`、`Stacked Bar Chart`、`Lollipop Chart`、`Ranged Dot Plot`、`Pyramid Chart`、`Waterfall Chart`、`Bullet Chart`（支持在离散轴通过 `sortBy`/`sortOrder` 排序）
- **趋势与区间**：`Line Chart`、`Area Chart`、`Range Area Chart`、`Connected Scatter Plot`、`Bump Chart`、`Slope Chart`、`Streamgraph`、`Calendar Heatmap`、`Gantt Chart`、`Candlestick Chart`（插值支持 `linear`、`monotone`、`step`、`step-before`、`step-after` 等）
- **分布与关系**：`Scatter Plot`、`Regression`（`linear|log|exp|pow|quad|poly`）、`Strip Plot`、`Boxplot`、`Histogram`、`Density Plot`、`ECDF Plot`、`Heatmap`、`Parallel Coordinates`
- **构成、层级与流向**：`Pie Chart`、`Rose Chart`、`Funnel Chart`、`Treemap`、`Sunburst Chart`、`Tree`、`Sankey Diagram`、`Network Graph`、`Radar Chart`
- **单值指标与分面**：`Gauge Chart`，以及任意兼容直角坐标模板的 `column` / `row` 分面（最多 12 个面板，保持同尺度或显式说明）。
