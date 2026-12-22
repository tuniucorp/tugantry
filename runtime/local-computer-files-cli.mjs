#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Usage: local-computer files list | import TRANSFER_ID --to RELATIVE_PATH | export RELATIVE_PATH | remove TRANSFER_ID\n");
  process.exit(0);
}
const request = { cwd: process.cwd(), action: argv[0] };
if (argv[0] === "list" && argv.length === 1) {}
else if (argv[0] === "import" && argv.length === 4 && argv[2] === "--to") { request.transferId = transferID(argv[1]); request.to = relativePath(argv[3]); }
else if (argv[0] === "export" && argv.length === 2) request.file = relativePath(argv[1]);
else if (argv[0] === "remove" && argv.length === 2) request.transferId = transferID(argv[1]);
else fail("invalid_local_computer_files_request");

const body = await postBridgeBroker(
  process.env.TUGANTRY_LOCAL_COMPUTER_FILES_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/local-computer/files",
  request,
  { timeoutMs: 70000, unavailableMessage: "local_computer_files_unavailable", failedLabel: "local computer files" },
).catch((err) => fail(err.message));
process.stdout.write(JSON.stringify(body) + "\n");

function transferID(value) { value = String(value || "").trim(); if (!/^tr_[a-f0-9]{32}$/u.test(value)) fail("invalid_local_computer_transfer_id"); return value; }
function relativePath(value) { value = String(value || "").trim(); if (!value || value.startsWith("/") || value.split(/[\\/]/u).some((part) => !part || part === "." || part === "..") || value.includes("\0") || value.length > 512) fail("invalid_local_computer_file_path"); return value; }
function fail(message) { process.stderr.write(message + "\n"); process.exit(2); }
