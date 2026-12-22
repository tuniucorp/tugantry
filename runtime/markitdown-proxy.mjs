#!/usr/bin/env node
import { execFile } from "node:child_process";
import { realpathSync } from "node:fs";
import { mkdtemp, readFile, realpath, rename, rm, stat, writeFile } from "node:fs/promises";
import { basename, dirname, extname, isAbsolute, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const execFileAsync = promisify(execFile);
const MAX_INPUT = 100 * 1024 * 1024;
const MAX_OUTPUT = 16 * 1024 * 1024;

const LOCAL_CONVERSION_PY = `
import sys, csv, re, html, subprocess
from pathlib import Path

p = Path(sys.argv[1])
ext = p.suffix.lower()

def md_cell(v):
    return ("" if v is None else str(v)).strip().replace("|", "\\\\|").replace("\\r\\n", " ").replace("\\n", " ")

if ext in (".txt", ".md", ".json", ".yaml", ".yml", ".xml", ".log"):
    sys.stdout.write(p.read_text(encoding="utf-8", errors="replace"))
elif ext == ".csv":
    with p.open("r", encoding="utf-8-sig", errors="replace", newline="") as f:
        rows = list(csv.reader(f))
    if rows:
        hdr = [md_cell(c) for c in rows[0]]
        sys.stdout.write("| " + " | ".join(hdr) + " |\\n")
        sys.stdout.write("| " + " | ".join(["---"] * len(hdr)) + " |\\n")
        for r in rows[1:500]:
            cells = [md_cell(c) for c in r] + [""] * max(0, len(hdr) - len(r))
            sys.stdout.write("| " + " | ".join(cells[:len(hdr)]) + " |\\n")
elif ext in (".html", ".htm"):
    raw = p.read_text(encoding="utf-8", errors="replace")
    raw = re.sub(r"<(script|style)[^>]*>.*?</\\1>", "", raw, flags=re.S | re.I)
    text = html.unescape(re.sub(r"<[^>]+>", " ", raw))
    sys.stdout.write(re.sub(r"\\s+", " ", text).strip() + "\\n")
elif ext == ".docx":
    import docx
    doc = docx.Document(str(p))
    out = [para.text for para in doc.paragraphs if para.text.strip()]
    for tbl in doc.tables:
        rows = [[md_cell(cell.text) for cell in row.cells] for row in tbl.rows]
        if rows:
            out.append("| " + " | ".join(rows[0]) + " |")
            out.append("| " + " | ".join(["---"] * len(rows[0])) + " |")
            for r in rows[1:]:
                out.append("| " + " | ".join(r) + " |")
    sys.stdout.write("\\n\\n".join(out) + "\\n")
elif ext == ".xlsx":
    import openpyxl
    wb = openpyxl.load_workbook(str(p), read_only=True, data_only=True)
    try:
        parts = []
        for name in wb.sheetnames:
            ws = wb[name]
            parts.append(f"## {name}")
            rows = []
            for idx, r in enumerate(ws.iter_rows(values_only=True)):
                if idx >= 500:
                    break
                rows.append([md_cell(c) for c in r])
            if rows:
                parts.append("| " + " | ".join(rows[0]) + " |")
                parts.append("| " + " | ".join(["---"] * len(rows[0])) + " |")
                for r in rows[1:]:
                    parts.append("| " + " | ".join(r) + " |")
        sys.stdout.write("\\n".join(parts) + "\\n")
    finally:
        wb.close()
elif ext == ".pptx":
    from pptx import Presentation
    prs = Presentation(str(p))
    parts = []
    for idx, slide in enumerate(prs.slides, 1):
        parts.append(f"## Slide {idx}")
        for shape in slide.shapes:
            if getattr(shape, "has_text_frame", False) and shape.text_frame.text.strip():
                parts.append(shape.text_frame.text.strip())
    sys.stdout.write("\\n\\n".join(parts) + "\\n")
elif ext == ".pdf":
    try:
        from pypdf import PdfReader
        reader = PdfReader(str(p))
        parts = [f"## Page {i+1}\\n\\n{(page.extract_text() or '').strip()}" for i, page in enumerate(reader.pages)]
        sys.stdout.write("\\n\\n".join(parts) + "\\n")
    except Exception:
        res = subprocess.run(["pdftotext", str(p), "-"], capture_output=True, text=True, check=True)
        sys.stdout.write(res.stdout)
else:
    sys.stderr.write(f"unsupported local markitdown format: {ext} (configure MARKITDOWN_WORKER_URL for full markitdown-worker)\\n")
    sys.exit(2)
`;

export async function convertLocally(filePath) {
  try {
    const { stdout } = await execFileAsync("python3", ["-c", LOCAL_CONVERSION_PY, filePath], {
      maxBuffer: MAX_OUTPUT,
      timeout: 60_000,
    });
    return Buffer.from(stdout || "", "utf8");
  } catch (err) {
    throw new Error(`MarkItDown local conversion failed: ${String(err?.stderr || err?.message || err).slice(0, 300)}`);
  }
}

export async function executeMarkItDownProxy({
  target,
  allowLocalFallback = false,
  fetchFn = fetch,
  inputPath,
  localConverter = convertLocally,
}) {
  if (!target && !allowLocalFallback) {
    throw new Error("TuGantry MarkItDown proxy is not configured");
  }
  if (target) {
    const response = await fetchFn(target.endpoint, {
      method: "POST",
      signal: proxyTimeoutSignal(300_000),
      headers: {
        ...correlationHeaders(),
        ...target.headers,
        "content-type": "application/octet-stream",
        "x-tugantry-input-extension": extname(inputPath).toLowerCase(),
      },
      body: await readFile(inputPath),
    });
    if (response.ok) {
      return Buffer.from(await response.arrayBuffer());
    }
    if (response.status !== 503 || !allowLocalFallback) {
      throw new Error(`MarkItDown request failed (${response.status}): ${(await response.text()).slice(0, 500)}`);
    }
  }
  return localConverter(inputPath);
}

async function runCLI() {
  const endpoint = process.env.TUGANTRY_MARKITDOWN_URL || "";
  const principal = process.env.TUGANTRY_MARKITDOWN_PRINCIPAL || "";
  const token = process.env.TUGANTRY_MARKITDOWN_TOKEN || "";
  const allowLocalFallback = process.env.TUGANTRY_MARKITDOWN_LOCAL_FALLBACK === "1";
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "markitdown" });
  const argv = process.argv.slice(2);

  if (argv.includes("-h") || argv.includes("--help")) usage(0);
  if (argv.includes("--version")) {
    process.stdout.write("markitdown 0.1.6\n");
    process.exit(0);
  }
  if (!target && !allowLocalFallback) fail("TuGantry MarkItDown proxy is not configured");

  let input = "";
  let output = "";
  for (let index = 0; index < argv.length; index += 1) {
    const value = argv[index];
    if (value === "-o" || value === "--output") output = required(argv[++index], value);
    else if (value.startsWith("-")) fail(`unsupported option: ${value}`);
    else if (input) fail("exactly one input file is required");
    else input = value;
  }
  if (!input) fail("input file is required");

  const inputPath = await validateInput(input);
  let converted;
  try {
    converted = await executeMarkItDownProxy({ target, allowLocalFallback, inputPath });
  } catch (error) {
    fail(error?.message || "MarkItDown conversion failed");
  }
  if (!converted.length || converted.length > MAX_OUTPUT) fail("MarkItDown converter returned an invalid output");
  if (!output) process.stdout.write(converted);
  else await atomicOutput(output, converted);
}

async function validateInput(value) {
  const path = await realpath(resolve(process.cwd(), required(value, "input"))).catch(() => "");
  assertInsideTask(path);
  const info = await stat(path).catch(() => null);
  if (!info?.isFile() || info.size <= 0 || info.size > MAX_INPUT) fail("input must be a regular file between 1 byte and 100 MiB");
  if (!/^\.[a-z0-9]{1,8}$/.test(extname(path).toLowerCase())) fail("input requires a simple file extension");
  return path;
}
async function atomicOutput(value, bytes) {
  const path = resolve(process.cwd(), required(value, "output"));
  assertInsideTask(path);
  const parent = await realpath(dirname(path)).catch(() => "");
  assertInsideTask(parent);
  const current = await stat(path).catch(() => null);
  if (current && !current.isFile()) fail("output must be a regular file");
  const temporary = await mkdtemp(join(parent, ".tugantry-markitdown-"));
  const staged = join(temporary, basename(path));
  try {
    await writeFile(staged, bytes, { mode: 0o600 });
    await rename(staged, path);
  } finally {
    await rm(temporary, { recursive: true, force: true });
  }
}
function assertInsideTask(path) {
  const root = resolve(process.cwd());
  if (!root.startsWith("/workspace/")) fail("current directory must be a task directory under /workspace");
  const rel = relative(root, path);
  if (!path || rel.startsWith("..") || isAbsolute(rel)) fail("document files must remain inside the current task directory");
}
function required(value, label) {
  if (!value || value.startsWith("-")) fail(`${label} requires a value`);
  return value;
}
function usage(code) {
  process.stdout.write("Usage: markitdown INPUT [-o OUTPUT]\n");
  process.exit(code);
}
function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}

function isExecutedDirectly() {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(process.argv[1]) === fileURLToPath(import.meta.url);
  } catch {
    return false;
  }
}

if (isExecutedDirectly()) {
  await runCLI();
}
