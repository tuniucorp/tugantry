import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("composer keeps reasoning and model fixed without selectors", async () => {
  const source = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(source, /aria-label="思考强度"/);
  assert.doesNotMatch(source, /changeTaskReasoning/);
  assert.doesNotMatch(source, /\/api\/v1\/tasks\/\$\{task\.id\}\/reasoning/);
  assert.doesNotMatch(source, /className="task-agent-name"/);
  assert.doesNotMatch(source, /aria-label="当前任务模型"/);
  assert.doesNotMatch(source, /task-model-select/);
  assert.match(source, /modelId: "deepseek-flash"/);
});

test("desktop sidebar uses a flat white background", async () => {
  const css = await readFile(new URL("./globals.css", import.meta.url), "utf8");
  assert.match(css, /\.sidebar \{[^}]*background: #fff;/);
  assert.match(css, /\.account-area \{[^}]*background: #fff;/);
});
