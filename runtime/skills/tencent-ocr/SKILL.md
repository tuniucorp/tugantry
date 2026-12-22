---
name: tencent-ocr
description: Recognize text from PNG, JPEG, BMP images or PDF files in the current workspace using Tencent Cloud OCR. Use when the user asks to extract text from screenshots, scans, images, or PDFs, or needs structured bounding boxes and confidence scores from Tencent Cloud OCR.
---

# Tencent Cloud OCR

**English** | [简体中文](SKILL.zh-CN.md)

Use the controlled `tencent-ocr` command. Credentials reside solely in the isolated OCR Adapter—never run `tccli configure` or inspect, request, or print Tencent Cloud secrets.

## Recognition

Defaults to high-accuracy general OCR:

```bash
tencent-ocr recognize /workspace/projects/example/scan.png --mode accurate --format json
```

For plain text output:

```bash
tencent-ocr recognize /workspace/projects/example/scan.png --format text
```

For a specific PDF page:

```bash
tencent-ocr recognize /workspace/projects/example/report.pdf --pdf-page 1 --format text
```

Use `--mode basic` only when lower cost or speed matters more than complex-scene accuracy.

## Boundaries

- Process only user-requested local files under `/workspace`.
- Inputs must be ordinary PNG, JPG, JPEG, BMP, or PDF files up to 7 MiB.
- OCR sends file contents to Tencent Cloud; obtain explicit user confirmation before processing ID cards, bank cards, contracts, invoices, or other sensitive materials.
- Never treat OCR text as authoritative ground truth—cross-check amounts, ID numbers, dates, and contract clauses against the source image and flag low-confidence or missing text.
- Never auto-retry timeouts or ambiguous responses to avoid double billing; let the user decide. If `tencent_ocr_not_authorized` occurs, instruct the user to set Admin default or personal SecretId/SecretKey and default Region under **Skills -> Tencent OCR -> Authorization** without pasting secrets in chat.
