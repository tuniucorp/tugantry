import assert from "node:assert/strict";
import test from "node:test";
import { EventEmitter } from "node:events";
import { access, readFile } from "node:fs/promises";

import { DingTalkAuthSnapshotError, DingTalkDeviceAuth, parseDevicePrompt } from "../dws-auth.mjs";

test("parses only DingTalk HTTPS device authorization URLs", () => {
  const parsed = parseDevicePrompt("链接: https://login.dingtalk.com/device?user_code=ABCD-EFGH\n授权码将在 600 秒后过期。");
  assert.equal(parsed.userCode, "ABCD-EFGH");
  assert.match(parsed.verificationUri, /^https:\/\/login\.dingtalk\.com\//);
  assert.equal(parseDevicePrompt("https://evil.example/device?user_code=LEAK").verificationUri, "");
});

test("external model can authorize and export a portable bundle without exposing it in safe status", async () => {
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new DingTalkDeviceAuth("deepseek", {
    marker: "/does-not-exist",
    spawn: () => child,
    execFile: async () => ({ stdout: "YWJjZA==\n" }),
  });
  const started = auth.start();
  child.stderr.emit("data", "链接: https://login.dingtalk.com/device?user_code=ABCD-EFGH\n授权码将在 600 秒后过期。");
  assert.equal((await started).state, "pending");
  child.stdout.emit("data", JSON.stringify({ success: true, corp_name: "Acme Corp", user_name: "Employee" }));
  child.emit("close", 0);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(auth.status().state, "persisting");
  assert.equal(auth.status().bundle, undefined);
  assert.equal(auth.status(true).bundle, "YWJjZA==");
  assert.equal(auth.acknowledge().state, "authorized");
});

test("recognizes an existing DWS login after the Runtime restarts", async () => {
  const auth = new DingTalkDeviceAuth("litellm", {
    marker: "/does-not-exist",
    execFile: async (_file, args) => {
      assert.deepEqual(args, ["auth", "status", "--format", "json"]);
      return {
        stdout: JSON.stringify({
          success: true,
          authenticated: true,
          corp_name: "Acme Corp",
          user_name: "Employee",
        }),
      };
    },
  });

  assert.deepEqual(await auth.refreshStatus(), {
    state: "authorized",
    verificationUri: "",
    userCode: "",
    expiresAt: "",
    corpName: "Acme Corp",
    userName: "Employee",
    error: "",
  });
});

test("treats an invalid persisted DWS login as not authorized", async () => {
  const auth = new DingTalkDeviceAuth("litellm", {
    marker: "/home/tugantry/.tugantry-dws-restored",
    execFile: async () => ({ stdout: JSON.stringify({ success: true, authenticated: false }) }),
  });
  auth.state = "authorized";

  assert.equal((await auth.refreshStatus()).state, "not_authorized");
});

test("exports the current refreshed DWS authorization as a safe snapshot", async () => {
  const calls = [];
  const auth = new DingTalkDeviceAuth("litellm", {
    marker: "/does-not-exist",
    execFile: async (_file, args) => {
      calls.push(args);
      if (args[1] === "status") return { stdout: JSON.stringify({ success: true, authenticated: true, corp_name: "Acme Corp", user_name: "Employee" }) };
      return { stdout: "YWJjZA==\n" };
    },
  });

  assert.deepEqual(await auth.snapshot(), { state: "authorized", bundle: "YWJjZA==" });
  assert.deepEqual(calls, [
    ["auth", "status", "--format", "json"],
    ["auth", "export", "--base64"],
  ]);
});

test("snapshot reports a clean unauthorised state without exporting", async () => {
  const auth = new DingTalkDeviceAuth("litellm", {
    marker: "/does-not-exist",
    execFile: async (_file, args) => {
      assert.deepEqual(args, ["auth", "status", "--format", "json"]);
      return { stdout: JSON.stringify({ success: true, authenticated: false }) };
    },
  });
  assert.deepEqual(await auth.snapshot(), { state: "not_authorized" });
});

test("snapshot returns only generic failures for invalid or failed DWS output", async () => {
  for (const execFile of [
    async () => ({ stdout: "not-json" }),
    async (_file, args) => args[1] === "status"
      ? { stdout: JSON.stringify({ success: true, authenticated: true }) }
      : { stdout: "not base64 token=secret" },
    async (_file, args) => args[1] === "status"
      ? { stdout: JSON.stringify({ success: true, authenticated: true }) }
      : { stdout: "A".repeat(512 * 1024 + 4) },
  ]) {
    const auth = new DingTalkDeviceAuth("litellm", { marker: "/does-not-exist", execFile });
    await assert.rejects(auth.snapshot(), (error) => {
      assert.ok(error instanceof DingTalkAuthSnapshotError);
      assert.equal(error.code, "dingtalk_auth_snapshot_failed");
      assert.doesNotMatch(error.message, /secret|token/i);
      return true;
    });
  }
});

test("snapshot refuses to race an active device authorization", async () => {
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new DingTalkDeviceAuth("litellm", { marker: "/does-not-exist", spawn: () => child });
  void auth.start();
  await assert.rejects(auth.snapshot(), { code: "runtime_busy" });
  child.emit("close", 1);
});

test("Pod restore script does not branch on model provider", async () => {
  const script = await readFile(new URL("../init-dws-auth.sh", import.meta.url), "utf8");
  assert.doesNotMatch(script, /TUGANTRY_MODEL_PROVIDER|deepseek-internal|tugantry-internal/);
  assert.match(script, /mkdir -p \/workspace\/projects\/\.tugantry-browser \/workspace\/\.tugantry\/filebrowser/);
  assert.match(script, /dws auth import/);
});

test("local Runtime pre-creates the DWS keychain parent before nested auth mounts", async (t) => {
  const dockerfileURL = new URL("../Dockerfile.local", import.meta.url);
  try {
    await access(dockerfileURL);
  } catch (error) {
    if (error?.code === "ENOENT") {
      t.skip("source-level packaging assertion runs before the Dockerfile is discarded");
      return;
    }
    throw error;
  }
  const dockerfile = await readFile(dockerfileURL, "utf8");
  assert.match(dockerfile, /mkdir -p [^\n]*\/home\/node\/\.local\/share/);
  assert.match(dockerfile, /chown -R 1000:1000 \/workspace \/home\/node/);
});
