import test from "node:test";
import assert from "node:assert/strict";
import { WECOM_CLI_VERSION, parseFileOptions, parseMessageOptions, parseTaskOperation } from "../wecom-proxy.mjs";

test("wecom proxy pins the reviewed upstream version", () => {
  assert.equal(WECOM_CLI_VERSION, "1.1.0");
});

test("wecom message preparation accepts only explicit target and content", () => {
  assert.deepEqual(parseMessageOptions(["--chat-name", "研发群", "--content", "发布完成"]), { chatName: "研发群", content: "发布完成" });
  assert.deepEqual(parseMessageOptions(["--chat-id", "secret", "--content", "hello"]), {});
});

test("wecom task binding accepts only the current task without target identifiers", () => {
  assert.equal(parseTaskOperation(["task", "bind-current"]), "bind");
  assert.equal(parseTaskOperation(["task", "unbind-current"]), "unbind");
  assert.equal(parseTaskOperation(["task", "bind-current", "userid"]), "");
  assert.equal(parseTaskOperation(["task", "bind"]), "");
});

test("wecom self file sending accepts a task file and optional filename", () => {
  assert.deepEqual(parseFileOptions(["--file", "reports/quarterly.pdf", "--filename", "报告.pdf"]), {
    file: "reports/quarterly.pdf",
    fileName: "报告.pdf",
  });
  assert.deepEqual(parseFileOptions(["--artifact", "generated/artifacts/task/report.pdf"]), {});
  assert.deepEqual(parseFileOptions(["--file", "one", "--file", "two"]), {});
});
