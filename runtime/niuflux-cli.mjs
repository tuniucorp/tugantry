#!/usr/bin/env node
import { realpathSync } from "node:fs";
import { parseArgs } from "node:util";
import { pathToFileURL } from "node:url";
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const wishes = ["resolution", "ratio", "orientation", "width", "height", "duration", "fps", "count", "audio", "reference"];
const help = [
  "niuflux image|video prepare --prompt TEXT [--resolution SIZE] [--ratio W:H] [--orientation portrait|landscape|square]",
  "  [--duration SECONDS] [--fps FPS] [--count N] [--audio true|false] [--reference true|false]",
  "  image: --resolution 1K|1.5K|2K --ratio W:H --count 1..8, or --width PIXELS --height PIXELS",
  "  video: --duration 4..15 (default 5); default 720p, 16:9; availability follows the service",
  "  [--item N] [--request-id ID --revision N]",
  "niuflux status --operation-id ID",
].join("\n");

export function fluxArguments(argv) {
  const isStatus = argv[0] === "status";
  if (!isStatus && (!["image", "video"].includes(argv[0]) || argv[1] !== "prepare")) throw Error("invalid_niuflux_request");
  const names = isStatus ? ["operation-id"] : ["prompt", ...wishes, "item", "request-id", "revision"];
  const options = Object.fromEntries(names.map(name => [name, {type: "string"}]));
  const {values} = parseArgs({args: argv.slice(isStatus ? 1 : 2), options});
  const identifier = /^[a-f0-9]{32}$/u;
  if (isStatus) {
    if (!identifier.test(values["operation-id"] || "")) throw Error("invalid_operation_id");
    return {action: "status", operationId: values["operation-id"]};
  }
  if (!values.prompt?.trim() || Array.from(values.prompt).length > 12000) throw Error("invalid_niuflux_prompt");
  if (Object.hasOwn(values,"width") !== Object.hasOwn(values,"height")) throw Error("image_dimensions_required");
  if (values["request-id"] !== undefined && !identifier.test(values["request-id"])) throw Error("invalid_request_id");
  const positive = /^[1-9]\d{0,4}$/u;
  if (values.revision !== undefined && (!positive.test(values.revision) || !values["request-id"] || Number(values.revision)>10000)) throw Error("invalid_revision");
  if (values.item !== undefined && (!/^(0|[1-9]\d{0,3})$/u.test(values.item) || Number(values.item)>1000)) throw Error("invalid_item");
  return {
    action: "prepare", kind: argv[0], prompt: values.prompt,
    spec: Object.fromEntries(wishes.filter(name => Object.hasOwn(values, name)).map(name => [name, values[name]])),
    item: Number(values.item || 0), requestId: values["request-id"], revision: Number(values.revision || 1),
  };
}

async function main(argv) {
  if (argv.includes("--version")) return console.log("niuflux 1.3.0");
  if (!argv.length || argv.includes("--help")) return console.log(help);
  let input;
  try { input = fluxArguments(argv); } catch { throw Error("参数无效，可运行 niuflux --help 查看用法。"); }
  const body = await postBridgeBroker(
    "http://127.0.0.1:8787/internal/v1/integrations/niuflux/agent",
    { ...input, cwd: process.cwd() },
    {
      timeoutMs: 65000,
      unavailableMessage: "niuflux_broker_unavailable",
      onErrorResponse: (errBody) => errBody.error || "niuflux_broker_unavailable",
    },
  );
  console.log(JSON.stringify(body));
}

if (process.argv[1] && pathToFileURL(realpathSync(process.argv[1])).href === import.meta.url) {
  main(process.argv.slice(2)).catch(error => { console.error(error.message); process.exitCode = 2; });
}
