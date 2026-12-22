#!/usr/bin/env node
import { randomUUID } from "node:crypto";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";
const argv=process.argv.slice(2); const endpoint=process.env.TUGANTRY_DREAMINA_URL||""; const principal=process.env.TUGANTRY_DREAMINA_PRINCIPAL||""; const token=process.env.TUGANTRY_DREAMINA_TOKEN||"";
const target=resolveToolProxyTarget({url:endpoint,principal,token,tool:"dreamina"});
const requestFlag=argv.find(arg=>arg.startsWith("--tugantry-request-id=")); const requestArgv=argv.filter(arg=>!arg.startsWith("--tugantry-request-id="));
const localOnly=argv.length===0||argv.includes("-h")||argv.includes("--help")||argv[0]==="version"||argv[0]==="--version";
if(localOnly){process.stdout.write(requestArgv.includes("-h")||requestArgv.includes("--help")||requestArgv.length===0?help(requestArgv[0]):"dreamina 1.4.11 (TuGantry worker proxy)\n");}
else if(!target){process.stderr.write("TuGantry Dreamina proxy is not configured\n");process.exit(2);}
else{const idempotencyKey=requestFlag?.slice("--tugantry-request-id=".length)||randomUUID();const response=await fetch(target.endpoint,{method:"POST",signal: proxyTimeoutSignal(300_000), headers:{...correlationHeaders(),...target.headers,"content-type":"application/json"},body:JSON.stringify({principal,argv:requestArgv,idempotencyKey})});const text=await response.text();if(!response.ok){let parsed=null;try{parsed=JSON.parse(text);}catch{}if(parsed?.error==="dreamina_not_authorized"){process.stdout.write(JSON.stringify({ok:false,error:"dreamina_not_authorized",message:"即梦尚未配置 Session ID，请前往 Skills → 即梦授权配置中添加管理员默认或个人 Session ID。"})+"\n");process.exit(1);}}process.stdout.write(text+(text.endsWith("\n")?"":"\n"));process.exit(response.ok?0:1);}

function help(command) {
  const usage = {
    user_credit: "Usage: dreamina user_credit",
    list_task: "Usage: dreamina list_task [--gen_status=<status>] [--gen_task_type=<type>] [--limit=<n>] [--offset=<n>] [--submit_id=<id>]",
    query_result: "Usage: dreamina query_result --submit_id=<id>",
    text2image: "Usage: dreamina text2image --prompt=<text> [--session=<id>] [--ratio=<ratio>] [--resolution_type=<type>] [--model_version=<version>] [--generate_num=<n>] [--poll=<seconds>] [--tugantry-request-id=<UUID>]",
    text2video: "Usage: dreamina text2video --prompt=<text> [--session=<id>] [--duration=<seconds>] [--ratio=<ratio>] [--video_resolution=<type>] [--model_version=<version>] [--poll=<seconds>] [--tugantry-request-id=<UUID>]",
  };
  if (usage[command]) return `${usage[command]}\nAll options must use --name=value syntax.\n`;
  return `TuGantry Dreamina worker proxy. Supported commands:\n${Object.values(usage).join("\n")}\nAll options must use --name=value syntax.\n`;
}
