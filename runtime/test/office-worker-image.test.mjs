import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

for (const dockerfile of ["../Dockerfile", "../Dockerfile.local"]) {
  const dockerfileURL = new URL(dockerfile, import.meta.url);
  const hasDockerfile = await access(dockerfileURL).then(() => true, () => false);
  test(`${dockerfile} preinstalls locked Office packages for both Runtime engines`, {
    skip: !hasDockerfile && "repository-only source assertion",
  }, async () => {
    const source = await readFile(dockerfileURL, "utf8");
    assert.match(source, /office-python\.mjs/);
    assert.match(source, /office-python/);
    const common = source.slice(source.indexOf("AS runtime-common"), source.indexOf("FROM runtime-common AS runtime-pi"));
    assert.match(common, /COPY runtime\/office-python\/requirements.lock runtime\/office-python\/smoke_test.py/);
    assert.match(common, /--no-cache-dir --no-compile --require-hashes --only-binary=:all:/);
    assert.match(common, /python3 \/opt\/tugantry\/office-python\/smoke_test.py/);
    assert.match(common, /libreoffice-writer libreoffice-impress libreoffice-draw/);
    assert.match(common, /office-kit-version/);
    assert.match(source, /office-convert\.c/);
    assert.match(source, /office-render\.mjs/);
    assert.match(source, /pptx_inspect\.py/);
    assert.match(common, /python3 -m pip check/);
    assert.match(common, /COPY .*runtime\/office-python\/patch_openpyxl\.py/);
    const patch = common.indexOf("python3 /opt/tugantry/office-python/patch_openpyxl.py");
    assert.ok(patch > common.indexOf("python3 -m pip install"));
    assert.ok(patch < common.indexOf("python3 -m pip check"));
    assert.match(source, /skills\/office-documents\/SKILL\.md/);
  });
}

test("Office workflow lives in its own lazily loaded Skill", async () => {
  const skill = await readFile(new URL("../skills/office-documents/SKILL.md", import.meta.url), "utf8")
    .catch(() => readFile("/opt/tugantry/pi/skills/office-documents/SKILL.md", "utf8"));
  assert.match(skill, /office-python run build_report\.py/);
  assert.match(skill, /--input source\.docx/);
  assert.match(skill, /--output report\.docx/);
  assert.match(skill, /python-docx/);
  assert.match(skill, /Never install or upgrade these packages inside the Runtime/);
  assert.match(skill, /office-python render/);
  assert.match(skill, /office_render_sandbox_unavailable/);
});
