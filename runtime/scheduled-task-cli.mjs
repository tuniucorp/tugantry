#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv=process.argv.slice(2);
if(argv.includes("--version")||argv[0]==="version"){process.stdout.write("scheduled-task version 1.1.0 (TuGantry Backend controlled)\n");process.exit(0)}
if(!argv.length||argv.includes("--help")||argv.includes("-h")){process.stdout.write("Usage: scheduled-task list | runs --schedule-id ID [--limit N] | create --name NAME (--cron 'M H DOM MON DOW' | --at 'YYYY-MM-DD HH:MM') --prompt TEXT | pause|resume|delete --schedule-id ID\n");process.exit(0)}
const action=argv[0];if(!["list","runs","create","pause","resume","delete"].includes(action))fail("unsupported scheduled task operation");
const options=parseOptions(argv.slice(1));
if(action==="create"){const hasCron=Boolean(options.cron),hasAt=Boolean(options.runAt);if(!options.name||!options.prompt||hasCron===hasAt)fail("create requires --name, --prompt, and exactly one of --cron or --at")}
if(["runs","pause","resume","delete"].includes(action)&&!options.scheduleId)fail(`${action} requires --schedule-id`);
const body=await postBridgeBroker(
  process.env.TUGANTRY_SCHEDULED_TASK_BROKER_URL||"http://127.0.0.1:8787/internal/v1/integrations/scheduled-task/agent",
  {cwd:process.cwd(),action,...options},
  {timeoutMs:60000,unavailableMessage:"TuGantry scheduled task broker is unavailable",failedLabel:"scheduled task"},
).catch((err)=>fail(err.message));
process.stdout.write(JSON.stringify(body,null,2)+"\n");
function parseOptions(values){const result={};for(let i=0;i<values.length;i+=1){const key={"--schedule-id":"scheduleId","--name":"name","--cron":"cron","--at":"runAt","--prompt":"prompt","--limit":"limit"}[values[i]];if(!key||i+1>=values.length)fail("invalid scheduled task option");result[key]=values[++i]}if(result.limit!==undefined){result.limit=Number(result.limit);if(!Number.isInteger(result.limit)||result.limit<1||result.limit>50)fail("--limit must be between 1 and 50")}return result}
function fail(message){process.stderr.write(message+"\n");process.exit(2)}
