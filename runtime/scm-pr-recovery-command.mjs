const invalid = () => new Error("scm_pr_preparation_incomplete");
const and = Symbol("and");

// Read literal arguments only. Nothing here is evaluated or passed to a shell.
function literalWords(command) {
  if (typeof command !== "string" || command.length > 16000 || command.includes("\0")) throw invalid();
  const source = command.trim();
  const pattern = /[ \t]+|&&|'([^']*)'|"((?:[^"\\$\x60]|\\["\\$\x60])*)"|\\(['"\\ ])|([^\s;&|<>()\\'"\x60$*?{}]+)/gy;
  const words = [];
  let word = null;
  while (pattern.lastIndex < source.length) {
    const part = pattern.exec(source);
    if (!part) throw invalid();
    if (part[0] === "&&" || /^[ \t]/u.test(part[0])) {
      if (word !== null) words.push(word);
      word = null;
      if (part[0] === "&&") words.push(and);
    } else {
      const literal = part[1] ?? part[2]?.replace(/\\(["\\$\x60])/gu, "$1") ?? part[3] ?? part[4];
      word = (word ?? "") + literal;
    }
  }
  if (word !== null) words.push(word);
  return words;
}

export function legacyPRArguments(command, { cwd, action, diffKey, offset }) {
  const words = literalWords(command);
  if (words[0] === "cd" && words[1] === cwd && words[2] === and) words.splice(0, 3);
  const [cli, operation, ...args] = words;
  if (!["scm", "gitea"].includes(cli) || operation !== action || args.length % 2) throw invalid();
  const flags = new Map();
  const allowed = action === "pr-diff" ? ["--diff-key", "--offset", "--purpose"] : ["--diff-key", "--title", "--description"];
  for (let i = 0; i < args.length; i += 2) {
    if (!allowed.includes(args[i]) || flags.has(args[i]) || typeof args[i + 1] !== "string") throw invalid();
    flags.set(args[i], args[i + 1]);
  }
  if (flags.has("--diff-key") && flags.get("--diff-key") !== diffKey) throw invalid();
  if (action === "pr-diff") {
    if ((flags.get("--purpose") ?? "prepare-pr") !== "prepare-pr" ||
        flags.has("--offset") !== flags.has("--diff-key") || (flags.has("--offset") && flags.get("--offset") !== String(offset))) throw invalid();
    return {};
  }
  const title = flags.get("--title"), description = flags.get("--description");
  if (action !== "prepare-pr" || !flags.has("--diff-key") || !flags.has("--title") || !flags.has("--description")) throw invalid();
  return { title, description };
}
