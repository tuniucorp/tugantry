const readFlags = {
  user_credit: new Set(),
  list_task: new Set(["gen_status", "gen_task_type", "limit", "offset", "submit_id"]),
  query_result: new Set(["submit_id"]),
};
const paidFlags = {
  text2image: new Set(["prompt", "session", "ratio", "resolution_type", "model_version", "generate_num", "poll"]),
  text2video: new Set(["prompt", "session", "duration", "ratio", "video_resolution", "model_version", "poll"]),
};

export function validateDreaminaArgs(argv) {
  if (!Array.isArray(argv) || argv.length < 1 || argv.length > 24 || argv.some((arg) => typeof arg !== "string" || arg.length > 4096)) throw new Error("invalid_arguments");
  const action = argv[0]; const allowed = readFlags[action] || paidFlags[action];
  if (!allowed) throw new Error("unsupported_action");
  const values = {};
  for (const arg of argv.slice(1)) {
    if (!arg.startsWith("--") || !arg.includes("=")) throw new Error("invalid_flag_format");
    const index = arg.indexOf("="); const key = arg.slice(2, index); const value = arg.slice(index + 1);
    if (!allowed.has(key) || !value || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(value)) throw new Error("invalid_flag");
    values[key] = value;
  }
  if (action === "query_result" && !values.submit_id) throw new Error("submit_id_required");
  if (paidFlags[action] && !values.prompt?.trim()) throw new Error("prompt_required");
  if (values.poll !== undefined && (!/^\d+$/.test(values.poll) || Number(values.poll) > 30)) throw new Error("invalid_poll");
  return { action, paid: Boolean(paidFlags[action]) };
}
