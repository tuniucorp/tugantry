// 手工真实扫码验证；仅在用户明确授权后运行，不进入自动测试或正式镜像。
// node workers/xiaohongshu-worker/test/local-auth-check.mjs --allow-real-login [--memory-mib=1024] [--browser=firefox]
import { execFile } from "node:child_process";
import { randomBytes, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import { promisify } from "node:util";

if (!process.argv.includes("--allow-real-login")) throw new Error("real login requires explicit user authorization");
const memoryOption = process.argv.slice(2).find((arg) => arg.startsWith("--memory-mib="));
const memoryMiB = memoryOption ? Number(memoryOption.slice("--memory-mib=".length)) : 512;
if (![512, 1024].includes(memoryMiB)) throw new Error("only the reviewed 512 MiB or 1024 MiB local comparisons are supported");
// 默认保留历史512Mi对照；按当前主VAT验证需显式传入--memory-mib=1024。
const profile = memoryMiB === 512 ? "legacy-vat" : "vat";
const browserOption = process.argv.slice(2).find((arg) => arg.startsWith("--browser="));
const browserName = browserOption ? browserOption.slice("--browser=".length) : "camoufox";
const browsers = new Map([
  ["camoufox", { image: "tugantry/xiaohongshu-worker:qr-single-fixed", label: "Camoufox 152.0.4-beta.30" }],
  ["firefox", { image: "tugantry/xiaohongshu-worker:existing-firefox-local", label: "公司已有 Firefox（revision 1533）" }],
]);
const browser = browsers.get(browserName);
if (!browser) throw new Error("only explicitly reviewed local browser variants are supported");
const exec = promisify(execFile);
const image = browser.image;
const principal = "local-authorized-qr-verification";
const workerToken = randomBytes(32).toString("hex");
const viewerToken = randomBytes(32).toString("hex");
const csrf = randomBytes(32).toString("hex");
const nonce = randomBytes(24).toString("base64");
const state = { state: "idle", error: "", stage: "", qrImage: "", expiresAt: "", verified: null, cleaned: false };
const metrics = { limitBytes: memoryMiB * 1024 * 1024, currentBytes: null, peakBytes: null, oom: 0, oomKill: 0, temporaryKiB: null };
let container, workerURL, origin, starting = false, polling = false, verifying = false, finished = false, sampling = false;
let memoryTimer, statusTimer, lifeTimer;
let samplingDone = Promise.resolve();
const docker = async (args) => (await exec("docker", args, { maxBuffer: 1024 * 1024, timeout: 20_000 })).stdout;
const equal = (value, expected) => { const a = Buffer.from(value || ""); const b = Buffer.from(expected); return a.length === b.length && timingSafeEqual(a, b); };
const safeErrors = new Set(["browser_unavailable", "browser_launch_failed", "qr_expired", "status_poll_failed", "confirmation_missing_user", "session_completion_failed", "cookie_incomplete", "verification_required", "risk_controlled", "upstream_response_invalid", "upstream_api_error", "authorization_interrupted"]);
const diagnostics = () => ({ state: state.state, error: state.error, stage: state.stage, verified: state.verified, cleaned: state.cleaned, ...metrics, architecture: "arm64", browser: browserName, profile, cpuLimit: 0.4, productionTouched: false, realUserInformationExposed: false });
function log(event) { console.log(JSON.stringify({ event, ...diagnostics() })); }

async function worker(path, body) {
  const response = await fetch(workerURL + path, { method: "POST", headers: { authorization: "Bearer " + workerToken, "content-type": "application/json" }, body: JSON.stringify(body), signal: AbortSignal.timeout(40_000) });
  const data = await response.json();
  if (!response.ok) throw new Error("worker_request_failed");
  return data;
}

async function sample() {
  if (!container || state.cleaned) return;
  if (sampling) { await samplingDone; return sample(); }
  sampling = true;
  let completeSample;
  samplingDone = new Promise((resolve) => { completeSample = resolve; });
  try {
    const lines = (await docker(["exec", container, "cat", "/sys/fs/cgroup/memory.current", "/sys/fs/cgroup/memory.peak", "/sys/fs/cgroup/memory.events"])).trim().split("\n");
    const values = Object.fromEntries(lines.slice(2).map((line) => { const [key, value] = line.split(" "); return [key, Number(value)]; }));
    metrics.currentBytes = Number(lines[0]);
    metrics.peakBytes = Math.max(metrics.peakBytes || 0, Number(lines[1]));
    metrics.oom = values.oom || 0;
    metrics.oomKill = values.oom_kill || 0;
    metrics.temporaryKiB = Number((await docker(["exec", container, "du", "-sk", "/tmp"])).split(/\s+/)[0]);
  } catch {
    try {
      const value = JSON.parse(await docker(["inspect", container, "--format", "{{json .State}}"]));
      if (value.OOMKilled) metrics.oomKill = Math.max(1, metrics.oomKill);
    } catch {}
  } finally { sampling = false; completeSample(); }
}

async function cleanup() {
  clearInterval(memoryTimer); clearInterval(statusTimer);
  if (!container || state.cleaned) return;
  try { await docker(["rm", "-fv", container]); state.cleaned = true; }
  catch { state.error = "cleanup_failed"; }
  state.qrImage = "";
}

async function finish(error) {
  if (finished) return;
  finished = true;
  await sample();
  if (error) { state.state = "failed"; state.error = metrics.oomKill ? "memory_limit" : error; }
  await cleanup();
  log("local_real_login_finished");
}

async function acceptStatus(data) {
  if (finished) return;
  const previous = state.state;
  state.state = ["starting", "pending", "scanned", "confirming", "persisting", "authorized", "failed", "not_authorized"].includes(data.state) ? data.state : "failed";
  state.error = safeErrors.has(data.error) ? data.error : "";
  state.stage = typeof data.stage === "string" && /^[a-z_]{0,40}$/.test(data.stage) ? data.stage : "";
  state.expiresAt = typeof data.expiresAt === "string" && Number.isFinite(Date.parse(data.expiresAt)) ? data.expiresAt : "";
  state.qrImage = typeof data.qrImage === "string" && data.qrImage.length <= 192 * 1024 && /^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(data.qrImage) ? data.qrImage : "";
  if (previous !== state.state) log("local_real_login_state");
  if (state.state === "failed") { await finish(state.error || "authorization_failed"); return; }
  if (data.state === "persisting" && data.bundle && !verifying) {
    verifying = true;
    state.qrImage = "";
    // Keep the bundle only in the disposable Worker, never in a browser or file.
    await worker("/v1/auth/ack", { principal, attemptId: data.attemptId, retainBundle: true });
    data.bundle = "";
    if (finished) return;
    state.state = "checking";
    log("local_readonly_check_started");
    await new Promise((resolve) => setTimeout(resolve, 1000));
    const response = await worker("/v1/execute", { principal, argv: ["status", "--json"] });
    if (finished) return;
    let payload;
    try { payload = JSON.parse(response.stdout); } catch { payload = null; }
    const result = payload?.data || payload;
    const user = result?.user;
    state.verified = response.exitCode === 0 && result?.authenticated === true && user?.guest === false && typeof user?.id === "string" && user.id.length > 0;
    // Do not retain or log the account profile or CLI stdout/stderr.
    response.stdout = ""; response.stderr = ""; payload = null;
    state.state = state.verified ? "authorized" : "check_failed";
    state.error = state.verified ? "" : "readonly_unverified";
    await finish();
  }
}

async function poll() {
  if (finished || starting || polling || verifying || state.state === "idle") return;
  polling = true;
  try { await acceptStatus(await worker("/v1/auth/status", { principal })); }
  catch { if (!finished) await finish("status_unavailable"); }
  finally { polling = false; }
}

async function start() {
  if (state.state !== "idle" || finished) return;
  starting = true; state.state = "starting";
  log("local_real_login_started");
  try { await acceptStatus(await worker("/v1/auth/start", { principal })); }
  catch { await finish("start_unavailable"); }
  finally { starting = false; }
}

function page() {
  return `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>小红书本地扫码验证</title>
<style nonce="${nonce}">body{font:16px/1.65 system-ui;background:#f5f6f8;color:#202124;margin:0}main{max-width:650px;margin:40px auto;padding:30px;background:white;border-radius:16px}h1{font-size:25px}button{font:inherit;border:0;border-radius:8px;padding:10px 18px;margin:8px 8px 8px 0;background:#2563eb;color:white;cursor:pointer}button:disabled{opacity:.5}#stop{background:#555}img{display:block;width:280px;height:280px;margin:20px auto}img[hidden]{display:none}small{color:#666}#metrics{background:#f5f6f8;padding:12px;border-radius:8px}.error{color:#ad2525}</style>
<main><h1>小红书本地扫码验证</h1><p>本次使用 ${browser.label}，本地 ARM64 容器，内存上限 ${memoryMiB} MiB、CPU 上限 0.4 核。只验证扫码登录及一次只读身份查询，不连接 VAT 或生产。</p><p>请使用可用于测试的小红书账号。登录信息只在本地临时环境中使用，结束后自动清理；不会写入任务文件或显示在此页面。</p>
<button id="start">生成二维码</button><button id="stop">结束并清理</button><h2 id="status">等待开始</h2><p id="detail"></p><img id="qr" hidden alt="小红书授权二维码"><p id="expiry"></p><div id="metrics">正在读取本地状态…</div><small>不要把二维码截图发送到聊天；直接用手机小红书 App 扫描，并在手机上确认。</small></main>
<script nonce="${nonce}">const csrf=${JSON.stringify(csrf)};const el=id=>document.getElementById(id);const names={idle:'等待开始',starting:'正在生成二维码',pending:'请用手机小红书 App 扫码',scanned:'已扫码，请在手机上确认',confirming:'正在建立登录会话',persisting:'正在处理登录结果',checking:'登录已确认，正在验证只读查询',authorized:'真实扫码与只读验证通过',check_failed:'登录已确认，但只读验证未通过',failed:'本次验证未完成',stopped:'验证已结束'};const reasons={memory_limit:'容器触发内存限制，本次验证停止。',qr_expired:'二维码已过期。',verification_required:'平台要求额外验证，本轮已停止并清理。请回到任务核对结果，旧二维码不能继续使用。',risk_controlled:'本次登录触发了平台风控。',readonly_unverified:'没有确认到有效的登录身份，账号资料未展示或保存。',status_unavailable:'暂时无法读取授权状态，测试环境已清理。',start_unavailable:'未能启动授权，请回到任务查看诊断结果。'};
async function refresh(){try{const r=await fetch('/api/state',{cache:'no-store'});if(!r.ok)throw Error();const s=await r.json();el('status').textContent=names[s.state]||'正在验证';el('detail').textContent=reasons[s.error]||(s.error?'授权链路返回错误：'+s.error:'');el('start').disabled=s.state!=='idle';el('stop').disabled=s.cleaned;el('qr').hidden=!s.qrImage;if(s.qrImage)el('qr').src=s.qrImage;else el('qr').removeAttribute('src');el('expiry').textContent=s.expiresAt?'二维码有效至 '+new Date(s.expiresAt).toLocaleTimeString():'';const peak=s.peakBytes===null?'尚未测得':(s.peakBytes/1048576).toFixed(1)+' MiB';el('metrics').textContent='内存峰值：'+peak+' / '+(s.limitBytes/1048576)+' MiB；OOM 终止：'+s.oomKill+'；临时环境：'+(s.cleaned?'已清理':'运行中');}catch{el('detail').textContent='本地验证页暂时不可用，请回到任务。';}}
el('start').onclick=async()=>{el('start').disabled=true;await fetch('/api/start',{method:'POST',headers:{'X-Local-CSRF':csrf}});await refresh();};el('stop').onclick=async()=>{await fetch('/api/stop',{method:'POST',headers:{'X-Local-CSRF':csrf}});await refresh();};refresh();setInterval(refresh,2000);</script></html>`;
}

const server = createServer(async (req, res) => {
  const json = (code, value) => { res.writeHead(code, { "content-type": "application/json", "cache-control": "no-store" }); res.end(JSON.stringify(value)); };
  if (!origin || req.headers.host !== new URL(origin).host) return json(403, { error: "invalid_host" });
  if (req.method === "GET" && req.url === "/diagnostics") return json(200, diagnostics());
  if (req.method === "GET" && req.url === "/") {
    res.writeHead(200, { "content-type": "text/html; charset=utf-8", "cache-control": "no-store", "set-cookie": "local_xhs_viewer=" + viewerToken + "; HttpOnly; SameSite=Strict; Path=/", "content-security-policy": "default-src 'none'; img-src data:; connect-src 'self'; style-src 'nonce-" + nonce + "'; script-src 'nonce-" + nonce + "'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'", "referrer-policy": "no-referrer", "x-content-type-options": "nosniff" });
    return res.end(page());
  }
  const cookie = /(?:^|;\s*)local_xhs_viewer=([a-f0-9]+)/.exec(req.headers.cookie || "")?.[1];
  if (!equal(cookie, viewerToken)) return json(403, { error: "local_session_required" });
  if (req.method === "GET" && req.url === "/api/state") return json(200, { ...state, ...metrics });
  if (req.method !== "POST" || req.headers.origin !== origin || !equal(req.headers["x-local-csrf"], csrf)) return json(403, { error: "local_confirmation_required" });
  req.resume();
  if (req.url === "/api/start") { void start(); return json(202, { ok: true }); }
  if (req.url === "/api/stop") { if (!finished) { state.state = "stopped"; await finish(); } return json(200, diagnostics()); }
  return json(404, { error: "not_found" });
});

async function shutdown() {
  clearTimeout(lifeTimer);
  if (!finished) { state.state = "stopped"; await finish(); }
  server.close(() => process.exit(0));
}

try {
  container = (await docker(["run", "-d", "--name", "tugantry-xhs-real-local-" + Date.now(), "--publish", "127.0.0.1::8795", "--memory", memoryMiB + "m", "--memory-swap", memoryMiB + "m", "--cpus", "0.4", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--mount", "type=volume,destination=/tmp", "--user", "10001:10001", "-e", "XIAOHONGSHU_WORKER_TOKEN=" + workerToken, image])).trim();
  if (!/^[a-f0-9]{64}$/.test(container)) throw new Error("invalid_container");
  const address = (await docker(["port", container, "8795/tcp"])).trim();
  if (!/^127\.0\.0\.1:\d+$/.test(address)) throw new Error("invalid_loopback_binding");
  workerURL = "http://" + address;
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  origin = "http://127.0.0.1:" + server.address().port;
  await sample();
  memoryTimer = setInterval(() => { void sample(); }, 2000);
  statusTimer = setInterval(() => { void poll(); }, 2000);
  lifeTimer = setTimeout(() => { void shutdown(); }, 20 * 60_000);
  for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, () => { void shutdown(); });
  console.log(JSON.stringify({ event: "local_test_ready", url: origin, browser: browserName, profile, memoryLimitMiB: memoryMiB, cpuLimit: 0.4, loginStarted: false }));
} catch {
  await cleanup();
  console.error(JSON.stringify({ event: "local_test_setup_failed" }));
  process.exitCode = 1;
  server.close();
}
