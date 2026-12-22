---
name: office-documents
description: Create or edit DOCX, PPTX, and XLSX files via TuGantry Runtime's preinstalled local Python environment, and render PPTX presentations into standard PDFs and per-slide PNG previews. Use when the user asks to create, update, format, inspect, render, or transform Microsoft Word, PowerPoint, or Excel files.
---

# Office Document Editing

**English** | [简体中文](SKILL.zh-CN.md)

Write plain Python scripts inside the current task directory and run them via the preinstalled `office-python` wrapper. Commands execute in Python 3.12 inside your Runtime without remote workers; you may also invoke `python3` directly for debugging, generation, or verification.

## Workflow

1. Write your script inside the current task directory, e.g., `build_report.py`.
2. Explicitly declare every existing input file read and every output file created/modified:

```bash
office-python run build_report.py \
  --input source.docx \
  --input data.xlsx \
  --output report.docx \
  --output summary.xlsx \
  -- --title "Monthly Report"
```

3. Arguments after `--` are passed verbatim to the script. Working directory is the current task directory; ensure parent output directories exist beforehand. Stdout/stderr stream live without automatic retries while preserving Python exit codes. Python runs with `-I` (`sys.path` isolated), so add the script's directory explicitly if importing sibling modules.
4. After execution, verify every output exists and validates cleanly, then deliver via `project-files` artifact publication rather than claiming success from memory.

## PPTX to PDF & Slide Previews

When a finished editable PPTX needs PDF export or per-slide previews, use:

```bash
office-python render --input "deck.pptx" --output-dir "deck-preview" --preview
```

- Input must be a task-relative `.pptx` file up to 32 MiB (128 MiB max expanded ZIP). Ensure output parent exists; target `--output-dir` must not already exist. Macros, OLE objects, and external linked media are rejected; standard web hyperlinks are preserved.
- Always produces `slides.pdf`; `--preview` additionally outputs PNGs per visible slide (1600 px max edge). Speaker notes and hidden slides are omitted while leaving source `.pptx` intact; explain upfront if notes handouts are requested.
- Rendering allows up to 120s (`wait` beyond 120s so timeout/cleanup completes safely; never launch duplicate concurrent renders). Exit 0 + final JSON returning relative PDF path, page count, and preview image paths confirms completion; inspect previews and publish the PPTX, PDF, and images via `project-files`.
- `office_render_dependency_missing` / `office_render_sandbox_unavailable` means missing runtime components or confinement failure—stop and report the exact gap without downloading packages, extracting `.deb`s, disabling isolation, or improvising an alternative renderer. Users on older images can update runtime under Settings.

## XLSX Cell-Value Analysis

When reading existing `.xlsx` files solely for analysis, statistics, or sampling, open in `read_only` mode and stream rows. Ordinary `load_workbook()` materializes full workbook styles and pivot caches and can exhaust memory even on small compressed files:

```python
import openpyxl

wb = openpyxl.load_workbook("source.xlsx", read_only=True, data_only=True)
try:
    ws = wb["Data Sheet"]  # Select actual sheet name
    for row in ws.iter_rows(values_only=True):
        # Aggregate/sample row-by-row without buffering the entire sheet.
        pass
finally:
    wb.close()
```

- `data_only=True` reads cached formula values stored in the workbook rather than recalculating formulas (use `data_only=False` to inspect formulas); report missing/stale caches clearly rather than substituting zero.
- Use `read_only` only for cell reads—never overwrite rich workbooks containing charts, styles, merges, or pivot tables via `read_only` saves. Verify worksheet dimension headers first so abnormal sheet bounds do not truncate trailing rows.

## Available Packages

- DOCX: `python-docx`
- PPTX: `python-pptx`
- XLSX: `openpyxl`, `XlsxWriter`

Never install or upgrade these packages inside the Runtime; pinned versions plus Pillow, lxml, LibreOffice Writer/Impress/Draw, and Poppler are preinstalled in Pi/Codex Runtime images.

## Boundaries

- Accept only relative paths inside the current task directory; never pass `/workspace/...` absolute paths or cross-task paths.
- Pass `--input` for every existing read target and `--output` for every verified artifact rather than scanning folders implicitly.
- Never inspect or emit secret env vars. Both `run` and `render` share the Runtime's task file permissions and execution isolation boundaries rather than implementing separate Landlock filesystems.
- Keep `run` for document editing and `render` for PPTX PDF/preview (no DOCX-to-PDF or notes handouts); retain scripts and concise error summaries on failure without claiming outputs exist.
