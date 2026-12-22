#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") { process.stdout.write("image-library version 1.0.0 (TuGantry Backend controlled)\n"); process.exit(0); }
if (!argv.length || argv.includes("--help") || argv.includes("-h")) { process.stdout.write("Usage: image-library list | get --image ID | search --query TEXT | import --file PROJECT_IMAGE\n"); process.exit(0); }
const action = argv[0]; if (!["list", "get", "search", "import"].includes(action)) fail("unsupported image library operation");
const options = parseOptions(argv.slice(1)); if (action === "get" && !options.imageId) fail("get requires --image"); if (action === "search" && !options.query) fail("search requires --query"); if (action === "import" && !options.file) fail("import requires --file");
const body = await postBridgeBroker(
  process.env.TUGANTRY_IMAGE_LIBRARY_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/image-library/agent",
  { cwd: process.cwd(), action, ...options },
  { timeoutMs: action === "import" ? 5 * 60 * 1000 : 65000, unavailableMessage: "TuGantry image library broker is unavailable", failedLabel: "image library" },
).catch((err) => fail(err.message));
const images = action === "get" ? [body.image] : action === "search" ? body.results : [];
body.artifacts = images.filter((item) => item?.id && item?.contentPath).slice(0, 20).map((item) => ({ version: 1, kind: "image", url: item.contentPath, title: item.title || item.filename || "语义图片" }));
process.stdout.write(JSON.stringify(body) + "\n");

function parseOptions(values) { const result = {}; const names = { "--image": "imageId", "--query": "query", "--file": "file" }; for (let index=0;index<values.length;index++){const key=names[values[index]];if(!key||index+1>=values.length)fail("invalid image library option");result[key]=values[++index].trim();} if(result.imageId!==undefined&&!/^[a-f0-9]{32}$/u.test(result.imageId))fail("--image must be a valid image ID");if(result.query!==undefined&&(!result.query||result.query.length>4096))fail("--query must contain 1..4096 characters");if(result.file!==undefined&&(!result.file||result.file.length>4096||result.file.includes("\0")))fail("--file must contain a valid project image path");return result; }
function fail(message) { process.stderr.write(message+"\n"); process.exit(2); }
