import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";

import { createTaskAdminTools } from "../task-admin-tool.mjs";

test("task admin tools are owner-only and bind the supervisor-scoped task", async () => {
  assert.deepEqual(createTaskAdminTools({ executionProfile: "collaborator_safe" }), []);
  let received;
  const server = createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => { body += chunk; });
    req.on("end", () => {
      received = { authorization: req.headers.authorization, body: JSON.parse(body) };
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({
        binding: { taskId: received.body.taskId, conversationTitle: received.body.conversationTitle },
      }));
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const { port } = server.address();
    const tools = createTaskAdminTools({
      url: `http://127.0.0.1:${port}/internal/v1/task-admin/execute`,
      token: "runtime-token",
      principal: "owner-resource-key",
      taskID: "a".repeat(32),
      executionProfile: "owner_normal",
    });
    assert.deepEqual(tools.map((tool) => tool.name), [
      "finalize_current_task_dingtalk_group_binding",
      "unbind_current_task_from_dingtalk_group",
    ]);
	const groupTool = tools.find((tool) => tool.name === "finalize_current_task_dingtalk_group_binding");
    const result = await groupTool.execute("call-1", {
      openConversationId: "cid-test-group==",
      conversationTitle: "TuGantry测试2",
      robotCode: "ding-test-robot",
      robotConfirmedInGroup: true,
    });
    assert.equal(received.authorization, "Bearer runtime-token");
    assert.deepEqual(received.body, {
      principal: "owner-resource-key",
      taskId: "a".repeat(32),
      action: "bind_dingtalk_group",
      openConversationId: "cid-test-group==",
      conversationTitle: "TuGantry测试2",
      robotCode: "ding-test-robot",
      robotConfirmedInGroup: true,
    });
    assert.match(result.content[0].text, /TuGantry测试2/);
    assert.match(result.content[0].text, /首次 @/);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});

test("unbind returns the former group so the owner can remove the robot", async () => {
  const server = createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => { body += chunk; });
    req.on("end", () => {
      const input = JSON.parse(body);
      assert.equal(input.action, "unbind_dingtalk_group");
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({
        unbound: true,
        membersRevoked: 2,
        binding: {
          taskId: input.taskId,
          openConversationId: "cid-test-group==",
          conversationTitle: "TuGantry测试2",
        },
      }));
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const { port } = server.address();
    const tools = createTaskAdminTools({
      url: `http://127.0.0.1:${port}/internal/v1/task-admin/execute`,
      token: "runtime-token",
      principal: "owner-resource-key",
      taskID: "a".repeat(32),
      executionProfile: "owner_normal",
    });
	const unbindTool = tools.find((tool) => tool.name === "unbind_current_task_from_dingtalk_group");
    const result = await unbindTool.execute("call-2", {});
    assert.equal(result.details.openConversationId, "cid-test-group==");
    assert.equal(result.details.conversationTitle, "TuGantry测试2");
    assert.equal(result.details.membersRevoked, 2);
    assert.match(result.content[0].text, /继续用 DWS/);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});
