import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { resolveCollaboratorSandbox } from "../collaborator-policy.mjs";
import { scanPersonalSkills, personalSkillInstructions } from "../personal-skills.mjs";
import { buildRuntimeSystemPrompt, createSDKRuntime } from "../sdk-runtime.mjs";

const personalDescription = "TUGANTRY_PERSONAL_SKILL_INIT_TEST";

function fixture(t) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "tugantry-sdk-init-")));
  const runtimes = new Set();
  t.after(() => {
    for (const runtime of runtimes) runtime.dispose();
    rmSync(root, { recursive: true, force: true });
  });
  t.mock.timers.enable({ apis: ["Date"], now: Date.UTC(2026, 8, 7, 4) });
  const fetch = t.mock.method(globalThis, "fetch", () => {
    throw new Error("SDK initialization must not call the model or other network services");
  });
  t.after(() => assert.equal(fetch.mock.callCount(), 0));
  const options = {
    cwd: join(root, "task"),
    sessionDir: join(root, "sessions"),
    agentDir: join(root, "agent"),
    personalWorkspace: root,
    provider: "litellm",
    modelId: "deepseek-flash",
    modelAPIKey: "sdk-init-test-not-a-real-key",
    liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  };
  return {
    root,
    options,
    async create(overrides = {}) {
      const runtime = await createSDKRuntime({ ...options, ...overrides });
      runtimes.add(runtime);
      return runtime;
    },
    close(runtime) {
      runtime.dispose();
      runtimes.delete(runtime);
    },
  };
}

function writeSkill(root, description = personalDescription) {
  const directory = join(root, ".agents", "skills", "weekly-report");
  mkdirSync(directory, { recursive: true });
  const file = join(directory, "SKILL.md");
  writeFileSync(file, `---\nname: weekly-report\ndescription: ${description}\n---\nUse existing platform tools.\n`);
  return file;
}

async function assertOwnerPrompt(session, options) {
  const expected = [
    ...buildRuntimeSystemPrompt(options),
    personalSkillInstructions(options.personalWorkspace, options.disabledSkills, await scanPersonalSkills(options.personalWorkspace)),
  ];
  assert.deepEqual(session.resourceLoader.getAppendSystemPrompt(), expected);
  for (const section of expected) assert.ok(session.systemPrompt.includes(section));
}

test("Pi initializes without personal Skills and preserves platform prompts and owner tools", async t => {
  const f = fixture(t);
  const { session } = await f.create();
  await assertOwnerPrompt(session, f.options);
  for (const name of ["read", "bash", "edit", "write"]) {
    assert.ok(session.getActiveToolNames().includes(name), `owner tool ${name} is missing`);
  }
  assert.equal(session.model.id, f.options.modelId);
  assert.equal(session.model.api, "openai-responses");
  assert.equal(session.thinkingLevel, "high");
  assert.deepEqual(session.messages, []);
});

for (const enabled of [true, false]) {
  test(`Pi initialization respects ${enabled ? "enabled" : "disabled"} personal Skills`, async t => {
    const f = fixture(t);
    const skillFile = writeSkill(f.root);
    const options = { ...f.options, disabledSkills: enabled ? [] : ["personal:weekly-report", "dws"] };
    const { session } = await f.create(options);
    await assertOwnerPrompt(session, options);
    assert.equal(session.resourceLoader.getSkills().skills.some(skill => skill.filePath === skillFile), enabled);
    assert.equal(session.systemPrompt.includes(personalDescription), enabled);
    if (!enabled) {
      assert.ok(!session.resourceLoader.getSkills().skills.some(skill => skill.name === "dws"));
      assert.match(session.systemPrompt, /must not be used unless the employee enables them again/);
    }
  });
}

test("Pi loads legacy scalar fields from the validated snapshot without changing original files", async t => {
  const f = fixture(t);
  const cases = [['numeric-description', '123'], ['boolean-description', 'true'], ['null-description', 'null'], ['literal-description', '- report'], ['123', 'Old Skill'], ['null', 'Old Skill']];
  const originals = new Map();
  for (const [name, description] of cases) {
    const directory = join(f.root, '.agents', 'skills', name);
    mkdirSync(join(directory, 'references'), { recursive: true });
    const document = `---\nname: ${name}\ndescription: ${description}\n---\nRead references/example.md.\n`;
    writeFileSync(join(directory, 'SKILL.md'), document);
    writeFileSync(join(directory, 'references/example.md'), 'Original reference');
    originals.set(join(directory, 'SKILL.md'), document);
  }
  const snapshot = await scanPersonalSkills(f.root);
  assert.deepEqual(snapshot.errors, []);
  const runtime = await f.create({ personalSnapshot: snapshot });
  const { session } = runtime;
  const { skills, diagnostics } = session.resourceLoader.getSkills();
  for (const [name, description] of cases) {
    const directory = join(f.root, '.agents', 'skills', name), path = join(directory, 'SKILL.md');
    const skill = skills.find(skill => skill.filePath === path);
    assert.ok(skill, `legacy Skill ${name} must be registered with Pi`);
    assert.equal(skill.name, name);
    assert.equal(skill.description, description);
    assert.equal(skill.baseDir, directory);
    assert.equal(skill.disableModelInvocation, false);
    assert.equal(readFileSync(path, 'utf8'), originals.get(path));
    assert.equal(readFileSync(join(skill.baseDir, 'references/example.md'), 'utf8'), 'Original reference');
    assert.ok(!diagnostics.some(diagnostic => diagnostic.path === path));
  }
  await assertOwnerPrompt(session, f.options);
  f.close(runtime);
  const disabled = await f.create({ disabledSkills: cases.map(([name]) => `personal:${name}`) });
  assert.ok(!disabled.session.resourceLoader.getSkills().skills.some(skill => originals.has(skill.filePath)));
});

test("Pi initialization does not enable default workspace Skill discovery", async t => {
  const f = fixture(t);
  const directory = join(f.options.cwd, ".pi", "skills", "hidden-default");
  mkdirSync(directory, { recursive: true });
  writeFileSync(join(directory, "SKILL.md"), "---\nname: hidden-default\ndescription: TUGANTRY_DEFAULT_SKILL_MUST_STAY_DISABLED\n---\nNot an explicit Skill.\n");
  const { session } = await f.create();
  await assertOwnerPrompt(session, f.options);
  assert.ok(!session.resourceLoader.getSkills().skills.some(skill => skill.name === "hidden-default"));
  assert.doesNotMatch(session.systemPrompt, /TUGANTRY_DEFAULT_SKILL_MUST_STAY_DISABLED/);
});

test("Pi collaborator initialization excludes personal Skills, owner context and owner tools", async t => {
  const f = fixture(t);
  writeSkill(f.root);
  mkdirSync(f.options.cwd, { recursive: true });
  writeFileSync(join(f.options.cwd, "AGENTS.md"), "TUGANTRY_OWNER_CONTEXT_MUST_STAY_PRIVATE\n");
  // Local test hosts may not have the Linux helper; never enable this fallback in production.
  const collaboratorSandbox = await resolveCollaboratorSandbox({ allowChatOnlyFallback: true });
  const { session } = await f.create({ executionProfile: "collaborator_safe", collaboratorChatOnlyFallback: true });
  assert.deepEqual(session.resourceLoader.getAppendSystemPrompt(), buildRuntimeSystemPrompt({
    ...f.options, executionProfile: "collaborator_safe", collaboratorSandbox,
  }));
  assert.deepEqual(session.resourceLoader.getSkills().skills, []);
  assert.deepEqual(session.getActiveToolNames(), collaboratorSandbox === "shell" ? ["bash"] : []);
  assert.doesNotMatch(session.systemPrompt, /TUGANTRY_PERSONAL_SKILL_INIT_TEST|Personal Skills are|TUGANTRY_OWNER_CONTEXT_MUST_STAY_PRIVATE/);
  assert.doesNotMatch(session.systemPrompt, /shared-workbenches|Workbench file collaboration/);
  assert.match(session.systemPrompt, /No owner-authenticated or side-effecting platform skill is available/);
});

test("Pi reloads personal Skill changes without replacing or clearing persisted history", async t => {
  const f = fixture(t);
  const initial = await f.create();
  const messages = [
    { role: "user", content: "SDK initialization history fixture", timestamp: Date.now() },
    {
      role: "assistant", content: [{ type: "text", text: "Saved before the Skill change" }],
      api: "openai-responses", provider: f.options.provider, model: f.options.modelId,
      usage: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, totalTokens: 0,
        cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } },
      stopReason: "stop", timestamp: Date.now(),
    },
  ];
  // An assistant entry makes the real SDK flush the initial session to disk.
  for (const message of messages) initial.session.sessionManager.appendMessage(message);
  const sessionID = initial.session.sessionManager.getSessionId();
  const sessionFile = initial.session.sessionManager.getSessionFile();
  const savedHistory = readFileSync(sessionFile, "utf8");
  const schemaFile = join(f.options.sessionDir, ".tugantry-session-schema");
  const schema = readFileSync(schemaFile, "utf8");
  assert.ok(savedHistory.includes("Saved before the Skill change"));
  f.close(initial);

  const stages = [
    { name: "unchanged", description: "", disabledSkills: [] },
    { name: "installed", description: personalDescription, disabledSkills: [] },
    { name: "legacy numeric text", description: "123", disabledSkills: [] },
    { name: "legacy boolean text", description: "true", disabledSkills: [] },
    { name: "legacy null text", description: "null", disabledSkills: [] },
    { name: "legacy disabled", description: "null", disabledSkills: ["personal:weekly-report"] },
    { name: "disabled", description: personalDescription, disabledSkills: ["personal:weekly-report"] },
    { name: "updated and re-enabled", description: `${personalDescription}_UPDATED`, disabledSkills: [] },
  ];
  for (const stage of stages) {
    if (stage.description) writeSkill(f.root, stage.description);
    const options = { ...f.options, disabledSkills: stage.disabledSkills };
    const runtime = await f.create(options);
    const { session } = runtime;
    assert.equal(session.sessionManager.getSessionId(), sessionID, stage.name);
    assert.equal(session.sessionManager.getSessionFile(), sessionFile, stage.name);
    assert.deepEqual(session.messages, messages, stage.name);
    assert.ok(readFileSync(sessionFile, "utf8").startsWith(savedHistory), stage.name);
    assert.equal(readFileSync(schemaFile, "utf8"), schema, stage.name);
    await assertOwnerPrompt(session, options);
    const enabled = Boolean(stage.description) && stage.disabledSkills.length === 0;
    assert.equal(session.resourceLoader.getSkills().skills.some(skill => skill.name === "weekly-report"), enabled, stage.name);
    assert.equal(session.systemPrompt.includes(personalDescription), enabled && stage.description.includes(personalDescription), stage.name);
    if (enabled) assert.equal(session.resourceLoader.getSkills().skills.find(skill => skill.name === "weekly-report").description, stage.description, stage.name);
    if (enabled) assert.ok(session.systemPrompt.includes(stage.description), stage.name);
    f.close(runtime);
  }
});
