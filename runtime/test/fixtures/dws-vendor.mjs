#!/usr/local/bin/node
// Offline image acceptance only: mounted over the fixed vendor binary in a
// disposable container. No production override or credentials are involved.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

const args = process.argv.slice(2);
const signed = "https://object.invalid/test.png?Signature=synthetic-only";
function error(message, code = 5, details = {}) {
  process.stderr.write(JSON.stringify({ error: { message, ...details } }) + "\n");
  process.exitCode = code;
}
const values = Object.fromEntries(args.filter(v => v.startsWith("--") && v.includes("=")).map(v => {
  const index = v.indexOf("="); return [v.slice(2, index), v.slice(index + 1)];
}));
if (args.slice(0, 3).join(" ") === "chat message download-media") {
  error("Get http://object.invalid/test.png: dial tcp 127.0.0.1:80: i/o timeout");
} else if (args[0] === "chat" && args[1] === "+messages-resource-download") {
  const message = values["message-id"];
  if (!values["resource-id"] || !message || !values["open-conversation-id"]) {
    error("missing resource identity", 2);
  } else if (message === "permission") {
    error("[AUTH_PERMISSION_DENIED] " + signed, 7, { server_error_code: "NO_PERMISSION" });
  } else if (message === "timeout") {
    error("下载消息资源失败: Get " + signed + ": timeout");
  } else if (message === "wait") {
    process.on("SIGTERM", () => {});
    writeFileSync("download.pid", String(process.pid));
    setInterval(() => {}, 1000);
  } else {
    let path = values.output;
    if (path.endsWith("/") || path === ".") path = join(path, "image.png");
    if (existsSync(path)) error("目标文件已存在", 3);
    else {
      mkdirSync(dirname(path), { recursive: true });
      const bytes = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgaPgPAAIDAYAkYfWXAAAAAElFTkSuQmCC", "base64");
      writeFileSync(path, bytes, { flag: "wx" });
      process.stderr.write("[INFO] " + signed + "\n");
      process.stdout.write(JSON.stringify({ data: { localPath: path, sizeBytes: bytes.length, downloadUrl: signed } }) + "\n");
    }
  }
} else if (args.includes("auth") && args.includes("login")) {
  writeFileSync("auth.pid", String(process.pid));
  setInterval(() => {}, 1000);
} else if (args.includes("auth") && args.includes("import")) {
  process.stdout.write(readFileSync(0));
  process.stderr.write("synthetic-import-stderr");
  process.exitCode = 23;
} else {
  process.stdout.write(JSON.stringify({ executable: basename(process.argv[1]), args, pid: process.pid }) + "\n");
}
