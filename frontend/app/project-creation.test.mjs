import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { buildGiteaRepositoryURL, createWorkspaceProject } from "./project-creation.mjs";

const pageSource = await readFile(new URL("./page.tsx", import.meta.url), "utf8");

function response(status, body) {
  return { ok: status >= 200 && status < 300, json: async () => body };
}

test("creates a regular project with one request", async () => {
  const requests = [];
  const project = { id: "project-1", name: "空项目", tasks: [] };
  const result = await createWorkspaceProject(async (...request) => {
    requests.push(request);
    return response(201, project);
  }, { name: "空项目" });

  assert.deepEqual(result, { state: "created", project });
  assert.equal(requests.length, 1);
  assert.deepEqual(JSON.parse(requests[0][1].body), { name: "空项目" });
});

test("creates a Gitea project without hardcoding an external repository origin", async () => {
  const requests = [];
  const project = { id: "project/2", name: "tugantry", repositoryProvider: "gitea", tasks: [] };
  const result = await createWorkspaceProject(async (...request) => { requests.push(request); return response(201, project); }, { name: "tugantry", giteaOwner: "org", giteaRepository: "tugantry" });
  assert.deepEqual(result, { state: "connected", project });
  assert.deepEqual(JSON.parse(requests[0][1].body), { name: "tugantry", giteaOwner: "org", giteaRepository: "tugantry" });
  assert.equal(buildGiteaRepositoryURL("org", "tugantry", "https://gitea.example.test"), "https://gitea.example.test/org/tugantry.git");
});

test("Gitea project creation collects names instead of a full clone URL", () => {
  const start = pageSource.indexOf('className="project-form-card new-project-card"');
  const end = pageSource.indexOf("</form>", start);
  const form = pageSource.slice(start, end);
  assert.doesNotMatch(form, /new-project-bbt2/);
  assert.match(form, /id="new-project-gitea-repository"/);
  assert.doesNotMatch(form, /type="url"/);
  assert.match(pageSource, /const name = \(newProjectFromGitea \? newProjectGiteaRepository : newProjectName\)\.trim\(\)/);
});

test("independent sidebar workspaces do not leave the previous task highlighted", () => {
  assert.match(pageSource, /const taskNavigationActive = taskWorkspaceVisible && !creatingProject/);
  assert.match(pageSource, /new-project-button \$\{creatingProject \? "active" : ""\}/);
  assert.match(pageSource, /task-entry \$\{taskNavigationActive && selectedTask\?\.id === task\.id \? "active" : ""\}/);
  assert.match(pageSource, /shared-task-row \$\{taskNavigationActive && selectedTask\?\.id === task\.id \? "active" : ""\}/);
});

test("selecting a task always leaves skill authorization workspaces", () => {
  assert.match(pageSource, /async function selectTask\([\s\S]*?\{\s*setTaskView\(\);/);
});

test("does not expose a partially created project when Gitea import fails", async () => {
  const result = await createWorkspaceProject(async () => {
    return response(502, { error: "gitea_operation_failed" });
  }, { name: "代码项目", giteaOwner: "org", giteaRepository: "tugantry" });

  assert.deepEqual(result, { state: "project_failed", error: "gitea_operation_failed" });
});

test("explains unrecoverable project branch states", async () => {
  const { projectCreationErrorMessage } = await import("./project-creation.mjs");
  assert.match(projectCreationErrorMessage("project_default_branch_conflict"), /冲突|其他任务使用/);
  assert.match(projectCreationErrorMessage("project_default_branch_unavailable"), /权威分支/);
  assert.match(projectCreationErrorMessage("gitea_unavailable"), /Gitea/);
  assert.match(projectCreationErrorMessage("unknown_code"), /项目创建失败/);
});
