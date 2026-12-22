const dwsAuthMutations = new Set(["login", "exchange", "logout", "reset", "import", "export", "migrate-keychain"]);

export function ownerCommandViolation(command) {
  for (const segment of String(command || "").split(/&&|\|\||[;|\n]/u)) {
    const words = segment.trim().match(/(?:[^\s"'`]+|"[^"]*"|'[^']*'|`[^`]*`)/gu) || [];
    const executable = words.findIndex((word) => /(?:^|\/)dws$/u.test(unquote(word)));
    if (executable < 0) continue;
    const prefix = words.slice(0, executable).map(unquote);
    if (prefix.some((word) => !["command", "exec", "env"].includes(word) && !word.startsWith("-") && !/^[A-Za-z_][A-Za-z0-9_]*=/u.test(word))) continue;
    const rawArgs = words.slice(executable + 1).map(unquote);
    const args = rawArgs.filter((word) => !word.startsWith("-"));
    const auth = args.indexOf("auth");
    if (auth >= 0 && args.slice(auth + 1).some((word) => dwsAuthMutations.has(word))) {
      return "dingtalk_auth_managed_by_tugantry";
    }
  }
  return "";
}

function unquote(word) {
  return word.replace(/^(["'`])|(["'`])$/gu, "");
}
