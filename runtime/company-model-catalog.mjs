import { readFileSync } from "node:fs";
// The image installs the same Backend-owned JSON beside this module. Source
// checkout uses the original file, not a second hand-maintained copy.
const source = new URL("../backend/internal/modelcatalog/catalog.json", import.meta.url);
const packaged = new URL("./company-model-catalog.json", import.meta.url);
let raw;
try { raw = readFileSync(packaged, "utf8"); } catch (error) {
  if (error.code !== "ENOENT") throw error;
  raw = readFileSync(source, "utf8");
}
const catalog = JSON.parse(raw);
if (catalog.version !== 1 || !Array.isArray(catalog.models)) throw new Error("invalid_company_model_catalog");
const entries = new Map();
for (const model of catalog.models) {
  if (!model.id || entries.has(model.id) || !(model.contextWindow > 0) || !(model.maxTokens > 0) || model.maxTokens > model.contextWindow) throw new Error("invalid_company_model_catalog");
  if (model.autoCompactTokenLimit !== undefined && (!Number.isSafeInteger(model.autoCompactTokenLimit) || model.autoCompactTokenLimit <= 0 || model.autoCompactTokenLimit >= model.contextWindow || model.contextWindow - model.autoCompactTokenLimit < 16384)) {
    throw new Error("invalid_company_model_catalog");
  }
  entries.set(model.id, Object.freeze({...model, efforts: Object.freeze([...model.efforts])}));
}
if (!entries.has(catalog.defaultModel)) throw new Error("invalid_company_model_default");
export const defaultCompanyModel = catalog.defaultModel;
export const companyModelIDs = Object.freeze([...entries.keys()]);
export const companyModel = id => entries.get(id);
