---
name: tencent-ocr
description: 使用腾讯云 OCR 识别当前工作区中的 PNG、JPEG、BMP 图片或 PDF 文本。适用于用户要求提取截图、扫描件、图片或 PDF 中的文字，或需要保留腾讯云返回的文字框和置信度信息时。
---

# 腾讯云 OCR

[English](SKILL.md) | **简体中文**

使用受控命令 `tencent-ocr`。凭证只由平台 OCR Adapter 持有；不得调用 `tccli configure`，不得读取、索取或输出腾讯云 Secret。

## 识别

默认使用通用文字识别高精度版：

```bash
tencent-ocr recognize /workspace/projects/example/scan.png --mode accurate --format json
```

只需要连续文本时：

```bash
tencent-ocr recognize /workspace/projects/example/scan.png --format text
```

识别 PDF 指定页：

```bash
tencent-ocr recognize /workspace/projects/example/report.pdf --pdf-page 1 --format text
```

仅在用户更看重成本或速度、接受较低困难场景精度时使用 `--mode basic`。

## 边界

- 只处理用户请求直接相关、位于 `/workspace` 下的本地文件。
- 输入必须是 PNG、JPG、JPEG、BMP 或 PDF 普通文件，大小不超过 7 MiB。
- OCR 会把文件内容发送给腾讯云；涉及身份证、银行卡、合同、票据或其他敏感信息时，先明确告知外部处理边界并取得用户确认。
- 不把 OCR 结果视为权威原文。金额、证件号、日期、合同条款等关键字段必须结合原图复核，并清楚标记低置信度或缺失内容。
- 超时或结果不明确时不要自动重试，避免重复计费。说明失败并让用户决定是否重试。若返回 `tencent_ocr_not_authorized`，提示用户在 TuGantry `Skills → 腾讯云 OCR → 授权配置` 中设置 SecretId/SecretKey 与默认 Region，不要索取或粘贴密钥到聊天中。
