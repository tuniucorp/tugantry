"use client";

import { type FormEvent, useEffect, useState } from "react";
import { useBrand } from "./brand-provider";
import {
  buildMobileConnectUri,
  formatApkBytes,
  type MobileClientSettings,
  mobileSigningLabel,
  normalizeMobileSettings,
  validMobileDownloadInput,
} from "./mobile-client.mjs";

type FetchLike = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

const emptyMobileSettings = normalizeMobileSettings(null);

export function MobileClientPanel({ request }: { request: FetchLike }) {
  const brand = useBrand();
  const [settings, setSettings] = useState<MobileClientSettings>(emptyMobileSettings);
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [enabledDraft, setEnabledDraft] = useState(false);
  const [apkUrlDraft, setApkUrlDraft] = useState("");
  const [versionDraft, setVersionDraft] = useState("");

  function applySettings(next: MobileClientSettings) {
    setSettings(next);
    setEnabledDraft(next.adminConfig ? next.adminConfig.enabled : next.enabled);
    setApkUrlDraft(next.adminConfig?.apkDownloadUrl || "");
    setVersionDraft(next.adminConfig?.version || "");
  }

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const response = await request("/api/v1/settings/mobile", { credentials: "include" });
        if (!response.ok || cancelled) return;
        const body = await response.json();
        if (!cancelled) {
          applySettings(normalizeMobileSettings(body));
          setLoaded(true);
        }
      } catch {
        if (!cancelled) setLoaded(true);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [request]);

  const effectiveServerUrl =
    settings.serverUrl || (typeof window !== "undefined" ? window.location.origin : "");
  const effectiveDeepLink =
    settings.deepLinkUrl || buildMobileConnectUri(effectiveServerUrl, settings.ssoOrigin);
  const formattedSize = formatApkBytes(settings.sizeBytes);
  const signingLabel = mobileSigningLabel(settings.signingMode);

  async function copyServerUrl() {
    if (!effectiveServerUrl) return;
    setNotice("");
    setError("");
    try {
      await navigator.clipboard.writeText(effectiveServerUrl);
      setNotice("已复制当前服务器地址。");
    } catch {
      setError("复制失败，请手动选中下方服务器地址复制。");
    }
  }

  async function saveMobileConfig(event: FormEvent) {
    event.preventDefault();
    if (saving) return;
    setNotice("");
    setError("");
    if (!validMobileDownloadInput(apkUrlDraft)) {
      setError("APK 下载地址格式无效：请填写 /downloads/ 站内路径或 https:// 链接。");
      return;
    }
    setSaving(true);
    try {
      const response = await request("/api/v1/settings/mobile", {
        method: "PUT",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          enabled: enabledDraft,
          apkDownloadUrl: apkUrlDraft.trim(),
          version: versionDraft.trim(),
        }),
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        setError((body as { message?: string }).message || "保存 Android 客户端配置失败。");
        return;
      }
      applySettings(normalizeMobileSettings(body));
      setNotice("已更新 Android 客户端配置。");
    } catch {
      setError("保存 Android 客户端配置失败，请稍后重试。");
    } finally {
      setSaving(false);
    }
  }

  async function resetMobileConfig() {
    if (saving) return;
    setSaving(true);
    setNotice("");
    setError("");
    try {
      const response = await request("/api/v1/settings/mobile", {
        method: "DELETE",
        credentials: "include",
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        setError("恢复默认配置失败，请稍后重试。");
        return;
      }
      applySettings(normalizeMobileSettings(body));
      setNotice("已恢复环境默认值。");
    } catch {
      setError("恢复默认配置失败，请稍后重试。");
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="provider-auth-card mobile-client-card" aria-labelledby="mobile-client-title">
      <div>
        <p className="eyebrow">ANDROID APP</p>
        <h2 id="mobile-client-title">手机客户端（Android）</h2>
      </div>
      <p>
        安装 {brand.name} Android 客户端后，填写当前集群的 HTTPS 地址即可登录工作台；若集群使用自签证书，App 内首次连接会显示证书 SHA-256 指纹供核对确认。
      </p>

      <div className="mobile-connect-box">
        <div>
          <span className="mobile-connect-label">当前服务器地址</span>
          <code>{effectiveServerUrl || "加载中…"}</code>
          {settings.ssoOrigin && (
            <small>外部 SSO 登录域名：{settings.ssoOrigin}</small>
          )}
        </div>
        <div className="mobile-client-actions">
          {effectiveDeepLink && (
            <a className="mobile-client-btn secondary" href={effectiveDeepLink}>
              在 App 中打开配置
            </a>
          )}
          <button
            type="button"
            className="mobile-client-btn secondary"
            disabled={!effectiveServerUrl}
            onClick={() => {
              void copyServerUrl();
            }}
          >
            复制服务器地址
          </button>
          {settings.caCertificateUrl && (
            <a className="mobile-client-btn secondary" href={settings.caCertificateUrl}>
              下载 CA 证书（tugantry-ca.crt）
            </a>
          )}
        </div>
      </div>

      {settings.enabled && settings.apkUrl ? (
        <div className="mobile-download-summary">
          <div className="mobile-client-meta">
            {settings.version && <span>版本：{settings.version}</span>}
            <span>系统要求：Android {settings.minAndroidVersion || "10"}+</span>
            {formattedSize && <span>大小：{formattedSize}</span>}
            {signingLabel && <span>签名：{signingLabel}</span>}
          </div>
          {settings.sha256 && (
            <p className="mobile-sha256">
              <strong>SHA-256：</strong>
              <code>{settings.sha256}</code>
            </p>
          )}
          <div className="mobile-client-actions">
            <a className="mobile-client-btn primary-action" href={settings.apkUrl} download>
              下载 Android APK
            </a>
            {settings.installPageUrl && (
              <a
                className="mobile-client-btn secondary"
                href={settings.installPageUrl}
                target="_blank"
                rel="noreferrer"
              >
                打开下载引导页
              </a>
            )}
          </div>
          {settings.signingMode === "ad_hoc_ci" && (
            <small>
              提示：当前安装包使用开源 CI 临时签名构建；若日后更换为企业自有密钥重签，或切换不同构建来源覆盖安装，请先卸载旧版本再安装。
            </small>
          )}
        </div>
      ) : (
        <p className="settings-help">
          {loaded
            ? "当前尚未启用集群内 APK 托管；你可从项目 GitHub Releases 下载安装包，再使用上方服务器地址或深度链接完成接入。"
            : "正在检查客户端配置…"}
        </p>
      )}

      {notice && (
        <p className="settings-notice" role="status">
          {notice}
        </p>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}

      {settings.canConfigure && (
        <details className="mobile-admin-config">
          <summary>管理员配置：{settings.configSource === "database" ? "使用控制台覆盖配置" : settings.configSource === "env" ? "使用环境变量 / 托管清单" : "未配置"}</summary>
          <form className="mobile-admin-form" onSubmit={saveMobileConfig}>
            <label className="mobile-client-checkbox">
              <input
                type="checkbox"
                checked={enabledDraft}
                onChange={(event) => setEnabledDraft(event.target.checked)}
                disabled={saving}
              />
              <span>在设置页展示 Android APK 下载入口</span>
            </label>
            <label htmlFor="mobile-apk-url">APK 下载地址</label>
            <input
              id="mobile-apk-url"
              type="text"
              value={apkUrlDraft}
              onChange={(event) => setApkUrlDraft(event.target.value)}
              placeholder="/downloads/android/tugantry-android.apk 或 https://..."
              disabled={saving}
            />
            <label htmlFor="mobile-apk-version">版本号（可选）</label>
            <input
              id="mobile-apk-version"
              type="text"
              value={versionDraft}
              onChange={(event) => setVersionDraft(event.target.value)}
              maxLength={40}
              placeholder="例如 0.2.0"
              disabled={saving}
            />
            <small>
              留空时自动使用环境变量 `ANDROID_DOWNLOADS_MANIFEST_URL` 返回的托管版本；支持站内 `/downloads/...` 路径或企业镜像 `https://` 地址。
            </small>
            <div className="mobile-client-actions">
              <button type="submit" disabled={saving}>
                {saving ? "保存中…" : "保存配置"}
              </button>
              {settings.configSource === "database" && (
                <button
                  type="button"
                  className="mobile-client-btn secondary"
                  disabled={saving}
                  onClick={() => {
                    void resetMobileConfig();
                  }}
                >
                  恢复默认
                </button>
              )}
            </div>
          </form>
        </details>
      )}
    </section>
  );
}
