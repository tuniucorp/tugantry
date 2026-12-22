import { platformSkillPaths, canonicalSkillID, modelAllowsInternalSkills } from "./model-config.mjs";
import { personalSkillID } from "./personal-skills.mjs";
import { declaredPluginSkillIDs, disabledPluginSkillPaths, parseDeclaredPlugins } from "./plugin-loader.mjs";
import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const installedCatalogURL = new URL("./skill-catalog.json", import.meta.url);
const sourceCatalogURL = new URL("../backend/internal/runtime/skill-catalog.json", import.meta.url);
const catalogURL = existsSync(fileURLToPath(installedCatalogURL)) ? installedCatalogURL : sourceCatalogURL;
const allCatalog = JSON.parse(readFileSync(catalogURL, "utf8"));
const catalog = allCatalog.filter((skill) => !skill.featureFlag || process.env[skill.featureFlag] === "true");

function publicSkill(skill) {
  const { deepseekOnly: _deepseekOnly, featureFlag: _featureFlag, runtimeEngines: _runtimeEngines, ...result } = skill;
  return result;
}

export function installedSkillCatalog(provider, modelId = "", runtimeEngine = process.env.TUGANTRY_RUNTIME_ENGINE || "pi", liteLLMModels = []) {
  const available = new Set(platformSkillPaths(provider, modelId, [], runtimeEngine, liteLLMModels).map((path) => path.split("/").pop()));
  const builtIn = catalog.filter((skill) => !skill.runtimeEngines || skill.runtimeEngines.includes(runtimeEngine))
    .map((skill) => ({ ...publicSkill(skill), available: available.has(skill.id), enabled: available.has(skill.id), userEnabled: true }));
  const builtInIDs = new Set(builtIn.map((skill) => skill.id));
  const internalAllowed = modelAllowsInternalSkills(provider, modelId, liteLLMModels);
  const declared = parseDeclaredPlugins()
    .filter((p) => !builtInIDs.has(p.id))
    .map((p) => {
      const ok = !p.internalOnly || internalAllowed;
      return {
        id: p.id,
        name: p.name,
        cli: p.cli,
        version: p.version,
        versionSource: "skill",
        description: p.description,
        availability: p.availability,
        available: ok,
        enabled: ok,
        userEnabled: true,
      };
    });
  return [...builtIn, ...declared];
}

export const builtInAgentCapabilityIDs = ["scheduled-task", "background-task", "readonly-subagent"];
const builtInAgentCapabilitySet = new Set(builtInAgentCapabilityIDs);
// Keep feature-gated IDs valid while an environment rolls the feature off;
// stored employee preferences must not become undecodable during that rollout.
export const installedSkillIDs = new Set(allCatalog.map((skill) => skill.id));

export function disabledSkillPaths(provider, modelId = "", userDisabledSkills = [], runtimeEngine = process.env.TUGANTRY_RUNTIME_ENGINE || "pi", liteLLMModels = [], options = {}) {
  const available = new Set(platformSkillPaths(provider, modelId, [], runtimeEngine, liteLLMModels).map((path) => path.split("/").pop()));
  const userDisabled = new Set(normalizeDisabledSkills(userDisabledSkills));
  // The pilot is packaged in the shared image and Codex also discovers /etc/codex/skills.
  const candidates = allCatalog.filter(skill => skill.id === "niuflux" || catalog.includes(skill));
  const catalogPaths = candidates.filter((skill) => !skill.runtimeEngines || skill.runtimeEngines.includes(runtimeEngine))
    .filter((skill) => !available.has(skill.id) || userDisabled.has(skill.id))
    .map((skill) => `/opt/tugantry/pi/skills/${skill.id}/SKILL.md`);
  const builtInPaths = builtInAgentCapabilityIDs
    .filter((id) => !available.has(id) || userDisabled.has(id))
    .map((id) => `/opt/tugantry/pi/skills/${id}/SKILL.md`);
  const internalAllowed = modelAllowsInternalSkills(provider, modelId, liteLLMModels);
  const pluginPaths = disabledPluginSkillPaths(parseDeclaredPlugins(), internalAllowed, [...userDisabled], options);
  return [...catalogPaths, ...builtInPaths, ...pluginPaths];
}

export function normalizeDisabledSkills(values = []) {
  const declared = declaredPluginSkillIDs(parseDeclaredPlugins());
  const result = [...new Set(values.map(canonicalSkillID))].sort();
  if (result.some((value) => !installedSkillIDs.has(value) && !builtInAgentCapabilitySet.has(value) && !declared.has(value) && !(typeof value === "string" && value.length <= 73 && personalSkillID.test(value)))) throw new Error("invalid_skill_policy");
  return result;
}
