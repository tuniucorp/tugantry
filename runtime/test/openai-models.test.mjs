import test from "node:test";
import assert from "node:assert/strict";
import { openAIModels, openAIReasoning } from "../openai-models.mjs";
import { reasoningForModel } from "../codex-runtime.mjs";
import { platformSkillPaths } from "../model-config.mjs";

test("every reviewed model maps its supported reasoning and excludes domestic skills", () => {
 for (const [model, efforts] of Object.entries(openAIModels)) {
  for (const effort of efforts) assert.equal(reasoningForModel(model, effort).effort, effort);
  assert.equal(openAIReasoning(model), "medium");
  assert.throws(() => openAIReasoning(model, "invalid"), /invalid_reasoning_effort/);
  const paths=platformSkillPaths("openai",model);
  assert.ok(paths.some(p=>p.endsWith("/markitdown")));
  for(const name of ["dws","wecom-cli","bind-dingtalk-group"]) assert.ok(!paths.some(p=>p.endsWith("/"+name)));
 }
 assert.throws(()=>openAIReasoning("gpt-5.5","ultra"),/invalid_reasoning_effort/);
 assert.throws(()=>openAIReasoning("unknown","medium"),/invalid_reasoning_effort/);
});
