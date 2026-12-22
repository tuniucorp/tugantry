import { existsSync, readFileSync } from 'node:fs';

const installed = new URL('./personal-skill-policy.json', import.meta.url);
const source = new URL('../backend/internal/personalskillpolicy/policy.json', import.meta.url);
const { versions } = JSON.parse(readFileSync(existsSync(installed) ? installed : source, 'utf8'));
export const supportedVersions = Object.freeze(versions.map(p => p.version));
export function skillPolicy(version = 2) {
  const policy = versions.find(p => p.version === version);
  if (!policy) throw new SkillFailure('skill_policy_unsupported', 'policy_version');
  return policy;
}
export class SkillFailure extends Error {
  constructor(code, reason, details) { super(code); this.code = code; this.reason = reason; this.details = details; }
  toJSON() { return { error: this.code, ...(this.reason ? { reason: this.reason } : {}), ...(this.details ? { details: this.details } : {}) }; }
}
export function invalidSkill(reason, field) { throw new SkillFailure('invalid_skill_package', reason, field ? { field } : undefined); }
export function skillLimit(reason, field, limit, observed, unit = 'bytes', atLeast = false) {
  throw new SkillFailure('skill_package_too_large', reason, { field, limit, observed, unit, ...(atLeast ? { atLeast } : {}) });
}
export function validateSkillPath(path, policy = skillPolicy()) {
  if (typeof path !== 'string' || !path || Buffer.from(path).toString('utf8') !== path || /[\\\x00-\x1f\x7f:]/.test(path) || path.split('/').some(p => !p || p === '.' || p === '..')) invalidSkill('unsafe_path');
  if (Buffer.byteLength(path) > policy.pathBytes) skillLimit('path_too_long', 'path', policy.pathBytes, Buffer.byteLength(path));
  if (path.split('/').length > policy.depth) skillLimit('directory_too_deep', 'depth', policy.depth, path.split('/').length, 'components');
}
export function packageNodes(paths, policy = skillPolicy()) {
  const nodes = new Map();
  for (const path of paths) {
    validateSkillPath(path, policy);
    const parts = path.split('/');
    for (let i = 1; i <= parts.length; i++) {
      const key = parts.slice(0, i).join('/'), type = i === parts.length ? 'file' : 'directory';
      if (nodes.has(key) && (nodes.get(key) !== type || type === 'file')) invalidSkill('duplicate_path');
      nodes.set(key, type);
    }
  }
  if (nodes.size > policy.nodes) skillLimit('too_many_nodes', 'nodes', policy.nodes, nodes.size, 'count');
  return nodes.size;
}
