import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { chmod, mkdtemp, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { PullRequestPatchRedactor } from "../scm-patch-redaction.mjs";
import { redactPullRequestPatch } from "../scm-pull-request.mjs";
import { createDiffSnapshot, readDiffPage, readModelDiff, pullRequestPageBytes, pullRequestModelBytes } from "../scm-diff-snapshot.mjs";

const env = { ...process.env, GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null", GIT_TERMINAL_PROMPT: "0" };
const metadata = { diffKey: "a".repeat(64), sourceBranch: "feature/test", targetBranch: "develop" };

async function fixture(t, text) {
  const root = await mkdtemp(join(tmpdir(), "tugantry-pr-snapshot-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const git = args => execFileSync("git", ["-C", root, ...args], { env, encoding: "utf8", maxBuffer: 16 * 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] });
  git(["init", "--initial-branch=develop"]);
  git(["config", "user.name", "Snapshot Test"]);
  git(["config", "user.email", "snapshot@example.invalid"]);
  await writeFile(join(root, "source.txt"), "base\n");
  git(["add", "source.txt"]);
  git(["commit", "-m", "base"]);
  await writeFile(join(root, "source.txt"), text);
  const args = ["-C", root, "diff", "--no-ext-diff", "--no-textconv", "--unified=3", "HEAD"];
  const patch = git(args.slice(2));
  return { root, args, patch, directory: join(root, "cache") };
}

test("redacts credentials and multiline private keys at every chunk boundary", () => {
  const text = "safe\n+Authorization: Bearer test-access-value\n-api_key = test-key-value\n client_secret: test-client-value\n" +
    "const header = 'Bearer test-embedded-value';\n" +
    "+-----BEGIN RSA PRIVATE KEY-----\n+test-private-value\n+-----END RSA PRIVATE KEY-----\n+tail🙂中文\n";
  const expected = redactPullRequestPatch(text);
  assert.doesNotMatch(expected, /test-access-value|test-key-value|test-client-value|test-embedded-value|test-private-value/u);
  assert.match(expected, /tail🙂中文/u);
  for (let split = 0; split <= text.length; split++) {
    const redactor = new PullRequestPatchRedactor();
    assert.equal(redactor.write(text.slice(0, split)) + redactor.write(text.slice(split)) + redactor.end(), expected);
  }
  const redactor = new PullRequestPatchRedactor();
  assert.equal([...text].map(char => redactor.write(char)).join("") + redactor.end(), expected);
  assert.equal(redactPullRequestPatch(expected), expected);
  assert.match(redactPullRequestPatch("Bearer short\n"), /Bearer short/u);
  assert.doesNotMatch(redactPullRequestPatch("-----BEGIN PRIVATE KEY-----\nunfinished-private-value"), /unfinished-private-value/u);
});

test("assignment redaction retains whitespace and multiline credential protection", () => {
  for (const text of [
    "+api_key:\n  multiline-value\n+tail\n",
    "client_secret\n  =\r\n  multiline-value\r\ntail\n",
    "authorization\napi_key=multiline-value\ntail\n",
  ]) {
    for (let split = 0; split <= text.length; split++) {
      const redactor = new PullRequestPatchRedactor();
      const output = redactor.write(text.slice(0, split)) + redactor.write(text.slice(split)) + redactor.end();
      assert.doesNotMatch(output, /multiline-value/u);
      assert.match(output, /\[REDACTED\]/u);
      assert.match(output, /tail/u);
    }
  }
});

test("keeps ordinary content and streams long values with bounded pending state", () => {
  const text = "public key\n-----BEGIN CERTIFICATE-----\nPUBLIC\n-----END CERTIFICATE-----\nconst bearerName = 'value';\n";
  assert.equal(redactPullRequestPatch(text), text);
  const redactor = new PullRequestPatchRedactor();
  let output = redactor.write("+api_key = ");
  for (let index = 0; index < 100; index++) {
    output += redactor.write("s".repeat(65536));
    assert.ok(redactor.linePending.length <= 20);
    assert.ok(redactor.bearerPending.length <= 8);
    assert.ok(redactor.keyPending.length <= 256);
  }
  output += redactor.write("\n+tail\n") + redactor.end();
  assert.equal(output, "+api_key = [REDACTED]\n+tail\n");
});

test("pages a >2 MiB single-line diff without lost Unicode, JSON escapes or duplicate progress", async t => {
  const data = await fixture(t, "开头🙂\\\"".repeat(190000) + "\nTAIL_BEHAVIOR_CHANGE\n");
  assert.ok(Buffer.byteLength(data.patch) > 2 * 1024 * 1024);
  const snapshot = await createDiffSnapshot(data.directory, data.args, env);
  let offset = 0, combined = "", count = 0;
  while (offset < snapshot.bytes) {
    const page = await readDiffPage(snapshot, metadata, offset);
    assert.ok(Buffer.byteLength(JSON.stringify(page, null, 2) + "\n") <= pullRequestPageBytes);
    assert.deepEqual(await readDiffPage(snapshot, metadata, offset), page);
    assert.equal(snapshot.readThrough, page.nextOffset);
    assert.ok(page.nextOffset > offset);
    combined += page.patch;
    offset = page.nextOffset;
    count++;
  }
  assert.ok(count > 1);
  assert.equal(combined, redactPullRequestPatch(data.patch));
  assert.equal(snapshot.lastPage.complete, true);
  await assert.rejects(readModelDiff(snapshot), /pr_diff_requires_reading/u);
  await assert.rejects(readDiffPage(snapshot, metadata, -1), /invalid_scm_diff_offset/u);
});

test("model input remains complete past 64 KiB and rejects only its own 256 KiB budget", async t => {
  const data = await fixture(t, "x".repeat(100000) + "\nLAST_CHANGED_BEHAVIOR\n");
  const snapshot = await createDiffSnapshot(data.directory, data.args, env);
  const patch = await readModelDiff(snapshot);
  assert.ok(snapshot.bytes > 64 * 1024 && snapshot.bytes < pullRequestModelBytes);
  assert.equal(patch, data.patch);
  assert.match(patch, /LAST_CHANGED_BEHAVIOR/u);
  await assert.rejects(readDiffPage(snapshot, metadata, 100), /invalid_scm_diff_offset/u);
  await chmod(snapshot.path, 0o600);
  await writeFile(snapshot.path, "tampered");
  await assert.rejects(readDiffPage(snapshot, metadata, 0), /pr_diff_expired/u);
  await assert.rejects(readModelDiff(snapshot), /pr_diff_expired/u);
});

test("failed or cancelled Git reads leave no published or partial snapshot", async t => {
  const data = await fixture(t, "changed\n");
  await assert.rejects(createDiffSnapshot(data.directory, ["-C", data.root, "diff", "nonexistent-revision"], env), /pr_diff_read_failed/u);
  assert.deepEqual(await readdir(data.directory), []);
  const controller = new AbortController();
  controller.abort();
  await assert.rejects(createDiffSnapshot(data.directory, data.args, env, controller.signal), /pr_diff_cancelled/u);
  assert.deepEqual(await readdir(data.directory), []);
  const recovered = await createDiffSnapshot(data.directory, data.args, env);
  assert.equal(await readModelDiff(recovered), data.patch);
});

test("exact 64 KiB and 256 KiB boundaries preserve the whole diff", async t => {
  const data = await fixture(t, "x\n");
  const overhead = Buffer.byteLength(data.patch) - 1;
  for (const size of [65535, 65536, 65537, 262143, 262144, 262145]) {
    await writeFile(join(data.root, "source.txt"), "x".repeat(size - overhead) + "\n");
    const snapshot = await createDiffSnapshot(data.directory, data.args, env);
    assert.equal(snapshot.bytes, size);
    let offset = 0, combined = "";
    do {
      const page = await readDiffPage(snapshot, metadata, offset);
      combined += page.patch;
      offset = page.nextOffset;
    } while (offset < snapshot.bytes);
    assert.equal(Buffer.byteLength(combined), size);
    if (size <= pullRequestModelBytes) assert.equal(await readModelDiff(snapshot), combined);
    else await assert.rejects(readModelDiff(snapshot), /pr_diff_requires_reading/u);
  }
});

test("cancelling an active stream removes partial files and permits a fresh read", async t => {
  const data = await fixture(t, "x".repeat(8 * 1024 * 1024) + "\n");
  const controller = new AbortController();
  const pending = createDiffSnapshot(data.directory, data.args, env, controller.signal);
  const cancelled = assert.rejects(pending, /pr_diff_cancelled/u);
  let sawPartial = false;
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    const names = await readdir(data.directory).catch(() => []);
    if (names.some(name => name.startsWith(".pending-"))) { sawPartial = true; break; }
    await new Promise(resolve => setImmediate(resolve));
  }
  controller.abort();
  await cancelled;
  assert.equal(sawPartial, true);
  assert.deepEqual(await readdir(data.directory), []);
  await writeFile(join(data.root, "source.txt"), "recovered\n");
  const recovered = await createDiffSnapshot(data.directory, data.args, env);
  assert.match(await readModelDiff(recovered), /recovered/u);
});
