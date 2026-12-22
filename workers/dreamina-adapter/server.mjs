import { spawn } from "node:child_process";
import { existsSync, readdirSync, statSync } from "node:fs";
import {
  createWorkerHttpServer,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
} from "../worker-lib/http-server.mjs";
import { validateDreaminaArgs } from "./policy.mjs";

const port = Number(process.env.PORT || 8790); const token = process.env.DREAMINA_ADAPTER_TOKEN || "";
const binary = process.env.DREAMINA_REAL_BINARY || "/usr/local/libexec/tugantry/dreamina-real";
if (token.length < 32) throw new Error("DREAMINA_ADAPTER_TOKEN must contain at least 32 characters");
function hasLocalDreaminaAuth() {
  if (String(process.env.DREAMINA_SESSION_ID || "").trim().length >= 8) return true;
  const candidates = [`${process.env.HOME || "/tmp"}/.local/share/dreamina`, "/home/tugantry/.local/share/dreamina"];
  for (const dir of candidates) {
    try {
      if (!existsSync(dir)) continue;
      const st = statSync(dir);
      if (st.isFile() && st.size > 0) return true;
      if (st.isDirectory() && readdirSync(dir).length > 0) return true;
    } catch {}
  }
  return false;
}
function safeHeaderSession(header) {
  if (header === undefined) return "";
  if (typeof header !== "string") throw new Error("invalid_credential");
  const trimmed = header.trim();
  if (!trimmed) return "";
  if (trimmed.length < 8 || trimmed.length > 4096 || /[\s\r\n\0]/u.test(trimmed)) throw new Error("invalid_credential");
  return trimmed;
}
function execute(argv, sessionId = "") { return new Promise((resolve, reject) => {
  const env={...process.env}; for (const key of ["DREAMINA_ADAPTER_TOKEN","TUGANTRY_DREAMINA_TOKEN","TUGANTRY_DREAMINA_URL","TUGANTRY_DREAMINA_PRINCIPAL"]) delete env[key];
  if (sessionId) env.DREAMINA_SESSION_ID = sessionId;
  const hasSessionFlag = argv.some((arg) => arg.startsWith("--session="));
  const finalArgv = sessionId && !hasSessionFlag && ["text2image", "text2video"].includes(argv[0]) ? [...argv, `--session=${sessionId}`] : argv;
  const child=spawn(binary, finalArgv, {cwd:"/tmp",env,shell:false,stdio:["ignore","pipe","pipe"]}); const out={stdout:[],stderr:[],bytes:0};
  const collect=kind=>chunk=>{ out.bytes += chunk.length; if(out.bytes>1024*1024){child.kill("SIGKILL");return;} out[kind].push(chunk); };
  child.stdout.on("data",collect("stdout")); child.stderr.on("data",collect("stderr")); const timer=setTimeout(()=>child.kill("SIGKILL"),300000); child.on("error",reject);
  child.on("close",(code,signal)=>{clearTimeout(timer);if(out.bytes>1024*1024)return resolve({status:502,body:{error:"output_too_large"}});let stdout=Buffer.concat(out.stdout).toString("utf8").trim();if(sessionId)stdout=stdout.replaceAll(sessionId,"[REDACTED]");let result=stdout;try{result=JSON.parse(stdout);}catch{} resolve({status:code===0?200:502,body:{ok:code===0,exitCode:code,signal:signal||undefined,result,error:code===0?undefined:"dreamina_failed"}});});
}); }
const server = createWorkerHttpServer({
  token,
  noStore: true,
  status: hasLocalDreaminaAuth,
  defaultErrorStatus: 400,
  defaultErrorCode: (error) => (error instanceof Error ? error.message : "invalid_request"),
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/execute") {
      return sendJson(res, 404, { error: "not_found" }, { noStore: true });
    }
    const body = await readJsonBody(req, { maxBytes: 65536, tooLargeCode: "body_too_large" });
    if (typeof body.requestId !== "string" || !/^[a-f0-9]{32}$/.test(body.requestId)) {
      return sendJson(res, 400, { error: "invalid_request_id" }, { noStore: true });
    }
    validateDreaminaArgs(body.argv);
    const sessionId = safeHeaderSession(req.headers["x-tugantry-dreamina-session"]);
    const hasSessionFlag = body.argv.some((arg) => arg.startsWith("--session="));
    if (!sessionId && !hasSessionFlag && !hasLocalDreaminaAuth()) {
      return sendJson(res, 403, { error: "dreamina_not_authorized" }, { noStore: true });
    }
    const result = await execute(body.argv, sessionId);
    return sendJson(res, result.status, result.body, { noStore: true });
  },
});
server.listen(port, "0.0.0.0", () => process.stderr.write(`Dreamina adapter listening on ${port}\n`));
installShutdownHandlers(server);
