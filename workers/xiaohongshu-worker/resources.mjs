import { readFileSync } from "node:fs";

// Fixed kernel counters only. Peaks and OOM counts cover the container lifetime,
// not an individual authorization. Missing counters must never be reported as 0.
export function readResources(read = path => readFileSync(path, "utf8")) {
  const number = value => typeof value === "string" && /^[0-9]+$/.test(value.trim()) && Number.isSafeInteger(Number(value)) ? Number(value) : null;
  try {
    const text = name => { const value = read("/sys/fs/cgroup/" + name); if (typeof value !== "string" || value.length > 4096) throw Error(); return value.trim(); };
    const memoryLimitBytes = number(text("memory.max"));
    const memoryPeakBytes = number(text("memory.peak"));
    const memoryCurrentBytes = number(text("memory.current"));
    const events = Object.fromEntries(text("memory.events").split("\n").map(line => line.trim().split(/\s+/)));
    const oom = number(events.oom), oomKill = number(events.oom_kill);
    const cpu = text("cpu.max").split(/\s+/).map(number);
    if ([memoryLimitBytes, memoryPeakBytes, memoryCurrentBytes, oom, oomKill].some(value => value === null) || cpu.length !== 2 || cpu.some(value => value === null || value <= 0)) throw Error();
    return { available: true, scope: "container_lifetime", runtimeArch: process.arch, memoryLimitBytes, memoryPeakBytes, memoryCurrentBytes, oom, oomKill, cpuQuotaMicros: cpu[0], cpuPeriodMicros: cpu[1] };
  } catch {
    return { available: false, scope: "container_lifetime", runtimeArch: process.arch };
  }
}
