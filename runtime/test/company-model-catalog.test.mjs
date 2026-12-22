import test from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { companyModel, companyModelIDs, defaultCompanyModel } from "../company-model-catalog.mjs";
import { renderCompanyModels } from "../render-company-models.mjs";

test("company catalog is authoritative and excludes unlisted models", () => {
 // The image deliberately has no repository tree. Verify the deployed copy
 // there; source checkouts use the authoritative Backend file directly.
 const packaged = new URL("../company-model-catalog.json", import.meta.url);
 const original = JSON.parse(readFileSync(existsSync(packaged) ? packaged : new URL("../../backend/internal/modelcatalog/catalog.json", import.meta.url)));
 assert.deepEqual(companyModelIDs, original.models.map(model => model.id));
 assert.equal(defaultCompanyModel, original.defaultModel);
 assert.equal(companyModel("kimi-k3"), undefined);
 assert.equal(companyModel("gpt-5.6-sol"), undefined);
 assert.ok(Object.isFrozen(companyModel(defaultCompanyModel).efforts));
});
test("Codex templates take capabilities from company catalog", () => {
 const raw = JSON.parse(readFileSync(new URL("../codex-models.json", import.meta.url)));
 assert.deepEqual(raw, renderCompanyModels(raw), "committed codex-models.json must stay synced with catalog for Open Design");
 const template = structuredClone(raw);
 template.models[0].context_window = 1;
 template.models[0].max_context_window = 1;
 template.models[0].auto_compact_token_limit = null;
 const result = renderCompanyModels(template);
 for (const entry of result.models) {
  const model = companyModel(entry.slug);
  assert.equal(entry.context_window, model.contextWindow);
  assert.equal(entry.max_context_window, model.contextWindow);
  assert.equal(entry.auto_compact_token_limit, model.autoCompactTokenLimit ?? null);
  assert.equal(entry.default_reasoning_level, model.defaultEffort);
  assert.deepEqual(entry.supported_reasoning_levels.map(level => level.effort), model.efforts);
  assert.deepEqual(entry.input_modalities, model.images ? ["text", "image"] : ["text"]);
 }
 assert.throws(() => renderCompanyModels({models: []}), /missing_reviewed/);
});
