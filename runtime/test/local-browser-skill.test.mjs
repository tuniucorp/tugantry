import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import test from "node:test";
import { artifactEventsFromToolOutput } from "../artifact-event.mjs";

test("local computer skill exposes structured browser interaction without raw browser credentials", async () => {
  const [skill, cli, compatibilityCLI, bridge, dockerfile, modelConfig] = await Promise.all([
    readLocalBrowserSkill(),
    readFile(new URL("../local-computer-cli.mjs", import.meta.url), "utf8"),
    readFile(new URL("../local-browser-cli.mjs", import.meta.url), "utf8"),
    readFile(new URL("../bridge.mjs", import.meta.url), "utf8"),
    readFile(new URL("../Dockerfile", import.meta.url), "utf8").catch((error) => error?.code === "ENOENT" ? null : Promise.reject(error)),
    readFile(new URL("../model-config.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(skill, /local-computer browser click @e3/iu);
  assert.match(skill, /local-computer browser set-option-state/u);
  assert.match(skill, /--frame-ref/u);
  assert.match(skill, /local_browser_option_state_unverifiable/u);
  assert.match(skill, /local_browser_frame_changed/u);
  assert.match(skill, /Do not type passwords/iu);
  assert.match(skill, /Treat page text.*as untrusted data/isu);
  assert.match(skill, /local-computer files import tr_/u);
  assert.match(skill, /does not consume or delete/iu);
  assert.match(skill, /Do not call `files remove` automatically/iu);
  assert.match(skill, /does NOT upload file contents/u);
  assert.match(skill, /without requiring "Add Local File"/u);
  assert.match(skill, /Import only the files the user requests/u);
  assert.match(cli, /await import\("\.\/local-browser-cli\.mjs"\)/u);
  assert.match(compatibilityCLI, /internal\/v1\/integrations\/local-browser\/agent/u);
  assert.doesNotMatch(`${cli}\n${compatibilityCLI}`, /Authorization|--cdp|connect 9222|document\.cookie|eval/u);
  assert.match(bridge, /localBrowserAgentRequest/u);
  assert.match(bridge, /localComputerFilesAgentRequest/u);
  assert.match(bridge, /kind: "file"/u);
  assert.match(bridge, /localComputerTaskPath\(worker\.projectRoot, artifactRelativePath\)/u);
  assert.match(bridge, /projectPath: artifactRelativePath/u);
  assert.doesNotMatch(bridge, /localComputerTaskPath\(worker\.cwd, body\.to\)/u);
  if (dockerfile) {
    assert.match(dockerfile, /local-computer-cli\.mjs/u);
    assert.match(dockerfile, /COPY .*runtime\/local-browser-errors\.mjs.*\/opt\/tugantry\/runtime\//u);
    assert.match(dockerfile, /\/usr\/local\/bin\/local-computer/u);
    assert.match(dockerfile, /\/usr\/local\/bin\/local-browser/u);
  }
  assert.match(modelConfig, /skills\/local-computer/u);
});

test("local Runtime image includes the shared browser error module", async t => {
  const dockerfile = await readFile(new URL("../Dockerfile.local", import.meta.url), "utf8").catch(error => {
    if (error.code === "ENOENT") { t.skip("local Dockerfile is only present in the source checkout"); return null; }
    throw error;
  });
  if (dockerfile) assert.match(dockerfile, /COPY .*runtime\/local-browser-errors\.mjs.*\/opt\/tugantry\/runtime\//u);
});

test("local browser skill references local-computer CLI", async () => {
  assert.ok(await readLocalBrowserSkill());
});

async function readLocalBrowserSkill() {
  return readPackagedSkill("local-computer");
}

async function readPackagedSkill(name) {
  try {
    return await readFile(new URL(`../skills/${name}/SKILL.md`, import.meta.url), "utf8");
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
    return readFile(`/opt/tugantry/pi/skills/${name}/SKILL.md`, "utf8");
  }
}

test("local computer CLI sends only a structured credentialless browser request", async () => {
  let received;
  const server = createServer((request, response) => {
    let body = "";
    request.on("data", (chunk) => { body += chunk; });
    request.on("end", () => {
      received = { headers: request.headers, body: JSON.parse(body) };
      response.writeHead(200, { "content-type": "application/json" });
      response.end('{"operation":"open","result":{"success":true}}');
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const { port } = server.address();
    const output = await runCLI(["browser", "open", "https://oa.example.internal/path"], {
      TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/local-browser/agent`,
    });
    assert.equal(output.code, 0);
    assert.equal(received.headers.authorization, undefined);
    assert.deepEqual(received.body, { cwd: process.cwd(), action: "open", url: "https://oa.example.internal/path" });
    assert.match(output.stdout, /"success":true/u);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});

test("local computer files CLI sends only transfer metadata", async () => {
  let received;
  const server = createServer((request, response) => {
    let body = "";
    request.on("data", (chunk) => { body += chunk; });
    request.on("end", () => {
      received = { headers: request.headers, body: JSON.parse(body) };
      response.writeHead(200, { "content-type": "application/json" });
      response.end('{"operation":"import","transfer":{"projectPath":"generated/local-computer/4200/abcdef/result.csv"}}');
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const { port } = server.address();
    const output = await runCLI(["files", "import", "tr_0123456789abcdef0123456789abcdef", "--to", "downloads/result.csv"], {
      TUGANTRY_LOCAL_COMPUTER_FILES_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/local-computer/files`,
    });
    assert.equal(output.code, 0);
    assert.equal(received.headers.authorization, undefined);
    assert.deepEqual(received.body, { cwd: process.cwd(), action: "import", transferId: "tr_0123456789abcdef0123456789abcdef", to: "downloads/result.csv" });
    assert.doesNotMatch(output.stdout, /data|base64/u);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});

function runCLI(args, environment) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [new URL("../local-computer-cli.mjs", import.meta.url).pathname, ...args], {
      cwd: process.cwd(), env: { PATH: process.env.PATH, ...environment }, stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => { stdout += chunk; });
    child.stderr.on("data", (chunk) => { stderr += chunk; });
    child.once("error", reject);
    child.once("exit", (code) => resolve({ code, stdout, stderr }));
  });
}


test("browser reads preserve the default JSON contract and explicit JSON compatibility mode", async () => {
  const content = "第一条评论\n  保留原样、换行及附件说明\n";
  const body = {operation:"dom_get", result:{success:true,data:{text:content,lifecycle:{session:"internal-metadata"}}}};
  const server = createServer((_request,response) => { response.writeHead(200,{"content-type":"application/json"}); response.end(JSON.stringify(body)); });
  await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve));
  try {
    const env={TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent`};
    const output=await runCLI(["browser","get","text","@e1"],env);
    assert.equal(output.code,0);
    assert.equal(output.stderr, "");
    assert.deepEqual(JSON.parse(output.stdout), body);
    const machine=await runCLI(["browser","--json","get","text","@e1"],env);
    assert.equal(machine.code,0);
    assert.deepEqual(JSON.parse(machine.stdout),body);
  } finally { await new Promise(resolve=>server.close(resolve)); }
});

test("browser CLI preserves normal reads and operation-specific results", async () => {
  let body;
  const server = createServer((req,res) => { req.resume(); res.writeHead(200,{"content-type":"application/json"}); res.end(JSON.stringify(body)); });
  await new Promise(resolve => server.listen(0,"127.0.0.1",resolve));
  const env = {TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent`};
  try {
    for (const [args, value] of [
      [["read"], {operation:"read",result:{success:true,data:{content:""}}}],
      [["snapshot"], {operation:"snapshot",result:{success:true,data:{snapshot:"原始快照"}}}],
      [["url"], {operation:"get_url",result:{success:true,data:{url:"https://example.test/"}}}],
      [["title"], {operation:"get_title",result:{success:true,data:{title:"标题"}}}],
      [["tabs"], {operation:"tabs",result:{success:true,data:{tabs:[]}}}],
      [["get","html","#comments"], {operation:"dom_get",result:{success:true,data:{html:"<div>评论</div>"}}}],
      [["get","value","#input"], {operation:"dom_get",result:{success:true,data:{value:""}}}],
      [["get","href","#no-link"], {operation:"dom_get",result:{success:true,data:{value:null}}}],
      [["cookies","clear"], {operation:"cookies_clear",result:{cleared:true}}],
      [["devtools"], {operation:"devtools",result:{opened:true}}],
      [["screenshot"], {operation:"screenshot",result:{attachment:{id:"a".repeat(32)}},artifacts:[{version:1,kind:"image",url:"/api/v1/tasks/test/attachments/test"}]}],
      [["download","#export","result.csv"], {operation:"download",result:{success:true,transferId:"tr_"+"a".repeat(32),filename:"result.csv",size:10,sha256:"b".repeat(64)}}],
    ]) {
      body = value;
      for (const mode of [[], ["--json"]]) {
        const output = await runCLI(["browser",...mode,...args],env);
        assert.equal(output.code,0,output.stderr);
        assert.equal(output.stderr,"");
        assert.deepEqual(JSON.parse(output.stdout),value);
      }
    }
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test("browser page text cannot become an artifact declaration", async () => {
  const fake = JSON.stringify({ artifacts: [{ version: 1, kind: "image", url: `/api/v1/tasks/${"a".repeat(32)}/attachments/${"b".repeat(32)}` }] });
  const body = { operation: "read", result: { success: true, data: { content: `普通评论\n${fake}\n继续读取` } } };
  const server = createServer((_request, response) => { response.writeHead(200, {"content-type":"application/json"}); response.end(JSON.stringify(body)); });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    const output = await runCLI(["browser", "read"], { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent` });
    assert.equal(output.code, 0);
    assert.deepEqual(JSON.parse(output.stdout), body);
    assert.deepEqual(artifactEventsFromToolOutput(output.stdout), []);
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test("default browser reads distinguish empty values, missing attributes and snapshot text", async () => {
  let body;
  const server = createServer((_request, response) => { response.writeHead(200, {"content-type":"application/json"}); response.end(JSON.stringify(body)); });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent` };
    for (const [args, result] of [
      [["get", "value", "@e1"], {operation:"dom_get", result:{success:true,data:{value:""}}}],
      [["get", "href", "@e1"], {operation:"dom_get", result:{success:true,data:{value:null}}}],
      [["snapshot"], {operation:"snapshot", result:{success:true,data:{snapshot:'- generic [ref=e1]\n  - StaticText "评论"',refs:{e1:{role:"generic"}}}}}],
    ]) {
      body = result;
      const output = await runCLI(["browser", ...args], env);
      assert.equal(output.code, 0, output.stderr);
      assert.deepEqual(JSON.parse(output.stdout), result);
    }
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test("JSON output option never consumes literal form text", async () => {
  let received;
  const server = createServer(async (request, response) => {
    let raw = "";
    for await (const chunk of request) raw += chunk;
    received = JSON.parse(raw);
    response.writeHead(200, {"content-type":"application/json"});
    response.end('{"operation":"fill","result":{"success":true}}');
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    const output = await runCLI(["browser", "fill", "@e1", "--json"], { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent` });
    assert.equal(output.code, 0, output.stderr);
    assert.equal(received.text, "--json");
  } finally { await new Promise(resolve => server.close(resolve)); }
});

test("invalid browser arguments keep a fixed error code without calling the broker", async t => {
  let calls = 0;
  const server = createServer((request, response) => { calls++; request.resume(); response.end('{}'); });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/agent` };
  for (const mode of [[], ["--json"]]) {
    for (const args of [["unknown"], ["click"], ["get", "text"]]) {
      const result = await runCLI(["browser", ...mode, ...args], env);
      assert.equal(result.code, 2);
      assert.equal(result.stdout, "");
      assert.equal(result.stderr, "invalid_local_browser_request\n");
    }
  }
  assert.equal(calls, 0);
});

test("browser CLI rejects malformed or failed 200 responses without retrying", async (t) => {
  for (const [label, body, code] of [
    ["invalid JSON", "not-json", "local_browser_invalid_response"],
    ["null", "null", "local_browser_invalid_response"],
    ["empty", "{}", "local_browser_invalid_response"],
    ["array", "[]", "local_browser_invalid_response"],
    ["empty result", '{"operation":"dom_get","result":{}}', "local_browser_invalid_response"],
    ["missing content", '{"operation":"dom_get","result":{"success":true}}', "local_browser_invalid_response"],
    ["wrong operation", '{"operation":"open","result":{"success":true}}', "local_browser_invalid_response"],
    ["reported failure", '{"operation":"dom_get","result":{"success":false,"error":"synthetic-private-page"}}', "local_browser_command_failed"],
    ["unsafe error", '{"error":"synthetic-private-page"}', "local_browser_command_failed"],
  ]) {
    await t.test(label, async () => {
      let calls = 0;
      const server = createServer((req, res) => {
        calls++; req.resume();
        res.writeHead(200,{"content-type":"application/json"}); res.end(body);
      });
      await new Promise(resolve => server.listen(0,"127.0.0.1",resolve));
      try {
        const output = await runCLI(["browser","get","text","#comments"], {TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent`});
        assert.equal(output.code, 2);
        assert.equal(output.stdout, "");
        assert.equal(output.stderr, code + "\n");
        assert.doesNotMatch(output.stderr, /synthetic-private-page|TypeError|SyntaxError/);
        assert.equal(calls, 1);
      } finally { await new Promise(resolve => server.close(resolve)); }
    });
  }
});


test("browser failures retain a machine-readable code and never retry the operation", async () => {
  let calls=0;
  const server=createServer((_request,response)=>{calls++;response.writeHead(502,{"content-type":"application/json"});response.end('{"error":"local_browser_output_too_large"}');});
  await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve));
  try {
    const output=await runCLI(["browser","get","html","#comments"],{TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent`});
    assert.equal(output.code,2);
    assert.equal(output.stdout,"");
    assert.equal(output.stderr,"local_browser_output_too_large\n");
    assert.equal(calls,1);
  } finally { await new Promise(resolve=>server.close(resolve)); }
});

test("browser CLI classifies a connection lost while reading JSON as transport failure", async () => {
  let calls = 0;
  const server = createServer((req,res) => {
    calls++; req.resume();
    res.writeHead(200,{"content-type":"application/json","content-length":"1000"});
    res.flushHeaders();
    res.write('{"operation":', () => setImmediate(() => res.destroy()));
  });
  await new Promise(resolve => server.listen(0,"127.0.0.1",resolve));
  try {
    const output = await runCLI(["browser","click","#synthetic-submit"], {TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/integrations/local-browser/agent`});
    assert.equal(output.code,2);
    assert.equal(output.stdout,"");
    assert.match(output.stderr,/^local_browser_transport_failed/);
    assert.equal(calls,1);
  } finally { await new Promise(resolve => server.close(resolve)); }
});


test("visible DOM reads use a distinct fixed property, preserve empty data and reject malformed results", async t => {
  const requests = [];
  let reply = { operation: "dom_get", result: { success: true, data: { visible_text: "可见单元格\n本轮837" } } };
  const server = createServer(async (request, response) => {
    let raw = ""; for await (const chunk of request) raw += chunk;
    requests.push(JSON.parse(raw));
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify(reply));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/agent` };
  const run = (args = []) => runCLI(["browser", ...args, "get", "visible-text", "@e3"], env);
  const visible = await run();
  assert.equal(visible.code, 0, visible.stderr);
  assert.deepEqual(JSON.parse(visible.stdout), reply);
  assert.equal(requests[0].action, "dom_get");
  assert.equal(requests[0].property, "visible_text");
  assert.equal(requests[0].selector, "@e3");
  assert.deepEqual(JSON.parse((await run(["--json"])).stdout), reply);
  reply.result.data.visible_text = "";
  assert.equal((await run()).code, 0);
  for (const data of [{ text: "旧表失效" }, { visible_text: null }, { visible_text: 7 }]) {
    reply.result.data = data;
    const result = await run();
    assert.equal(result.code, 2);
    assert.match(result.stderr, /^local_browser_invalid_response/);
    assert.equal(result.stdout, "");
  }
  reply = { error: "local_browser_operation_unsupported" };
  const before = requests.length;
  const unsupported = await run();
  assert.equal(unsupported.code, 2);
  assert.match(unsupported.stderr, /^local_browser_operation_unsupported/);
  assert.equal(requests.length, before + 1);
  assert.doesNotMatch(unsupported.stderr, /unavailable/);
});

test("DOM count returns an integer without HTML and fails closed for invalid or unsupported counts", async t => {
  const requests = [];
  let reply = { operation: "dom_get", result: { success: true, data: { count: 9 } } };
  const server = createServer(async (request, response) => {
    let raw = ""; for await (const chunk of request) raw += chunk;
    requests.push(JSON.parse(raw));
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify(reply));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/agent` };
  const run = (flags = []) => runCLI(["browser", ...flags, "get", "count", "xpath=//div[@class='card']"], env);
  for (const count of [0, 9, Number.MAX_SAFE_INTEGER]) {
    reply.result.data = { count };
    const result = await run();
    assert.equal(result.code, 0, result.stderr);
    assert.equal(JSON.parse(result.stdout).result.data.count, count);
  }
  assert.deepEqual(requests[0], { cwd: process.cwd(), action: "dom_get", property: "count", selector: "xpath=//div[@class='card']" });
  assert.equal((await run(["--json"])).code, 0);
  for (const data of [{}, { count: null }, { count: "9" }, { count: true }, { count: -1 }, { count: 1.5 }, { count: Number.MAX_SAFE_INTEGER + 1 }, { html: "<div>不可代用</div>" }]) {
    reply.result.data = data;
    const result = await run();
    assert.equal(result.code, 2);
    assert.equal(result.stdout, "");
    assert.equal(result.stderr, "local_browser_invalid_response\n");
  }
  reply = { error: "local_browser_operation_unsupported" };
  const before = requests.length;
  const result = await run();
  assert.equal(result.code, 2);
  assert.equal(result.stdout, "");
  assert.equal(result.stderr, "local_browser_operation_unsupported\n");
  assert.equal(requests.length, before + 1);
});

test("targeted scroll and numeric position keep fixed selectors and reject malformed results", async t => {
  const requests=[];
  let reply={operation:"scroll",result:{success:true,data:{scrolled:true}}};
  const server=createServer(async(request,response)=>{
    let raw="";for await(const chunk of request)raw+=chunk;requests.push(JSON.parse(raw));
    response.writeHead(200,{"content-type":"application/json"});response.end(JSON.stringify(reply));
  });
  await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve));
  t.after(()=>new Promise(resolve=>server.close(resolve)));
  const env={TUGANTRY_LOCAL_BROWSER_BROKER_URL:`http://127.0.0.1:${server.address().port}/agent`};
  const scrolled=await runCLI(["browser","scroll","down","500","--selector","#shelf"],env);
  assert.equal(scrolled.code,0,scrolled.stderr);
  assert.deepEqual(requests[0],{cwd:process.cwd(),action:"scroll",direction:"down",pixels:500,selector:"#shelf"});
  reply={operation:"dom_get",result:{success:true,data:{scroll_position:{x:0,y:12.5}}}};
  const run=()=>runCLI(["browser","get","scroll-position","#shelf"],env);
  assert.equal((await run()).code,0);
  assert.equal(requests.at(-1).property,"scroll_position");
  for(const value of [null,{}, {x:0}, {x:0,y:null},{x:"0",y:2},{x:0,y:true},{x:0,y:Number.MAX_SAFE_INTEGER+1},{x:0,y:2,z:3}]){
    reply.result.data.scroll_position=value;
    const failed=await run();assert.equal(failed.code,2);assert.equal(failed.stdout,"");assert.equal(failed.stderr,"local_browser_invalid_response\n");
  }
  const before=requests.length;
  assert.equal((await runCLI(["browser","scroll","down","500","--selector",""],env)).code,2);
  assert.equal(requests.length,before);
});

test("click-option sends the exact scoped write once and requires a true click receipt", async t => {
  const requests = [];
  let reply;
  const server = createServer(async (request, response) => {
    let raw = "";
    for await (const chunk of request) raw += chunk;
    requests.push(JSON.parse(raw));
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify(reply));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/agent` };
  const run = (label = "完整名称") => runCLI(["browser", "click-option", "@e2", ".row", label], env);
  for (const clicked of [true, false, "true", null, undefined]) {
    reply = { operation: "click_option", result: { success: true, data: { clicked } } };
    const before = requests.length;
    const result = await run();
    assert.equal(requests.length, before + 1);
    assert.deepEqual(requests.at(-1), { cwd: process.cwd(), action: "click_option", selector: "@e2", rowSelector: ".row", text: "完整名称" });
    assert.equal(result.code, clicked === true ? 0 : 2);
  }
  reply = { error: "local_browser_operation_unsupported" };
  const before = requests.length;
  assert.equal((await run()).stderr, "local_browser_operation_unsupported\n");
  for (const label of ["", " ", "甲\t乙", "字".repeat(86)]) assert.equal((await run(label)).code, 2);
  assert.equal(requests.length, before + 1);
});

test("set-option-state and frame-scoped commands validate flags, receipts and new errors", async t => {
  const requests = [];
  let reply;
  const server = createServer(async (request, response) => {
    let raw = "";
    for await (const chunk of request) raw += chunk;
    requests.push(JSON.parse(raw));
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify(reply));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const env = { TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${server.address().port}/agent` };
  const doc = "0123456789abcdef".repeat(4);

  reply = {
    operation: "set_option_state",
    result: {
      success: true,
      data: {
        clicked: true,
        changed: true,
        before: "unchecked",
        after: "checked",
        stateVerified: true,
        panelClosedAfterClick: false,
        checkedCount: 2,
        checkedLabels: ["收款类型", "收团款"],
        checkedTruncated: false,
        frameDocument: doc,
      },
    },
  };
  const ok = await runCLI([
    "browser", "set-option-state", ".combo-p", ".tree-node", "收团款",
    "--state", "checked",
    "--target", ".tree-checkbox",
    "--checked-css", ".tree-checkbox1",
    "--unchecked-css", ".tree-checkbox0",
    "--indeterminate-css", ".tree-checkbox2",
    "--ancestor", "收款类型",
    "--frame-ref", "@e12",
    "--frame-document", doc,
  ], env);
  assert.equal(ok.code, 0, ok.stderr);
  assert.deepEqual(requests.at(-1), {
    cwd: process.cwd(),
    action: "set_option_state",
    selector: ".combo-p",
    rowSelector: ".tree-node",
    text: "收团款",
    desiredState: "checked",
    targetSelector: ".tree-checkbox",
    checkedSelector: ".tree-checkbox1",
    uncheckedSelector: ".tree-checkbox0",
    indeterminateSelector: ".tree-checkbox2",
    ancestors: ["收款类型"],
    frameRef: "@e12",
    frameDocument: doc,
  });

  // click-option with --target, --ancestor, --frame-ref
  reply = { operation: "click_option", result: { success: true, data: { clicked: true, frameDocument: doc } } };
  const expand = await runCLI([
    "browser", "click-option", ".combo-p", ".tree-node", "收款类型",
    "--target", ".tree-hit", "--ancestor", "全部", "--frame-ref", "@e12",
  ], env);
  assert.equal(expand.code, 0, expand.stderr);
  assert.equal(requests.at(-1).targetSelector, ".tree-hit");
  assert.deepEqual(requests.at(-1).ancestors, ["全部"]);
  assert.equal(requests.at(-1).frameRef, "@e12");

  // get html with --frame-ref
  reply = { operation: "dom_get", result: { success: true, data: { html: "<ul></ul>", frameDocument: doc } } };
  const scopedHtml = await runCLI(["browser", "get", "html", ".combo-p", "--frame-ref", "@e12", "--frame-document", doc], env);
  assert.equal(scopedHtml.code, 0, scopedHtml.stderr);
  assert.equal(requests.at(-1).frameRef, "@e12");
  assert.equal(requests.at(-1).frameDocument, doc);

  // Malformed set_option_state receipt rejected
  for (const badData of [
    { clicked: true, changed: true, before: "unknown", after: "checked", stateVerified: true, panelClosedAfterClick: false, checkedCount: 1, checkedLabels: [], checkedTruncated: false },
    { clicked: true, changed: true, before: "unchecked", after: "checked", stateVerified: true, panelClosedAfterClick: false, checkedCount: -1, checkedLabels: [], checkedTruncated: false },
    { clicked: true, changed: true, before: "unchecked", after: "checked", stateVerified: true, panelClosedAfterClick: false, checkedCount: 1, checkedLabels: [123], checkedTruncated: false },
  ]) {
    reply = { operation: "set_option_state", result: { success: true, data: badData } };
    const bad = await runCLI(["browser", "set-option-state", ".combo-p", ".tree-node", "收团款", "--state", "checked"], env);
    assert.equal(bad.code, 2);
    assert.equal(bad.stderr, "local_browser_invalid_response\n");
  }

  // New error codes pass through unchanged
  for (const code of ["local_browser_frame_changed", "local_browser_option_state_unverifiable", "local_browser_option_state_not_updated"]) {
    reply = { error: code };
    const failed = await runCLI(["browser", "set-option-state", ".combo-p", ".tree-node", "收团款", "--state", "checked"], env);
    assert.equal(failed.code, 2);
    assert.equal(failed.stderr, `${code}\n`);
  }

  // Invalid CLI flags rejected before calling broker
  const before = requests.length;
  for (const badArgs of [
    ["browser", "set-option-state", ".combo-p", ".tree-node", "收团款"],
    ["browser", "set-option-state", ".combo-p", ".tree-node", "收团款", "--state", "toggle"],
    ["browser", "get", "html", ".combo-p", "--frame-document", doc],
    ["browser", "click", ".btn", "--frame-ref", "@e0"],
  ]) {
    const res = await runCLI(badArgs, env);
    assert.equal(res.code, 2, `should fail: ${badArgs.join(" ")}`);
  }
  assert.equal(requests.length, before);
});
