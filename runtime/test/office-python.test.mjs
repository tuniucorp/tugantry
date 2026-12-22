import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const cli = fileURLToPath(new URL("../office-python.mjs", import.meta.url));
async function fixture(t) {
  const cwd = await mkdtemp(join(tmpdir(), "office-local-"));
  t.after(() => rm(cwd, { recursive: true, force: true }));
  return cwd;
}
function run(cwd, args, executable = cli) {
  return spawnSync(process.execPath, [executable, ...args], { cwd, encoding: "utf8", env: { ...process.env, TUGANTRY_OFFICE_URL: "http://127.0.0.1:1", TUGANTRY_OFFICE_TOKEN: "" } });
}
const officeInstalled = spawnSync("python3", ["-I", "-c", "import docx, pptx, openpyxl, xlsxwriter"]).status === 0;
test("local CLI generates and reopens real DOCX, PPTX and XLSX", { skip: !officeInstalled && "requires pinned Office packages; exercised in Python 3.12 container" }, async t => {
  const cwd = await fixture(t);
  await writeFile(join(cwd, "build.py"), `from docx import Document
from pptx import Presentation
from openpyxl import Workbook, load_workbook
d = Document(); d.add_paragraph('牛派文档'); d.save('report.docx')
assert Document('report.docx').paragraphs[0].text == '牛派文档'
p = Presentation(); p.slides.add_slide(p.slide_layouts[6]); p.save('slides.pptx')
assert len(Presentation('slides.pptx').slides) == 1
w = Workbook(); w.active['A1'] = '牛派'; w.save('data.xlsx')
assert load_workbook('data.xlsx').active['A1'].value == '牛派'
`);
  const result = run(cwd, ["run", "build.py", "--output", "report.docx", "--output", "slides.pptx", "--output", "data.xlsx"]);
  assert.equal(result.status, 0, result.stderr);
  for (const file of ["report.docx", "slides.pptx", "data.xlsx"]) assert.equal((await readFile(join(cwd, file))).subarray(0, 2).toString(), "PK");
});
test("local command works without Backend, supports spaces, arguments and symlink entrypoint", async t => {
  const cwd = await fixture(t);
  await writeFile(join(cwd, "source.txt"), "input");
  await writeFile(join(cwd, "build.py"), "from pathlib import Path\nimport sys\nprint('progress', flush=True)\nPath('report file.docx').write_text(Path('source.txt').read_text() + sys.argv[1])\n");
  await symlink(cli, join(cwd, "office-python"));
  const result = run(cwd, ["run", "build.py", "--input", "source.txt", "--output", "report file.docx", "--", "标题"], join(cwd, "office-python"));
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /progress/);
  assert.equal(await readFile(join(cwd, "report file.docx"), "utf8"), "input标题");
});
test("Python failures preserve exit status and stderr, missing output fails", async t => {
  const cwd = await fixture(t);
  await writeFile(join(cwd, "fail.py"), "import sys\nprint('diagnostic', file=sys.stderr)\nsys.exit(7)\n");
  const failed = run(cwd, ["run", "fail.py", "--output", "out.docx"]);
  assert.equal(failed.status, 7);
  assert.match(failed.stderr, /diagnostic/);
  await writeFile(join(cwd, "empty.py"), "pass\n");
  assert.equal(run(cwd, ["run", "empty.py", "--output", "out.docx"]).status, 2);
  await writeFile(join(cwd, "out.docx"), "previous output");
  const stale = run(cwd, ["run", "empty.py", "--output", "out.docx"]);
  assert.equal(stale.status, 2);
  assert.match(stale.stderr, /did not update output/);
  assert.equal(await readFile(join(cwd, "out.docx"), "utf8"), "previous output");
});
test("declared paths reject traversal, symlink escape and duplicate outputs before execution", async t => {
  const cwd = await fixture(t), other = await fixture(t);
  await writeFile(join(cwd, "build.py"), "raise RuntimeError('should not execute')\n");
  await writeFile(join(other, "secret"), "outside");
  await symlink(join(other, "secret"), join(cwd, "escape"));
  for (const args of [
    ["--output", "../out.docx"], ["--input", "escape", "--output", "out.docx"],
    ["--output", "escape"], ["--output", "out.docx", "--output", "out.docx"],
    ["--output", "build.py"], ["--output", "out.docx", "--bad"],
  ]) {
    const result = run(cwd, ["run", "build.py", ...args]);
    assert.equal(result.status, 2, result.stderr);
    assert.doesNotMatch(result.stderr, /should not execute/);
  }
  assert.equal(await readFile(join(other, "secret"), "utf8"), "outside");
});
