export class QueueFullError extends Error { constructor() { super("runtime queue is full"); this.name = "QueueFullError"; } }

// Turns and direct integration calls enter the shared side synchronously. A
// maintenance operation can therefore acquire the exclusive side only when no
// existing work is active, and newly arriving work waits until maintenance
// completes.
export class ExclusiveMaintenanceGate {
  #shared = 0;
  #exclusive = false;
  #waiters = [];

  get shared() { return this.#shared; }
  get exclusive() { return this.#exclusive; }

  enterShared() {
    if (!this.#exclusive) {
      this.#shared++;
      return Promise.resolve(this.#sharedLease());
    }
    return new Promise((resolve) => this.#waiters.push(resolve));
  }

  tryEnterExclusive() {
    if (this.#exclusive || this.#shared > 0) return null;
    this.#exclusive = true;
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.#exclusive = false;
      const waiters = this.#waiters.splice(0);
      this.#shared += waiters.length;
      for (const resolve of waiters) resolve(this.#sharedLease());
    };
  }

  #sharedLease() {
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.#shared--;
    };
  }
}

export class BoundedScheduler {
  #active = 0;
  #queue = [];
  constructor(limit = 3, maxQueue = 10) {
    if (!Number.isInteger(limit) || limit < 1 || !Number.isInteger(maxQueue) || maxQueue < 0) throw new Error("invalid scheduler limits");
    this.limit = limit;
    this.maxQueue = maxQueue;
  }
  get active() { return this.#active; }
  get queued() { return this.#queue.length; }

  acquire(signal) {
    if (signal?.aborted) return { queued: false, promise: Promise.reject(abortError()) };
    if (this.#active < this.limit) {
      this.#active++;
      return { queued: false, promise: Promise.resolve(this.#lease()) };
    }
    if (this.#queue.length >= this.maxQueue) throw new QueueFullError();
    let entry;
    const promise = new Promise((resolve, reject) => { entry = { resolve, reject, signal, onAbort: null }; });
    entry.onAbort = () => {
      const index = this.#queue.indexOf(entry);
      if (index >= 0) this.#queue.splice(index, 1);
      entry.reject(abortError());
    };
    signal?.addEventListener("abort", entry.onAbort, { once: true });
    this.#queue.push(entry);
    return { queued: true, promise };
  }

  #lease() {
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.#active--;
      while (this.#queue.length > 0) {
        const next = this.#queue.shift();
        next.signal?.removeEventListener("abort", next.onAbort);
        if (next.signal?.aborted) { next.reject(abortError()); continue; }
        this.#active++;
        next.resolve(this.#lease());
        break;
      }
    };
  }
}

function abortError() { const error = new Error("request aborted"); error.name = "AbortError"; return error; }
