import { readFileSync, writeFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { companyModel, companyModelIDs } from "./company-model-catalog.mjs";

// Codex prompts/protocol fields remain reviewed templates. Model selection and
// capabilities are projected from the authoritative catalog during image build.
export function renderCompanyModels(template) {
  return { ...template, models: companyModelIDs.map(id => {
    const base = template.models.find(model => model.slug === id);
    if (!base) throw new Error("missing_reviewed_codex_model_template");
    const model = companyModel(id);
    return { ...base, display_name: model.name,
      context_window: model.contextWindow,
      max_context_window: model.contextWindow,
      auto_compact_token_limit: model.autoCompactTokenLimit ?? null,
      default_reasoning_level: model.defaultEffort,
      supported_reasoning_levels: model.efforts.map(effort => ({
        effort, description: base.supported_reasoning_levels.find(level => level.effort === effort)?.description || effort,
      })),
      input_modalities: model.images ? ["text", "image"] : ["text"],
    };
  }) };
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const path = process.argv[2];
  writeFileSync(path, JSON.stringify(renderCompanyModels(JSON.parse(readFileSync(path, "utf8"))), null, 2) + "\n");
}
