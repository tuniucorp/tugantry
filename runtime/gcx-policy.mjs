const MAX_ARGUMENTS = 128;
const MAX_ARGUMENT_BYTES = 64 * 1024;
const MAX_TOTAL_BYTES = 256 * 1024;

export const GCX_CLI_VERSION = "0.4.4";

const FORBIDDEN_OPTION_PREFIXES = [
  "--insecure-log-http-payload",
  "--config",
  "--server",
  "--token",
  "--org-id",
  "--cloud-token",
  "--cloud-stack",
  "--username",
  "--password",
  "--authorization",
  "--api-key",
  "--apikey",
];

const PROTOTYPE_KEY_FLAGS = new Set([
  "--constructor",
  "--tostring",
  "--valueof",
  "--__proto__",
  "--hasownproperty",
]);

const FORBIDDEN_CONFIG_SUBCOMMANDS = new Set([
  "edit",
  "set",
  "unset",
  "use-context",
  "view",
  "init",
  "delete",
  "remove",
  "rm",
  "import",
  "export",
]);

export function validateGcxArgs(args) {
  if (!Array.isArray(args) || args.length === 0 || args.length > MAX_ARGUMENTS || args.some(invalidArgument)) {
    throw new Error("invalid gcx arguments");
  }
  if (args.some(isPrototypeFlag)) {
    throw new Error("invalid gcx flag");
  }
  if (Buffer.byteLength(JSON.stringify(args)) > MAX_TOTAL_BYTES) {
    throw new Error("gcx arguments are too large");
  }
  if (
    args.length === 1 &&
    (args[0] === "--version" || args[0] === "version" || args[0] === "-h" || args[0] === "--help")
  ) {
    return { kind: "local", group: args[0].replace(/^--?/u, "") };
  }
  if (args.some(isForbiddenOption)) {
    throw new Error("gcx credential and config overrides are disabled by TuGantry");
  }
  const cmd = args[0].toLowerCase();
  const sub = typeof args[1] === "string" ? args[1].toLowerCase() : "";
  if (cmd === "login" || cmd === "logout" || cmd === "auth") {
    throw new Error("unsupported gcx auth command");
  }
  if (cmd === "agent" && sub === "skills") {
    throw new Error("unsupported gcx command");
  }
  if (cmd === "cloud" && (sub === "login" || sub === "logout")) {
    throw new Error("unsupported gcx cloud auth command");
  }
  if (cmd === "config" && FORBIDDEN_CONFIG_SUBCOMMANDS.has(sub)) {
    throw new Error("unsupported gcx config command");
  }
  return { kind: "execute", group: cmd };
}

function invalidArgument(arg) {
  return (
    typeof arg !== "string" ||
    !arg ||
    Buffer.byteLength(arg) > MAX_ARGUMENT_BYTES ||
    /[\u0000-\u001f\u007f]/u.test(arg)
  );
}

function isPrototypeFlag(arg) {
  const head = arg.split("=", 1)[0].toLowerCase();
  return PROTOTYPE_KEY_FLAGS.has(head);
}

function isForbiddenOption(arg) {
  const normalized = arg.toLowerCase();
  if (normalized === "-c" || normalized.startsWith("-c=")) {
    return true;
  }
  return FORBIDDEN_OPTION_PREFIXES.some(
    (option) => normalized === option || normalized.startsWith(`${option}=`),
  );
}
