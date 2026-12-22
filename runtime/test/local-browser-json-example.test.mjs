import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { createBashToolDefinition } from "@earendil-works/pi-coding-agent";

const quote = value => `'${value.replaceAll("'", "'\"'\"'")}'`;

async function readLocalComputerSkill() {
  try {
    return await readFile(new URL("../skills/local-computer/SKILL.md", import.meta.url), "utf8");
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
    return readFile("/opt/tugantry/pi/skills/local-computer/SKILL.md", "utf8");
  }
}

test("documented Python browser reader uses the correct field and stops before parsing failures", async t => {
  const skill = await readLocalComputerSkill();
  const examples = [...skill.matchAll(/<!-- local-browser-json-example -->\s*```python\n([\s\S]*?)\n```/gu)];
  assert.equal(examples.length, 1, "execute the single documented example without rewriting it");
  const root = await realpath(await mkdtemp(join(tmpdir(), "tugantry-browser-json-example-")));
  t.after(() => rm(root, { recursive: true, force: true }));
  const bin = join(root, "bin");
  await mkdir(bin);
  const cli = fileURLToPath(new URL("../local-computer-cli.mjs", import.meta.url));
  const cliCommand = `${quote(process.execPath)} ${quote(cli)} "$@"`;
  await writeFile(join(bin, "local-computer"), `#!/bin/sh\nexec ${cliCommand}\n`, { mode: 0o755 });
  await writeFile(join(root, "example.py"), examples[0][1]);
  // Observe parsing from outside the unchanged documentation example. Each run
  // has a fresh Python process; the real CLI is a separate Node subprocess.
  await writeFile(join(root, "observe.py"), `import json
import runpy

original_loads = json.loads
def observed_loads(*args, **kwargs):
    with open("parse-count", "a", encoding="utf-8") as counter:
        counter.write("1\\n")
    return original_loads(*args, **kwargs)

json.loads = observed_loads
runpy.run_path("example.py", run_name="__main__")
`);
  let reply;
  const requests = [];
  const broker = createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    requests.push(JSON.parse(raw));
    if (reply.disconnect) { req.socket.destroy(); return; }
    res.writeHead(reply.status ?? 200, { "content-type": "application/json" });
    res.end(typeof reply.body === "string" ? reply.body : JSON.stringify(reply.body));
  });
  await new Promise(resolve => broker.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => broker.close(resolve)));
  const tool = createBashToolDefinition(root, {
    spawnHook: context => ({ ...context, env: {
      PATH: [bin, dirname(process.execPath), process.env.PATH].join(delimiter),
      PYTHONIOENCODING: "utf-8",
      TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${broker.address().port}/internal/v1/integrations/local-browser/agent`,
    } }),
  });

  await t.test("help exposes both exact JSON paths without calling the broker", async () => {
    const result = await tool.execute("browser-help", { command: "local-computer browser --help", timeout: 10 });
    const output = result.content.find(item => item.type === "text").text;
    assert.match(output, /get visible-text → result\.data\.visible_text/u);
    assert.match(output, /get text → result\.data\.text/u);
    assert.match(output, /先检查退出码/u);
    assert.match(skill, /`get visible-text SELECTOR` \| `result\.data\.visible_text`/u);
    assert.match(skill, /`get text SELECTOR` \| `result\.data\.text`/u);
    assert.equal(requests.length, 0);
  });

  const visibleText = "中文正文\n  保留空白与换行\n";
  const success = text => ({ operation: "dom_get", result: { success: true, data: { visible_text: text, text: "错误字段诱饵" } } });
  for (const scenario of [
    { name: "correct field with distinct text field", body: success(visibleText), text: visibleText },
    { name: "legitimate empty text", body: success(""), text: "" },
    { name: "missing field", body: { operation: "dom_get", result: { success: true, data: { text: "不可代用" } } }, error: "local_browser_invalid_response" },
    { name: "wrong field type", body: success(null), error: "local_browser_invalid_response" },
    { name: "invalid JSON", body: "not-json", error: "local_browser_invalid_response" },
    { name: "reported failure with HTTP 200", body: { operation: "dom_get", result: { success: false } }, error: "local_browser_command_failed" },
    { name: "output too large", status: 502, body: { error: "local_browser_output_too_large" }, error: "local_browser_output_too_large" },
    { name: "transport failure", disconnect: true, error: "local_browser_transport_failed" },
  ]) {
    await t.test(scenario.name, async () => {
      reply = scenario;
      const before = requests.length;
      await writeFile(join(root, "parse-count"), "");
      const execution = tool.execute(scenario.name, { command: "python3 observe.py", timeout: 10 });
      if (scenario.error) {
        await assert.rejects(execution, error => {
          assert.ok(error.message.includes(scenario.error), error.message);
          assert.match(error.message, /Command exited with code 2/u);
          assert.doesNotMatch(error.message, /JSONDecodeError|Traceback|Browser visible_text/u);
          return true;
        });
        assert.equal(await readFile(join(root, "parse-count"), "utf8"), "");
      } else {
        const result = await execution;
        assert.equal(result.content.find(item => item.type === "text").text,
          `Browser visible_text:\n${scenario.text.split("\n").map(line => `│ ${line}`).join("\n")}\n`);
        assert.equal(await readFile(join(root, "parse-count"), "utf8"), "1\n");
      }
      assert.equal(requests.length, before + 1, "failed browser calls must not be retried");
      assert.deepEqual(requests.at(-1), { cwd: root, action: "dom_get", property: "visible_text", selector: "@e2" });
    });
  }

  await t.test("nonzero exit wins over plausible residual stdout", async () => {
    reply = { status: 502, body: { error: "local_browser_output_too_large" } };
    const before = requests.length;
    // The actual CLI still fails normally. Only this test wrapper adds stale
    // output, checking the example does not trust stdout ahead of the exit code.
    const residual = JSON.stringify(success("不得使用的残留正文"));
    await writeFile(join(bin, "local-computer"), `#!/bin/sh\n${cliCommand}\nbrowser_status=$?\nprintf '%s\\n' ${quote(residual)}\nexit "$browser_status"\n`, { mode: 0o755 });
    await writeFile(join(root, "parse-count"), "");
    await assert.rejects(tool.execute("browser-residual", { command: "python3 observe.py", timeout: 10 }), error => {
      assert.match(error.message, /local_browser_output_too_large/u);
      assert.match(error.message, /Command exited with code 2/u);
      assert.doesNotMatch(error.message, /不得使用的残留正文|JSONDecodeError|Traceback/u);
      return true;
    });
    assert.equal(await readFile(join(root, "parse-count"), "utf8"), "");
    assert.equal(requests.length, before + 1);
  });
});
