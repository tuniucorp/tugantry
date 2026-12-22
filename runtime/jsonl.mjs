export class LFJSONParser {
  constructor(onValue, maxBytes = 1024 * 1024) { this.onValue = onValue; this.maxBytes = maxBytes; this.buffer = Buffer.alloc(0); }
  push(chunk) {
    this.buffer = Buffer.concat([this.buffer, chunk]);
    if (this.buffer.length > this.maxBytes) throw new Error("Pi RPC record exceeds limit");
    let index;
    while ((index = this.buffer.indexOf(0x0a)) >= 0) {
      let line = this.buffer.subarray(0, index); this.buffer = this.buffer.subarray(index + 1);
      if (line.at(-1) === 0x0d) line = line.subarray(0, -1);
      if (line.length) this.onValue(JSON.parse(line.toString("utf8")));
    }
  }
}

