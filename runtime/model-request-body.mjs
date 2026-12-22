import { randomUUID } from "node:crypto";
import { open, unlink } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import { StringDecoder } from "node:string_decoder";

// Keep the existing control/history budget. Native image data has a separate
// bounded transport budget, including Base64 and replayed image Turns.
const MAX_CONTROL_BYTES = 4 * 1024 * 1024;
export const MAX_MODEL_REQUEST_BYTES = 256 * 1024 * 1024;
const imagePrefixes = ['"data:image/png;base64,', '"data:image/jpeg;base64,', '"data:image/webp;base64,', '"data:image/gif;base64,'];

export async function readModelRequest(input) {
  const controls = [], pending = [], images = new Map();
  const nonce = randomUUID();
  let received = 0, controlBytes = 0, pendingBytes = 0, position = 0;
  let file, output, mode = "outside", image = null, prefix = "", unicodeLeft = 0, currentImage;
  const appendControl = value => {
    controlBytes += Buffer.byteLength(value);
    if (controlBytes > MAX_CONTROL_BYTES) throw new Error("request_too_large");
    if (!value) return;
    pending.push(value);
    pendingBytes += Buffer.byteLength(value);
    if (pending.length >= 1024 || pendingBytes >= 65536) {
      controls.push(pending.join("")); pending.length = 0; pendingBytes = 0;
    }
  };
  const close = async () => {
    output?.destroy();
    if (file) { const handle = file; file = null; await handle.close(); }
  };
  const appendImage = async value => {
    const bytes = Buffer.from(value);
    if (position + bytes.length > MAX_MODEL_REQUEST_BYTES) throw new Error("request_too_large");
    for (let offset = 0; offset < bytes.length;) {
      const { bytesWritten } = await file.write(bytes, offset, bytes.length - offset, position);
      if (!bytesWritten) throw new Error("model_request_spool_failed");
      offset += bytesWritten;
      position += bytesWritten;
    }
  };
  const appendString = async value => {
    if (image === true) return appendImage(value);
    if (image === false) return appendControl(value);
    prefix += value;
    if (imagePrefixes.includes(prefix)) {
      if (!file) {
        const path = join(tmpdir(), `tugantry-model-body-${randomUUID()}`);
        file = await open(path, "wx+", 0o600);
        // An anonymous open file consumes disk, not a JS/Base64 buffer. The OS
        // also reclaims it on process termination, without stale image files.
        try { await unlink(path); }
        catch (error) { await close(); throw error; }
      }
      const marker = `tugantry-model-image-${nonce}-${images.size}`;
      currentImage = { start: position, end: -1 };
      images.set(marker, currentImage);
      appendControl(JSON.stringify(marker));
      image = true;
      await appendImage(prefix);
      prefix = "";
    } else if (!imagePrefixes.some(candidate => candidate.startsWith(prefix))) {
      image = false;
      appendControl(prefix);
      prefix = "";
    }
  };
  const consume = async text => {
    let offset = 0;
    while (offset < text.length) {
      if (mode === "outside") {
        const end = text.indexOf('"', offset);
        if (end < 0) { appendControl(text.slice(offset)); break; }
        appendControl(text.slice(offset, end));
        mode = "string"; image = null; prefix = '"'; offset = end + 1;
      } else if (mode === "escape") {
        const char = text[offset++];
        if (!'"\\/bfnrtu'.includes(char)) throw new Error("invalid_model_request");
        await appendString(char);
        mode = char === "u" ? "unicode" : "string";
        unicodeLeft = char === "u" ? 4 : 0;
      } else if (mode === "unicode") {
        const char = text[offset++];
        if (!/[0-9a-fA-F]/.test(char)) throw new Error("invalid_model_request");
        await appendString(char);
        if (--unicodeLeft === 0) mode = "string";
      } else {
        const special = /["\\\u0000-\u001f]/g;
        special.lastIndex = offset;
        const match = special.exec(text);
        const end = match ? match.index : text.length;
        // Only the short data-URL prefix needs character-by-character matching.
        while (offset < end && image === null) await appendString(text[offset++]);
        if (offset < end) { await appendString(text.slice(offset, end)); offset = end; }
        if (!match) break;
        const char = text[offset++];
        if (char !== '"' && char !== "\\") throw new Error("invalid_model_request");
        await appendString(char);
        if (char === "\\") mode = "escape";
        else {
          if (image) currentImage.end = position - 1;
          mode = "outside";
        }
      }
    }
  };
  try {
    const decoder = new StringDecoder("utf8");
    // Leave a rejected HTTP input open long enough to send its controlled 413.
    const chunks = input.iterator ? input.iterator({ destroyOnReturn: false }) : input;
    for await (const chunk of chunks) {
      received += chunk.length;
      if (received > MAX_MODEL_REQUEST_BYTES) throw new Error("request_too_large");
      await consume(decoder.write(chunk));
    }
    await consume(decoder.end());
    if (mode !== "outside") throw new Error("invalid_model_request");
    const body = JSON.parse(controls.join("") + pending.join(""));
    return {
      body,
      close,
      serialize(value) {
        const text = JSON.stringify(value);
        if (!images.size) return text;
        const pattern = new RegExp(`"tugantry-model-image-${nonce}-[0-9]+"`, "g");
        output = Readable.from((async function* () {
          let offset = 0;
          for (const match of text.matchAll(pattern)) {
            const range = images.get(JSON.parse(match[0]));
            if (!range) continue;
            yield text.slice(offset, match.index);
            for (let position = range.start; position <= range.end;) {
              const buffer = Buffer.allocUnsafe(Math.min(65536, range.end - position + 1));
              const { bytesRead } = await file.read(buffer, 0, buffer.length, position);
              if (!bytesRead) throw new Error("model_request_spool_failed");
              yield buffer.subarray(0, bytesRead);
              position += bytesRead;
            }
            offset = match.index + match[0].length;
          }
          yield text.slice(offset);
        })());
        return output;
      },
    };
  } catch (error) { await close(); throw error; }
}
