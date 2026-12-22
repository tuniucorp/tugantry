const readCommands = new Set([
  "identity whoami", "contact users search", "message aibot sessions list",
  "doc search", "doc contents get", "sheet get", "sheet ranges get",
  "smartpage pages get", "smartpage databases get",
  "disk files list", "disk files search", "disk files get",
  "todo list", "todo get", "meeting list", "meeting get", "meeting search", "meeting original get",
  "calendar schedules list", "calendar schedules get", "calendar schedules search", "calendar schedules free list",
  "meeting rooms buildings list", "meeting rooms search",
  "mail list", "mail get", "mail search",
]);
const services = new Set(["identity", "contact", "message", "doc", "sheet", "smartpage", "disk", "todo", "meeting", "calendar", "mail"]);
const confirmedWriteCommands = new Set(["message aibot send"]);

export function validateArgv(value) {
  if (!Array.isArray(value) || value.length < 1 || value.length > 32 || value.some(invalidArgument)) throw fault(400, "invalid_argv");
  if (value.some((arg) => arg === "auth" || arg === "--output" || arg === "-o" || arg === "--output-dir" || arg === "--dry-run" || arg === "--set" || arg.startsWith("--output=") || arg.startsWith("--output-dir=") || arg.startsWith("--set="))) throw fault(400, "unsupported_option");
  if (value.length === 1 && ["--version", "--help", "-h"].includes(value[0])) return value;
  if (services.has(value[0]) && value.some((arg) => ["--help", "-h", "--schema", "--doc"].includes(arg)) && !value.includes("--json")) return value;
  const jsonIndex = value.indexOf("--json");
  const command = value.slice(0, jsonIndex < 0 ? value.length : jsonIndex).join(" ");
  if (!readCommands.has(command) && !confirmedWriteCommands.has(command)) throw fault(403, "command_not_enabled");
  if (jsonIndex >= 0) {
    if (jsonIndex !== value.length - 2) throw fault(400, "invalid_json_arguments");
    let payload;
    try { payload = JSON.parse(value[jsonIndex + 1]); } catch { throw fault(400, "invalid_json_arguments"); }
    if (!payload || Array.isArray(payload) || typeof payload !== "object" || Buffer.byteLength(value[jsonIndex + 1]) > 64 * 1024) throw fault(400, "invalid_json_arguments");
  }
  return value;
}
function invalidArgument(arg) { return typeof arg !== "string" || !arg || arg.length > 64 * 1024 || /[\u0000-\u001f\u007f]/u.test(arg); }
function fault(status, code) { return Object.assign(new Error(code), { status, code }); }
