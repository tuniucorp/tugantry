import test from 'node:test';
import assert from 'node:assert/strict';
import { skillPolicyText, skillTransferMessage } from './personal-skill-transfer.mjs';

const modern = { available: true, version: 2, limits: { zipBytes: 6291456, contentBytes: 5242880, documentBytes: 65536 } };
const legacy = { available: true, version: 1, limits: { zipBytes: 2097152, contentBytes: 1048576, documentBytes: 65536 } };
test('limits shown to employees follow their Runtime capability', () => {
  assert.match(skillPolicyText(modern), /ZIP 最多 6 MiB，解压内容最多 5 MiB，SKILL.md 最多 64 KiB/);
  assert.match(skillPolicyText(legacy), /ZIP 最多 2 MiB，解压内容最多 1 MiB/);
  assert.match(skillPolicyText(null), /无法确认/);
});
test('size and format failures offer concrete corrections and legacy update guidance', () => {
  assert.match(skillTransferMessage({ error: 'skill_package_too_large', reason: 'content_too_large', details: { limit: 5242880, observed: 5242881, atLeast: true } }, modern), /解压内容已超过 5 MiB/);
  assert.match(skillTransferMessage({ reason: 'content_too_large', details: { limit: 1048576 } }, legacy), /设置中检查运行环境更新/);
  assert.match(skillTransferMessage({ reason: 'missing_field', details: { field: 'description' } }), /缺少 description/);
  assert.match(skillTransferMessage({ reason: 'invalid_field_type', details: { field: 'description' } }), /数字文本需加引号/);
  assert.match(skillTransferMessage({ error: 'skill_transfer_busy' }), /稍后重试/);
  assert.match(skillTransferMessage({ error: 'skill_transfer_failed' }), /核对结果.*勿直接重复提交/);
  assert.doesNotMatch(skillTransferMessage({ reason: 'unsupported_field', details: { field: 'private-customer-data' } }), /private-customer-data/);
});
