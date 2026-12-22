import { execFile as execFileCallback } from "node:child_process";
import { promisify } from "node:util";

const execFile = promisify(execFileCallback);
const staffIDPattern = /^[A-Za-z0-9._:$+-]{1,256}$/u;

export async function resolveDingTalkStaffEmail(staffId, run = execFile) {
  staffId = String(staffId || "").trim();
  if (!staffIDPattern.test(staffId)) throw new Error("invalid_dingtalk_staff_id");

  const { stdout } = await run(
    "/usr/local/bin/dws",
    ["contact", "user", "profile", "get", "--staff-id", staffId, "--fields", "邮箱", "--format", "json"],
    { encoding: "utf8", maxBuffer: 1024 * 1024, timeout: 30000, env: process.env },
  );
  const body = JSON.parse(stdout);
  const fields = body?.result?.fields;
  if (body?.success !== true || !Array.isArray(fields)) throw new Error("dingtalk_staff_email_unavailable");

  const values = fields
    .filter((field) => field?.fieldCode === "邮箱" || field?.fieldName === "邮箱")
    .map((field) => String(field?.value || "").trim())
    .filter(Boolean);
  if (values.length !== 1 || values[0].length > 254) throw new Error("dingtalk_staff_email_unavailable");
  return values[0];
}
