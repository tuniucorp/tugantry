import assert from "node:assert/strict";
import test from "node:test";

import {
  assertCollaboratorSandbox,
  collaboratorCommandViolation,
  collaboratorEnvironment,
  resolveCollaboratorSandbox,
} from "../collaborator-policy.mjs";

test("collaborator shell permits edits, tests, and public network requests", () => {
  assert.equal(collaboratorCommandViolation("npm test && curl https://example.com/status"), "");
  assert.equal(collaboratorCommandViolation("python scripts/check.py"), "");
});

test("collaborator shell rejects git mutations, identity CLIs, and protected paths", () => {
  assert.equal(collaboratorCommandViolation("git status"), "");
  assert.equal(collaboratorCommandViolation("git -C . commit -am test"), "git_mutation_forbidden");
  assert.equal(collaboratorCommandViolation("env mcp call search query"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("qichacha search --keyword test"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("zhihu search --query test"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("wecom-cli contact list"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("dws todo list"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("dreamina image generate --prompt test"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("flint-chart render --spec chart.json --output chart.png"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("minimax video generate --confirm"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("readonly-subagent run --prompt test"), "employee_capability_forbidden");
  assert.equal(collaboratorCommandViolation("cat /proc/1/environ"), "protected_path_forbidden");
  assert.equal(collaboratorCommandViolation("cat /run/tugantry-auth/dws/token"), "protected_path_forbidden");
  assert.equal(collaboratorCommandViolation("find /workspace -maxdepth 3"), "protected_path_forbidden");
  assert.equal(collaboratorCommandViolation("cat ../other-task/file"), "protected_path_forbidden");
});

test("collaborator shell receives a credential-free temporary home", () => {
  const env = collaboratorEnvironment({
    PATH: "/usr/bin",
    MCP_TOKEN: "secret",
    TUGANTRY_LITELLM_API_KEY: "model",
    SSH_AUTH_SOCK: "/tmp/agent",
    HTTP_PROXY: "http://proxy",
    NODE_OPTIONS: "--require /tmp/hook.cjs",
    BASH_ENV: "/tmp/bash-env",
    TUGANTRY_OFFICE_URL: "http://backend/office",
    TUGANTRY_OFFICE_PRINCIPAL: "owner",
    TUGANTRY_OFFICE_TOKEN: "office-token",
  }, "/tmp/safe-home");
  assert.equal(env.HOME, "/tmp/safe-home");
  assert.equal(env.TMPDIR, "/tmp/safe-home/tmp");
  assert.equal(env.PATH, "/usr/local/bin:/usr/bin:/bin");
  assert.equal(env.HTTP_PROXY, "http://proxy");
  assert.equal(env.MCP_TOKEN, undefined);
  assert.equal(env.TUGANTRY_LITELLM_API_KEY, undefined);
  assert.equal(env.SSH_AUTH_SOCK, undefined);
  assert.equal(env.NODE_OPTIONS, undefined);
  assert.equal(env.BASH_ENV, undefined);
  assert.equal(env.TUGANTRY_OFFICE_TOKEN, undefined);
});

test("collaborator sandbox fails closed when its helper is unavailable", async () => {
  await assert.rejects(
    assertCollaboratorSandbox("/definitely/missing/tugantry-landlock-exec"),
  );
  await assert.rejects(
    assertCollaboratorSandbox("/usr/bin/false"),
    /collaborator_sandbox_unavailable/,
  );
});

test("explicit local fallback removes shell capability when the sandbox is unavailable", async () => {
  assert.equal(await resolveCollaboratorSandbox({
    executable: "/definitely/missing/tugantry-landlock-exec",
    allowChatOnlyFallback: true,
  }), "chat_only");
});
