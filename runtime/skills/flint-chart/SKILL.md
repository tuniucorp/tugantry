---
name: flint-chart
description: Create polished interactive ECharts visualizations and protected PNG fallbacks from structured data with the TuGantry Flint Chart CLI. Use when the user asks for a chart, graph, plot, visualization, trend, ranking, distribution, comparison, composition, relationship, hierarchy, flow, schedule, KPI, financial chart, or data-driven visual summary. Supports 37 reviewed Flint ECharts templates, faceting, semantic formatting, and editable SVG output.
---

# Flint Chart

**English** | [简体中文](SKILL.zh-CN.md)

Use the fixed `flint-chart` CLI. It renders through a credential-free shared worker using Microsoft Flint Chart 0.4.1 and the ECharts backend. PNG rendering also creates a protected interactive ECharts resource; the browser automatically falls back to the PNG snapshot when interaction is unavailable. Do not install chart packages or call the worker HTTP API directly.

## Capabilities

- Compare and rank categories with bars, grouped/stacked bars, lollipops, ranged dots, pyramids, bullets and waterfalls.
- Show change over time with line, area, range-area, bump, slope, connected scatter, streamgraph, calendar heatmap, Gantt and candlestick charts.
- Explain distributions and relationships with scatter, regression, strip, boxplot, histogram, density, ECDF, heatmap and parallel-coordinate charts.
- Show composition, hierarchy and flow with pie/donut, funnel, treemap, sunburst, tree, Sankey, network, radar and rose charts.
- Show one bounded KPI with a gauge. Prefer a concise text/table answer when a chart adds no information.
- Split compatible axis charts into `column` or `row` small multiples, apply semantic number/date formatting, preserve natural month/quarter ordering, and create legends from `color` or `group` fields.
- In TuGantry Web, provide template-generated Tooltip, legend show/hide and responsive resizing. Interaction does not include arbitrary filters, brush selection, editing, JavaScript callbacks or custom events.

Read [chart-types.md](references/chart-types.md) for the exact 37-template catalog, required channels and supported properties. Read [data-and-encodings.md](references/data-and-encodings.md) for input shape, semantic types, sorting, aggregation, multi-series and sizing. Read [advanced-recipes.md](references/advanced-recipes.md) for reusable chart patterns and business transformations.

## Workflow

1. Inspect and clean the source data. Never invent missing values.
2. Identify the analytical question before choosing the chart: comparison/ranking, trend/change, distribution/relationship, composition/hierarchy/flow, schedule, or bounded progress.
3. Choose the smallest chart that answers it. Do not create a chart merely because a table exists.
4. Reshape and calculate the data explicitly. Flint assembles and renders the supplied rows; it is not the business-calculation engine.
5. Write one JSON spec inside the current task directory. Use bare paths relative to the current task directory, such as `chart.json` and `chart.png`; never pass `/workspace/...`, `file://...`, or another absolute path. Data must be inline under `data.values`; `data.url` is forbidden.
6. Render PNG unless the user explicitly needs an editable vector file. This single command creates both the interactive chart and its PNG fallback:

```bash
flint-chart render --spec chart.json --output chart.png --format png --scale 2 --alt "Monthly Revenue Trend"
```

7. The CLI result declares the protected chart as a structured artifact. TuGantry Runtime forwards that artifact independently of model text. In the final answer, do not add any Markdown image/file link for the rendered PNG: neither an absolute local path nor a relative link such as `[Chart](chart.png)` or `![Chart](chart.png)` is browser-accessible. Let the artifact card display and open the chart; refer to it only by title in prose. Do not copy, rewrite or mention its resource URL. Mention warnings only when they materially affect interpretation.
8. State material transformations and caveats next to the chart: filters, Top N/Other, aggregation, normalization, missing values, currency/unit, timezone, log scale, sample size or confidence limitations.
9. For SVG, use `--format svg`, write a `.svg` output, and link to the local file instead; SVG is not embedded in chat and does not create the interactive artifact.

Task identity is platform routing metadata, not something to discover. `TUGANTRY_TASK_ID` is the stable task ID, not the Turn `runId`. Pi and Codex both inject `TUGANTRY_TASK_ID` into the command environment, and `flint-chart` consumes it automatically. Run the command exactly as shown above: do not add `--task-id`. Never inspect environment variables, Runtime source, SQLite, Session files, Turn journals, other task directories, or command history to find an ID. If the CLI reports that current task identity is unavailable, stop before rendering and report the platform error; never guess or reuse an ID.
- Render multiple charts sequentially. Do not launch parallel renders; the bounded worker may return `chart_busy`.

## Spec shape

```json
{
  "data": {
    "values": [
      { "month": "Jan", "revenue": 120 },
      { "month": "Feb", "revenue": 168 }
    ]
  },
  "semantic_types": {
    "month": "Month",
    "revenue": "Amount"
  },
  "field_display_names": {
    "month": "Month",
    "revenue": "Revenue (10k CNY)"
  },
  "chart_spec": {
    "chartType": "Bar Chart",
    "encodings": {
      "x": { "field": "month" },
      "y": { "field": "revenue" }
    },
    "chartProperties": { "cornerRadius": 4 },
    "baseSize": { "width": 760, "height": 420 }
  }
}
```

## Constraints

- At most 10,000 row objects and 2 MiB of request JSON.
- Inline values only. Never use remote URLs, local file references, scripts, HTML, raw ECharts options, formatter code, or custom image/path symbols.
- `baseSize` and `canvasSize` widths must be 160–2,000 px and heights 120–2,000 px; PNG scale is 1 or 2.
- Prefer clear labels in the user's language, units, sorted categories, restrained colors, and readable aspect ratios.
- Put only template-specific controls under `chart_spec.chartProperties`. Put sorting, aggregation, type and color scheme on the relevant encoding. Never invent raw ECharts options.
- Use `aggregate` only when its meaning is valid. Never sum prices, rates, ranks or IDs merely because they are numeric.
- For Top N, cumulative values, percentages, moving averages, regression inputs, conversion rates, or an “Other” bucket, calculate or verify explicit derived rows before rendering and state the transformation.
- Use zero baselines for ordinary bar charts. Do not imply causality, hide missing data, or use a pie chart for many categories.
- Keep legends low-cardinality, facets at 12 panels or fewer, and pie/rose slices preferably at 6 or fewer. Use horizontal bars for long category labels.
- Do not claim dashboard-style filtering or editing. Current interaction is Tooltip, legend show/hide and responsive resizing from reviewed templates.
- Do not use this Skill in collaborator-safe turns; the platform intentionally does not load it there.
- Rendering creates a protected chart resource and PNG attachment governed by the task ACL. Do not automatically retry a timeout or unknown result; report it and let the user decide.
