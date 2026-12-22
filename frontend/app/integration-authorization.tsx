"use client";

import { useEffect, useState, type FormEvent } from "react";
import {
  allIntegrationProviderSpecs,
  buildIntegrationSaveBody,
  findIntegrationStatus,
  initialIntegrationDraft,
  integrationEffectiveSourceLabel,
  integrationSaveErrorMessage,
  resolveIntegrationProviderSpec,
  validateIntegrationDraft,
  type IntegrationScope,
  type IntegrationStatusItem,
} from "./integration-authorization.mjs";
import { formatCNYMilli, formatCompactNumber, type MiniMaxUsage } from "./profile-formatters.mjs";

type Props = {
  provider: string;
  initialItems: IntegrationStatusItem[];
  fetcher: typeof fetch;
  onSelectProvider: (provider: string) => void;
  onStatusUpdated: (item: IntegrationStatusItem, allItems: IntegrationStatusItem[]) => void;
  onBack: () => void;
};

export function SkillIntegrationAuthorization({
  provider,
  initialItems,
  fetcher,
  onSelectProvider,
  onStatusUpdated,
  onBack,
}: Props) {
  const [items, setItems] = useState<IntegrationStatusItem[]>(initialItems);
  const [loading, setLoading] = useState(initialItems.length === 0);
  const [savingScope, setSavingScope] = useState<IntegrationScope | "">("");
  const [platformDraft, setPlatformDraft] = useState<Record<string, string>>(() => initialIntegrationDraft(provider, initialItems));
  const [personalDraft, setPersonalDraft] = useState<Record<string, string>>(() => initialIntegrationDraft(provider, initialItems));
  const [platformNotice, setPlatformNotice] = useState("");
  const [personalNotice, setPersonalNotice] = useState("");
  const [miniMaxUsage, setMiniMaxUsage] = useState<MiniMaxUsage | null>(null);
  const [miniMaxUsageLoading, setMiniMaxUsageLoading] = useState(false);

  const allSpecs = allIntegrationProviderSpecs(items);
  const spec = resolveIntegrationProviderSpec(provider, items) || allSpecs[0];
  const activeStatus = findIntegrationStatus(items, spec.provider);
  const miniMaxMaxDailyRequests = Math.max(1, ...(miniMaxUsage?.daily || []).map((day) => day.requests));

  useEffect(() => {
    setItems(initialItems);
  }, [initialItems]);

  useEffect(() => {
    setPlatformDraft(initialIntegrationDraft(spec.provider, items));
    setPersonalDraft(initialIntegrationDraft(spec.provider, items));
    setPlatformNotice("");
    setPersonalNotice("");
  }, [spec.provider, items.length]);

  useEffect(() => {
    if (spec.provider !== "minimax") {
      setMiniMaxUsage(null);
      setMiniMaxUsageLoading(false);
      return;
    }
    let cancelled = false;
    setMiniMaxUsage(null);
    setMiniMaxUsageLoading(true);
    void (async () => {
      try {
        const response = await fetcher("/api/v1/settings/integrations/minimax/usage", { credentials: "include", cache: "no-store" });
        if (!response.ok) throw new Error("failed");
        const body = await response.json() as MiniMaxUsage;
        if (!cancelled) setMiniMaxUsage(body);
      } catch {
        if (!cancelled) setMiniMaxUsage({ available: false } as MiniMaxUsage);
      } finally {
        if (!cancelled) setMiniMaxUsageLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [fetcher, spec.provider]);

  async function refreshAll() {
    setLoading(true);
    try {
      const response = await fetcher("/api/v1/settings/integrations", { credentials: "include", cache: "no-store" });
      if (!response.ok) throw new Error("failed");
      const body = await response.json();
      const list = Array.isArray(body?.integrations) ? body.integrations as IntegrationStatusItem[] : [];
      setItems(list);
      const current = findIntegrationStatus(list, spec.provider);
      if (current) onStatusUpdated(current, list);
    } catch {
      // Keep cached items if refresh fails transiently.
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (initialItems.length === 0) void refreshAll();
  }, []);

  async function saveScope(event: FormEvent, scope: IntegrationScope) {
    event.preventDefault();
    if (savingScope) return;
    const draft = scope === "platform" ? platformDraft : personalDraft;
    const setNotice = scope === "platform" ? setPlatformNotice : setPersonalNotice;
    const validationError = validateIntegrationDraft(spec.provider, draft, items);
    if (validationError) {
      setNotice(validationError);
      return;
    }
    setSavingScope(scope);
    setNotice("");
    try {
      const response = await fetcher(`/api/v1/settings/integrations/${encodeURIComponent(spec.provider)}`, {
        method: "PUT",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(buildIntegrationSaveBody(spec.provider, scope, draft, items)),
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        setNotice(integrationSaveErrorMessage(typeof body?.error === "string" ? body.error : ""));
        return;
      }
      const updated = body as IntegrationStatusItem;
      const nextList = items.some((item) => item.provider === updated.provider)
        ? items.map((item) => (item.provider === updated.provider ? updated : item))
        : [...items, updated];
      setItems(nextList);
      onStatusUpdated(updated, nextList);
      if (scope === "platform") setPlatformDraft(initialIntegrationDraft(spec.provider, nextList));
      else setPersonalDraft(initialIntegrationDraft(spec.provider, nextList));
      setNotice(scope === "platform" ? "系统默认凭证已加密保存并生效。" : "个人专属凭证已加密保存，将优先覆盖系统默认。");
    } catch {
      setNotice("保存失败，请检查网络连接后重试。");
    } finally {
      setSavingScope("");
    }
  }

  async function clearScope(scope: IntegrationScope) {
    if (savingScope) return;
    const setNotice = scope === "platform" ? setPlatformNotice : setPersonalNotice;
    setSavingScope(scope);
    setNotice("");
    try {
      const response = await fetcher(`/api/v1/settings/integrations/${encodeURIComponent(spec.provider)}?scope=${scope}`, {
        method: "DELETE",
        credentials: "include",
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        setNotice(integrationSaveErrorMessage(typeof body?.error === "string" ? body.error : ""));
        return;
      }
      const updated = body as IntegrationStatusItem;
      const nextList = items.some((item) => item.provider === updated.provider)
        ? items.map((item) => (item.provider === updated.provider ? updated : item))
        : [...items, updated];
      setItems(nextList);
      onStatusUpdated(updated, nextList);
      setNotice(scope === "platform" ? "已清除系统默认凭证。" : "已清除个人凭证。");
    } catch {
      setNotice("清除失败，请稍后重试。");
    } finally {
      setSavingScope("");
    }
  }

  const canConfigurePlatform = activeStatus?.canConfigurePlatform === true;

  return (
    <section className="provider-auth-workspace" aria-labelledby="integration-auth-title">
      <div className="archive-heading">
        <div>
          <p className="eyebrow">{spec.eyebrow}</p>
          <h1 id="integration-auth-title">{spec.displayName} · 授权配置</h1>
          <p>{spec.summary}</p>
        </div>
        <button type="button" onClick={onBack}>返回 Skills</button>
      </div>

      <nav className="integration-provider-tabs" aria-label="切换 API 授权服务">
        {allSpecs.map((item) => {
          const itemStatus = findIntegrationStatus(items, item.provider);
          const isCurrent = item.provider === spec.provider;
          return (
            <button
              key={item.provider}
              type="button"
              className={`integration-provider-tab${isCurrent ? " active" : ""}`}
              onClick={() => onSelectProvider(item.provider)}
              aria-current={isCurrent ? "page" : undefined}
            >
              <span>{item.displayName}</span>
              <em className={`status-dot ${itemStatus?.state || "not_authorized"}`} aria-hidden="true" />
            </button>
          );
        })}
      </nav>

      <div className="provider-auth-card integration-summary-card">
        <div className="integration-summary-head">
          <div>
            <h2>当前生效状态</h2>
            <p>
              {loading && !activeStatus
                ? "正在读取服务端状态…"
                : activeStatus?.state === "authorized"
                  ? `${integrationEffectiveSourceLabel(activeStatus.effectiveSource)} · 可直接供 Skill 使用`
                  : activeStatus?.state === "unavailable"
                    ? "服务端未启用对应 Worker，凭证保存后会在服务就绪时生效"
                    : "尚未配置任何有效凭证，对应 Skill 调用将提示未授权"}
            </p>
          </div>
          <span className={`integration-status-badge state-${activeStatus?.state || "not_authorized"}`}>
            {activeStatus?.state === "authorized" ? "已生效" : activeStatus?.state === "unavailable" ? "Worker 未部署" : "尚未配置"}
          </span>
        </div>
        {spec.skillIds.length > 1 && (
          <small>共用此凭证的 Skills：语义图片库（image-library）、语义视频库（video-library）。</small>
        )}
        <small>{spec.securityNote}</small>
      </div>

      <form className="provider-auth-card" onSubmit={(event) => { void saveScope(event, "platform"); }}>
        <div className="integration-scope-heading">
          <div>
            <p className="eyebrow">PLATFORM DEFAULT</p>
            <h2>系统默认凭证（全员共享）</h2>
          </div>
          <span className={`integration-status-badge ${activeStatus?.platformConfigured ? "state-authorized" : activeStatus?.envConfigured ? "state-authorized" : "state-not_authorized"}`}>
            {activeStatus?.platformConfigured
              ? `已保存 ${activeStatus.platformHint || ""}`
              : activeStatus?.envConfigured
                ? "已由环境变量提供"
                : "暂未配置"}
          </span>
        </div>
        <p>
          {canConfigurePlatform
            ? "管理员配置后，未单独设置个人凭证的成员将自动使用系统默认凭证；数据库配置优先于 Worker 启动环境变量。"
            : activeStatus?.platformConfigured
              ? `当前已由管理员${activeStatus.platformUpdatedBy ? `（${activeStatus.platformUpdatedBy}）` : ""}配置系统默认凭证，可直接正常使用。`
              : activeStatus?.envConfigured
                ? "当前由部署环境变量提供系统默认凭证。"
                : "管理员尚未配置系统默认凭证；若需要单独使用，可在下方填入你的个人专属凭证。"}
        </p>
        {activeStatus?.platformUpdatedAt && (
          <small>最近更新：{new Date(activeStatus.platformUpdatedAt).toLocaleString("zh-CN")}</small>
        )}
        {canConfigurePlatform && (
          <>
            {spec.fields.map((field) => (
              <div key={`platform-${field.name}`} className="integration-field">
                <label htmlFor={`platform-${spec.provider}-${field.name}`}>{field.label}</label>
                {field.multiline ? (
                  <textarea
                    id={`platform-${spec.provider}-${field.name}`}
                    rows={2}
                    value={platformDraft[field.name] || ""}
                    onChange={(event) => setPlatformDraft((prev) => ({ ...prev, [field.name]: event.target.value }))}
                    placeholder={activeStatus?.platformConfigured ? `已保存 ${activeStatus.platformHint || ""}（输入新值以覆盖）` : field.placeholder}
                    disabled={Boolean(savingScope)}
                  />
                ) : (
                  <input
                    id={`platform-${spec.provider}-${field.name}`}
                    type={field.type}
                    value={platformDraft[field.name] || ""}
                    onChange={(event) => setPlatformDraft((prev) => ({ ...prev, [field.name]: event.target.value }))}
                    placeholder={field.name !== "region" && activeStatus?.platformConfigured ? `已保存 ${activeStatus.platformHint || ""}（输入新值以覆盖）` : field.placeholder}
                    autoComplete="off"
                    disabled={Boolean(savingScope)}
                  />
                )}
                {field.helpText && <small>{field.helpText}</small>}
              </div>
            ))}
            {platformNotice && <p className="settings-notice" role="status">{platformNotice}</p>}
            <div className="integration-actions">
              <button type="submit" disabled={Boolean(savingScope)}>
                {savingScope === "platform" ? "正在保存…" : activeStatus?.platformConfigured ? "更新系统默认" : "保存系统默认"}
              </button>
              {activeStatus?.platformConfigured && (
                <button className="danger" type="button" disabled={Boolean(savingScope)} onClick={() => { void clearScope("platform"); }}>
                  清除系统默认
                </button>
              )}
            </div>
          </>
        )}
      </form>

      <form className="provider-auth-card" onSubmit={(event) => { void saveScope(event, "personal"); }}>
        <div className="integration-scope-heading">
          <div>
            <p className="eyebrow">PERSONAL OVERRIDE</p>
            <h2>个人专属凭证（优先覆盖系统默认）</h2>
          </div>
          <span className={`integration-status-badge ${activeStatus?.personalConfigured ? "state-authorized" : "state-not_authorized"}`}>
            {activeStatus?.personalConfigured ? `已保存 ${activeStatus.personalHint || ""}` : "未单独配置"}
          </span>
        </div>
        <p>仅对当前登录账号生效；设置后在执行该 Skill 时优先使用你的个人额度与账号。</p>
        {activeStatus?.personalUpdatedAt && (
          <small>最近更新：{new Date(activeStatus.personalUpdatedAt).toLocaleString("zh-CN")}</small>
        )}
        {spec.fields.map((field) => (
          <div key={`personal-${field.name}`} className="integration-field">
            <label htmlFor={`personal-${spec.provider}-${field.name}`}>{field.label}</label>
            {field.multiline ? (
              <textarea
                id={`personal-${spec.provider}-${field.name}`}
                rows={2}
                value={personalDraft[field.name] || ""}
                onChange={(event) => setPersonalDraft((prev) => ({ ...prev, [field.name]: event.target.value }))}
                placeholder={activeStatus?.personalConfigured ? `已保存 ${activeStatus.personalHint || ""}（输入新值以覆盖）` : field.placeholder}
                disabled={Boolean(savingScope)}
              />
            ) : (
              <input
                id={`personal-${spec.provider}-${field.name}`}
                type={field.type}
                value={personalDraft[field.name] || ""}
                onChange={(event) => setPersonalDraft((prev) => ({ ...prev, [field.name]: event.target.value }))}
                placeholder={field.name !== "region" && activeStatus?.personalConfigured ? `已保存 ${activeStatus.personalHint || ""}（输入新值以覆盖）` : field.placeholder}
                autoComplete="off"
                disabled={Boolean(savingScope)}
              />
            )}
            {field.helpText && <small>{field.helpText}</small>}
          </div>
        ))}
        {personalNotice && <p className="settings-notice" role="status">{personalNotice}</p>}
        <div className="integration-actions">
          <button type="submit" disabled={Boolean(savingScope)}>
            {savingScope === "personal" ? "正在保存…" : activeStatus?.personalConfigured ? "更新个人凭证" : "保存个人凭证"}
          </button>
          {activeStatus?.personalConfigured && (
            <button className="danger" type="button" disabled={Boolean(savingScope)} onClick={() => { void clearScope("personal"); }}>
              清除个人凭证
            </button>
          )}
        </div>
      </form>
      {spec.provider === "minimax" && (
        <section className="litellm-usage-card minimax-usage-card" aria-labelledby="minimax-usage-title">
          <div className="litellm-usage-heading">
            <div>
              <p className="eyebrow">MINIMAX</p>
              <h2 id="minimax-usage-title">MiniMax 使用统计</h2>
            </div>
            {miniMaxUsage?.available && <small>{miniMaxUsage.periodStart} 至 {miniMaxUsage.periodEnd}</small>}
          </div>
          {miniMaxUsageLoading && !miniMaxUsage ? (
            <p className="litellm-unavailable" role="status">正在读取 MiniMax 用量统计…</p>
          ) : miniMaxUsage?.available ? (
            <>
              <div className="litellm-metrics">
                <div><span>生成请求</span><strong>{formatCompactNumber(miniMaxUsage.total.requests)}</strong></div>
                <div><span>图片请求 / 计划 / 成功</span><strong>{formatCompactNumber(miniMaxUsage.total.imageRequests)} / {formatCompactNumber(miniMaxUsage.total.requestedImages)} / {formatCompactNumber(miniMaxUsage.total.successfulImages)}</strong></div>
                <div><span>视频请求 / 计划 / 实际输出</span><strong>{formatCompactNumber(miniMaxUsage.total.videoRequests)} / {formatCompactNumber(miniMaxUsage.total.videoSeconds)} / {formatCompactNumber(miniMaxUsage.total.actualOutputVideoSeconds)} 秒</strong></div>
                <div><span>API 回报 Token（仅观测）</span><strong>{formatCompactNumber(miniMaxUsage.total.totalTokens)}</strong></div>
                <div><span>刊例价估算 / 覆盖（历史）</span><strong>{formatCNYMilli(miniMaxUsage.total.estimatedCostMilliCNY)} / {formatCompactNumber(miniMaxUsage.total.pricedRequests)}（{formatCompactNumber(miniMaxUsage.total.backfilledPricedRequests)}）</strong></div>
                <div><span>完成 / 处理中 / 失败或未知</span><strong>{formatCompactNumber(miniMaxUsage.total.succeeded)} / {formatCompactNumber(miniMaxUsage.total.inProgress)} / {formatCompactNumber(miniMaxUsage.total.failed + miniMaxUsage.total.unknown)}</strong></div>
              </div>
              <div className="litellm-daily-chart" aria-label="最近 30 天每日 MiniMax 生成请求">
                {(miniMaxUsage.daily || []).some((day) => day.requests > 0)
                  ? miniMaxUsage.daily.map((day) => (
                      <div key={day.date} title={`${day.date} · ${day.requests} 次请求 · ${day.videoSeconds} 秒视频`}>
                        <span style={{ height: `${Math.max(day.requests > 0 ? 4 : 0, (day.requests / miniMaxMaxDailyRequests) * 100)}%` }} />
                      </div>
                    ))
                  : <p>最近 30 天暂无 MiniMax 生成请求。</p>}
              </div>
              <small>统计来自 Backend 按用户保存的受控生成记录，不读取或展示提示词。实际用量只统计供应商已经回报的成功结果；普通 H3 视频按分辨率与输入/输出秒数估算，Token 只作观测，图片按成功张数估算。新请求采用操作记录中的版本化价格快照；括号内是缺少快照、按当前刊例价回溯估算的历史请求。金额不是供应商最终账单，尚未完成或结果不明确的请求不会估算。</small>
            </>
          ) : (
            <p className="litellm-unavailable">MiniMax 用量统计暂不可用。</p>
          )}
        </section>
      )}
    </section>
  );
}
