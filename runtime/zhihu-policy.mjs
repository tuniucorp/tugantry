export const ZHIHU_PROXY_VERSION = "1.0.0";
export const ZHIHU_OPERATIONS = new Set(["search-zhihu", "search-global", "hot", "answer"]);
export const ZHIHU_MODELS = new Set(["zhida-fast-1p5", "zhida-thinking-1p5", "zhida-agent"]);

export function validateZhihuArgs(args) {
  if (!Array.isArray(args) || args.length < 1 || args.length > 3 || args.some(invalidArgument)) {
    throw new Error("invalid zhihu arguments");
  }
  if (args.length === 1 && ["--version", "--help", "-h"].includes(args[0])) return { kind: "local" };
  if (args.length !== 3 || args[0] !== "call" || !ZHIHU_OPERATIONS.has(args[1])) {
    throw new Error("zhihu operation is not in the reviewed allowlist");
  }
  if (Buffer.byteLength(args[2]) > 16 * 1024) throw new Error("zhihu arguments are too large");
  let input;
  try { input = JSON.parse(args[2]); } catch { throw new Error("zhihu arguments must be valid JSON"); }
  if (!input || Array.isArray(input) || typeof input !== "object") throw new Error("zhihu arguments must be a JSON object");
  const operation = args[1];
  const allowed = operation === "search-global" ? ["query", "count", "filter", "search_db"]
    : operation === "search-zhihu" ? ["query", "count"]
      : operation === "hot" ? ["limit"] : ["query", "model"];
  if (Object.keys(input).some((key) => !allowed.includes(key))) throw new Error("zhihu arguments contain an unknown field");
  if (operation === "hot") {
    input.limit = boundedInteger(input.limit ?? 30, 1, 30, "limit");
  } else {
    input.query = boundedString(input.query, 2, operation === "answer" ? 4000 : 100, "query");
  }
  if (operation === "search-zhihu") input.count = boundedInteger(input.count ?? 10, 1, 10, "count");
  if (operation === "search-global") {
    input.count = boundedInteger(input.count ?? 10, 1, 20, "count");
    if (input.filter !== undefined) input.filter = boundedString(input.filter, 1, 1000, "filter");
    input.search_db ??= "all";
    if (!["all", "realtime", "static"].includes(input.search_db)) throw new Error("invalid search_db");
  }
  if (operation === "answer") {
    input.model ??= "zhida-fast-1p5";
    if (!ZHIHU_MODELS.has(input.model)) throw new Error("invalid zhida model");
  }
  return { kind: "read", operation, input };
}

function invalidArgument(value) {
  return typeof value !== "string" || !value || value.length > 16 * 1024 || /[\u0000-\u001f\u007f]/u.test(value);
}
function boundedString(value, min, max, name) {
  if (typeof value !== "string" || value.trim().length < min || value.length > max || /[\u0000-\u001f\u007f]/u.test(value)) throw new Error(`invalid ${name}`);
  return value.trim();
}
function boundedInteger(value, min, max, name) {
  if (!Number.isInteger(value) || value < min || value > max) throw new Error(`invalid ${name}`);
  return value;
}
