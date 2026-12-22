import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

test("conversational confirmation CLI uses the task-bound Backend broker", async () => {
  const [cli, bridge, collaboratorPolicy] = await Promise.all([
    readFile(new URL("../tugantry-confirm-cli.mjs", import.meta.url), "utf8"),
    readFile(new URL("../bridge.mjs", import.meta.url), "utf8"),
    readFile(new URL("../collaborator-policy.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(cli, /confirm\|reject --confirmation-key KEY/u);
  assert.match(cli, /internal\/v1\/integrations\/confirmation\/agent/u);
  assert.match(cli, /"result"/u);
  assert.match(cli, /errorCode/u);
  assert.match(bridge, /integration_confirmation_decide/u);
  assert.match(bridge, /ownerWorkerForCWD/u);
  assert.match(bridge, /confirmation\/agent[\s\S]*result[\s\S]*operationId/u);
  assert.match(bridge, /errorCount/);
  for (const code of [
    "scheduled_task_change_failed",
    "scheduled_tasks_unavailable",
    "gitea_issue_unavailable",
    "gitea_pr_edit_failed",
    "confirmation_requires_later_turn",
  ]) {
    assert.match(bridge, new RegExp(`"${code}"`, "u"));
  }
  assert.doesNotMatch(cli, /Authorization|Bearer|RUNTIME.*TOKEN/u);
  assert.match(collaboratorPolicy, /tugantry-confirm/u);
});

for (const name of ["Dockerfile", "Dockerfile.local"]) {
  const dockerfileURL = new URL(`../${name}`, import.meta.url);
  const hasSource = await access(dockerfileURL).then(() => true, () => false);
  test(`conversational confirmation CLI is packaged by ${name}`, {
    skip: !hasSource && "source packaging check runs before the Runtime image discards Dockerfiles",
  }, async () => {
    const dockerfile = await readFile(dockerfileURL, "utf8");
    assert.match(dockerfile, /tugantry-confirm-cli\.mjs/u);
    assert.match(dockerfile, /\/usr\/local\/bin\/tugantry-confirm/u);
  });
}
