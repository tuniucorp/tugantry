# Data, semantics and encodings

**English** | [简体中文](data-and-encodings.zh-CN.md)

Use this reference when preparing a Flint spec or when a chart renders with the wrong order, scale, labels or series.

## Input contract

Supply long-form inline row objects whenever possible:

```json
{
  "data": {
    "values": [
      { "month": "2026-01", "channel": "App", "revenue": 120.5 },
      { "month": "2026-01", "channel": "Mini Program", "revenue": 86.2 }
    ]
  },
  "semantic_types": {
    "month": "YearMonth",
    "channel": "Category",
    "revenue": "Amount"
  },
  "field_display_names": {
    "month": "Month",
    "channel": "Sales Channel",
    "revenue": "Revenue (10k CNY)"
  },
  "chart_spec": {
    "chartType": "Line Chart",
    "encodings": {
      "x": { "field": "month" },
      "y": { "field": "revenue" },
      "color": { "field": "channel" }
    },
    "baseSize": { "width": 760, "height": 420 }
  },
  "options": { "addTooltips": true }
}
```

- Every encoding field must occur in at least one row.
- Keep each column's value type consistent. Use JSON numbers for measures, ISO `YYYY-MM-DD` or ISO timestamps for dates, and strings for identifiers with meaningful leading zeros.
- Represent unavailable values as `null` or omit them consistently; never replace unknown values with zero.
- Put units in `field_display_names`, not in numeric cells.
- Use one row per observation. Reshape wide tables to long form when a legend, grouping or faceting field expresses the series more clearly.

## Semantic types

Semantic types help Flint choose temporal/ordinal/quantitative scales, zero baselines, number formatting, color schemes and natural order. Prefer the most meaningful reviewed type:

| Meaning | Types |
|---|---|
| Date and time | `DateTime`, `Date`, `Time`, `Timestamp` |
| Ordered calendar units | `Year`, `Quarter`, `Month`, `Week`, `Day`, `Hour`, `YearMonth`, `YearQuarter`, `YearWeek`, `Decade` |
| Measures | `Quantity`, `Count`, `Amount`, `Price`, `Percentage`, `Temperature`, `Duration` |
| Signed measures | `Profit`, `PercentageChange`, `Sentiment`, `Correlation` |
| Ordered/discrete numbers | `Rank`, `Score`, `ID` |
| Categories and entities | `Category`, `Name`, `Status`, `Boolean`, `Direction`, `Range` |
| Geography | `Country`, `State`, `City`, `Region`, `Address`, `ZipCode`, `Latitude`, `Longitude` |
| Fallback | `Number`, `Unknown` |

Do not annotate an ID as `Number`, revenue as `Price`, or a percentage stored as 35 as though it were a 0.35 ratio without checking how the source defines it. When a field is omitted, Flint infers a basic type from values, but it cannot infer the business meaning reliably.

## Encoding channels

Use only channels exposed by the selected template. Common channels are:

| Channel | Meaning |
|---|---|
| `x`, `y` | Primary position/category/measure axes |
| `x2`, `y2` | End of a range, such as Gantt end time or range-area upper value |
| `color` | Low-cardinality series, category, or intensity |
| `group` | Side-by-side subgroup or hierarchy level, depending on template |
| `size` | Magnitude, bubble size, flow weight or KPI value |
| `detail` | Series identity, node name, hierarchy path, or task detail |
| `order` | Explicit sequence for connected scatter plots |
| `column`, `row` | Small-multiple facets |
| `open`, `high`, `low`, `close` | Candlestick values |
| `goal` | Bullet-chart target |

A bare field name is valid shorthand, but the object form is clearer when adding behavior:

```json
{
  "x": { "field": "product", "sortBy": "y", "sortOrder": "descending" },
  "y": { "field": "revenue", "aggregate": "sum" },
  "color": { "field": "channel", "scheme": "tableau10" }
}
```

Supported encoding controls are `type`, `aggregate`, `sortBy`, `sortOrder`, and `scheme`:

- `type`: `quantitative`, `nominal`, `ordinal`, or `temporal`; normally let semantic types decide.
- `aggregate`: `count`, `sum`, `average`, or `mean`. Pre-aggregate when the business definition is more complex.
- `sortBy`: another channel such as `x`, `y`, `color`, `size`, or `group`; pair with `sortOrder`.
- `sortOrder`: `ascending` or `descending`.
- `scheme`: a reviewed ECharts/Flint color scheme name. Omit it unless color meaning requires a specific sequential/diverging scheme.

For multiple measure columns on the same axis, Flint accepts an array on `x` or `y`, for example `"y": ["revenue", "profit"]`. Prefer long-form rows plus `color` when downstream transformations, filtering or series labels matter.

## Sizing and facets

- `baseSize` is the target whole-chart size; the default upstream size is 400×320, while TuGantry report charts should normally use 760×420.
- `canvasSize` is a hard growth ceiling for dense labels or facets. Both sizes must remain within TuGantry's 2,000 px limit.
- Use `column` or `row` for compatible axis-based charts when overlays become unreadable. Keep at most 12 panels.
- Avoid faceting axis-less charts unless the selected template demonstrably supports it. Pie, radar, streamgraph, tree, Sankey and network layouts are usually clearer as separate charts.
- Use PNG `--scale 2` for slides/high-density screens; use scale 1 for faster previews.

## Data preparation responsibilities

Flint performs template assembly and limited declared aggregation. Prepare these business calculations before rendering:

- Top N and explicit “Other” buckets;
- shares, conversion rates and percentage-point changes;
- cumulative totals, rolling averages and period-over-period changes;
- duplicate Sankey edge aggregation;
- task start/end normalization and timezone conversion;
- benchmark, target and variance fields;
- statistical assumptions, confidence intervals and regression suitability.

Always describe material transformations in the response so the visual remains auditable.
