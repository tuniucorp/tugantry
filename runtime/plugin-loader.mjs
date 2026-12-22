import { mkdirSync, chmodSync, existsSync, readdirSync, readFileSync, readlinkSync, rmSync, symlinkSync, lstatSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, isAbsolute, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const VALID_SLUG = /^[a-z][a-z0-9-]{1,47}$/;
const DEFAULT_PLUGIN_SKILLS_DIR = "/tmp/tugantry-plugin-skills";
const DEFAULT_PLUGIN_CACHE_FILE = "/tmp/tugantry-plugins-runtime.json";
const MAX_ENV_MANIFEST_BYTES = 64 * 1024;
let syncedPlugins = null;
let syncedEnvString = null;

function runtimeCachePath(options = {}) {
  return options.cacheFile || process.env.TUGANTRY_PLUGINS_CACHE_FILE || DEFAULT_PLUGIN_CACHE_FILE;
}

export function compactPluginManifest(plugins = []) {
  return (Array.isArray(plugins) ? plugins : []).map(({ skillMarkdown: _sm, skillFiles: _sf, ...rest }) => rest);
}

export function setDeclaredPlugins(plugins, options = {}) {
  if (plugins == null) {
    syncedPlugins = null;
    syncedEnvString = null;
    if (options.clearEnv !== false) delete process.env.TUGANTRY_PLUGINS;
    const cacheFile = runtimeCachePath(options);
    if (options.persist !== false && existsSync(cacheFile)) {
      try { rmSync(cacheFile, { force: true }); } catch {}
    }
    return [];
  }
  const serialized = typeof plugins === "string" ? plugins : JSON.stringify(plugins);
  const normalized = parseDeclaredPlugins(serialized);
  syncedPlugins = normalized;
  const normalizedJSON = JSON.stringify(normalized);
  const envJSON = Buffer.byteLength(normalizedJSON, "utf8") <= MAX_ENV_MANIFEST_BYTES
    ? normalizedJSON
    : JSON.stringify(compactPluginManifest(normalized));
  syncedEnvString = envJSON;
  process.env.TUGANTRY_PLUGINS = envJSON;
  if (options.persist !== false) {
    const cacheFile = runtimeCachePath(options);
    try {
      mkdirSync(dirname(cacheFile), { recursive: true, mode: 0o755 });
      writeFileSync(cacheFile, normalizedJSON, { mode: 0o644 });
    } catch {}
  }
  return normalized;
}

export function parseDeclaredPlugins(raw) {
  let source = raw;
  if (source === undefined) {
    const envRaw = String(process.env.TUGANTRY_PLUGINS || "").trim();
    if (syncedPlugins !== null && syncedEnvString !== null && envRaw === syncedEnvString) {
      return syncedPlugins;
    }
    const cacheFile = runtimeCachePath();
    if (existsSync(cacheFile)) {
      let cacheRaw = "";
      try { cacheRaw = readFileSync(cacheFile, "utf8"); } catch {}
      if (!envRaw) {
        source = cacheRaw;
      } else {
        const envParsed = parseDeclaredPlugins(envRaw);
        const cacheParsed = parseDeclaredPlugins(cacheRaw);
        const sameIDs = cacheParsed.length > 0 && cacheParsed.length === envParsed.length &&
          cacheParsed.every((p, idx) => p.id === envParsed[idx].id);
        const envMissingContent = envParsed.some((p) => !p.skillMarkdown && !p.skillFiles);
        const cacheHasContent = cacheParsed.some((p) => Boolean(p.skillMarkdown) || Boolean(p.skillFiles));
        if (sameIDs && envMissingContent && cacheHasContent) {
          return cacheParsed;
        }
        return envParsed;
      }
    } else if (envRaw) {
      source = envRaw;
    } else if (syncedPlugins !== null) {
      return syncedPlugins;
    } else {
      source = "";
    }
  }
  const trimmed = String(source || "").trim();
  if (!trimmed) return [];
  let parsed;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return [];
  }
  if (!Array.isArray(parsed)) return [];
  const seenIDs = new Set();
  const seenCLIs = new Set();
  const result = [];
  for (const item of parsed) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const id = typeof item.id === "string" ? item.id.trim() : "";
    const kind = item.kind === "skill" ? "skill" : "worker";
    const rawCLI = typeof item.cli === "string" ? item.cli.trim() : "";
    const cli = kind === "skill" ? rawCLI : (rawCLI || id);
    if (!VALID_SLUG.test(id)) continue;
    if (kind !== "skill" && !VALID_SLUG.test(cli)) continue;
    if (cli && !VALID_SLUG.test(cli)) continue;
    if (seenIDs.has(id) || (kind !== "skill" && seenCLIs.has(cli))) continue;
    const skillDir = typeof item.skillDir === "string" && item.skillDir.trim() && isAbsolute(item.skillDir.trim())
      ? resolve(item.skillDir.trim()) : "";
    const skillMarkdown = typeof item.skillMarkdown === "string" ? item.skillMarkdown.trim() : "";
    const skillFiles = normalizeSkillFiles(item.skillFiles);
    const confirmSubcommands = kind !== "skill" && Array.isArray(item.confirmSubcommands)
      ? item.confirmSubcommands.filter((s) => typeof s === "string" && s.trim())
      : [];
    const confirmation = kind !== "skill" && item.confirmation && typeof item.confirmation === "object" && !Array.isArray(item.confirmation)
      ? {
          serviceLabel: typeof item.confirmation.serviceLabel === "string" ? item.confirmation.serviceLabel.trim() : "",
          actionLabel: typeof item.confirmation.actionLabel === "string" ? item.confirmation.actionLabel.trim() : "",
          summaryTitle: typeof item.confirmation.summaryTitle === "string" ? item.confirmation.summaryTitle.trim() : "",
          commandName: typeof item.confirmation.commandName === "string" ? item.confirmation.commandName.trim() : "",
        }
      : null;
    seenIDs.add(id);
    if (kind !== "skill") seenCLIs.add(cli);
    result.push({
      id,
      ...(kind === "skill" ? { kind } : {}),
      cli,
      name: typeof item.name === "string" && item.name.trim() ? item.name.trim() : id,
      version: typeof item.version === "string" && item.version.trim() ? item.version.trim() : "1.0.0",
      description: typeof item.description === "string" ? item.description.trim() : "",
      availability: typeof item.availability === "string" && item.availability.trim() ? item.availability.trim() : "所有已支持模型",
      internalOnly: Boolean(item.internalOnly),
      allowedSubcommands: kind !== "skill" && Array.isArray(item.allowedSubcommands) ? item.allowedSubcommands.filter((s) => typeof s === "string" && s.trim()) : [],
      requiresConfirmation: kind !== "skill" && (Boolean(item.requiresConfirmation) || confirmSubcommands.length > 0),
      confirmSubcommands,
      confirmation,
      skillDir,
      skillMarkdown,
      ...(skillFiles ? { skillFiles } : {}),
    });
  }
  return result;
}

function normalizeSkillFiles(raw) {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const cleaned = {};
  let count = 0;
  for (const [key, value] of Object.entries(raw)) {
    if (typeof key !== "string" || typeof value !== "string") continue;
    if (!isSafeRelativeSkillFile(key)) continue;
    cleaned[key] = value;
    count += 1;
    if (count >= 16) break;
  }
  return count > 0 ? cleaned : null;
}

function isSafeRelativeSkillFile(relPath) {
  if (!relPath || relPath.startsWith("/") || relPath.includes("\\") || relPath.includes("\0")) return false;
  const segments = relPath.split("/");
  if (segments.some((s) => !s || s === "." || s === "..")) return false;
  if (segments[0] !== "references" && segments[0] !== "agents") return false;
  return /\.(md|txt|ya?ml|json)$/i.test(relPath);
}

export function loadDeclaredPluginsFromFile(filePath) {
  if (!filePath || !existsSync(filePath)) return [];
  try {
    return parseDeclaredPlugins(readFileSync(filePath, "utf8"));
  } catch {
    return [];
  }
}

export function resolvePluginSkillDir(plugin, options = {}) {
  if (!plugin) return "";
  if (plugin.skillMarkdown) {
    const skillsRoot = options.skillsRoot || process.env.TUGANTRY_PLUGIN_SKILLS_DIR || DEFAULT_PLUGIN_SKILLS_DIR;
    const dir = join(skillsRoot, plugin.id);
    const skillPath = join(dir, "SKILL.md");
    const desired = `${plugin.skillMarkdown}\n`;
    mkdirSync(dir, { recursive: true, mode: 0o755 });
    let current = "";
    try { current = readFileSync(skillPath, "utf8"); } catch {}
    if (current !== desired) {
      writeFileSync(skillPath, desired, { mode: 0o644 });
    }
    syncMaterializedSkillFiles(dir, plugin.skillFiles);
    return dir;
  }
  return plugin.skillDir || "";
}

function syncMaterializedSkillFiles(dir, skillFiles) {
  const desired = skillFiles && typeof skillFiles === "object" ? Object.entries(skillFiles) : [];
  for (const sub of ["references", "agents"]) {
    const subDir = join(dir, sub);
    if (!desired.some(([rel]) => rel.startsWith(`${sub}/`))) {
      if (existsSync(subDir)) {
        try { rmSync(subDir, { recursive: true, force: true }); } catch {}
      }
    }
  }
  if (!desired.length) return;
  const desiredSet = new Set(desired.map(([rel]) => resolve(dir, rel)));
  for (const [rel, content] of desired) {
    if (!isSafeRelativeSkillFile(rel)) continue;
    const target = resolve(dir, rel);
    if (!target.startsWith(`${resolve(dir)}/`)) continue;
    mkdirSync(dirname(target), { recursive: true, mode: 0o755 });
    let existing = null;
    try { existing = readFileSync(target, "utf8"); } catch {}
    if (existing !== content) {
      writeFileSync(target, content, { mode: 0o644 });
    }
  }
  for (const sub of ["references", "agents"]) {
    pruneExtraSkillFiles(join(dir, sub), desiredSet);
  }
}

function pruneExtraSkillFiles(rootSubDir, desiredSet) {
  if (!existsSync(rootSubDir)) return;
  try {
    for (const entry of readdirSync(rootSubDir, { withFileTypes: true })) {
      const fullPath = resolve(rootSubDir, entry.name);
      if (entry.isDirectory()) {
        pruneExtraSkillFiles(fullPath, desiredSet);
      } else if (entry.isFile() && !desiredSet.has(fullPath)) {
        try { unlinkSync(fullPath); } catch {}
      }
    }
  } catch {}
}

export function materializePluginSkillDirs(plugins = parseDeclaredPlugins(), options = {}) {
  const dirs = [];
  for (const plugin of plugins) {
    const dir = resolvePluginSkillDir(plugin, options);
    if (dir) dirs.push(dir);
  }
  return dirs;
}

export function syncCodexPluginSkills(codeHome, plugins = parseDeclaredPlugins(), options = {}) {
  if (!codeHome) return [];
  const codexSkillsRoot = join(codeHome, "skills");
  mkdirSync(codexSkillsRoot, { recursive: true, mode: 0o755 });
  const skillsRoot = resolve(options.skillsRoot || process.env.TUGANTRY_PLUGIN_SKILLS_DIR || DEFAULT_PLUGIN_SKILLS_DIR);
  const desired = new Map();
  for (const plugin of plugins) {
    const dir = resolvePluginSkillDir(plugin, { ...options, skillsRoot });
    if (dir) desired.set(plugin.id, dir);
  }
  // Prune stale symlinks previously pointed at plugin skill directories.
  try {
    for (const name of readdirSync(codexSkillsRoot)) {
      const linkPath = join(codexSkillsRoot, name);
      try {
        const st = lstatSync(linkPath);
        if (!st.isSymbolicLink()) continue;
        const target = readlinkSync(linkPath);
        const targetNext = desired.get(name);
        if (targetNext === target) continue;
        const managedPluginLink = resolve(target).startsWith(`${skillsRoot}/`) || plugins.some((p) => p.id === name);
        if (!targetNext && managedPluginLink) {
          unlinkSync(linkPath);
        } else if (targetNext && target !== targetNext) {
          unlinkSync(linkPath);
        }
      } catch {}
    }
  } catch {}
  const synced = [];
  for (const [id, target] of desired.entries()) {
    const linkPath = join(codexSkillsRoot, id);
    if (existsSync(linkPath)) {
      try {
        if (lstatSync(linkPath).isSymbolicLink() && readlinkSync(linkPath) === target) {
          synced.push(linkPath);
          continue;
        }
      } catch {}
    }
    try {
      symlinkSync(target, linkPath, "dir");
      synced.push(linkPath);
    } catch {}
  }
  return synced;
}

export function ensurePluginShims(plugins = parseDeclaredPlugins(), options = {}) {
  const workerPlugins = plugins.filter((p) => p.kind !== "skill" && p.cli);
  const binDir = options.binDir || process.env.TUGANTRY_PLUGIN_BIN_DIR || "/tmp/tugantry-plugin-bin";
  const prune = options.prune !== undefined ? options.prune : Boolean(options.binDir);
  if (!workerPlugins.length && !options.ensureDir) {
    if (prune && existsSync(binDir)) {
      pruneShims(binDir, new Set());
    }
    return "";
  }
  const proxyScript = options.proxyScript || fileURLToPath(new URL("./plugin-cli-proxy.mjs", import.meta.url));
  mkdirSync(binDir, { recursive: true, mode: 0o755 });
  const activeCLIs = new Set(workerPlugins.map((p) => p.cli));
  if (prune) {
    pruneShims(binDir, activeCLIs);
  }
  for (const plugin of workerPlugins) {
    const targetPath = join(binDir, plugin.cli);
    if (existsSync(targetPath)) {
      try {
        const st = lstatSync(targetPath);
        if (st.isSymbolicLink() || st.isFile()) unlinkSync(targetPath);
      } catch {
        continue;
      }
    }
    if (process.platform === "win32") {
      writeFileSync(targetPath, `#!/usr/bin/env sh\nexec node ${JSON.stringify(proxyScript)} "$@"\n`, { mode: 0o755 });
    } else {
      symlinkSync(proxyScript, targetPath);
      try { chmodSync(dirname(proxyScript), 0o755); } catch {}
    }
  }
  return binDir;
}

function pruneShims(binDir, keepNames) {
  try {
    for (const name of readdirSync(binDir)) {
      if (keepNames.has(name)) continue;
      const entryPath = join(binDir, name);
      try {
        const st = lstatSync(entryPath);
        if (st.isSymbolicLink() || st.isFile()) unlinkSync(entryPath);
      } catch {}
    }
  } catch {}
}

export function declaredPluginSkillIDs(plugins = parseDeclaredPlugins()) {
  return new Set(plugins.map((p) => p.id));
}

export function declaredPluginSkillPaths(plugins = parseDeclaredPlugins(), internalAllowed = true, disabledSkills = [], options = {}) {
  const disabled = new Set(disabledSkills);
  const paths = [];
  for (const p of plugins) {
    if (p.internalOnly && !internalAllowed) continue;
    const resolvedDir = resolvePluginSkillDir(p, options);
    if (!resolvedDir) continue;
    if (disabled.has(p.id) || disabled.has(basenameOrSelf(resolvedDir)) || (p.skillDir && disabled.has(basenameOrSelf(p.skillDir)))) {
      continue;
    }
    paths.push(resolvedDir);
  }
  return paths;
}

export function disabledPluginSkillPaths(plugins = parseDeclaredPlugins(), internalAllowed = true, disabledSkills = [], options = {}) {
  const disabled = new Set(disabledSkills);
  const paths = new Set();
  const skillsRoot = options.skillsRoot || process.env.TUGANTRY_PLUGIN_SKILLS_DIR || DEFAULT_PLUGIN_SKILLS_DIR;
  for (const p of plugins) {
    const blocked = (p.internalOnly && !internalAllowed) || disabled.has(p.id);
    if (!blocked) continue;
    if (p.skillMarkdown) {
      paths.add(join(skillsRoot, p.id, "SKILL.md"));
    }
    if (p.skillDir) {
      paths.add(join(p.skillDir, "SKILL.md"));
    }
    if (options.codexHome && (p.skillMarkdown || p.skillDir)) {
      paths.add(join(options.codexHome, "skills", p.id, "SKILL.md"));
    }
  }
  return [...paths];
}

export function pluginConfirmationInstructions(plugins = parseDeclaredPlugins(), internalAllowed = true, disabledSkills = []) {
  const disabled = new Set(disabledSkills);
  const gated = plugins.filter((p) => (!p.internalOnly || internalAllowed) && !disabled.has(p.id) && p.requiresConfirmation);
  if (!gated.length) return "";
  const summary = gated.map((p) => {
    const subs = p.confirmSubcommands?.length ? ` (subcommands: ${p.confirmSubcommands.join(", ")})` : "";
    return `${p.cli}${subs}`;
  }).join("; ");
  return `Declared plugins with cross-turn confirmation gates (${summary}): calling a protected command returns JSON containing \`pendingConfirmation: true\` and \`confirmationKey\`. Stop write execution, show the preview to the user, and wait for explicit approval before running \`tugantry-confirm confirm --confirmation-key '<key>'\` in the next Turn.`;
}

function basenameOrSelf(p) {
  const parts = String(p || "").split("/").filter(Boolean);
  return parts.length ? parts[parts.length - 1] : p;
}
