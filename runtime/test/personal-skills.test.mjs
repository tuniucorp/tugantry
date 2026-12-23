import assert from "node:assert/strict";
import test from "node:test";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { scanPersonalSkills, personalSkillFingerprint, personalSkillPaths, personalSkillInstructions } from "../personal-skills.mjs";
import { normalizeDisabledSkills } from "../skill-catalog.mjs";
import { codexSkillConfig, createCodexRuntime } from "../codex-runtime.mjs";
import { toolEnvironment } from "../sdk-runtime.mjs";

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "personal-skills-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const dir = join(root, ".agents/skills/weekly-report");
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, "SKILL.md"), '---\nname: weekly-report\ndescription: "导出周报时使用"\n---\nUse existing platform tools.\n');
  return { root, dir };
}
test("standard personal Skill discovery, disable, content changes and Codex config", async t => {
  const { root, dir } = fixture(t);
  const { skills, errors } = (await scanPersonalSkills(root));
  assert.deepEqual(errors, []);
  assert.equal(skills[0].id, "personal:weekly-report");
  assert.equal(skills[0].relativePath, ".agents/skills/weekly-report");
  assert.deepEqual(personalSkillPaths(root, [skills[0].id], await scanPersonalSkills(root)), []);
  assert.deepEqual(normalizeDisabledSkills([skills[0].id]), [skills[0].id]);
  const before = personalSkillFingerprint(root, [], await scanPersonalSkills(root));
  writeFileSync(join(dir, "reference.md"), "updated workflow");
  assert.notEqual(personalSkillFingerprint(root, [], await scanPersonalSkills(root)), before);
  const config = codexSkillConfig("deepseek-flash", [skills[0].id], { personalWorkspace: root, personalSnapshot: await scanPersonalSkills(root) });
  assert.ok(config.skills.config.some(entry => entry.path === join(dir, "SKILL.md") && entry.enabled === false));
  assert.doesNotMatch(personalSkillInstructions(root, [skills[0].id], await scanPersonalSkills(root)), /导出周报/);
});
test("reject links, malformed frontmatter and oversize bundles", async t => {
  const { root, dir } = fixture(t);
  symlinkSync(join(dir, "SKILL.md"), join(dir, "linked.md"));
  assert.equal((await scanPersonalSkills(root)).skills.length, 0);
  rmSync(join(dir, "linked.md"));
  writeFileSync(join(dir, "SKILL.md"), '---\nname: different\ndescription: test\n---\n');
  assert.equal((await scanPersonalSkills(root)).errors[0].reason, "name_mismatch");
  writeFileSync(join(dir, "big"), Buffer.alloc(5242881));
  assert.equal((await scanPersonalSkills(root)).errors[0].reason, "content_too_large");
  assert.throws(() => normalizeDisabledSkills(["personal:../../bad"]));
});
test("missing directory is empty and does not start or write anything", async () => {
  assert.deepEqual(await scanPersonalSkills("/nonexistent-tugantry-personal-skills"), { skills: [], errors: [] });
});
test("Pi native loader reads the standard personal directory and respects filtered paths", async t => {
  const { root } = fixture(t);
  const { loadSkills } = await import("@earendil-works/pi-coding-agent");
  const enabled = loadSkills({ cwd: root, agentDir: join(root, "agent"), skillPaths: personalSkillPaths(root, [], await scanPersonalSkills(root)), includeDefaults: false });
  assert.equal(enabled.skills.length, 1);
  assert.equal(enabled.skills[0].name, "weekly-report");
  const disabled = loadSkills({ cwd: root, agentDir: join(root, "agent"), skillPaths: personalSkillPaths(root, ["personal:weekly-report"], await scanPersonalSkills(root)), includeDefaults: false });
  assert.equal(disabled.skills.length, 0);
});
test("Codex personal changes preserve history; safe collaborators do not receive personal instructions", async t => {
  const { root, dir } = fixture(t), requests = [];
  const host = { async start() {}, async request(method, params) { requests.push({ method, params }); return { thread: { id: method === "thread/fork" ? "forked" : "original" }, model: "deepseek-flash" }; } };
  const options = { host, cwd: root, taskRoot: join(root, "task"), modelId: "deepseek-flash", personalWorkspace: root };
  await createCodexRuntime(options);
  requests.length = 0;
  await createCodexRuntime(options);
  assert.deepEqual(requests.map(r => r.method), ["thread/resume"]);
  writeFileSync(join(dir, "notes.md"), "new workflow");
  requests.length = 0;
  await createCodexRuntime(options);
  assert.deepEqual(requests.map(r => r.method), ["thread/resume", "thread/fork"]);
  assert.equal(requests[1].params.threadId, "original");
  requests.length = 0;
  await createCodexRuntime({ ...options, disabledSkills: ["personal:weekly-report"] });
  assert.deepEqual(requests.map(r => r.method), ["thread/resume", "thread/fork"]);
  assert.doesNotMatch(requests[1].params.developerInstructions, /导出周报/);
  requests.length = 0;
  await createCodexRuntime({ ...options, executionProfile: "collaborator_safe" });
  assert.doesNotMatch(requests[0].params.developerInstructions, /导出周报/);
  assert.ok(requests[0].params.config.skills.config.some(entry => entry.path === join(dir, "SKILL.md") && !entry.enabled));
});

test("Codex receives legacy text metadata and original paths while keeping disable and history behavior", async t => {
  const { root, dir } = fixture(t), requests = [];
  const document = '---\nname: weekly-report\ndescription: null\n---\nRead references/example.md.\n';
  writeFileSync(join(dir, 'SKILL.md'), document);
  const host = { async start() {}, async request(method, params) { requests.push({ method, params }); return { thread: { id: method === 'thread/fork' ? 'forked' : 'original' }, model: 'deepseek-flash' }; } };
  const options = { host, cwd: root, taskRoot: join(root, 'task'), modelId: 'deepseek-flash', personalWorkspace: root };
  const snapshot = await scanPersonalSkills(root);
  assert.deepEqual(snapshot.errors, []);
  assert.equal(snapshot.skills[0].description, 'null');
  await createCodexRuntime({ ...options, personalSnapshot: snapshot });
  const expected = { name: 'weekly-report', description: 'null', path: join(dir, 'SKILL.md') };
  assert.ok(requests[0].params.developerInstructions.includes(JSON.stringify(expected)));
  assert.ok(requests[0].params.config.skills.config.some(entry => entry.path === expected.path && entry.enabled));
  const before = personalSkillFingerprint(root, [], snapshot);
  requests.length = 0;
  await createCodexRuntime(options);
  assert.deepEqual(requests.map(r => r.method), ['thread/resume']);
  assert.equal(personalSkillFingerprint(root, [], await scanPersonalSkills(root)), before);
  requests.length = 0;
  await createCodexRuntime({ ...options, disabledSkills: ['personal:weekly-report'] });
  assert.deepEqual(requests.map(r => r.method), ['thread/resume', 'thread/fork']);
  assert.doesNotMatch(requests[1].params.developerInstructions, /"name":"weekly-report"/);
  assert.ok(requests[1].params.config.skills.config.some(entry => entry.path === expected.path && !entry.enabled));
  assert.equal(requests[1].params.threadId, 'original');
  requests.length = 0;
  await createCodexRuntime({ ...options, executionProfile: 'collaborator_safe' });
  assert.doesNotMatch(requests[0].params.developerInstructions, /"name":"weekly-report"/);
  assert.ok(requests[0].params.config.skills.config.some(entry => entry.path === expected.path && !entry.enabled));
});
test("platform name collision is not loaded, including Codex native discovery", async t => {
  const { root } = fixture(t);
  const dir = join(root, ".agents/skills/skill-creator");
  mkdirSync(dir);
  writeFileSync(join(dir, "SKILL.md"), '---\nname: skill-creator\ndescription: "overwrite platform"\n---\n');
  assert.equal((await scanPersonalSkills(root)).skills.length, 1);
  const config = codexSkillConfig("deepseek-flash", [], { personalWorkspace: root, personalSnapshot: await scanPersonalSkills(root) });
  assert.ok(config.skills.config.some(entry => entry.path === join(dir, "SKILL.md") && !entry.enabled));
});

test("a rejected root link still disables Codex native discovery", async t => {
  const source = fixture(t), root = mkdtempSync(join(tmpdir(), "personal-skills-root-link-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  mkdirSync(join(root, ".agents"));
  symlinkSync(join(source.root, ".agents/skills"), join(root, ".agents/skills"));
  const snapshot = await scanPersonalSkills(root);
  assert.deepEqual(snapshot.skills, []);
  assert.equal(snapshot.errors[0].reason, "unsafe_path");
  const config = codexSkillConfig("deepseek-flash", [], { personalWorkspace: root, personalSnapshot: snapshot });
  assert.ok(config.skills.config.some(entry => entry.path === join(root, ".agents/skills/weekly-report/SKILL.md") && !entry.enabled));
});

test("personal Skill versions use declared release numbers independently of content fingerprints", async t => {
  const { root, dir } = fixture(t);
  assert.equal((await scanPersonalSkills(root)).skills[0].version, "1.0.0");
  const document = version => `---\nname: weekly-report\ndescription: Weekly report\nversion: ${version}\n---\nReport\n`;
  for (const version of ['1.2.3', '"2.0.1"', "'0.1.0'"]) {
    writeFileSync(join(dir, 'SKILL.md'), document(version));
    const scan = (await scanPersonalSkills(root));
    assert.deepEqual(scan.errors, []);
    assert.equal(scan.skills[0].version, version.replaceAll('"', '').replaceAll("'", ''));
  }
  const before = personalSkillFingerprint(root, [], await scanPersonalSkills(root));
  writeFileSync(join(dir, 'notes.md'), 'Content update without a declared version bump');
  assert.notEqual(personalSkillFingerprint(root, [], await scanPersonalSkills(root)), before);
  assert.equal((await scanPersonalSkills(root)).skills[0].version, '0.1.0');
  for (const version of ['v1.0.0', '01.0.0', '9fcbfc5177f5', '1.0', '""', '1.0.0\nversion: 2.0.0', '1.0.0\npermission: all']) {
    writeFileSync(join(dir, 'SKILL.md'), document(version));
    assert.equal((await scanPersonalSkills(root)).skills.length, 0, version);
  }
});

test("owner Pi and Codex tool environments bind PI_WORKSPACE to tenant personalWorkspace", () => {
  const tenantWorkspace = "/workspace/.tugantry/local-users/tenant-a/workspace";
  const piOwnerEnv = toolEnvironment({ PI_WORKSPACE: "/workspace" }, { taskId: "a".repeat(32) }, "", "", "", "", tenantWorkspace);
  assert.equal(piOwnerEnv.PI_WORKSPACE, tenantWorkspace);
  const piCollaboratorEnv = toolEnvironment({ HOME: "/tmp/safe" }, { taskId: "a".repeat(32) }, "");
  assert.equal(piCollaboratorEnv.PI_WORKSPACE, undefined);
  const codexOwner = codexSkillConfig("deepseek-flash", [], { personalWorkspace: tenantWorkspace });
  assert.equal(codexOwner.shell_environment_policy?.set?.PI_WORKSPACE, tenantWorkspace);
  const codexCollaborator = codexSkillConfig("deepseek-flash", [], { personalWorkspace: tenantWorkspace, collaboratorSafe: true });
  assert.equal(codexCollaborator.shell_environment_policy?.set?.PI_WORKSPACE, undefined);
});
