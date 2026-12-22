# Advanced chart recipes

**English** | [简体中文](advanced-recipes.zh-CN.md)

All fragments belong inside `chart_spec`. Keep raw values under top-level `data.values`.

## Ranked horizontal comparison

Use a bar chart, put the category on `y`, the measure on `x`, and sort by value:

```json
{"chartType":"Bar Chart","encodings":{"y":{"field":"product","sortBy":"x","sortOrder":"descending"},"x":{"field":"revenue"}},"chartProperties":{"cornerRadius":4}}
```

Precompute and label Top N or “Other”; do not silently discard rows.

## Grouped and 100% stacked comparison

Grouped uses a dedicated `group` channel; also set `color` when a legend is needed:

```json
{"chartType":"Grouped Bar Chart","encodings":{"x":{"field":"month"},"y":{"field":"revenue"},"group":{"field":"channel"},"color":{"field":"channel"}},"chartProperties":{"dodge":"global"}}
```

For shares, provide non-negative components and normalize the stack:

```json
{"chartType":"Stacked Bar Chart","encodings":{"x":{"field":"month"},"y":{"field":"orders"},"color":{"field":"channel"}},"chartProperties":{"stackMode":"normalize"}}
```

## Trend variants

Use `monotone` only when smoothing cannot imply unsupported intermediate values. Use `step` for state changes.

```json
{"chartType":"Line Chart","encodings":{"x":{"field":"date"},"y":{"field":"conversionRate"},"color":{"field":"channel"}},"chartProperties":{"interpolate":"linear","showPoints":true}}
```

Calculate moving averages, cumulative totals and period-over-period changes as explicit fields before rendering. Plot the original and derived series with a `color` field.

## Small multiples

Use `column` or `row` rather than an unreadable legend when series have different shapes:

```json
{"chartType":"Line Chart","encodings":{"x":{"field":"date"},"y":{"field":"revenue"},"column":{"field":"region"}},"chartProperties":{"showPoints":false}}
```

Limit panels to 12 and keep scales comparable unless the answer explicitly requires independent scales.

## Distribution

- `Histogram`: one numeric `x`; use for one population.
- `Boxplot`: category `x`, numeric `y`; set `showOutliers: true` and `whiskerMethod: "iqr"` by default.
- `Scatter Plot`: numeric `x` and `y`; optional low-cardinality `color` and numeric `size`.

```json
{"chartType":"Boxplot","encodings":{"x":{"field":"channel"},"y":{"field":"aov"}},"chartProperties":{"whiskerMethod":"iqr","showOutliers":true}}
```

## Waterfall and KPI

Use `Waterfall Chart` for signed contributions in their meaningful sequence. Include explicit start/total rows only when the source definition requires them.

Use `Gauge Chart` only when a bounded range exists:

```json
{"chartType":"Gauge Chart","encodings":{"size":{"field":"completionRate"}},"chartProperties":{"min":0,"max":100,"showProgress":true}}
```

Prefer a concise text answer or table over a gauge when no defensible minimum, maximum, or target exists. Use `Bullet Chart` when comparing actual and target values across categories.

## Hierarchy, schedule, and flow

- `Treemap`/`Sunburst Chart`: hierarchical part-to-whole; avoid deep labels.
- `Tree`: parent-child structure; `orient` may be `LR` or `TB`.
- `Gantt Chart`: task, start and end fields; preserve timezone and milestones.
- `Sankey Diagram`: source, target and positive magnitude; aggregate duplicate edges first.
- `Calendar Heatmap`: date plus measure; use only for daily seasonality.

Read the selected template definition through the documented chart catalog when an encoding is uncertain. Never substitute raw ECharts configuration.

## Presentation quality

- Default report size: 760×420; dense labels: 900×520; small multiples: at least 960×560.
- Use `scale 2` for slides or high-density displays.
- Keep one unit per axis. Flint does not expose a reviewed dual-axis template; use aligned small multiples instead.
- Use log axes only for positive values spanning several orders of magnitude, and state that the axis is logarithmic.

## Interval and target comparison

Use `Range Area Chart` for a lower/upper band over an ordered x field:

```json
{"chartType":"Range Area Chart","encodings":{"x":{"field":"date"},"y":{"field":"lowerBound"},"y2":{"field":"upperBound"},"color":{"field":"series"}}}
```

Use `Bullet Chart` for actual versus goal. Keep actual and goal in the same unit:

```json
{"chartType":"Bullet Chart","encodings":{"y":{"field":"team"},"x":{"field":"actualRevenue"},"goal":{"field":"targetRevenue"}}}
```

## Financial and schedule charts

Candlestick rows require one ordered time field plus numeric `open`, `high`, `low`, and `close`. Validate `low ≤ open/close ≤ high`. The optional moving average is only a display calculation:

```json
{"chartType":"Candlestick Chart","encodings":{"x":{"field":"date"},"open":{"field":"open"},"high":{"field":"high"},"low":{"field":"low"},"close":{"field":"close"}},"chartProperties":{"showMA":true,"maWindow":5}}
```

Gantt rows require a task field on `y`, start on `x`, and end on `x2`. Normalize timestamps and state the timezone before rendering:

```json
{"chartType":"Gantt Chart","encodings":{"y":{"field":"task"},"x":{"field":"startTime"},"x2":{"field":"endTime"},"color":{"field":"status"}},"chartProperties":{"intervalLabels":true}}
```

## Statistical views

- `ECDF Plot` preserves the exact empirical distribution and avoids bin-width choices.
- `Density Plot` is smoother but bandwidth-sensitive; do not use it for tiny samples without warning.
- `Regression` supports linear, logarithmic, exponential, power, quadratic and polynomial fits. Check domain restrictions and do not present a visual fit as causal evidence.
- `Range Area Chart` can display a confidence band only when the lower/upper values were computed by a valid method; Flint does not calculate the interval.
