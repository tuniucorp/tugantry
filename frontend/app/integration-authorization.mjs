export const INTEGRATION_PROVIDER_SPECS = [
  {
    provider: "tencent-web-search",
    displayName: "腾讯联网搜索",
    eyebrow: "TENCENT WSA",
    skillIds: ["tencent-web-search"],
    summary: "配置腾讯云联网搜索 SearchPro API Key，支持系统默认与个人覆盖。",
    securityNote: "Key 采用 AES-256-GCM 加密持久化在后端，仅由后端请求腾讯 WSA 时使用，绝不进入 Agent Runtime。",
    fields: [
      {
        name: "apiKey",
        label: "SearchPro API Key",
        type: "password",
        multiline: true,
        placeholder: "输入密钥或直接粘贴腾讯云导出的 KeyName / API KEY 两行文本",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "qichacha",
    displayName: "企查查",
    eyebrow: "QICHACHA",
    skillIds: ["qichacha"],
    summary: "配置企查查只读 MCP API Key，支持系统默认与个人覆盖。",
    securityNote: "API Key 仅由后端动态注入隔离 qichacha-worker（按密钥隔离工作目录），不进入 Agent Runtime。",
    fields: [
      {
        name: "apiKey",
        label: "企查查 API Key",
        type: "password",
        placeholder: "请输入企查查 API Key",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "zhihu",
    displayName: "知乎",
    eyebrow: "ZHIHU",
    skillIds: ["zhihu"],
    summary: "配置知乎开放平台 Access Secret，用于知乎搜索、热榜与直答。",
    securityNote: "Access Secret 仅由后端直连知乎开放平台（或经 APISIX 出口网关）时注入并在输出中脱敏，绝不进入 Agent Runtime。",
    fields: [
      {
        name: "accessSecret",
        label: "Access Secret",
        type: "password",
        placeholder: "请输入知乎 Access Secret",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "dreamina",
    displayName: "即梦",
    eyebrow: "DREAMINA",
    skillIds: ["dreamina-cli"],
    summary: "配置即梦（Dreamina）图文与视频生成 Session ID。",
    securityNote: "Session ID 仅由后端传入隔离 dreamina-adapter 并在日志与返回值中脱敏，绝不进入 Agent Runtime。",
    fields: [
      {
        name: "sessionId",
        label: "Session ID",
        type: "password",
        placeholder: "请输入即梦 Session ID",
        minLength: 8,
        maxLength: 4096,
        noWhitespace: true,
      },
    ],
  },
  {
    provider: "minimax",
    displayName: "MiniMax H3",
    eyebrow: "MINIMAX H3",
    skillIds: ["minimax-h3"],
    summary: "配置 MiniMax image-01 生图与 MiniMax-H3 视频生成 API Key。",
    securityNote: "API Key 仅由后端直连 MiniMax 上游（或经 APISIX 出口网关）并在调用确认记录中绑定指纹版本，绝不进入 Agent Runtime。",
    fields: [
      {
        name: "apiKey",
        label: "MiniMax API Key",
        type: "password",
        placeholder: "请输入 MiniMax API Key",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "hunyuan-3d",
    displayName: "混元生 3D",
    eyebrow: "HUNYUAN 3D",
    skillIds: ["hunyuan-3d"],
    summary: "配置腾讯云混元生 3D Pro 专用 API Key。",
    securityNote: "API Key 仅由后端直连混元生 3D 上游（或经 APISIX 出口网关）时注入，不暴露给 Agent Runtime 或任务日志。",
    fields: [
      {
        name: "apiKey",
        label: "混元 3D API Key",
        type: "password",
        placeholder: "请输入混元生 3D API Key",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "tencent-ocr",
    displayName: "腾讯云 OCR",
    eyebrow: "TENCENT OCR",
    skillIds: ["tencent-ocr"],
    summary: "配置腾讯云文字识别 SecretId、SecretKey 与默认 Region。",
    securityNote: "腾讯云 SecretId/SecretKey 仅在后端调用隔离 ocr-adapter 时注入，不持久化到用户目录或进入 Runtime。",
    fields: [
      {
        name: "secretId",
        label: "SecretId",
        type: "text",
        placeholder: "请输入腾讯云 SecretId（如 AKID...）",
        minLength: 8,
        maxLength: 512,
        noWhitespace: true,
      },
      {
        name: "secretKey",
        label: "SecretKey",
        type: "password",
        placeholder: "请输入腾讯云 SecretKey",
        minLength: 8,
        maxLength: 512,
      },
      {
        name: "region",
        label: "Region（默认 ap-guangzhou）",
        type: "text",
        placeholder: "ap-guangzhou",
        defaultValue: "ap-guangzhou",
        optional: true,
        maxLength: 32,
      },
    ],
  },
  {
    provider: "volc-ark",
    displayName: "火山方舟 Ark（语义图片/视频库）",
    eyebrow: "VOLCENGINE ARK",
    skillIds: ["image-library", "video-library"],
    summary: "语义图片库与语义视频库共用火山方舟 Ark API Key，用于多模态画面理解与语义向量检索。",
    securityNote: "Ark API Key 仅由后端注入隔离 video-index-worker，不挂入用户 Runtime 或任务目录。",
    fields: [
      {
        name: "apiKey",
        label: "火山方舟 Ark API Key",
        type: "password",
        placeholder: "请输入火山方舟 Ark API Key",
        minLength: 8,
        maxLength: 4096,
      },
    ],
  },
  {
    provider: "grafana-gcx",
    displayName: "Grafana (gcx)",
    eyebrow: "GRAFANA",
    skillIds: ["grafana-gcx"],
    summary: "配置 Grafana 服务地址与 Service Account Token（可选 Org ID），支持系统默认与个人覆盖。",
    securityNote: "Grafana 地址与 Token 仅采用 AES-256-GCM 加密保存在后端，在调用隔离 gcx-worker 时在服务端下发，绝不进入 Agent Runtime。",
    fields: [
      {
        name: "server",
        label: "Grafana URL",
        type: "text",
        placeholder: "https://grafana.example.com",
        minLength: 8,
        maxLength: 512,
        noWhitespace: true,
        url: true,
      },
      {
        name: "token",
        label: "Service Account Token",
        type: "password",
        placeholder: "请输入 Grafana Service Account Token（如 glsa_...）",
        minLength: 8,
        maxLength: 4096,
        noWhitespace: true,
      },
      {
        name: "orgId",
        label: "Org ID（可选，默认主组织）",
        type: "text",
        placeholder: "1",
        optional: true,
        maxLength: 12,
        noWhitespace: true,
      },
    ],
  },
];

export const SKILL_TO_INTEGRATION_PROVIDER = Object.freeze(
  INTEGRATION_PROVIDER_SPECS.reduce((acc, spec) => {
    for (const skillId of spec.skillIds) acc[skillId] = spec.provider;
    return acc;
  }, {}),
);

export function getIntegrationProviderSpec(provider) {
  return INTEGRATION_PROVIDER_SPECS.find((item) => item.provider === provider) || null;
}

export function resolveIntegrationProviderSpec(provider, integrationItems = []) {
  const staticSpec = getIntegrationProviderSpec(provider);
  if (staticSpec) return staticSpec;
  const item = findIntegrationStatus(integrationItems, provider);
  if (!item || !Array.isArray(item.fields) || item.fields.length === 0) return null;
  return {
    provider: item.provider,
    displayName: item.displayName || item.provider,
    eyebrow: item.eyebrow || "EXTERNAL PLUGIN",
    skillIds: Array.isArray(item.skillIds) ? item.skillIds : [],
    summary: item.summary || `配置 ${item.displayName || item.provider} 外部插件凭证，支持系统默认与个人覆盖。`,
    securityNote: item.securityNote || "凭据采用 AES-256-GCM 加密持久化在后端，仅在请求外部 Worker 时注入，绝不进入 Agent Runtime。",
    fields: item.fields.map((field) => {
      const required = field.required !== false;
      const type = field.type === "text" ? "text" : "password";
      return {
        name: field.key,
        label: field.label || field.key,
        type,
        placeholder: field.placeholder || `请输入 ${field.label || field.key}`,
        optional: !required,
        minLength: required ? (type === "text" ? 1 : 4) : 0,
        maxLength: 4096,
        helpText: field.helpText || "",
      };
    }),
  };
}

export function allIntegrationProviderSpecs(integrationItems = []) {
  const specs = [...INTEGRATION_PROVIDER_SPECS];
  const seen = new Set(specs.map((spec) => spec.provider));
  if (Array.isArray(integrationItems)) {
    for (const item of integrationItems) {
      if (!item?.provider || seen.has(item.provider)) continue;
      const resolved = resolveIntegrationProviderSpec(item.provider, integrationItems);
      if (resolved) {
        specs.push(resolved);
        seen.add(resolved.provider);
      }
    }
  }
  return specs;
}

export function integrationProviderForSkill(skillId, integrationItems = []) {
  if (SKILL_TO_INTEGRATION_PROVIDER[skillId]) return SKILL_TO_INTEGRATION_PROVIDER[skillId];
  if (Array.isArray(integrationItems)) {
    const dynamicMatch = integrationItems.find((item) => Array.isArray(item?.skillIds) && item.skillIds.includes(skillId));
    if (dynamicMatch?.provider) return dynamicMatch.provider;
  }
  return "";
}

export function findIntegrationStatus(items, provider) {
  if (!Array.isArray(items)) return null;
  return items.find((item) => item?.provider === provider) || null;
}

export function integrationEffectiveSourceLabel(source) {
  if (source === "personal") return "个人专属覆盖";
  if (source === "platform") return "系统默认生效";
  if (source === "env") return "服务端环境变量默认";
  return "尚未配置";
}

export function integrationSkillStatusLabel(state, effectiveSource) {
  if (state === "authorized") {
    if (effectiveSource === "personal") return "已配置 · 个人";
    if (effectiveSource === "platform") return "已配置 · 默认";
    if (effectiveSource === "env") return "已配置 · 环境";
    return "已配置";
  }
  if (state === "unavailable") return "服务未部署";
  return "尚未配置";
}

export function applyIntegrationStatuses(skills, integrationItems) {
  if (!Array.isArray(skills)) return [];
  return skills.map((skill) => {
    if (skill.origin === "personal") return skill;
    const provider = integrationProviderForSkill(skill.id, integrationItems);
    if (!provider) return skill;
    const matched = findIntegrationStatus(integrationItems, provider);
    return {
      ...skill,
      authorizationKind: "integration",
      integrationProvider: provider,
      authorizationState: matched?.state || "not_authorized",
      effectiveSource: matched?.effectiveSource || "none",
    };
  });
}

export function initialIntegrationDraft(provider, integrationItems = []) {
  const spec = resolveIntegrationProviderSpec(provider, integrationItems);
  const draft = {};
  for (const field of spec?.fields || []) {
    draft[field.name] = field.defaultValue || "";
  }
  return draft;
}

export function validateIntegrationDraft(provider, draft, integrationItems = []) {
  const spec = resolveIntegrationProviderSpec(provider, integrationItems);
  if (!spec) return "不支持的集成服务";
  const payload = {};
  for (const field of spec.fields) {
    const raw = typeof draft?.[field.name] === "string" ? draft[field.name].trim() : "";
    if (!raw) {
      if (field.optional) {
        if (field.defaultValue) payload[field.name] = field.defaultValue;
        continue;
      }
      return `请输入${field.label}`;
    }
    if (field.minLength && raw.length < field.minLength) return `${field.label}长度不能少于 ${field.minLength} 位`;
    if (field.maxLength && raw.length > field.maxLength) return `${field.label}长度不能超过 ${field.maxLength} 位`;
    if (/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/u.test(raw)) return `${field.label}包含非法控制字符`;
    if (field.noWhitespace && /\s/u.test(raw)) return `${field.label}不能包含空格或换行`;
    if (field.url) {
      let valid = false;
      try {
        const parsed = new URL(raw);
        valid = (parsed.protocol === "https:" || parsed.protocol === "http:") && Boolean(parsed.hostname) && !parsed.username && !parsed.password && !parsed.search && !parsed.hash;
      } catch {}
      if (!valid) return `${field.label} 必须是有效的 http:// 或 https:// 地址`;
    }
    if (field.name === "orgId" && !/^[0-9]{1,12}$/u.test(raw)) return "Org ID 仅支持纯数字";
    if (field.name === "region" && !/^[a-z0-9-]{2,32}$/u.test(raw)) return "Region 仅支持小写字母、数字和连字符（例如 ap-guangzhou）";
    payload[field.name] = raw;
  }
  return "";
}

export function buildIntegrationSaveBody(provider, scope, draft, integrationItems = []) {
  const spec = resolveIntegrationProviderSpec(provider, integrationItems);
  const body = { scope: scope === "platform" ? "platform" : "personal" };
  for (const field of spec?.fields || []) {
    const raw = typeof draft?.[field.name] === "string" ? draft[field.name].trim() : "";
    if (!raw && field.optional && field.defaultValue) body[field.name] = field.defaultValue;
    else if (raw) body[field.name] = raw;
  }
  return body;
}

export function integrationSaveErrorMessage(errorCode) {
  if (errorCode === "admin_required") return "仅管理员可以配置或清除系统默认凭证。";
  if (errorCode === "invalid_integration_credentials") return "凭证格式无效，请检查必填项、长度及字符格式。";
  if (errorCode === "integration_settings_unavailable") return "凭证存储服务暂不可用，请稍后重试。";
  if (errorCode === "unsupported_integration_provider") return "不支持的集成服务类型。";
  return "操作失败，请核对输入后重试。";
}
