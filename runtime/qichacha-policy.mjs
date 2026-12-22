import { existsSync, readFileSync } from "node:fs";

const catalogURL = [
  new URL("./qichacha-tools.json", import.meta.url),
  new URL("../backend/internal/qichachapolicy/catalog.json", import.meta.url),
].find((candidate) => existsSync(candidate));
if (!catalogURL) throw new Error("qichacha tool catalog is missing");
const catalog = JSON.parse(readFileSync(catalogURL, "utf8"));
export const QICHACHA_CLI_VERSION = "1.0.10";
export const qichachaTools = new Map(
  Object.entries(catalog.services).map(([service, tools]) => [service, new Set(tools)]),
);

export function validateQichachaArgs(args) {
  if (!Array.isArray(args) || args.length < 1 || args.length > 128 || args.some(invalidArgument)) {
    throw new Error("invalid qichacha arguments");
  }
  if (args.length === 1 && ["--version", "--help", "-h"].includes(args[0])) return { kind: "local" };
  if (args.length < 3 || args.at(-1) !== "--json") throw new Error("qichacha commands must request JSON output");
  if (Buffer.byteLength(JSON.stringify(args)) > 128 * 1024) throw new Error("qichacha arguments are too large");
  if (args.some(isCredentialOrEndpointOption)) {
    throw new Error("qichacha credential and endpoint overrides are disabled by TuGantry");
  }
  const [service, tool] = args;
  if (!qichachaTools.get(service)?.has(tool)) throw new Error("qichacha tool is not in the reviewed allowlist");
  return { kind: "read", service, tool };
}

function invalidArgument(arg) {
  return typeof arg !== "string" || !arg || arg.length > 64 * 1024 || /[\u0000-\u001f\u007f]/u.test(arg);
}

function isCredentialOrEndpointOption(arg) {
  const normalized = arg.toLowerCase();
  return ["--authorization", "--mcpbaseurl", "--api-key", "--apikey", "--endpoint", "--base-url"].some(
    (option) => normalized === option || normalized.startsWith(`${option}=`),
  );
}
