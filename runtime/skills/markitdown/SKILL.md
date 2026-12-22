---
name: markitdown
description: Convert PDF, Word, PowerPoint, Excel, Outlook, HTML, and text files in the current workspace to Markdown using pinned Microsoft MarkItDown for agent reading and analysis.
---

# MarkItDown Document Conversion

**English** | [简体中文](SKILL.zh-CN.md)

Invoke pinned `markitdown 0.1.6` running inside the shared isolated Worker through the built-in controlled CLI proxy. Never install/upgrade MarkItDown or enable third-party plugins.

## Scope

- Supports local PDF, DOCX, PPTX, XLSX, XLS, Outlook messages, HTML, CSV, JSON, and XML files.
- Operates strictly on files inside the current task directory; symlink escapes, parent traversal, and other projects are rejected by the proxy.
- Does not provide OCR, audio transcription, YouTube extraction, Azure Document Intelligence, or Azure Content Understanding—scanned PDFs or image-only docs may extract little or no text (report accurately).
- Output optimizes for LLM text ingestion rather than visual layout fidelity; verify screenshots/PDF renders when checking layout, comments, headers/footers, or complex tables.

## Commands

Run `markitdown --help` first to inspect supported arguments. Common invocations:

```bash
markitdown ./report.pdf -o ./report.md
markitdown ./report.docx
```

Omitting `-o` writes Markdown to standard output.

## Safety & Output Handling

- Inputs and outputs must stay within the current task directory (ordinary files up to 100 MiB). Symlinks are resolved and cross-boundary targets rejected.
- Calls upstream `convert_local()` with third-party plugins disabled—never pass URLs, stdin, Azure endpoints, model keys, or remote resources.
- Write outputs to explicit paths inside the same project without overwriting original source files or unconfirmed existing targets.
- Never loop-retry failures or upload docs to external services; report filetype, concise error, and local alternatives instead.
- Spot-check headings, tables, page counts, and sheet coverage before citing content; disclose incomplete extractions rather than fabricating missing details.
