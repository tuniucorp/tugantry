# 高级图表配方

[English](advanced-recipes.md) | **简体中文**

以下 JSON 片段均写入 `chart_spec` 内，原始行数据放在顶层 `data.values`。

## 排序横向对比

将分类放 `y`、指标放 `x` 并按值降序：

```json
{"chartType":"Bar Chart","encodings":{"y":{"field":"产品","sortBy":"x","sortOrder":"descending"},"x":{"field":"收入"}},"chartProperties":{"cornerRadius":4}}
```

请先在渲染前预计算并标注 Top N 与“其他”合并项，勿静默丢弃行。

## 分组柱图与归一化堆叠对比

分组图同时传入 `group` 与 `color` 以生成图例；归一化占比使用 `stackMode: "normalize"`：

```json
{"chartType":"Grouped Bar Chart","encodings":{"x":{"field":"月份"},"y":{"field":"收入"},"group":{"field":"渠道"},"color":{"field":"渠道"}},"chartProperties":{"dodge":"global"}}
```

```json
{"chartType":"Stacked Bar Chart","encodings":{"x":{"field":"月份"},"y":{"field":"订单量"},"color":{"field":"渠道"}},"chartProperties":{"stackMode":"normalize"}}
```

## 趋势变体与分面

状态阶跃用 `step`，普通序列用 `linear`；系列形状差异较大时优先用 `column` / `row` 分面（最多 12 格）：

```json
{"chartType":"Line Chart","encodings":{"x":{"field":"日期"},"y":{"field":"转化率"},"color":{"field":"渠道"}},"chartProperties":{"interpolate":"linear","showPoints":true}}
```

```json
{"chartType":"Line Chart","encodings":{"x":{"field":"日期"},"y":{"field":"收入"},"column":{"field":"区域"}},"chartProperties":{"showPoints":false}}
```

## 分布、瀑布与目标对比

- `Histogram`（单数值 `x`）、`Boxplot`（分类 `x` + 数值 `y`，推荐 `whiskerMethod: "iqr"`, `showOutliers: true`）、`Scatter Plot`、`Waterfall Chart`、`Gauge Chart`（仅在明确上下界时使用）、`Range Area Chart`（`y`/`y2`）、`Bullet Chart`（`goal`）、`Candlestick Chart`（`open`/`high`/`low`/`close`）、`Gantt Chart`（`x`/`x2`）。

## 版面建议

- 常规报告：`760×420`；密集标签：`900×520`；分面：至少 `960×560`；幻灯片导出使用 `--scale 2`。
- 每条轴只放一个单位，暂不开放双轴模板；跨多数量级正值方可用对数轴并在说明中标出。
