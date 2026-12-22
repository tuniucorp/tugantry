# 数据契约、语义类型与编码通道

[English](data-and-encodings.md) | **简体中文**

## 输入契约

优先使用长表行数组形式提供内联数据：

```json
{
  "data": {
    "values": [
      { "月份": "2026-01", "渠道": "App", "收入": 120.5 },
      { "月份": "2026-01", "渠道": "小程序", "收入": 86.2 }
    ]
  },
  "semantic_types": {
    "月份": "YearMonth",
    "渠道": "Category",
    "收入": "Amount"
  },
  "field_display_names": {
    "月份": "月份",
    "渠道": "销售渠道",
    "收入": "收入（万元）"
  },
  "chart_spec": {
    "chartType": "Line Chart",
    "encodings": {
      "x": { "field": "月份" },
      "y": { "field": "收入" },
      "color": { "field": "渠道" }
    },
    "baseSize": { "width": 760, "height": 420 }
  },
  "options": { "addTooltips": true }
}
```

- 每个编码字段必须在至少一行数据中出现；缺失值保持 `null` 或省略，切勿用 0 替代。单位放入 `field_display_names`，不要写入数值单元格。

## 语义类型（`semantic_types`）

- 日期时间：`DateTime`、`Date`、`Time`、`Timestamp`
- 有序日历：`Year`、`Quarter`、`Month`、`Week`、`Day`、`Hour`、`YearMonth`、`YearQuarter`、`YearWeek`、`Decade`
- 度量指标：`Quantity`、`Count`、`Amount`、`Price`、`Percentage`、`Temperature`、`Duration`
- 带符号度量：`Profit`、`PercentageChange`、`Sentiment`、`Correlation`
- 有序/离散：`Rank`、`Score`、`ID`
- 分类实体：`Category`、`Name`、`Status`、`Boolean`、`Direction`、`Range`
- 地理：`Country`、`State`、`City`、`Region`、`Address`、`ZipCode`、`Latitude`、`Longitude`

## 常用通道（`encodings`）与画布尺寸

支持通道包括 `x`、`y`、`x2`、`y2`、`color`、`group`、`size`、`detail`、`order`、`column`、`row`、`open`、`high`、`low`、`close`、`goal`；编码控制项支持 `type`、`aggregate`（`count|sum|average|mean`）、`sortBy`、`sortOrder` 和 `scheme`。

- 报告图表默认推荐 `baseSize` `760×420`，分面最多 `12` 格，像素上限 `2000×2000`。Top N、“其他”、占比、累计与同比环比均需先在数据准备阶段算清。
