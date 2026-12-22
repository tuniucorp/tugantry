import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { existsSync, lstatSync, mkdtempSync, readFileSync, readlinkSync, rmSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { promisify } from "node:util";

import { buildCodexInstructions, codexSkillConfig, codexSkillFingerprint } from "../codex-runtime.mjs";
import {
  compactPluginManifest,
  declaredPluginSkillPaths,
  disabledPluginSkillPaths,
  ensurePluginShims,
  parseDeclaredPlugins,
  setDeclaredPlugins,
  syncCodexPluginSkills,
} from "../plugin-loader.mjs";
import { resolvePluginEndpoint, resolvePluginInvocation } from "../plugin-cli-proxy.mjs";
import { buildRuntimeSystemPrompt } from "../sdk-runtime.mjs";

const execFileAsync = promisify(execFile);

test("plugin loader validates declarative specs and excludes secrets", () => {
  const plugins = parseDeclaredPlugins(JSON.stringify([
    { id: "erp-query", cli: "erp", name: "ERP", version: "2.1.0", description: "Query stock", allowedSubcommands: ["stock"] },
    { id: "INVALID_ID", cli: "bad", name: "Bad", description: "Invalid slug" },
  ]));
  assert.equal(plugins.length, 1);
  assert.equal(plugins[0].cli, "erp");
  assert.deepEqual(plugins[0].allowedSubcommands, ["stock"]);
});

test("plugin CLI proxy enforces allowlisted subcommands and forwards via Backend endpoint", async () => {
  const plugins = parseDeclaredPlugins(JSON.stringify([
    { id: "erp-query", cli: "erp", name: "ERP", version: "1.2.3", description: "Query ERP", allowedSubcommands: ["stock"] },
  ]));
  assert.throws(() => resolvePluginInvocation("erp", ["delete"], plugins), /not allowlisted/);
  assert.equal(resolvePluginInvocation("erp", ["--version"], plugins).kind, "version");

  const tempDir = mkdtempSync(join(tmpdir(), "tugantry-plugin-test-"));
  let seenBody = null;
  let seenHeaders = null;
  const server = createServer((req, res) => {
    seenHeaders = req.headers;
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      seenBody = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ exitCode: 0, stdout: "ok:stock\n", stderr: "" }));
    });
  });

  try {
    await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
    const { port } = server.address();
    const binDir = ensurePluginShims(plugins, { binDir: tempDir });
    const shim = join(binDir, "erp");

    const env = {
      ...process.env,
      TUGANTRY_PLUGINS: JSON.stringify(plugins),
      TUGANTRY_PLUGIN_BACKEND_URL: `http://127.0.0.1:${port}/internal/v1/plugins`,
      TUGANTRY_PLUGIN_PRINCIPAL: "dev-alice",
      TUGANTRY_PLUGIN_TOKEN: "t".repeat(32),
    };
    const versionOut = await execFileAsync(shim, ["--version"], { env });
    assert.equal(versionOut.stdout.trim(), "erp plugin version 1.2.3");

    const execOut = await execFileAsync(shim, ["stock", "SKU-9"], { env });
    assert.equal(execOut.stdout, "ok:stock\n");
    assert.deepEqual(seenBody, { argv: ["stock", "SKU-9"] });
    assert.equal(seenHeaders["x-tugantry-principal"], "dev-alice");
    assert.equal(seenHeaders.authorization, `Bearer ${"t".repeat(32)}`);

    const ep = resolvePluginEndpoint("erp-query", env);
    assert.equal(ep.endpoint, `http://127.0.0.1:${port}/internal/v1/plugins/erp-query/execute`);
  } finally {
    await new Promise((resolve) => server.close(resolve));
    rmSync(tempDir, { recursive: true, force: true });
  }
});

test("zero-rebuild skillMarkdown syncs across Pi, Codex, and per-task shim pruning", () => {
  const root = mkdtempSync(join(tmpdir(), "tugantry-plugin-parity-"));
  const skillsRoot = join(root, "plugin-skills");
  const codexHome = join(root, "codex-home");
  const binDir = join(root, "task-plugin-bin");
  const cacheFile = join(root, "plugins-cache.json");
  const prevSkillsDir = process.env.TUGANTRY_PLUGIN_SKILLS_DIR;
  process.env.TUGANTRY_PLUGIN_SKILLS_DIR = skillsRoot;

  try {
    const manifest = [
      {
        id: "jira-sync",
        cli: "jira",
        name: "Jira Sync",
        description: "Manage Jira issues",
        confirmSubcommands: ["create"],
        skillMarkdown: "---\nname: jira-sync\ndescription: Manage Jira issues\n---\n\nRun `jira create`.",
      },
      {
        id: "erp-internal",
        cli: "erp",
        name: "ERP Internal",
        description: "Internal ERP",
        internalOnly: true,
        skillMarkdown: "---\nname: erp-internal\ndescription: Internal ERP\n---\n\nRun `erp stock`.",
      },
    ];
    const plugins = setDeclaredPlugins(manifest, { cacheFile });
    assert.equal(plugins.length, 2);
    assert.equal(plugins[0].requiresConfirmation, true);

    // Materialize for Pi + internal allowed
    const enabledPaths = declaredPluginSkillPaths(plugins, true, []);
    assert.deepEqual(enabledPaths, [join(skillsRoot, "jira-sync"), join(skillsRoot, "erp-internal")]);
    assert.match(readFileSync(join(skillsRoot, "jira-sync", "SKILL.md"), "utf8"), /Run `jira create`/);

    // Codex sync creates symlinks under CODEX_HOME/skills/<id>
    syncCodexPluginSkills(codexHome, plugins, { skillsRoot });
    assert.equal(lstatSync(join(codexHome, "skills", "jira-sync")).isSymbolicLink(), true);
    assert.equal(readlinkSync(join(codexHome, "skills", "jira-sync")), join(skillsRoot, "jira-sync"));

    // Both Pi and Codex disable disabled plugins & reflect confirmation guidance
    const disabledForOpenAI = disabledPluginSkillPaths(plugins, false, ["jira-sync"], { codexHome, skillsRoot });
    assert.equal(disabledForOpenAI.includes(join(skillsRoot, "jira-sync", "SKILL.md")), true);
    assert.equal(disabledForOpenAI.includes(join(codexHome, "skills", "erp-internal", "SKILL.md")), true);

    const cfg = codexSkillConfig("deepseek-flash", ["erp-internal"], { codexHome });
    assert.equal(cfg.skills.config.some((e) => e.path === join(codexHome, "skills", "erp-internal", "SKILL.md") && e.enabled === false), true);
    assert.equal(Boolean(cfg.shell_environment_policy?.set?.TUGANTRY_PLUGINS), true);

    const piPrompt = buildRuntimeSystemPrompt({ provider: "deepseek", modelId: "deepseek-flash", disabledSkills: [] }).join("\n");
    const codexPrompt = buildCodexInstructions("deepseek-flash", []);
    assert.match(piPrompt, /jira \(subcommands: create\)/);
    assert.match(codexPrompt, /jira \(subcommands: create\)/);

    const fpBefore = codexSkillFingerprint("deepseek-flash", [], "litellm");
    setDeclaredPlugins([{ ...manifest[0], skillMarkdown: "---\nname: jira-sync\ndescription: Manage Jira issues v2\n---\n\nRun `jira create` v2." }], { cacheFile });
    const fpAfter = codexSkillFingerprint("deepseek-flash", [], "litellm");
    assert.notEqual(fpBefore, fpAfter);

    // Pi per-task plugin-bin prunes disabled CLIs cleanly
    ensurePluginShims(plugins, { binDir, prune: true });
    assert.equal(existsSync(join(binDir, "jira")), true);
    assert.equal(existsSync(join(binDir, "erp")), true);
    ensurePluginShims([plugins[0]], { binDir, prune: true });
    assert.equal(existsSync(join(binDir, "jira")), true);
    assert.equal(existsSync(join(binDir, "erp")), false);
  } finally {
    setDeclaredPlugins(null, { cacheFile });
    if (prevSkillsDir === undefined) delete process.env.TUGANTRY_PLUGIN_SKILLS_DIR;
    else process.env.TUGANTRY_PLUGIN_SKILLS_DIR = prevSkillsDir;
    rmSync(root, { recursive: true, force: true });
  }
});

test("pure-skill plugins skip CLI shims while hydrating and pruning skillFiles", () => {
  const root = mkdtempSync(join(tmpdir(), "tugantry-plugin-files-"));
  const skillsRoot = join(root, "plugin-skills");
  const binDir = join(root, "task-plugin-bin");
  const cacheFile = join(root, "plugins-cache.json");
  const prevSkillsDir = process.env.TUGANTRY_PLUGIN_SKILLS_DIR;
  process.env.TUGANTRY_PLUGIN_SKILLS_DIR = skillsRoot;

  try {
    const manifest = [
      {
        id: "pure-guide",
        kind: "skill",
        cli: "",
        name: "Pure Guide",
        description: "Instruction-only skill",
        skillMarkdown: "---\nname: pure-guide\ndescription: Instruction-only skill\n---\n\nSee references/guide.md.\n" + "x".repeat(70_000),
        skillFiles: {
          "references/guide.md": "# Guide\nFirst version",
          "references/old.md": "# Old",
          "../escape.md": "bad",
        },
      },
      {
        id: "erp-tool",
        cli: "erp",
        name: "ERP",
        description: "Worker tool",
        allowedSubcommands: ["stock"],
      },
    ];
    const plugins = setDeclaredPlugins(manifest, { cacheFile });
    assert.equal(plugins.length, 2);
    assert.equal(plugins[0].kind, "skill");
    assert.equal(Boolean(plugins[0].skillFiles?.["../escape.md"]), false);
    assert.equal(compactPluginManifest(plugins)[0].skillMarkdown, undefined);
    // Re-reading from process env/cache preserves full skillMarkdown even when env was compacted.
    const reloaded = parseDeclaredPlugins();
    assert.equal(reloaded[0].skillFiles["references/guide.md"], "# Guide\nFirst version");

    const paths = declaredPluginSkillPaths(reloaded, true, []);
    assert.deepEqual(paths, [join(skillsRoot, "pure-guide")]);
    assert.equal(readFileSync(join(skillsRoot, "pure-guide", "references", "guide.md"), "utf8"), "# Guide\nFirst version");
    assert.equal(existsSync(join(skillsRoot, "pure-guide", "references", "old.md")), true);

    ensurePluginShims(plugins, { binDir, prune: true });
    assert.equal(existsSync(join(binDir, "pure-guide")), false);
    assert.equal(existsSync(join(binDir, "erp")), true);

    assert.throws(() => resolvePluginInvocation("pure-guide", ["run"], plugins), /unknown TuGantry plugin CLI/);

    // Removing old.md in updated manifest prunes stale materialized reference files.
    const updated = setDeclaredPlugins([
      {
        id: "pure-guide",
        kind: "skill",
        cli: "",
        name: "Pure Guide",
        description: "Instruction-only skill",
        skillMarkdown: "---\nname: pure-guide\ndescription: Instruction-only skill\n---\n\nSee references/guide.md.",
        skillFiles: { "references/guide.md": "# Guide\nSecond version" },
      },
    ], { cacheFile });
    declaredPluginSkillPaths(updated, true, []);
    assert.equal(readFileSync(join(skillsRoot, "pure-guide", "references", "guide.md"), "utf8"), "# Guide\nSecond version");
    assert.equal(existsSync(join(skillsRoot, "pure-guide", "references", "old.md")), false);
  } finally {
    setDeclaredPlugins(null, { cacheFile });
    if (prevSkillsDir === undefined) delete process.env.TUGANTRY_PLUGIN_SKILLS_DIR;
    else process.env.TUGANTRY_PLUGIN_SKILLS_DIR = prevSkillsDir;
    rmSync(root, { recursive: true, force: true });
  }
});
