// Coalesce unpublished adjacent text/thinking deltas and throttle replaceable
// bash tool_update snapshots before sequence assignment. Never rewrites a
// sequence or delays boundary, tool completion, artifact, or terminal events.
export class TurnEventBatcher {
  constructor(send, { delayMs = 50, maxBytes = 8192, toolUpdateIntervalMs = 1000, now = () => Date.now() } = {}) {
    this.send = send;
    this.delayMs = delayMs;
    this.maxBytes = maxBytes;
    this.toolUpdateIntervalMs = toolUpdateIntervalMs;
    this.now = now;
    this.pendingDelta = null;
    this.deltaTimer = null;
    this.lastDeltaType = "";
    this.bashUpdates = new Map();
    this.closed = false;
    this.rawTextDeltas = 0;
    this.rawThinkingDeltas = 0;
    this.rawToolUpdates = 0;
    this.emittedTextDeltas = 0;
    this.emittedThinkingDeltas = 0;
    this.emittedToolUpdates = 0;
    this.toolEvents = 0;
  }

  append(event) {
    if (this.closed || !event || typeof event !== "object") return false;
    const isDelta = (event.type === "text_delta" || event.type === "thinking_delta") && typeof event.data === "string";
    if (isDelta) {
      this.flushAllBashUpdates();
      if (event.type === "text_delta") this.rawTextDeltas++;
      else this.rawThinkingDeltas++;
      if (!event.data.length) return true;
      if (this.lastDeltaType !== event.type) {
        this.flushDelta();
        this.lastDeltaType = event.type;
        const [first, ...rest] = splitDelta(event.data, this.maxBytes);
        if (first !== undefined) this.emitDelta({ type: event.type, data: first });
        for (const part of rest) this.bufferDelta(event.type, part);
      } else {
        for (const part of splitDelta(event.data, this.maxBytes)) this.bufferDelta(event.type, part);
      }
      return true;
    }

    if (event.type === "tool_update") {
      this.rawToolUpdates++;
      this.flushDelta();
      this.lastDeltaType = "";
      const id = event.data?.id;
      if (event.data?.name === "bash" && typeof id === "string" && id) {
        return this.throttleBashUpdate(id, event);
      }
      this.flushAllBashUpdates();
      return this.emitToolUpdate(event);
    }

    if (event.type === "tool_end" && typeof event.data?.id === "string" && event.data.id) {
      this.dropBashUpdate(event.data.id);
    }

    this.flush();
    this.lastDeltaType = "";
    if (event.type === "tool_start" || event.type === "tool_end") this.toolEvents++;
    return this.send(event);
  }

  bufferDelta(type, part) {
    if (this.pendingDelta && (this.pendingDelta.type !== type || Buffer.byteLength(this.pendingDelta.data) + Buffer.byteLength(part) > this.maxBytes)) {
      this.flushDelta();
    }
    this.pendingDelta ??= { type, data: "" };
    this.pendingDelta.data += part;
    if (Buffer.byteLength(this.pendingDelta.data) >= this.maxBytes) {
      this.flushDelta();
    } else if (!this.deltaTimer) {
      this.deltaTimer = setTimeout(() => this.flushDelta(), this.delayMs);
      this.deltaTimer.unref?.();
    }
  }

  emitDelta(event) {
    if (event.type === "text_delta") this.emittedTextDeltas++;
    else if (event.type === "thinking_delta") this.emittedThinkingDeltas++;
    return this.send(event);
  }

  flushDelta() {
    if (this.deltaTimer) {
      clearTimeout(this.deltaTimer);
      this.deltaTimer = null;
    }
    if (this.closed || !this.pendingDelta) return;
    const event = this.pendingDelta;
    this.pendingDelta = null;
    this.emitDelta(event);
  }

  throttleBashUpdate(id, event) {
    const currentTime = this.now();
    let state = this.bashUpdates.get(id);
    if (!state) {
      state = { lastSentAt: -Infinity, pendingEvent: null, timer: null };
      this.bashUpdates.set(id, state);
    }
    const elapsed = currentTime - state.lastSentAt;
    if (elapsed >= this.toolUpdateIntervalMs) {
      if (state.timer) {
        clearTimeout(state.timer);
        state.timer = null;
      }
      state.pendingEvent = null;
      state.lastSentAt = currentTime;
      return this.emitToolUpdate(event);
    }
    state.pendingEvent = event;
    if (!state.timer) {
      const wait = Math.max(1, this.toolUpdateIntervalMs - elapsed);
      state.timer = setTimeout(() => this.flushBashUpdate(id), wait);
      state.timer.unref?.();
    }
    return true;
  }

  flushBashUpdate(id) {
    const state = this.bashUpdates.get(id);
    if (!state) return;
    if (state.timer) {
      clearTimeout(state.timer);
      state.timer = null;
    }
    if (this.closed || !state.pendingEvent) return;
    const event = state.pendingEvent;
    state.pendingEvent = null;
    state.lastSentAt = this.now();
    this.emitToolUpdate(event);
  }

  flushAllBashUpdates() {
    for (const id of [...this.bashUpdates.keys()]) {
      this.flushBashUpdate(id);
    }
  }

  dropBashUpdate(id) {
    const state = this.bashUpdates.get(id);
    if (!state) return;
    if (state.timer) {
      clearTimeout(state.timer);
      state.timer = null;
    }
    state.pendingEvent = null;
    this.bashUpdates.delete(id);
  }

  emitToolUpdate(event) {
    this.emittedToolUpdates++;
    return this.send(event);
  }

  flush() {
    this.flushDelta();
    this.flushAllBashUpdates();
  }

  close() {
    if (this.closed) return;
    this.flush();
    for (const state of this.bashUpdates.values()) {
      if (state.timer) clearTimeout(state.timer);
    }
    this.bashUpdates.clear();
    this.closed = true;
  }

  stats() {
    return {
      raw_text_deltas: this.rawTextDeltas,
      raw_thinking_deltas: this.rawThinkingDeltas,
      raw_tool_updates: this.rawToolUpdates,
      emitted_text_deltas: this.emittedTextDeltas,
      emitted_thinking_deltas: this.emittedThinkingDeltas,
      emitted_tool_updates: this.emittedToolUpdates,
      tool_events: this.toolEvents,
    };
  }
}

function splitDelta(value, maxBytes) {
  if (Buffer.byteLength(value) <= maxBytes) return [value];
  const result = [];
  let chunk = "";
  let bytes = 0;
  for (const point of value) {
    const size = Buffer.byteLength(point);
    if (bytes + size > maxBytes) {
      result.push(chunk);
      chunk = "";
      bytes = 0;
    }
    chunk += point;
    bytes += size;
  }
  if (chunk) result.push(chunk);
  return result;
}
