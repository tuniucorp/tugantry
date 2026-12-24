// Clipboard helper with execCommand fallback for non-HTTPS LAN origins where
// navigator.clipboard is unavailable or rejected by browser secure-context rules.
export async function copyTextToClipboard(text, deps = {}) {
  const nav = deps.navigator ?? (typeof navigator !== "undefined" ? navigator : null);
  const doc = deps.document ?? (typeof document !== "undefined" ? document : null);
  const value = String(text ?? "");
  if (nav?.clipboard && typeof nav.clipboard.writeText === "function") {
    try {
      await nav.clipboard.writeText(value);
      return true;
    } catch {
      // Fall through to legacy textarea copy for HTTP / restricted contexts.
    }
  }
  if (!doc?.body || typeof doc.createElement !== "function" || typeof doc.execCommand !== "function") {
    return false;
  }
  const textarea = doc.createElement("textarea");
  textarea.value = value;
  textarea.setAttribute?.("readonly", "");
  if (textarea.style) {
    textarea.style.position = "fixed";
    textarea.style.top = "-9999px";
    textarea.style.left = "-9999px";
    textarea.style.opacity = "0";
  }
  doc.body.appendChild(textarea);
  try {
    textarea.focus?.();
    textarea.select?.();
    textarea.setSelectionRange?.(0, value.length);
    return doc.execCommand("copy") === true;
  } catch {
    return false;
  } finally {
    textarea.remove?.();
  }
}
