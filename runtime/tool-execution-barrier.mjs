export class ToolExecutionBarrier {
  constructor() {
    this.active = new Set();
    this.waiters = new Set();
  }

  observe(event) {
    const id = typeof event?.data?.id === "string" ? event.data.id : "";
    if (!id) return;
    if (event.type === "tool_start") this.active.add(id);
    if (event.type === "tool_end") {
      this.active.delete(id);
      if (this.active.size === 0) this.release();
    }
  }

  waitUntilIdle() {
    if (this.active.size === 0) return Promise.resolve();
    return new Promise((resolve) => this.waiters.add(resolve));
  }

  reset() {
    this.active.clear();
    this.release();
  }

  release() {
    for (const resolve of this.waiters) resolve();
    this.waiters.clear();
  }
}
