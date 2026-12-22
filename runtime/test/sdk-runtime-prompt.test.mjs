import assert from "node:assert/strict";
import test from "node:test";

import { buildRuntimeSystemPrompt } from "../sdk-runtime.mjs";

test("runtime prompt keeps Skill-specific workflows out of the platform context", () => {
  const prompt = buildRuntimeSystemPrompt({
    projectRoot: "/workspace/projects/7a39",
    now: new Date("2026-07-14T00:00:00Z"),
  }).join("\n");

  assert.doesNotMatch(prompt, /File Browser-visible Dreamina output base/);
  assert.doesNotMatch(prompt, /File Browser-visible MiniMax output base/);
  assert.doesNotMatch(prompt, /office-python run SCRIPT/);
  assert.doesNotMatch(prompt, /finalize_current_task_dingtalk_group_binding/);
  assert.doesNotMatch(prompt, /BI capabilities are explicit-invocation only/);
  assert.doesNotMatch(prompt, /flint-chart Skill/);
  assert.match(prompt, /Follow each loaded Skill's risk classification and confirmation contract/);
  assert.match(prompt, /do not invent an extra confirmation requirement/);
  assert.match(prompt, /ordinary chat message grants authorization but never executes a prepared operation automatically/);
  assert.match(prompt, /tugantry-confirm confirm --confirmation-key/);
  assert.match(prompt, /only after that command returns a successful result/);
  assert.match(prompt, /Never claim that an operation was started, retried, sent, or completed unless the corresponding tool call completed successfully/);
  assert.match(prompt, /project-files publish/);
  assert.match(prompt, /Never expose `\/workspace` paths/);
});

test("runtime prompt exposes platform capabilities to supported models", () => {
  const domestic = buildRuntimeSystemPrompt({ provider: "litellm", modelId: "deepseek-flash", now: new Date("2026-07-14T00:00:00Z") }).join("\n");
  assert.match(domestic, /scm-git/);
  assert.match(domestic, /dws/);
  assert.doesNotMatch(domestic, /BI capabilities are explicit-invocation only/);
  assert.doesNotMatch(domestic, /服务端联网搜索/);
  assert.doesNotMatch(domestic, /overseas-model task/);

  const direct = buildRuntimeSystemPrompt({ provider: "deepseek", modelId: "deepseek-flash", now: new Date("2026-07-14T00:00:00Z") }).join("\n");
  assert.match(direct, /dws/);
  assert.doesNotMatch(direct, /服务端联网搜索/);
  assert.doesNotMatch(direct, /overseas-model task/);
});

test("runtime prompt excludes employee-disabled skills from the task", () => {
  const prompt = buildRuntimeSystemPrompt({
    provider: "litellm",
    modelId: "deepseek-flash",
    disabledSkills: ["dws", "zhihu"],
    now: new Date("2026-07-14T00:00:00Z"),
  }).join("\n");
  assert.match(prompt, /employee disabled these platform skills: dws, zhihu/i);
  assert.match(prompt, /must not be used unless the employee enables them again/);
});

test("collaborator prompt keeps shell work but reserves identity capabilities and commits for the owner", () => {
  const prompt = buildRuntimeSystemPrompt({ modelId: "deepseek-flash", executionProfile: "collaborator_safe" }).join("\n");
  assert.match(prompt, /Currently loaded platform skills: none/);
  assert.match(prompt, /confined by an OS-enforced filesystem sandbox/);
  assert.match(prompt, /work directly on current task files, run tests with bash/);
  assert.match(prompt, /Public network access remains available/);
  assert.match(prompt, /leave every change uncommitted/);
  assert.match(prompt, /No owner-authenticated or side-effecting platform skill is available/);
  assert.doesNotMatch(prompt, /tugantry-confirm confirm --confirmation-key/);
  assert.doesNotMatch(prompt, /project-files publish/);
  assert.doesNotMatch(prompt, /服务端联网搜索/);
});

test("local collaborator chat-only prompt does not claim filesystem or shell access", () => {
  const prompt = buildRuntimeSystemPrompt({
    modelId: "deepseek-flash",
    executionProfile: "collaborator_safe",
    collaboratorSandbox: "chat_only",
  }).join("\n");
  assert.match(prompt, /local chat-only development profile/);
  assert.match(prompt, /No shell, filesystem, network, or platform tools are available/);
  assert.doesNotMatch(prompt, /run tests with bash/);
});
