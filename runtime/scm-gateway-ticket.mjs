import { createHmac, timingSafeEqual } from "node:crypto";

const componentPattern = /^[A-Za-z0-9_-]+$/u;
const repositoryPattern = /^[A-Za-z0-9._-]{1,128}\/[A-Za-z0-9._-]{1,128}\.git$/u;

export function mintSCMReadTicket(secret, principal, repositoryPath, now = Date.now()) {
  if (typeof secret !== "string" || secret.length < 32 || typeof principal !== "string" || principal.length < 8 || principal.length > 256 ||
      !repositoryPattern.test(repositoryPath) || /[\r\n\x00]/u.test(principal)) throw new Error("scm_gateway_unavailable");
  const expiresAt = Math.floor(now / 1000) + 60;
  const unsigned = ["v1", String(expiresAt), encode(principal), encode(repositoryPath), "read"].join(".");
  const signature = createHmac("sha256", secret).update(unsigned).digest("base64url");
  return `${unsigned}.${signature}`;
}

export function inspectSCMReadTicket(ticket, secret, now = Date.now()) {
  const parts = String(ticket || "").split(".");
  if (parts.length !== 6 || parts[0] !== "v1" || !/^\d{10}$/u.test(parts[1]) || parts[4] !== "read" || !parts.slice(2).every((value) => componentPattern.test(value))) return null;
  const unsigned = parts.slice(0, 5).join(".");
  const expected = createHmac("sha256", secret).update(unsigned).digest();
  let actual;
  try { actual = Buffer.from(parts[5], "base64url"); } catch { return null; }
  if (actual.length !== expected.length || !timingSafeEqual(actual, expected)) return null;
  const expiresAt = Number(parts[1]);
  if (expiresAt < Math.floor(now / 1000) || expiresAt > Math.floor(now / 1000) + 90) return null;
  try {
    const principal = decode(parts[2]);
    const repositoryPath = decode(parts[3]);
    if (!principal || !repositoryPattern.test(repositoryPath) || /[\r\n\x00]/u.test(principal)) return null;
    return { principal, repositoryPath, access: "read", expiresAt };
  } catch { return null; }
}

function encode(value) { return Buffer.from(value, "utf8").toString("base64url"); }
function decode(value) { return Buffer.from(value, "base64url").toString("utf8"); }
