#!/usr/bin/env node
import { createWriteStream } from "node:fs";
import { mkdir, rename, rm } from "node:fs/promises";
import { basename, join } from "node:path";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") { process.stdout.write("hunyuan-3d version 1.0.2 (TuGantry Backend controlled)\n"); process.exit(0); }
if (!argv.length || argv.includes("--help") || argv.includes("-h")) { process.stdout.write("Usage: hunyuan-3d prepare (--prompt TEXT | --image FILE) [--mode pro] [--format STL|USDZ|FBX] [--pbr] [--model 3.0|3.1] [--generate-type Normal|LowPoly|Geometry|Sketch] [--face-count 3000..1500000] | hunyuan-3d generate --confirmation-key KEY --confirm | hunyuan-3d status --operation-id ID | hunyuan-3d retrieve --operation-id ID\n"); process.exit(0); }
const action = argv[0];
let downloadedBytes = 0;
if (!["prepare","generate","status","retrieve"].includes(action)) fail("unsupported Hunyuan 3D operation");
const options = parseOptions(argv.slice(1));
if (action === "prepare" && ((!options.prompt) === (!options.image))) fail("prepare requires exactly one of --prompt or --image");
if (action === "generate" && (!options.confirm || !options.confirmationKey)) fail("generate requires --confirmation-key and --confirm after in-chat confirmation");
if (["status","retrieve"].includes(action) && !options.operationId) fail(`${action} requires --operation-id`);

const body = await postBridgeBroker(
  process.env.TUGANTRY_HUNYUAN_3D_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/hunyuan-3d/agent",
  { cwd: process.cwd(), action, ...options },
  { timeoutMs: 60_000, unavailableMessage: "TuGantry Hunyuan 3D broker is unavailable", failedLabel: "Hunyuan 3D" },
).catch((err) => fail(err.message));
if (action === "retrieve" && Array.isArray(body?.result?.files)) {
  const files = [];
  const artifacts = [];
  const previewImages = [];
  const savedPreviews = new Map();
  for (const [index, file] of body.result.files.entries()) {
    const saved = await download(file.url, body.operationId, file.type, index, "model");
    const relative = `generated/hunyuan-3d/${body.operationId}/${saved}`;
    const url = projectFileURL(body.projectId, relative);
    let previewImage = "";
    if (typeof file.previewImageUrl === "string" && file.previewImageUrl.trim()) {
      const source = file.previewImageUrl.trim();
      previewImage = savedPreviews.get(source) || "";
      if (!previewImage) {
        const previewSaved = await download(source, body.operationId, "preview", savedPreviews.size, "preview");
        const previewRelative = `generated/hunyuan-3d/${body.operationId}/${previewSaved}`;
        previewImage = projectFileURL(body.projectId, previewRelative);
        savedPreviews.set(source, previewImage);
        previewImages.push({file:previewImage});
        artifacts.push({version:1,kind:"image",url:previewImage,title:"混元 3D 预览图"});
      }
    }
    files.push({type:file.type,file:url,...(previewImage?{previewImage}:{})});
    artifacts.push({version:1,kind:"file",url,title:`混元 3D 模型（${file.type}）`});
  }
  body.result.files = files;
  body.result.previewImages = previewImages;
  body.artifacts = artifacts;
}
process.stdout.write(JSON.stringify(body)+"\n");

async function download(rawURL, operationId, type, index, category) {
  const root=process.env.TUGANTRY_HUNYUAN_3D_OUTPUT_ROOT||"";
  if (!root || !/^[a-f0-9]{32}$/u.test(String(operationId||""))) fail("Hunyuan 3D output directory is unavailable");
  let url; try { url=new URL(rawURL); } catch { fail("Hunyuan 3D returned an invalid download URL"); }
  if (!safeURL(url)) fail("Hunyuan 3D returned an unsafe download URL");
  const directory=join(root,operationId); await mkdir(directory,{recursive:true,mode:0o700});
  const pathExtension=/\.([a-z0-9]{2,8})$/iu.exec(url.pathname)?.[1]?.toLowerCase();
  const allowedExtensions=category==="preview"?["png","jpg","jpeg","webp"]:["obj","glb","stl","usdz","fbx","mp4","zip"];
  const extension=allowedExtensions.includes(pathExtension)?pathExtension:(category==="preview"?"jpg":(String(type||"model").toLowerCase().replace(/[^a-z0-9]/gu,"")||"bin"));
  const name=category==="preview"?`hunyuan-3d-preview-${index+1}.${extension}`:`hunyuan-3d-${index+1}.${extension}`, target=join(directory,name), temporary=`${target}.partial`;
  const remote=await fetchSafe(url); if (!remote?.ok||!remote.body) fail("Hunyuan 3D model download failed");
  const itemLimit=category==="preview"?32*1024*1024:512*1024*1024;
  let size=0; const limiter=new Transform({transform(chunk,_encoding,callback){size+=chunk.length;downloadedBytes+=chunk.length;callback(size<=itemLimit&&downloadedBytes<=1024*1024*1024?null:new Error("model_too_large"),chunk);}});
  try { await pipeline(remote.body,limiter,createWriteStream(temporary,{mode:0o600})); await rename(temporary,target); } catch { await rm(temporary,{force:true}); fail(category==="preview"?"Hunyuan 3D preview download failed":"Hunyuan 3D model download failed"); }
  return basename(name);
}
async function fetchSafe(initial) { let current=initial; for(let redirects=0;redirects<=5;redirects++){const response=await fetch(current,{redirect:"manual",signal:AbortSignal.timeout(300_000)}).catch(()=>null);if(!response)return null;if(![301,302,303,307,308].includes(response.status))return response;const location=response.headers.get("location");if(!location)return null;try{current=new URL(location,current);}catch{return null;}if(!safeURL(current))return null;}return null; }
function safeURL(url){return url.protocol==="https:"&&!url.username&&!url.password&&!blockedHost(url.hostname);}
function blockedHost(hostname){const host=hostname.toLowerCase().replace(/^\[|\]$/gu,"");return host==="localhost"||host.endsWith(".local")||host.endsWith(".internal")||/^(?:127\.|10\.|0\.|169\.254\.|192\.168\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)/u.test(host)||host==="::1"||host.startsWith("fe80:")||host.startsWith("fc")||host.startsWith("fd");}
function projectFileURL(project,relative){if(!/^[a-f0-9]{32}$/u.test(String(project||""))||!/^generated\/hunyuan-3d\/[a-f0-9]{32}\/[A-Za-z0-9._-]+$/u.test(relative))fail("invalid Hunyuan 3D artifact path");return `/api/v1/files/files/${project}/${relative}`;}
function parseOptions(values){const result={};for(let i=0;i<values.length;i++){const value=values[i];if(value==="--confirm"){result.confirm=true;continue;}if(value==="--pbr"){result.enablePbr=true;continue;}const key={"--prompt":"prompt","--image":"image","--mode":"mode","--format":"resultFormat","--model":"model","--generate-type":"generateType","--face-count":"faceCount","--confirmation-key":"confirmationKey","--operation-id":"operationId"}[value];if(!key||i+1>=values.length)fail("invalid Hunyuan 3D option");const next=values[++i];result[key]=key==="faceCount"?Number(next):next;}return result;}
function fail(message){process.stderr.write(message+"\n");process.exit(2);}
