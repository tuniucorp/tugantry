export function skillSize(bytes) {
  return bytes >= 1048576 ? `${Number((bytes / 1048576).toFixed(2))} MiB` : `${Number((bytes / 1024).toFixed(2))} KiB`;
}
export function skillPolicyText(policy) {
  if (!policy?.available || !policy.limits) return '暂时无法确认 Skill 导入限制，请刷新列表后重试。';
  return `ZIP 最多 ${skillSize(policy.limits.zipBytes)}，解压内容最多 ${skillSize(policy.limits.contentBytes)}，SKILL.md 最多 ${skillSize(policy.limits.documentBytes)}。`;
}
export function skillTransferMessage(failure, policy) {
  const { error, reason, details = {} } = typeof failure === 'string' ? { error: failure } : failure || {};
  const fields = ['name', 'description', 'version', 'license', 'compatibility', 'metadata'];
  const field = fields.includes(details.field) ? details.field : '指定字段';
  const limit = Number.isSafeInteger(details.limit) && details.limit > 0 ? details.limit : null;
  const legacy = policy?.version === 1 ? ' 当前运行环境版本较旧，可在设置中检查运行环境更新。' : '';
  const sizeLabel = { zip_too_large: 'ZIP 文件', content_too_large: '解压内容', document_too_large: 'SKILL.md', message_too_large: '传输消息' }[reason];
  if (sizeLabel && limit) return `${sizeLabel}已超过 ${skillSize(limit)}，请精简文件后重新导入。${legacy}`;
  const counts = { too_many_files: '普通文件数量', too_many_nodes: '文件和目录总数', too_many_entries: 'ZIP 条目数量', directory_too_deep: '目录深度', path_too_long: '文件路径长度', too_many_skills: '个人 Skill 数量' };
  if (counts[reason] && limit) return `${counts[reason]}超过上限 ${limit}，请精简后重试。${legacy}`;
  const reasons = {
    missing_document: '包内缺少 SKILL.md，请放在根目录或一个包装目录内。',
    multiple_roots: 'ZIP 必须只包含一个 Skill，请将文件放在同一个 Skill 目录内。',
    invalid_zip: 'ZIP 已损坏或格式无效，请重新打包后导入。',
    invalid_frontmatter: 'SKILL.md 头部格式无效，请检查开头的 YAML 和 --- 分隔行。',
    invalid_yaml: 'SKILL.md 的 YAML 格式无效，请检查缩进、引号和重复字段。',
    unsupported_yaml: 'SKILL.md 暂不支持 YAML 标签、锚点或别名，请改为普通字段。',
    missing_field: `SKILL.md 缺少 ${field}，请补充后导入。`,
    invalid_field_type: `SKILL.md 的 ${field} 类型不正确，请使用文本字符串；数字文本需加引号，metadata 需为文本键值表。`,
    unsupported_field: 'SKILL.md 包含当前暂不支持的字段，请核对支持范围。',
    invalid_field: `SKILL.md 的 ${field} 内容或长度不符合要求，请修改后导入。`,
    invalid_version: 'version 请使用文本版本号，例如 "1.0.0"。',
    invalid_name: 'name 请使用最多 64 字符的小写字母、数字和连字符，并避免平台 Skill 同名。',
    name_mismatch: 'SKILL.md 的 name 必须与个人 Skill 目录名一致。',
    unsafe_path: '包内存在不安全路径或链接，请移除后重新打包。',
    unsafe_file_type: '包内只能包含普通文件和目录，请移除链接或特殊文件。',
    duplicate_path: '包内存在重复或冲突的文件路径，请整理后重新打包。',
    invalid_utf8: 'SKILL.md 请使用 UTF-8 编码。',
    legacy_format: '当前运行环境仅支持旧版 Skill 头部，请在设置中检查运行环境更新。',
    invalid_base64: 'Skill 文件传输格式无效，请重新打包后导入。',
  };
  if (reasons[reason]) return reasons[reason] + (reason === 'legacy_format' ? '' : legacy);
  return ({
    skill_transfer_unavailable: '当前运行环境暂不支持此 Skill 操作，请在设置中检查运行环境更新。',
    skill_policy_unavailable: '暂时无法确认 Skill 导入限制，请刷新列表后重试。',
    skill_policy_unsupported: '当前运行环境与平台版本不兼容，请在设置中检查运行环境更新。',
    skill_transfer_failed: 'Skill 文件传输未完成，请刷新列表核对结果；请勿直接重复提交。',
    skill_transfer_busy: '当前文件传输较多，请稍后重试。',
    skill_already_exists: '已存在同名个人 Skill，请修改包内名称后再导入。',
    skill_package_too_large: `文件过大。${skillPolicyText(policy)}${legacy}`,
    invalid_skill_package: `Skill 格式无效，请检查 SKILL.md 和包内文件。${legacy}`,
    runtime_busy: '当前有任务正在运行，请在任务结束后再导入或删除。',
    skill_not_found: '该个人 Skill 已不存在或文件校验未通过，请刷新列表。',
    skill_changed: '导出期间 Skill 内容发生变化，请等待文件保存完成后重新导出。',
  })[error] || '操作未完成，请刷新列表核对结果。';
}
export class SkillTransferFailure extends Error {
  constructor(failure, policy) { super(skillTransferMessage(failure, policy)); }
}
