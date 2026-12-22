const labels = ["authorization", "apikey", "api_key", "api-key", "api key", "accesstoken", "access_token", "access-token", "access token", "clientsecret", "client_secret", "client-secret", "client secret"];
const bearerWord = "bearer";
const beginKey = "-----BEGIN ";
const endKey = "-----END ";

// Each stage retains only a label or marker. Values and private-key bodies are
// discarded as they arrive, including values split across arbitrary chunks.
export class PullRequestPatchRedactor {
  constructor() {
    this.lineState = "start";
    this.linePending = "";
    this.lineSign = false;
    this.separatorAfterNewline = false;
    this.bearerState = "text";
    this.bearerPending = "";
    this.previousWord = false;
    this.keyState = "text";
    this.keyPending = "";
    this.keyDashes = 0;
  }

  write(text) {
    return this.redactKeys(this.redactBearers(this.redactAssignments(text)));
  }

  end() {
    const assignmentTail = this.linePending;
    this.linePending = "";
    const bearerTail = this.redactBearers(assignmentTail) + this.bearerPending;
    this.bearerPending = "";
    const output = this.redactKeys(bearerTail);
    const keyTail = this.keyState === "text" || this.keyState === "header" ? this.keyPending : "";
    this.keyPending = "";
    return output + keyTail;
  }

  redactAssignments(text) {
    const output = [];
    for (const char of text) {
      if (char === "\n" || char === "\r") {
        output.push(this.linePending, char);
        this.linePending = "";
        if (this.lineState === "value") continue;
        if (this.lineState === "separator") { this.separatorAfterNewline = true; continue; }
        this.lineState = "start";
        this.lineSign = false;
        continue;
      }
      if (this.lineState === "secret") continue;
      if (this.lineState === "body") { output.push(char); continue; }
      if (this.lineState === "value") {
        if (/\s/u.test(char)) output.push(char);
        else { output.push("[REDACTED]"); this.lineState = "secret"; }
        continue;
      }
      if (this.lineState === "separator") {
        if (char === ":" || char === "=") { output.push(char); this.lineState = "value"; continue; }
        if (/\s/u.test(char)) { output.push(char); continue; }
        if (!this.separatorAfterNewline) { output.push(char); this.lineState = "body"; continue; }
        // The preceding line was just a word, not an assignment. The current
        // line may itself start a sensitive field, so reprocess its first char.
        this.lineState = "start";
        this.lineSign = false;
      }
      if (this.lineState === "start") {
        if (!this.lineSign && (char === "+" || char === "-")) {
          this.lineSign = true;
          output.push(char);
          continue;
        }
        if (/\s/u.test(char)) { output.push(char); continue; }
        this.lineState = "label";
      }
      this.linePending += char;
      const lower = this.linePending.toLowerCase();
      if (labels.includes(lower)) {
        output.push(this.linePending);
        this.linePending = "";
        this.lineState = "separator";
        this.separatorAfterNewline = false;
      } else if (!labels.some(label => label.startsWith(lower))) {
        output.push(this.linePending);
        this.linePending = "";
        this.lineState = "body";
      }
    }
    return output.join("");
  }

  redactBearers(text) {
    const output = [];
    for (const char of text) {
      const wasWord = this.previousWord;
      this.previousWord = /[A-Za-z0-9_]/u.test(char);
      if (this.bearerState === "secret") {
        if (!/[A-Za-z0-9._~+/=-]/u.test(char)) {
          output.push(char);
          this.bearerState = "text";
        }
        continue;
      }
      if (this.bearerState === "value") {
        if (/\s/u.test(char) && !this.bearerPending) { output.push(char); continue; }
        if (/[A-Za-z0-9._~+/=-]/u.test(char)) {
          this.bearerPending += char;
          if (this.bearerPending.length === 8) {
            output.push("[REDACTED]");
            this.bearerPending = "";
            this.bearerState = "secret";
          }
        } else {
          output.push(this.bearerPending, char);
          this.bearerPending = "";
          this.bearerState = "text";
        }
        continue;
      }
      if (this.bearerState === "space") {
        output.push(this.bearerPending, char);
        this.bearerPending = "";
        this.bearerState = /\s/u.test(char) ? "value" : "text";
        continue;
      }
      if (this.bearerPending || (!wasWord && /b/iu.test(char))) {
        this.bearerPending += char;
        const lower = this.bearerPending.toLowerCase();
        if (lower === bearerWord) this.bearerState = "space";
        else if (!bearerWord.startsWith(lower)) {
          output.push(this.bearerPending);
          this.bearerPending = "";
        }
      } else output.push(char);
    }
    return output.join("");
  }

  redactKeys(text) {
    const output = [];
    for (const char of text) {
      if (this.keyState === "header" || this.keyState === "footer") {
        const opening = this.keyState === "header";
        if (char === "-" && (this.keyDashes > 0 || this.keyPending.endsWith("PRIVATE KEY"))) {
          this.keyPending += char;
          this.keyDashes++;
          if (this.keyDashes === 5) {
            if (opening) output.push("[REDACTED PRIVATE KEY]");
            this.keyPending = "";
            this.keyState = opening ? "body" : "text";
            this.keyDashes = 0;
          }
          continue;
        }
        if (this.keyDashes === 0 && /[A-Z ]/u.test(char)) {
          this.keyPending += char;
          if (this.keyPending.length > 256) {
            // A key type is public metadata. Keep a bounded suffix even for an
            // unusually long type, while still suppressing the entire body.
            if (opening) output.push(this.keyPending.slice(0, 128));
            this.keyPending = this.keyPending.slice(128);
          }
          continue;
        }
        this.keyState = opening ? "text" : "body";
        this.keyDashes = 0;
      }
      const marker = this.keyState === "text" ? beginKey : endKey;
      this.keyPending += char;
      while (this.keyPending && !marker.startsWith(this.keyPending)) {
        if (this.keyState === "text") output.push(this.keyPending[0]);
        this.keyPending = this.keyPending.slice(1);
      }
      if (this.keyPending === marker) {
        this.keyState = this.keyState === "text" ? "header" : "footer";
      }
    }
    return output.join("");
  }
}
