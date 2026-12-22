# ECharts chart catalog

**English** | [简体中文](chart-types.zh-CN.md)

This is the exact reviewed template catalog exposed by Flint Chart `0.4.1` in TuGantry. Chart names are case-sensitive. Use only the channels and `chartProperties` listed here; all other visual decisions come from Flint's deterministic compiler.

## Fast selection

| Question | Preferred template | Avoid when |
|---|---|---|
| Compare/rank categories | `Bar Chart`, `Lollipop Chart` | Categories are unordered and too numerous to read |
| Compare subgroups | `Grouped Bar Chart` | More than a few groups per category |
| Compare composition | `Stacked Bar Chart` | Precise subgroup comparison matters more than totals |
| Show trend/change | `Line Chart`, `Area Chart` | X has no meaningful order |
| Compare start and end | `Slope Chart` | There are more than a few periods |
| Show rank changes | `Bump Chart` | Y is not a rank/order |
| Show relationship | `Scatter Plot` | Either axis is categorical |
| Show distribution | `Histogram`, `Boxplot`, `Density Plot`, `ECDF Plot` | The sample is too small for the selected summary |
| Show few-part composition | `Pie Chart` | More than about 6 slices or close values require comparison |
| Show hierarchy | `Treemap`, `Sunburst Chart`, `Tree` | The parent-child/path relationship is unavailable |
| Show flow/network | `Sankey Diagram`, `Network Graph` | Links are not explicit or weights are invalid |
| Show stages | `Funnel Chart` | Stages are not sequential/comparable |
| Show schedule | `Gantt Chart` | Start/end timestamps are unavailable |
| Show bounded progress | `Gauge Chart`, `Bullet Chart` | No defensible target or range exists |

## Comparison and ranking

| Template | Channels | Supported properties | Use |
|---|---|---|---|
| `Bar Chart` | `x`, `y`; optional `color`, `opacity`, `column`, `row` | `cornerRadius` 0–15 | General category comparison; swap x/y for horizontal bars |
| `Grouped Bar Chart` | `x`, `y`, `group`; optional `color`, `column`, `row` | `dodge`: `auto`, `local`, `global` | Side-by-side subgroup comparison |
| `Stacked Bar Chart` | `x`, `y`, `color`; optional `column`, `row` | `stackMode`: default absolute or `normalize` | Totals and composition; normalized 100% shares |
| `Lollipop Chart` | `x`, `y`; optional `color`, `column`, `row` | `dotSize` 20–300 | Lighter ranked comparison with fewer categories |
| `Ranged Dot Plot` | `x`, `y`; optional `color` | None | Compare two endpoints/ranges per category |
| `Pyramid Chart` | `x`, `y`; optional `color` | None | Mirrored two-sided comparison such as population/segment profiles |
| `Waterfall Chart` | `x`, `y`; optional `color`, `column`, `row` | None | Ordered positive/negative contributions to a total |
| `Bullet Chart` | `y`, `x`, `goal`; optional `color`, `column`, `row` | None | Actual versus target across categories |

For value sorting, set it on the discrete axis encoding, for example:

```json
"encodings": {
  "y": { "field": "product", "sortBy": "x", "sortOrder": "descending" },
  "x": { "field": "revenue" }
}
```

## Trend, sequence and range

| Template | Channels | Supported properties | Use |
|---|---|---|---|
| `Line Chart` | `x`, `y`; optional `color`, `opacity`, `column`, `row` | `interpolate`, `showPoints` | Ordered trends and multiple series |
| `Area Chart` | `x`, `y`; optional `color`, `opacity`, `column`, `row` | `interpolate`, `opacity`, `stackMode`: default, `normalize`, `center`, `layered` | Magnitude over time or stacked composition |
| `Range Area Chart` | `x`, `y`, `y2`; optional `color`, `column`, `row` | None | Min/max, interval or confidence band |
| `Connected Scatter Plot` | `x`, `y`, `order`; optional `color`, `detail`, `column`, `row` | None | Ordered trajectory through two numeric dimensions |
| `Bump Chart` | `x`, `y`, `color`; optional `detail`, `column`, `row` | None | Rank changes over time |
| `Slope Chart` | `x`, `y`, `color`; optional `detail`, `column`, `row` | None | Change between two/few ordered points |
| `Streamgraph` | `x`, `y`, `color`; optional `column`, `row` | None | Relative evolving composition where exact baseline is secondary |
| `Calendar Heatmap` | `x`, `color` | None | Daily seasonality/activity intensity |
| `Gantt Chart` | `y`, `x`, `x2`; optional `color`, `detail`, `column`, `row` | `taskHeight` 40–90, `cornerRadius` 0–8, `intervalLabels` | Task schedule using start/end fields |
| `Candlestick Chart` | `x`, `open`, `high`, `low`, `close`; optional `column`, `row` | `showMA`, `maWindow` 3–30 | OHLC financial/price series |

Line/area interpolation supports `linear`, `monotone`, `step`, `step-before`, `step-after`, `basis`, `cardinal`, and `catmull-rom`. Prefer `linear`; use smoothing only when it does not imply unsupported intermediate values.

## Distribution and relationship

| Template | Channels | Supported properties | Use |
|---|---|---|---|
| `Scatter Plot` | `x`, `y`; optional `color`, `size`, `opacity`, `column`, `row` | `opacity` 0.1–1 | Relationship, clusters and outliers |
| `Regression` | `x`, `y`; optional `size`, `color`, `column`, `row` | `regressionMethod`, `polyOrder` 2–10 | Fitted relationship after assumptions are checked |
| `Strip Plot` | `x`, `y`; optional `color`, `size`, `column`, `row` | None | Raw observations across categories |
| `Boxplot` | `x`, `y`; optional `color`, `opacity`, `column`, `row` | `whiskerMethod`: `iqr`/`minmax`, `showOutliers`, `dodge` | Median, quartiles, spread and outliers |
| `Histogram` | `x`; optional `color`, `column`, `row` | `binCount` 5–50; 0 lets Flint decide | Binned numeric distribution |
| `Density Plot` | `x`; optional `color`, `column`, `row` | `bandwidth` 0.05–2; 0 lets Flint decide | Smoothed distribution; explain bandwidth/sample limits |
| `ECDF Plot` | `x`; optional `color`, `detail`, `column`, `row` | `showPoints` | Exact cumulative distribution without binning |
| `Heatmap` | `x`, `y`, `color`; optional `column`, `row` | None | Matrix intensity such as hour × weekday |
| `Parallel Coordinates` | `detail`; optional `color` | None | Multivariate profiles when several numeric dimensions are present in rows |

Regression methods are `linear`, `log`, `exp`, `pow`, `quad`, and `poly`. A rendered fit is not proof of causality or statistical significance.

## Composition, hierarchy and flow

| Template | Channels | Supported properties | Use |
|---|---|---|---|
| `Pie Chart` | `color`, `size`; optional `column`, `row` | `innerRadius` 0–60, `cornerRadius` 0–10, `sortSlices`, `labelType` | Few-part composition; `innerRadius > 0` makes a donut |
| `Rose Chart` | `x`, `y`, `color`; optional `column`, `row` | `alignment`, `sortSlices` | Polar category magnitude; use sparingly |
| `Funnel Chart` | `y`, `size` | `sort`, `orient`, `gap` 0–20 | Sequential stage values |
| `Treemap` | `color`, `size`; optional `detail` | `breadcrumb` | Hierarchical part-to-whole using path/detail |
| `Sunburst Chart` | `color`, `size`; optional `detail`, `group` | `innerRadius` 0–80, `labelRotate` | Multi-level radial hierarchy |
| `Tree` | `detail`; optional `color`, `size` | `orient`: `LR`/`TB`; `rootLabel` is accepted by the template | Parent-child hierarchy |
| `Sankey Diagram` | `x`, `y`, `size` | `orient`, `nodeWidth` 5–40, `nodeGap` 2–30 | Weighted source-to-target flow |
| `Network Graph` | `x`, `y`; optional `size` | `layout`: `circular`/`force` | Explicit source-target relationships |
| `Radar Chart` | `x`, `y`; optional `color`, `column`, `row` | `shape`, `filled`, `fillOpacity` 0.05–0.8 | Comparable multivariate profiles on common scales |

Aggregate duplicate Sankey/network edges first. Avoid treating arbitrary category columns as hierarchy or links.

## Single-value progress

| Template | Channels | Supported properties | Use |
|---|---|---|---|
| `Gauge Chart` | `size`; optional `column` | `min`, `max`, `showProgress` | One value within an explicit valid range |

Use a bullet chart for actual-versus-target comparisons across multiple categories. Use text or a compact table when there is no defensible minimum, maximum or target.

## Small multiples

`column` and `row` create small multiples for compatible templates. Keep the total panel count at 12 or fewer and keep scales comparable unless the answer explicitly requires independent views. Use small multiples instead of a crowded legend when series shapes matter more than overlay comparison.
