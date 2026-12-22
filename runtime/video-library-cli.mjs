#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") {
	process.stdout.write("video-library version 1.1.0 (TuGantry Backend controlled)\n");
  process.exit(0);
}
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
	process.stdout.write("Usage: video-library list | get --video ID | search --query TEXT | import --file PROJECT_VIDEO\n");
  process.exit(0);
}

const action = argv[0];
if (!["list", "get", "search", "import"].includes(action)) fail("unsupported video library operation");
const options = parseOptions(argv.slice(1));
if (action === "get" && !options.videoId) fail("get requires --video");
if (action === "search" && !options.query) fail("search requires --query");
if (action === "import" && !options.file) fail("import requires --file");

const body = await postBridgeBroker(
  process.env.TUGANTRY_VIDEO_LIBRARY_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/video-library/agent",
  { cwd: process.cwd(), action, ...options },
  { timeoutMs: action === "import" ? 30 * 60 * 1000 : 65000, unavailableMessage: "TuGantry video library broker is unavailable", failedLabel: "video library" },
).catch((err) => fail(err.message));
process.stdout.write(JSON.stringify(body, null, 2) + "\n");

function parseOptions(values) {
  const result = {};
	const names = { "--video": "videoId", "--query": "query", "--file": "file" };
  for (let index = 0; index < values.length; index += 1) {
    const key = names[values[index]];
    if (!key || index + 1 >= values.length) fail("invalid video library option");
    result[key] = values[++index].trim();
  }
  if (result.videoId !== undefined && !/^[a-f0-9]{32}$/u.test(result.videoId)) fail("--video must be a valid video ID");
	if (result.query !== undefined && (!result.query || result.query.length > 4096)) fail("--query must contain 1..4096 characters");
	if (result.file !== undefined && (!result.file || result.file.length > 4096 || result.file.includes("\0"))) fail("--file must contain a valid project video path");
  return result;
}

function fail(message) { process.stderr.write(message + "\n"); process.exit(2); }
