// Run in a temporary child of a local disk or dedicated test PVC. It never
// touches employee Skills and removes all synthetic data on completion.
import { createServer } from 'node:http';
import { mkdtemp, mkdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { performance } from 'node:perf_hooks';
import { setTimeout as delay } from 'node:timers/promises';
import { scanPersonalSkills } from '../personal-skills.mjs';
import { exportPersonalSkill } from '../personal-skill-transfer.mjs';
import { skillPolicy } from '../personal-skill-policy.mjs';

const root = await mkdtemp(join(process.env.TUGANTRY_BENCHMARK_PARENT || tmpdir(), 'personal-skill-benchmark-'));
const samples = [], health = [];
let peakRSS = 0, monitoring = true;
const memoryTimer = setInterval(() => { peakRSS = Math.max(peakRSS, process.memoryUsage().rss); }, 5);
const server = createServer((req, res) => res.end('ok'));
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const healthURL = `http://127.0.0.1:${server.address().port}`;
const monitor = (async () => { while (monitoring) { const start = performance.now(); await fetch(healthURL); health.push(performance.now() - start); await delay(10); } })();
try {
  const resource = Buffer.alloc(skillPolicy().contentBytes, 173);
  for (let i = 0; i < 100; i++) {
    const name = `benchmark-${i}`, dir = join(root, '.agents/skills', name);
    await mkdir(dir, { recursive: true });
    const document = Buffer.from(`---\nname: ${name}\ndescription: Synthetic benchmark\n---\n`);
    await writeFile(join(dir, 'SKILL.md'), document);
    await writeFile(join(dir, 'font.bin'), resource.subarray(document.length));
  }
  for (let i = 0; i < 31; i++) {
    const start = performance.now(), snapshot = await scanPersonalSkills(root);
    if (snapshot.errors.length || snapshot.skills.length !== 100) throw new Error('invalid benchmark fixture');
    samples.push(performance.now() - start);
    if (i % 10 === 0) process.stderr.write(`scan ${i + 1}/31 completed\n`);
  }
  const start = performance.now();
  await Promise.all([scanPersonalSkills(root), exportPersonalSkill(root, 'benchmark-0'), exportPersonalSkill(root, 'benchmark-1')]);
  const concurrentMs = performance.now() - start;
  const p95 = values => [...values].sort((a,b) => a-b)[Math.ceil(values.length * .95) - 1];
  console.log(JSON.stringify({ environment: 'local-node-process-not-container', node: process.version, skillCount: 100, contentBytesPerSkill: skillPolicy().contentBytes, firstScanMs: samples[0], laterScanP95Ms: p95(samples.slice(1)), concurrentScanAndTwoExportsMs: concurrentMs, healthP95Ms: p95(health), healthMaxMs: Math.max(...health), peakRSSBytes: peakRSS, samples: samples.length }, null, 2));
} finally {
  monitoring = false; await monitor; clearInterval(memoryTimer);
  await new Promise(resolve => server.close(resolve));
  await rm(root, { recursive: true, force: true });
}
