import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import test from "node:test";

import { builtInAgentCapabilityIDs, disabledSkillPaths, installedSkillCatalog, normalizeDisabledSkills } from "../skill-catalog.mjs";

test("runtime images copy the shared platform Skill catalog", (t) => {
  const dockerfiles = ["../Dockerfile", "../Dockerfile.local"].map((path) => new URL(path, import.meta.url));
  const sourceCatalogURL = new URL("../../backend/internal/runtime/skill-catalog.json", import.meta.url);
  const packagedCatalogURL = new URL("../skill-catalog.json", import.meta.url);
  if (![...dockerfiles, sourceCatalogURL].every((url) => existsSync(url))) {
    t.skip("source-level packaging assertions are covered before image sources are discarded");
    return;
  }
  for (const dockerfile of dockerfiles) {
    assert.match(readFileSync(dockerfile, "utf8"), /COPY [^\n]*runtime\/skill-catalog\.json[^\n]* \/opt\/tugantry\/runtime\//);
  }
  assert.equal(readFileSync(packagedCatalogURL, "utf8"), readFileSync(sourceCatalogURL, "utf8"));
  const qichacha = JSON.parse(readFileSync(packagedCatalogURL, "utf8")).find((skill) => skill.id === "qichacha");
  assert.deepEqual(
    { version: qichacha?.version, availability: qichacha?.availability },
    { version: "1.0.10", availability: "所有已支持模型" },
  );
});

test("runtime images do not package retired internal skills", (t) => {
  const dockerfiles = ["../Dockerfile", "../Dockerfile.local"].map((path) => new URL(path, import.meta.url));
  if (!dockerfiles.every((url) => existsSync(url))) {
    t.skip("source-level packaging assertions are covered before image sources are discarded");
    return;
  }
  for (const dockerfile of dockerfiles) {
    const source = readFileSync(dockerfile, "utf8");
    assert.doesNotMatch(source, /github-cli\.mjs|\/opt\/tugantry\/pi\/skills\/github-clone\/SKILL\.md/);
    assert.doesNotMatch(source, /ln -s .*\/usr\/local\/bin\/gh/);
    assert.doesNotMatch(source, /tuniu-cli|internal-mcp|difeng-cli|tuniu-rag/);
  }
});

test("catalog lists every installed platform skill and marks provider availability", () => {
  const external = installedSkillCatalog("deepseek", "deepseek-flash");
  assert.deepEqual(external.map((skill) => skill.id), ["tencent-web-search", "skill-creator", "qichacha", "zhihu", "grafana-gcx", "scm-git", "video-library", "image-library", "dws", "wecom-cli", "bind-dingtalk-group", "xiaohongshu-cli", "dreamina-cli", "minimax-h3", "hunyuan-3d", "markitdown", "office-documents", "patent-disclosure", "flint-chart", "mermaid-diagrams", "playwright-cli", "local-computer", "tencent-ocr"]);
  assert.equal(external.some((skill) => ["oceanengine", "workbench-share", "scheduled-task", "background-task", "readonly-subagent"].includes(skill.id)), false);
  assert.equal(external.every((skill) => skill.enabled), true);
  assert.equal(external.every((skill) => skill.name && skill.cli && skill.description && skill.availability), true);
  assert.equal(external.every((skill) => /^\d+\.\d+\.\d+$/u.test(skill.version)), true);
  assert.equal(external.every((skill) => ["skill", "tugantry"].includes(skill.versionSource)), true);
  assert.equal(external.every((skill) => skill.available === skill.enabled && skill.userEnabled), true);
  assert.deepEqual(
    (({ version, versionSource }) => ({ version, versionSource }))(external.find((skill) => skill.id === "scm-git")),
    { version: "1.0.0", versionSource: "tugantry" },
  );
  assert.deepEqual(
    (({ version, versionSource }) => ({ version, versionSource }))(external.find((skill) => skill.id === "patent-disclosure")),
    { version: "1.0.0", versionSource: "tugantry" },
  );
  assert.deepEqual(
    (({ version, versionSource }) => ({ version, versionSource }))(external.find((skill) => skill.id === "qichacha")),
    { version: "1.0.10", versionSource: "skill" },
  );
  assert.equal(external.find((skill) => skill.id === "github-clone"), undefined);
  assert.equal(external.find((skill) => skill.id === "open-design"), undefined);
  assert.equal(external.find((skill) => skill.id === "dws").availability, "国内模型");

  const liteLLMDeepSeek = installedSkillCatalog("litellm", "deepseek-flash");
  assert.equal(liteLLMDeepSeek.every((skill) => skill.enabled), true);

  const openAI = installedSkillCatalog("openai", "gpt-5.6-sol", "codex");
  assert.equal(openAI.find((skill) => skill.id === "markitdown").enabled, true);
  assert.equal(openAI.find((skill) => skill.id === "qichacha").enabled, true);
  assert.equal(openAI.find((skill) => skill.id === "dws").enabled, false);
  assert.equal(openAI.find((skill) => skill.id === "wecom-cli").enabled, false);
  assert.equal(openAI.find((skill) => skill.id === "bind-dingtalk-group").enabled, false);
  assert.deepEqual(
    openAI.filter((skill) => skill.enabled).map((skill) => skill.id),
    openAI.filter((skill) => skill.availability.startsWith("所有已支持模型")).map((skill) => skill.id),
  );

  const openDesign = installedSkillCatalog("litellm", "deepseek-flash", "open-design");
  assert.equal(openDesign.find((skill) => skill.id === "open-design"), undefined);

  const retiredGLM = installedSkillCatalog("litellm", "glm-5.2");
  assert.equal(retiredGLM.every((skill) => !skill.enabled), true);

  const retiredKimi = installedSkillCatalog("litellm", "kimi-k3");
  assert.equal(retiredKimi.every((skill) => !skill.enabled), true);

});

test("disabled skill policy accepts only installed IDs and is deterministic", () => {
  assert.deepEqual(normalizeDisabledSkills(["zhihu", "dws", "dws"]), ["dws", "zhihu"]);
  assert.throws(() => normalizeDisabledSkills(["consultant-dashboard"]), /invalid_skill_policy/);
  assert.throws(() => normalizeDisabledSkills(["warpgate", "oceanengine", "workbench-share", "dws"]), /invalid_skill_policy/);
  assert.deepEqual(normalizeDisabledSkills(["scheduled-task"]), ["scheduled-task"]);
  assert.throws(() => normalizeDisabledSkills(["not-installed"]), /invalid_skill_policy/);
});

test("disabled skill paths include model-ineligible and employee-disabled skills", () => {
  assert.deepEqual(disabledSkillPaths("litellm", "deepseek-flash", ["markitdown"]), [
    "/opt/tugantry/pi/skills/niuflux/SKILL.md",
    "/opt/tugantry/pi/skills/markitdown/SKILL.md",
  ]);
  const paths = disabledSkillPaths("litellm", "kimi-k3", ["markitdown"]);
  assert.equal(paths.filter(path => !path.endsWith("/niuflux/SKILL.md")).length, installedSkillCatalog("litellm", "kimi-k3").length + builtInAgentCapabilityIDs.length);
  assert.ok(paths.includes("/opt/tugantry/pi/skills/markitdown/SKILL.md"));
  assert.ok(paths.includes("/opt/tugantry/pi/skills/scheduled-task/SKILL.md"));
  assert.ok(disabledSkillPaths("litellm", "deepseek-flash", ["scheduled-task"]).includes("/opt/tugantry/pi/skills/scheduled-task/SKILL.md"));
});

// Help coverage spans repository components, so keep this check out of the
// frontend-only Docker context. Packaged runtimes also omit frontend sources;
// like the packaging checks above, this assertion runs against the full repo.
test("platform Skill catalog is fully covered by help and examples", async (t) => {
  const helpURL = new URL("../../frontend/app/help-content.mjs", import.meta.url);
  if (!existsSync(helpURL)) {
    t.skip("cross-component help coverage is checked in the source repository");
    return;
  }
  const { skillHelp } = await import(helpURL.href);
  const { skillExamples } = await import("../../frontend/app/skill-examples.mjs");
  const catalog = JSON.parse(readFileSync(new URL("../skill-catalog.json", import.meta.url), "utf8"));
  const ids = catalog.map(skill => skill.id).sort();
  assert.deepEqual(skillHelp.map(skill => skill.id).sort(), ids);
  assert.deepEqual(Object.keys(skillExamples).sort(), ids);
});

test("SCM skill disable policy disables scm-git across runtimes", () => {
  assert.deepEqual(normalizeDisabledSkills(["scm-git"]), ["scm-git"]);
  assert.throws(() => normalizeDisabledSkills(["bbt2-git"]), /invalid_skill_policy/);
  for (const engine of ["pi", "codex"]) {
    const skills = installedSkillCatalog("litellm", "deepseek-flash", engine);
    assert.equal(skills.filter(s => s.id === "scm-git").length, 1);
    assert.ok(disabledSkillPaths("litellm", "deepseek-flash", ["scm-git"], engine).includes("/opt/tugantry/pi/skills/scm-git/SKILL.md"));
  }
});
