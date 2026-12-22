import assert from "node:assert/strict";
import test from "node:test";
import {
  INTEGRATION_PROVIDER_SPECS,
  allIntegrationProviderSpecs,
  applyIntegrationStatuses,
  buildIntegrationSaveBody,
  integrationProviderForSkill,
  integrationSaveErrorMessage,
  integrationSkillStatusLabel,
  resolveIntegrationProviderSpec,
  validateIntegrationDraft,
} from "./integration-authorization.mjs";

test("all 9 integration providers map cleanly to the 10 external skills", () => {
  assert.equal(INTEGRATION_PROVIDER_SPECS.length, 9);
  assert.equal(integrationProviderForSkill("tencent-web-search"), "tencent-web-search");
  assert.equal(integrationProviderForSkill("qichacha"), "qichacha");
  assert.equal(integrationProviderForSkill("zhihu"), "zhihu");
  assert.equal(integrationProviderForSkill("grafana-gcx"), "grafana-gcx");
  assert.equal(integrationProviderForSkill("dreamina-cli"), "dreamina");
  assert.equal(integrationProviderForSkill("minimax-h3"), "minimax");
  assert.equal(integrationProviderForSkill("hunyuan-3d"), "hunyuan-3d");
  assert.equal(integrationProviderForSkill("tencent-ocr"), "tencent-ocr");
  assert.equal(integrationProviderForSkill("image-library"), "volc-ark");
  assert.equal(integrationProviderForSkill("video-library"), "volc-ark");
  assert.equal(integrationProviderForSkill("markitdown"), "");
});

test("applyIntegrationStatuses binds shared volc-ark status to both image-library and video-library without touching personal skills", () => {
  const skills = [
    { id: "image-library", name: "语义图片库" },
    { id: "video-library", name: "语义视频库" },
    { id: "qichacha", name: "企查查" },
    { id: "markitdown", name: "文档转 Markdown" },
    { id: "qichacha", name: "我的企查查流程", origin: "personal" },
  ];
  const statuses = [
    { provider: "volc-ark", state: "authorized", effectiveSource: "platform" },
    { provider: "qichacha", state: "not_authorized", effectiveSource: "none" },
  ];
  const enriched = applyIntegrationStatuses(skills, statuses);
  assert.equal(enriched[0].authorizationKind, "integration");
  assert.equal(enriched[0].integrationProvider, "volc-ark");
  assert.equal(enriched[0].authorizationState, "authorized");
  assert.equal(enriched[0].effectiveSource, "platform");

  assert.equal(enriched[1].integrationProvider, "volc-ark");
  assert.equal(enriched[1].authorizationState, "authorized");

  assert.equal(enriched[2].integrationProvider, "qichacha");
  assert.equal(enriched[2].authorizationState, "not_authorized");

  assert.equal(enriched[3].authorizationKind, undefined);
  assert.equal(enriched[4].authorizationKind, undefined);
});

test("integration draft validation and payload construction support OCR region default and Tencent WSA multiline paste", () => {
  assert.equal(validateIntegrationDraft("tencent-ocr", { secretId: "short", secretKey: "abcdefgh", region: "" }), "SecretId长度不能少于 8 位");
  assert.equal(validateIntegrationDraft("tencent-ocr", { secretId: "AKID12345678", secretKey: "Secret12345678", region: "BAD_REGION" }), "Region 仅支持小写字母、数字和连字符（例如 ap-guangzhou）");
  assert.equal(validateIntegrationDraft("tencent-ocr", { secretId: "AKID12345678", secretKey: "Secret12345678", region: "" }), "");
  assert.deepEqual(
    buildIntegrationSaveBody("tencent-ocr", "personal", { secretId: " AKID12345678 ", secretKey: " Secret12345678 ", region: "" }),
    { scope: "personal", secretId: "AKID12345678", secretKey: "Secret12345678", region: "ap-guangzhou" },
  );

  assert.equal(validateIntegrationDraft("tencent-web-search", { apiKey: "KeyName: default\nAPI KEY: wsa-1234567890" }), "");
  assert.deepEqual(
    buildIntegrationSaveBody("tencent-web-search", "platform", { apiKey: "KeyName: default\nAPI KEY: wsa-1234567890" }),
    { scope: "platform", apiKey: "KeyName: default\nAPI KEY: wsa-1234567890" },
  );

  assert.equal(integrationSkillStatusLabel("authorized", "personal"), "已配置 · 个人");
  assert.equal(integrationSkillStatusLabel("authorized", "platform"), "已配置 · 默认");
  assert.equal(integrationSkillStatusLabel("not_authorized", "none"), "尚未配置");
  assert.equal(integrationSkillStatusLabel("unavailable", "none"), "服务未部署");
  assert.match(integrationSaveErrorMessage("admin_required"), /仅管理员/);

  assert.equal(validateIntegrationDraft("grafana-gcx", { server: "ftp://grafana.example.com", token: "glsa_12345678", orgId: "" }), "Grafana URL 必须是有效的 http:// 或 https:// 地址");
  assert.equal(validateIntegrationDraft("grafana-gcx", { server: "https://grafana.example.com", token: "glsa_12345678", orgId: "abc" }), "Org ID 仅支持纯数字");
  assert.equal(validateIntegrationDraft("grafana-gcx", { server: "https://grafana.example.com", token: "glsa_12345678", orgId: "" }), "");
  assert.deepEqual(
    buildIntegrationSaveBody("grafana-gcx", "platform", { server: " https://grafana.example.com ", token: " glsa_12345678 ", orgId: "2" }),
    { scope: "platform", server: "https://grafana.example.com", token: "glsa_12345678", orgId: "2" },
  );
});

test("dynamic plugin auth providers render and validate without built-in frontend edits", () => {
  const dynamicItems = [
    {
      provider: "plugin:jira-sync",
      displayName: "Jira Sync",
      eyebrow: "ENTERPRISE PLUGIN",
      summary: "配置企业 Jira Token",
      securityNote: "Token 仅传给 jira-worker",
      skillIds: ["jira-sync"],
      state: "not_authorized",
      effectiveSource: "none",
      fields: [
        { key: "apiToken", label: "API Token", type: "password", required: true },
        { key: "projectKey", label: "默认项目", type: "text", required: false },
      ],
    },
  ];
  assert.equal(integrationProviderForSkill("jira-sync", dynamicItems), "plugin:jira-sync");
  const allSpecs = allIntegrationProviderSpecs(dynamicItems);
  assert.equal(allSpecs.some((s) => s.provider === "plugin:jira-sync"), true);

  const spec = resolveIntegrationProviderSpec("plugin:jira-sync", dynamicItems);
  assert.equal(spec.fields.length, 2);
  assert.equal(validateIntegrationDraft("plugin:jira-sync", { apiToken: "" }, dynamicItems), "请输入API Token");
  assert.equal(validateIntegrationDraft("plugin:jira-sync", { apiToken: "valid-token" }, dynamicItems), "");
  assert.deepEqual(
    buildIntegrationSaveBody("plugin:jira-sync", "personal", { apiToken: " valid-token ", projectKey: "" }, dynamicItems),
    { scope: "personal", apiToken: "valid-token" },
  );

  const enriched = applyIntegrationStatuses([{ id: "jira-sync", name: "Jira Sync" }], dynamicItems);
  assert.equal(enriched[0].authorizationKind, "integration");
  assert.equal(enriched[0].integrationProvider, "plugin:jira-sync");
  assert.equal(enriched[0].authorizationState, "not_authorized");
});
