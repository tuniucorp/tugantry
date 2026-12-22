// Reviewed against the pinned app-server model/list on 2026-09-06.
export const openAIModels = {
  "gpt-6.2-astra": ["low", "medium", "high", "xhigh", "max", "ultra"],
  "gpt-6-astra": ["low", "medium", "high", "xhigh", "max"],
  "gpt-5.6-sol": ["low", "medium", "high", "xhigh", "max", "ultra"],
  "gpt-5.6-terra": ["low", "medium", "high", "xhigh", "max", "ultra"],
  "gpt-5.6-luna": ["low", "medium", "high", "xhigh", "max"],
  "gpt-5.5": ["low", "medium", "high", "xhigh"],
  "gpt-5.4-mini": ["low", "medium", "high", "xhigh"],
  "gpt-5.3-codex-spark": ["low", "medium", "high", "xhigh"],
};
export const isOpenAIModel = (model) => Object.hasOwn(openAIModels, model);
export function openAIReasoning(model, effort = "medium") {
  if (!isOpenAIModel(model) || !openAIModels[model].includes(effort)) throw new Error("invalid_reasoning_effort");
  return effort;
}
