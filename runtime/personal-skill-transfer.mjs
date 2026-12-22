import { constants } from 'node:fs';
import { lstat, mkdir, mkdtemp, open, readdir, realpath, rename, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { parseSkillDocument, scanPersonalSkill, validPersonalSkillName, personalSkillsRoot } from './personal-skills.mjs';
import { invalidSkill, packageNodes, SkillFailure, skillLimit, skillPolicy } from './personal-skill-policy.mjs';

const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
const base64Values = new Int16Array(128).fill(-1);
export const skillTransferBodyBytes = Symbol('skillTransferBodyBytes');
for (let i = 0; i < alphabet.length; i++) base64Values[alphabet.charCodeAt(i)] = i;
// A linear check avoids V8 stack overflow on near-limit resources. Establish
// decoded length and canonical padding bits before allocating a Buffer.
export function decodeSkillBase64(value, remaining) {
  if (typeof value !== 'string' || value.length % 4) invalidSkill('invalid_base64');
  const padding = value.endsWith('==') ? 2 : value.endsWith('=') ? 1 : 0;
  const length = value.length / 4 * 3 - padding;
  if (length > remaining) skillLimit('content_too_large', 'content', remaining, length, 'bytes', true);
  const end = value.length - padding;
  for (let i = 0; i < end; i++) {
    const code = value.charCodeAt(i);
    if (code >= 128 || base64Values[code] < 0) invalidSkill('invalid_base64');
  }
  if (padding && (end < 2 || (base64Values[value.charCodeAt(end - 1)] & (padding === 2 ? 15 : 3)))) invalidSkill('invalid_base64');
  return Buffer.from(value, 'base64');
}
function validateFiles(entries, policy) {
  if (!Array.isArray(entries) || !entries.length) invalidSkill('missing_document');
  if (entries.length > policy.files) skillLimit('too_many_files', 'files', policy.files, entries.length, 'count');
  if (entries.some(f => !f || typeof f !== 'object')) invalidSkill('invalid_entry');
  packageNodes(entries.map(f => f.path), policy);
  let bytes = 0;
  return entries.map(f => {
    let data;
    try { data = decodeSkillBase64(f.data, policy.contentBytes - bytes); }
    catch (error) {
      if (error.reason === 'content_too_large') error.details = { ...error.details, limit: policy.contentBytes, observed: bytes + error.details.observed };
      throw error;
    }
    bytes += data.length;
    return { path: f.path, data };
  });
}
async function rootFor(workspace) {
  const real = await realpath(workspace), parent = join(real, '.agents'), root = personalSkillsRoot(real);
  for (const path of [parent, root]) {
    try { if ((await lstat(path)).isSymbolicLink()) invalidSkill('unsafe_path'); } catch (error) { if (error.code !== 'ENOENT') throw error; }
    await mkdir(path, { recursive: true, mode: 0o700 });
    if (await realpath(path) !== path) invalidSkill('unsafe_path');
  }
  return root;
}
async function exists(path) { try { await lstat(path); return true; } catch (error) { if (error.code === 'ENOENT') return false; throw error; } }

export async function importPersonalSkill(workspace, entries, { policyVersion = 2, signal } = {}) {
  const policy = skillPolicy(policyVersion), files = validateFiles(entries, policy), document = files.find(f => f.path === 'SKILL.md');
  if (!document) invalidSkill('missing_document');
  const { name } = parseSkillDocument(document.data, policy);
  const root = await rootFor(workspace), target = join(root, name);
  if (await exists(target)) throw new SkillFailure('skill_already_exists');
  const count = (await readdir(root)).length;
  if (count >= policy.skills) skillLimit('too_many_skills', 'skills', policy.skills, count + 1, 'count');
  const staging = await mkdtemp(join(await realpath(workspace), '.skill-import-'));
  try {
    const packageRoot = join(staging, '.agents', 'skills', name);
    await mkdir(packageRoot, { recursive: true, mode: 0o700 });
    for (const file of files) {
      signal?.throwIfAborted();
      const parts = file.path.split('/'); parts.pop();
      await mkdir(join(packageRoot, ...parts), { recursive: true, mode: 0o700 });
      const handle = await open(join(packageRoot, file.path), 'wx', 0o600);
      try { await handle.writeFile(file.data, { signal }); } finally { await handle.close(); }
    }
    const validated = await scanPersonalSkill(staging, name, { policy, signal });
    signal?.throwIfAborted();
    if (await exists(target)) throw new SkillFailure('skill_already_exists');
    // Caller holds the maintenance gate until this atomic installation ends.
    await rename(packageRoot, target);
    return { name, fileCount: validated.fileCount, contentBytes: validated.contentBytes, policyVersion };
  } finally { await rm(staging, { recursive: true, force: true }); }
}

async function selectedSkill(workspace, name, options) {
  if (typeof name !== 'string' || name.length > 64 || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(name)) invalidSkill('invalid_name', 'name');
  if (!validPersonalSkillName(name)) throw new SkillFailure('skill_not_found');
  try { return await scanPersonalSkill(workspace, name, options); }
  catch (error) { if (error.code === 'ENOENT') throw new SkillFailure('skill_not_found'); throw error; }
}
export async function exportPersonalSkill(workspace, name, { policyVersion = 2, signal } = {}) {
  const options = { policy: skillPolicy(policyVersion), signal };
  const before = await selectedSkill(workspace, name, options);
  let collected;
  try { collected = await selectedSkill(workspace, name, { ...options, collect: true }); }
  catch (error) {
    // The first scan was valid. A missing or newly invalid package during
    // collection is also a concurrent change, never a partial export.
    if (error instanceof SkillFailure && ['skill_not_found', 'invalid_skill_package', 'skill_package_too_large'].includes(error.code)) throw new SkillFailure('skill_changed', 'content_changed');
    throw error;
  }
  if (before.skill.contentHash !== collected.skill.contentHash) throw new SkillFailure('skill_changed', 'content_changed');
  return { name, files: collected.files, fileCount: collected.fileCount, contentBytes: collected.contentBytes, policyVersion };
}
export async function deletePersonalSkill(workspace, name, { policyVersion = 2, signal } = {}) {
  await selectedSkill(workspace, name, { policy: skillPolicy(policyVersion), signal });
  const root = await rootFor(workspace), target = join(root, name);
  if ((await lstat(target)).isSymbolicLink() || await realpath(target) !== target) invalidSkill('unsafe_path');
  const staging = await mkdtemp(join(await realpath(workspace), '.skill-delete-'));
  try { signal?.throwIfAborted(); await rename(target, join(staging, name)); }
  finally { await rm(staging, { recursive: true, force: true }); }
  return { name, policyVersion };
}

// Stop retaining bytes after the limit; preserve the connection long enough to
// return a typed error. Close afterwards so an unbounded body cannot be drained.
export function readSkillTransferBody(req, max = skillPolicy().messageBytes) {
  return new Promise((resolve, reject) => {
    let size = 0, settled = false; const chunks = [];
    const finish = (error, value) => { if (settled) return; settled = true; chunks.length = 0; error ? reject(error) : resolve(value); };
    req.on('data', chunk => {
      if (settled) return;
      size += chunk.length;
      if (size > max) { req.pause(); finish(new SkillFailure('skill_package_too_large', 'message_too_large', { limit: max, observed: max + 1, unit: 'bytes', atLeast: true })); }
      else chunks.push(chunk);
    });
    req.on('end', () => {
      if (settled) return;
      try {
        const body = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(Buffer.concat(chunks)));
        if (body && typeof body === 'object') Object.defineProperty(body, skillTransferBodyBytes, { value: size });
        finish(null, body);
      } catch { finish(new SkillFailure('invalid_skill_package', 'invalid_json')); }
    });
    req.on('error', () => finish(new SkillFailure('skill_transfer_failed', 'request_interrupted')));
    req.on('aborted', () => finish(new SkillFailure('skill_transfer_failed', 'request_interrupted')));
  });
}
