"use client";

import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useBrand } from "../brand-provider";
import styles from "./connectors.module.css";

type Pairing = { userCode: string; deviceName: string; platform: string; expiresAt: string; status: string };
type Device = { id: string; employeeDisplayName: string; deviceName: string; platform: string; createdAt: string; lastSeenAt: string; connected: boolean };
type ConnectorDownload = { id: string; arch: string; detail: string; href: string };
type ConnectorAdminConfig = {
  enabled: boolean;
  frpServerAddr: string;
  frpServerPort: number;
  frpServerName: string;
  frpInternalHost: string;
  frpRemotePortMin: number;
  frpRemotePortMax: number;
  hasTrustedCaPem: boolean;
  trustedCaFingerprint: string;
  hasFrpPluginToken: boolean;
  frpPluginTokenHint: string;
  hasTokenKey: boolean;
  version: string;
  macArm64DownloadUrl: string;
  macX64DownloadUrl: string;
  winX64DownloadUrl: string;
  updatedBy?: string;
  updatedAt?: string;
};
type ConnectorsResponse = {
  enabled: boolean;
  configured?: boolean;
  configSource?: "env" | "database" | "unconfigured";
  envConfigured?: boolean;
  canConfigure?: boolean;
  devices?: Device[];
  downloads?: ConnectorDownload[];
  caCertificateUrl?: string;
  adminConfig?: ConnectorAdminConfig;
  generatedFrpPluginToken?: string;
};

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, { credentials: "include", ...init, headers: { "Content-Type": "application/json", ...init?.headers } });
  const body = response.status === 204 ? undefined : await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(String(body?.message || body?.error || `http_${response.status}`));
    Object.assign(error, { status: response.status, code: body?.error });
    throw error;
  }
  return body as T;
}

function formatTime(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isFinite(date.getTime()) ? new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" }).format(date) : "—";
}

export function ConnectorPanel({ embedded = false, onClose }: { embedded?: boolean; onClose?: () => void }) {
  const brand = useBrand();
  const [userCode, setUserCode] = useState("");
  const [pairing, setPairing] = useState<Pairing>();
  const [devices, setDevices] = useState<Device[]>([]);
  const [downloads, setDownloads] = useState<ConnectorDownload[]>([]);
  const [caCertificateUrl, setCaCertificateUrl] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [configured, setConfigured] = useState(false);
  const [configSource, setConfigSource] = useState<"env" | "database" | "unconfigured">("unconfigured");
  const [canConfigure, setCanConfigure] = useState(false);
  const [adminConfig, setAdminConfig] = useState<ConnectorAdminConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [authRequired, setAuthRequired] = useState(false);
  const [notice, setNotice] = useState("");

  // Admin connector/FRP config form state
  const [cfgEnabled, setCfgEnabled] = useState(true);
  const [frpServerAddr, setFrpServerAddr] = useState("");
  const [frpServerPort, setFrpServerPort] = useState("7000");
  const [frpServerName, setFrpServerName] = useState("");
  const [frpInternalHost, setFrpInternalHost] = useState("");
  const [frpRemotePortMin, setFrpRemotePortMin] = useState("24000");
  const [frpRemotePortMax, setFrpRemotePortMax] = useState("24999");
  const [frpTrustedCaPem, setFrpTrustedCaPem] = useState("");
  const [frpPluginToken, setFrpPluginToken] = useState("");
  const [generatePluginToken, setGeneratePluginToken] = useState(false);
  const [clientVersion, setClientVersion] = useState("0.4.4");
  const [macArm64DownloadUrl, setMacArm64DownloadUrl] = useState("");
  const [macX64DownloadUrl, setMacX64DownloadUrl] = useState("");
  const [winX64DownloadUrl, setWinX64DownloadUrl] = useState("");
  const [cfgSaving, setCfgSaving] = useState(false);
  const [cfgNotice, setCfgNotice] = useState("");
  const [cfgError, setCfgError] = useState("");
  const [generatedToken, setGeneratedToken] = useState("");
  const formHydrated = useRef(false);
  const loginWindow = useRef<Window | null>(null);

  const hydrateAdminForm = useCallback((cfg: ConnectorAdminConfig) => {
    setCfgEnabled(cfg.enabled || !formHydrated.current);
    setFrpServerAddr(cfg.frpServerAddr || "");
    setFrpServerPort(String(cfg.frpServerPort || 7000));
    setFrpServerName(cfg.frpServerName || "");
    setFrpInternalHost(cfg.frpInternalHost || "");
    setFrpRemotePortMin(String(cfg.frpRemotePortMin || 24000));
    setFrpRemotePortMax(String(cfg.frpRemotePortMax || 24999));
    setClientVersion(cfg.version || "0.4.4");
    setMacArm64DownloadUrl(cfg.macArm64DownloadUrl || "");
    setMacX64DownloadUrl(cfg.macX64DownloadUrl || "");
    setWinX64DownloadUrl(cfg.winX64DownloadUrl || "");
    setGeneratePluginToken(!cfg.hasFrpPluginToken);
    formHydrated.current = true;
  }, []);

  const applySettingsPayload = useCallback((result: ConnectorsResponse, syncForm: boolean) => {
    setEnabled(result.enabled);
    setConfigured(Boolean(result.configured ?? result.enabled));
    setConfigSource(result.configSource || "unconfigured");
    setCanConfigure(Boolean(result.canConfigure));
    setDevices(result.devices ?? []);
    setDownloads(result.downloads ?? []);
    setCaCertificateUrl(result.caCertificateUrl || "");
    setAdminConfig(result.adminConfig ?? null);
    if (result.adminConfig && (syncForm || !formHydrated.current)) {
      hydrateAdminForm(result.adminConfig);
    }
  }, [hydrateAdminForm]);

  const handleError = useCallback((error: unknown) => {
    const status = error instanceof Error ? (error as Error & { status?: number }).status : undefined;
    const code = error instanceof Error ? (error as Error & { code?: string }).code : undefined;
    if (status === 401) {
      setAuthRequired(true);
      setNotice(`请先完成 ${brand.name} 登录，再回到此页面确认连接。`);
      return;
    }
    setNotice(code === "pairing_not_found" ? "配对码不存在或已经过期，请在连接器应用中重新发起连接。" : "连接器服务暂时不可用，请稍后重试。");
  }, [brand.name]);

  const load = useCallback(async (code: string, syncForm = false) => {
    try {
      if (code) {
        setPairing(await api<Pairing>(`/api/v1/settings/connectors/pairing/${encodeURIComponent(code)}`));
      } else {
        const result = await api<ConnectorsResponse>("/api/v1/settings/connectors", { cache: "no-store" });
        applySettingsPayload(result, syncForm);
      }
      setAuthRequired(false);
      setLoadFailed(false);
      setNotice("");
      if (loginWindow.current && !loginWindow.current.closed) loginWindow.current.close();
    } catch (error) {
      setLoadFailed(true);
      handleError(error);
    } finally {
      setLoading(false);
    }
  }, [applySettingsPayload, handleError]);

  useEffect(() => {
    const raw = new URLSearchParams(window.location.search).get("user_code")?.trim().toUpperCase() ?? "";
    setUserCode(raw);
    void load(raw, true);
  }, [load]);

  useEffect(() => {
    if (!authRequired) return;
    const timer = window.setInterval(() => void load(userCode), 2000);
    return () => window.clearInterval(timer);
  }, [authRequired, load, userCode]);

  useEffect(() => {
    if (userCode || authRequired) return;
    const timer = window.setInterval(() => void load(""), 10_000);
    return () => window.clearInterval(timer);
  }, [authRequired, load, userCode]);

  async function approve() {
    if (!pairing || pairing.status !== "pending") return;
    setLoading(true);
    try {
      await api(`/api/v1/settings/connectors/pairing/${encodeURIComponent(pairing.userCode)}/approve`, { method: "POST", body: "{}" });
      setPairing({ ...pairing, status: "approved" });
      setNotice(`连接已批准。${brand.name} 连接器会自动完成后续连接，你可以关闭此页面。`);
    } catch (error) {
      handleError(error);
    } finally {
      setLoading(false);
    }
  }

  async function revoke(device: Device) {
    if (!window.confirm(`断开“${device.deviceName}”？该设备必须重新配对后才能连接。`)) return;
    try {
      await api(`/api/v1/settings/connectors/${encodeURIComponent(device.id)}`, { method: "DELETE" });
      setDevices((current) => current.filter((item) => item.id !== device.id));
      setNotice("设备已断开。");
    } catch (error) {
      handleError(error);
    }
  }

  async function saveConnectorConfig(event: FormEvent) {
    event.preventDefault();
    if (cfgSaving) return;
    setCfgSaving(true);
    setCfgNotice("");
    setCfgError("");
    setGeneratedToken("");
    try {
      const result = await api<ConnectorsResponse>("/api/v1/settings/connectors/config", {
        method: "PUT",
        body: JSON.stringify({
          enabled: cfgEnabled,
          frpServerAddr: frpServerAddr.trim(),
          frpServerPort: Number(frpServerPort) || 7000,
          frpServerName: (frpServerName || frpServerAddr).trim(),
          frpInternalHost: frpInternalHost.trim(),
          frpRemotePortMin: Number(frpRemotePortMin) || 24000,
          frpRemotePortMax: Number(frpRemotePortMax) || 24999,
          frpTrustedCaPem: frpTrustedCaPem.trim(),
          frpPluginToken: frpPluginToken.trim(),
          generateFrpPluginToken: generatePluginToken && !frpPluginToken.trim(),
          version: clientVersion.trim(),
          macArm64DownloadUrl: macArm64DownloadUrl.trim(),
          macX64DownloadUrl: macX64DownloadUrl.trim(),
          winX64DownloadUrl: winX64DownloadUrl.trim(),
        }),
      });
      applySettingsPayload(result, true);
      setFrpTrustedCaPem("");
      setFrpPluginToken("");
      setGeneratePluginToken(false);
      if (result.generatedFrpPluginToken) setGeneratedToken(result.generatedFrpPluginToken);
      setCfgNotice("连接器服务端配置已加密保存。");
    } catch (error) {
      setCfgError(error instanceof Error ? error.message : "保存配置失败，请检查输入项。");
    } finally {
      setCfgSaving(false);
    }
  }

  async function resetConnectorConfig() {
    if (cfgSaving) return;
    setCfgSaving(true);
    setCfgNotice("");
    setCfgError("");
    setGeneratedToken("");
    try {
      const result = await api<ConnectorsResponse>("/api/v1/settings/connectors/config", { method: "DELETE" });
      applySettingsPayload(result, true);
      setFrpTrustedCaPem("");
      setFrpPluginToken("");
      setCfgNotice("已重置 Web 控制台连接器配置。");
    } catch (error) {
      setCfgError(error instanceof Error ? error.message : "重置配置失败。");
    } finally {
      setCfgSaving(false);
    }
  }

  function login() {
    loginWindow.current = window.open("/api/v1/auth/login", "tugantry-connector-login", "popup,width=560,height=760");
    setNotice("登录完成后，此页面会自动继续。");
  }

  const connectorBody = <>
      {authRequired ? <article className={styles.card}><h2>需要登录</h2><p>{notice}</p><button type="button" onClick={login}>打开登录窗口</button></article>
        : loading ? <article className={styles.card}><p className={styles.loading}>正在读取连接信息…</p></article>
        : loadFailed ? <article className={styles.card}><h2>暂时无法读取连接信息</h2></article>
        : userCode && pairing ? <article className={styles.card}>
          <div className={styles.code}>{pairing.userCode}</div>
          <dl><div><dt>设备</dt><dd>{pairing.deviceName}</dd></div><div><dt>平台</dt><dd>{pairing.platform === "darwin" ? "macOS" : pairing.platform === "win32" ? "Windows" : pairing.platform}</dd></div><div><dt>有效期</dt><dd>{formatTime(pairing.expiresAt)}</dd></div></dl>
          {pairing.status === "pending" ? <><div className={styles.warning}><strong>批准前请核对</strong><span>此配对码必须与桌面连接器窗口中显示的完全一致。</span></div><button type="button" onClick={() => void approve()}>批准这台设备</button></> : <div className={styles.success}>✓ 已批准，可以返回桌面连接器</div>}
        </article>
        : !enabled ? <article className={styles.card}><h2>尚未启用或未配置域名</h2><p>{canConfigure ? "当前部署未通过环境变量配置连接器与 FRP 内部域名。请在下方「连接器与 FRP 服务端配置」填写公网入口域名、内网回源主机、CA 证书与下载链接后启用。" : "当前环境尚未配置连接器与 FRP 服务端；请联系管理员在「Skills → 本地电脑使用」完成配置。"}</p></article>
        : <div className={styles.devices}>{devices.length === 0 ? <article className={styles.card}><h2>还没有连接设备</h2><p>安装并打开 {brand.name} Connector，在应用中输入本站点地址并点击「连接」，浏览器会打开本页完成授权。</p></article> : devices.map((device) => <article className={styles.device} key={device.id}><div><span className={styles.deviceIcon}>{device.platform === "win32" ? "⊞" : "⌘"}</span><div><h2>{device.deviceName}<span className={device.connected ? styles.online : styles.offline}>{device.connected ? "已连接" : "已离线"}</span></h2><p>最近在线：{formatTime(device.lastSeenAt)} · 添加于 {formatTime(device.createdAt)}</p></div></div><button className={styles.danger} type="button" onClick={() => void revoke(device)}>断开</button></article>)}</div>}
      {notice && !authRequired && <p className={pairing?.status === "approved" ? styles.noticeSuccess : styles.notice} role="status">{notice}</p>}
      {!userCode && <section className={styles.downloads} aria-labelledby="connector-download-title">
        <div><p className={styles.eyebrow}>DESKTOP APP</p><h2 id="connector-download-title">获取 {brand.name} Connector</h2><p>支持 macOS（Apple Silicon / Intel）与 Windows 10/11（64 位）。安装后填写当前 {brand.name} 访问地址即可配对。</p></div>
        {downloads.length > 0 ? <>
          <div className={styles.downloadActions}>{downloads.map((download) => <a key={download.id} href={download.href} download><strong>{download.arch}</strong><span>{download.detail}</span></a>)}</div>
          <div className={styles.unsignedHint}>
            <strong>未签名开源构建安装提示</strong>
            <p>客户端由开源源码自动构建，默认未附带商业代码签名。{downloads.some((item) => item.href.startsWith("/downloads/connector/")) ? <>安装前可下载 <a href="/downloads/connector/SHA256SUMS.txt" download="SHA256SUMS.txt">SHA256SUMS.txt</a> 校验摘要；</> : null}如需使用自有证书签名，可拉取源码 <code>connector/</code> 自行重签。</p>
            <ul>
              <li>macOS 若提示「无法验证开发者」：前往「系统设置 → 隐私与安全性 → 仍要打开」，或将应用拖入「应用程序」后执行 <code>xattr -dr com.apple.quarantine "/Applications/{brand.name} Connector.app"</code>（若原名则为 <code>TuGantry Connector.app</code>）。</li>
              <li>Windows 若出现 SmartScreen 拦截：点击「更多信息 → 仍要运行」。</li>
            </ul>
          </div>
        </>
          : <div className={styles.buildHint}><p>当前尚未配置预编译安装包下载链接。管理员可在下方配置各平台安装包地址，或从源码目录 <code>connector/</code> 构建桌面端（需 Node.js 24 与 Rust）：</p><pre><code>cd connector && npm ci && npm run vendor && npm run dist:mac</code></pre></div>}
        {caCertificateUrl && <div className={styles.caBanner}>
          <div><strong>纯公网 IP / 自签 HTTPS 信任证书</strong><p>若当前站点使用自签证书或未绑定域名，请下载 <code>tugantry-ca.crt</code> 并在 {brand.name} Connector 中选择导入（或安装到系统受信任根证书），即可安全连接。</p></div>
          <a href={caCertificateUrl} download="tugantry-ca.crt">下载 CA 证书（tugantry-ca.crt）</a>
        </div>}
      </section>}
      {!userCode && canConfigure && (
        <form className={styles.configCard} onSubmit={(event) => { void saveConnectorConfig(event); }} aria-labelledby="connector-config-title">
          <div className={styles.configHeader}>
            <div>
              <p className={styles.eyebrow}>SERVER CONFIGURATION</p>
              <h2 id="connector-config-title">连接器与 FRP 服务端配置</h2>
              <p>未通过环境变量配置内部域名时，可在此直接配置 FRP 隧道入口、回源主机、CA 信任证书及客户端下载地址。</p>
            </div>
            <span className={`${styles.configBadge} ${configured ? styles.configBadgeReady : ""}`}>
              {configSource === "database" ? "Web 控制台已保存" : configSource === "env" ? "环境变量提供默认值" : "待配置"}
            </span>
          </div>
          <label className={styles.configToggle}>
            <input type="checkbox" checked={cfgEnabled} onChange={(event) => setCfgEnabled(event.target.checked)} disabled={cfgSaving} />
            <span>启用「本地电脑使用」连接器配对与隧道能力</span>
          </label>
          <div className={styles.configGrid}>
            <label className={styles.configField}>
              <span>FRP 对外域名或 IP（客户端连接地址）</span>
              <input value={frpServerAddr} onChange={(event) => setFrpServerAddr(event.target.value)} placeholder="frp.example.com" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>FRP 控制端口</span>
              <input type="number" min={1} max={65535} value={frpServerPort} onChange={(event) => setFrpServerPort(event.target.value)} placeholder="7000" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>FRP TLS 服务名（SNI，留空同对外域名）</span>
              <input value={frpServerName} onChange={(event) => setFrpServerName(event.target.value)} placeholder="frp.example.com" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>FRP 内网回源主机（Backend 访问 frps 的地址）</span>
              <input value={frpInternalHost} onChange={(event) => setFrpInternalHost(event.target.value)} placeholder="tugantry-connector-frps 或 127.0.0.1" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>隧道最小远程端口</span>
              <input type="number" min={1024} max={65535} value={frpRemotePortMin} onChange={(event) => setFrpRemotePortMin(event.target.value)} placeholder="24000" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>隧道最大远程端口</span>
              <input type="number" min={1024} max={65535} value={frpRemotePortMax} onChange={(event) => setFrpRemotePortMax(event.target.value)} placeholder="24999" disabled={cfgSaving} />
            </label>
          </div>
          <label className={styles.configField}>
            <span>FRP 信任 CA 证书（PEM 格式公钥{adminConfig?.hasTrustedCaPem ? ` · 已保存指纹 ${adminConfig.trustedCaFingerprint}，留空保留原证书` : ""}）</span>
            <textarea rows={4} value={frpTrustedCaPem} onChange={(event) => setFrpTrustedCaPem(event.target.value)} placeholder={adminConfig?.hasTrustedCaPem ? "已保存 CA 证书，如需更换请粘贴新的 PEM 证书" : "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----"} disabled={cfgSaving} />
          </label>
          <div className={styles.configGrid}>
            <label className={styles.configField}>
              <span>FRP HTTP Plugin 鉴权 Token{adminConfig?.hasFrpPluginToken ? `（已保存 ${adminConfig.frpPluginTokenHint}）` : ""}</span>
              <input type="password" autoComplete="new-password" value={frpPluginToken} onChange={(event) => setFrpPluginToken(event.target.value)} placeholder={adminConfig?.hasFrpPluginToken ? "留空保持不变" : "至少 32 位，或勾选下方自动生成"} disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>桌面连接器版本号（可选）</span>
              <input value={clientVersion} onChange={(event) => setClientVersion(event.target.value)} placeholder="0.4.4" disabled={cfgSaving} />
            </label>
          </div>
          {!frpPluginToken.trim() && (
            <label className={styles.configToggle}>
              <input type="checkbox" checked={generatePluginToken} onChange={(event) => setGeneratePluginToken(event.target.checked)} disabled={cfgSaving} />
              <span>{adminConfig?.hasFrpPluginToken ? "保存时重新随机生成 FRP Plugin Token（需同步更新 frps sidecar）" : "保存时自动生成高强度随机 FRP Plugin Token"}</span>
            </label>
          )}
          <div className={styles.configGrid}>
            <label className={styles.configField}>
              <span>Mac (Apple Silicon) 下载链接</span>
              <input type="text" value={macArm64DownloadUrl} onChange={(event) => setMacArm64DownloadUrl(event.target.value)} placeholder="/downloads/connector/TuGantry-Connector-0.4.4-arm64.dmg" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>Mac (Intel x64) 下载链接</span>
              <input type="text" value={macX64DownloadUrl} onChange={(event) => setMacX64DownloadUrl(event.target.value)} placeholder="/downloads/connector/TuGantry-Connector-0.4.4-x64.dmg" disabled={cfgSaving} />
            </label>
            <label className={styles.configField}>
              <span>Windows 10/11 (x64) 下载链接</span>
              <input type="text" value={winX64DownloadUrl} onChange={(event) => setWinX64DownloadUrl(event.target.value)} placeholder="/downloads/connector/TuGantry-Connector-0.4.4-x64-setup.exe" disabled={cfgSaving} />
            </label>
          </div>
          {generatedToken && <div className={styles.tokenReveal} role="status"><strong>已生成 FRP Plugin Token（仅本次显示，请保存到 connector-frp-plugin 的 CONNECTOR_FRP_PLUGIN_TOKEN）</strong><code>{generatedToken}</code></div>}
          {cfgError && <p className={styles.notice} role="alert">{cfgError}</p>}
          {cfgNotice && <p className={styles.noticeSuccess} role="status">{cfgNotice}</p>}
          <div className={styles.configActions}>
            <button type="submit" disabled={cfgSaving}>{cfgSaving ? "正在保存…" : "保存连接器配置"}</button>
            {configSource === "database" && <button className={styles.danger} type="button" disabled={cfgSaving} onClick={() => { void resetConnectorConfig(); }}>恢复环境默认</button>}
          </div>
        </form>
      )}
      <aside className={styles.boundary}><strong>能力边界</strong><p>当前开放连接器健康检查、经过安全评审的结构化 Chrome Adapter 与受控文件交换区；不提供通用 TCP Tunnel、SSH、任意命令执行或原始浏览器调试协议。</p></aside>
    </>;

  const content = <section className={embedded ? "connector-workspace" : styles.content} aria-labelledby="connector-title">
      {embedded && <div className="archive-heading"><div><p className="eyebrow">LOCAL COMPUTER</p><h1 id="connector-title">本地电脑使用</h1><p>配置 {brand.name} 连接器与服务端域名、查看实时连接状态，并管理已经绑定到当前账号的电脑。</p></div><button type="button" onClick={onClose}>返回 SKILLS</button></div>}
      {!embedded && <>
      <p className={styles.eyebrow}>LOCAL COMPUTER</p>
      <h1 id="connector-title">{userCode ? "确认本地电脑连接" : "本地电脑使用"}</h1>
      <p className={styles.lede}>{userCode ? `只批准你刚刚在本人电脑上通过桌面连接器发起的连接。${brand.name} 不会获得任意端口转发或远程命令能力。` : `配置 ${brand.name} 连接器，查看本地电脑的实时连接状态。`}</p>
      </>}
      <div className={embedded ? styles.embeddedBody : undefined}>{connectorBody}</div>
    </section>;

  if (embedded) return content;
  return <main className={styles.shell}>
    <header className={styles.header}><a href="/" className={styles.brand}><span>{Array.from(brand.name)[0] || "N"}</span><strong>{brand.name}</strong></a><a href="/" className={styles.back}>返回任务</a></header>
    {content}
  </main>;
}
