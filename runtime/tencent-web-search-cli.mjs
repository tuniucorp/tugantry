#!/usr/bin/env node
import { pathToFileURL } from "node:url";
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const usage = "Usage: tencent-web-search search --query TEXT [--site DOMAIN] [--freshness d7|m3|y1] (Standard edition; result count determined by provider)";
export function safeSearchError(code) {
 return /^(web_search_[a-z_]+|capability_daily_limit_(?:exceeded|unavailable)|review_account_identity_unavailable|invalid_web_search_arguments|session_expired|task_not_found|Usage:.*)$/u.test(code) ? code : "web_search_failed";
}
export function parseSearchArgs(args) {
  if (args[0] !== "search") throw Error(usage);
  const names = {"--query":"Query", "--site":"Site", "--freshness":"Freshness"};
  const input = {};
  for (let i=1;i<args.length;i+=2) {
    const name=Object.hasOwn(names, args[i]) ? names[args[i]] : undefined;
    if(!name || input[name] !== undefined || typeof args[i+1] !== "string") throw Error("invalid_web_search_arguments");
    input[name]=args[i+1];
  }
  if (!input.Query?.trim() || Buffer.byteLength(input.Query)>1500 || /[\x00-\x1f\x7f]/u.test(input.Query)) throw Error("invalid_web_search_arguments");
  if (input.Freshness && !/^(d([1-9]|[12][0-9]|30)|m([1-9]|1[0-2])|y[1-5])$/u.test(input.Freshness)) throw Error("invalid_web_search_arguments");
  if (input.Site && (input.Site.length>253 || !/^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}$/u.test(input.Site))) throw Error("invalid_web_search_arguments");
  return input;
}

async function main() {
 const args=process.argv.slice(2);
 if(args.length===1 && args[0]==="--version") {console.log("tencent-web-search version 1.0.0 (TuGantry Backend controlled)");return;}
 if(args.length===0 || args[0]==="--help") {console.log(usage);return;}
 const webSearch=parseSearchArgs(args);
 const body=await postBridgeBroker(
  "http://127.0.0.1:8787/internal/v1/integrations/tencent-web-search/agent",
  {cwd:process.cwd(),webSearch},
  {
    timeoutMs:45000,
    unavailableMessage:"web_search_failed",
    onErrorResponse:(errBody)=>safeSearchError(String(errBody.error||"")),
  },
);
 console.log(JSON.stringify(body,null,2));
}
if (import.meta.url === pathToFileURL(process.argv[1] || "").href || process.argv[1]?.endsWith("/tencent-web-search")) {
 main().catch(error=>{console.error(safeSearchError(String(error.message||"")));process.exitCode=1;});
}
