import "./styles.css";
import appIconURL from "../assets/tugantry-connector-app-icon.png";
import { tugantryConnector, type ConnectorStatus as Status } from "./tauri";

type Phase = "unconfigured" | "disconnected" | "pairing" | "connecting" | "connected" | "error";
const app = document.querySelector<HTMLElement>("#app")!;
let status: Status;
let busy = false;
let exchangeNotice = "";
let exchangeError = false;
let diagnosticBusy = false;
let diagnosticNotice = "";

const phaseLabel: Record<Phase, string> = {
  unconfigured: "未配置",
  disconnected: "未连接",
  pairing: "等待授权",
  connecting: "正在连接",
  connected: "已安全连接",
  error: "连接异常",
};

const browserStateLabel: Record<Status["browserInstallation"]["state"], string> = {
  checking: "正在检查 Chrome for Testing",
  missing: "Chrome for Testing 尚未安装",
  installing: "正在下载安装",
  ready: "✓ Chrome for Testing 已安装",
  error: "Chrome for Testing 安装异常",
};

function escapeHTML(value: string): string {
  return value.replace(/[&<>'"]/g, (character) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;" })[character]!);
}

function render(): void {
  const paired = Boolean(status.connectorId);
  const serverConfigured = Boolean(status.serverUrl?.trim());
  app.innerHTML = `
    <header class="hero">
      <img class="brand" src="${appIconURL}" alt="" />
      <div><p class="eyebrow">TuGantry Connector</p><h1>TuGantry 连接器</h1><p>安全连接这台电脑上经过批准的本机与内网能力。</p></div>
      <span class="phase phase-${status.phase}"><i></i>${phaseLabel[status.phase]}</span>
    </header>
    <section class="grid">
      <article class="card connection-card">
        <div class="card-title"><div><p class="eyebrow">CONNECTION</p><h2>设备连接</h2></div><span class="transport">FRP ${escapeHTML(status.frpVersion)}</span></div>
        <label for="server-url">TuGantry 服务器地址</label>
        <div class="server-row">
          <input id="server-url" type="url" value="${escapeHTML(status.serverUrl || "")}" placeholder="https://tugantry.example.com" ${paired || status.phase === "pairing" ? "disabled" : ""} />
          <button id="save-server" class="secondary" ${paired || status.phase === "pairing" || busy ? "disabled" : ""}>保存</button>
        </div>
        <div class="ca-row">
          <span>${status.trustedCaFingerprint ? `已导入自签 CA（指纹 ${escapeHTML(status.trustedCaFingerprint)}）` : "无域名纯 IP / 自签 HTTPS 可选导入服务端 tugantry-ca.crt"}</span>
          <div class="ca-actions">
            <button id="import-ca" class="secondary" ${paired || status.phase === "pairing" || busy ? "disabled" : ""}>${status.trustedCaFingerprint ? "更换 CA" : "导入 CA 证书"}</button>
            ${status.trustedCaFingerprint ? `<button id="clear-ca" class="secondary" ${paired || status.phase === "pairing" || busy ? "disabled" : ""}>清除</button>` : ""}
          </div>
        </div>
        ${status.employeeDisplayName ? `<div class="identity"><span class="avatar">${escapeHTML(status.employeeDisplayName.slice(0, 1))}</span><div><strong>${escapeHTML(status.employeeDisplayName)}</strong><small>${escapeHTML(status.connectorId ?? "")}</small></div></div>` : ""}
        ${status.pairing ? `<div class="pairing"><span>在浏览器中确认设备</span><strong>${escapeHTML(status.pairing.userCode)}</strong><small>有效期至 ${new Date(status.pairing.expiresAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}</small><button id="open-pairing" class="secondary">重新打开授权页</button></div>` : ""}
        ${status.error ? `<p class="error" role="alert">${escapeHTML(status.error)}</p>` : ""}
        <div class="actions">
          <button id="export-diagnostics" class="secondary" aria-describedby="diagnostics-help" ${diagnosticBusy ? "disabled" : ""}>${diagnosticBusy ? "正在导出…" : "导出日志"}</button>
          ${status.phase === "pairing" ? `<button id="cancel-pairing" class="secondary" ${busy ? "disabled" : ""}>取消</button>` : paired ? `<button id="disconnect" class="danger" ${busy ? "disabled" : ""}>断开并撤销设备</button>` : `<button id="pair" class="primary" ${busy || !serverConfigured ? "disabled" : ""}>连接这台电脑</button>`}
        </div>
        <p class="diagnostics-help" id="diagnostics-help">遇到问题时，把导出的文件发给维护人员。</p>
        ${diagnosticNotice ? `<p class="exchange-notice" role="status">${escapeHTML(diagnosticNotice)}</p>` : ""}
      </article>
      <article class="card settings-card">
        <p class="eyebrow">SETTINGS</p><h2>运行设置</h2>
        <label class="toggle-row"><span><strong>登录时自动启动</strong><small>在菜单栏保持 Connector 在线</small></span><input id="launch-at-login" type="checkbox" ${status.launchAtLogin ? "checked" : ""} /></label>
        <div class="security-note"><strong>固定能力边界</strong><p>应用不接受自定义目标、端口、SSH、SOCKS 或 HTTP CONNECT。Agent 无法读取 FRP 和设备凭证。</p></div>
      </article>
    </section>
    <section class="card browser-setup ${status.browserInstallation.state === "ready" ? "browser-ready" : ""}">
      <div class="browser-copy">
        <span class="browser-mark">◎</span>
        <div>
          <p class="eyebrow">LOCAL BROWSER</p>
          <h2>Chrome for Testing</h2>
          <p>Agent 浏览器使用独立的 Chrome for Testing 与专用 Profile，不读取你日常 Chrome 的浏览记录和登录状态。</p>
        </div>
      </div>
      <div class="browser-action">
        <span class="install-state state-${status.browserInstallation.state}">${browserStateLabel[status.browserInstallation.state]}${status.browserInstallation.version ? ` · ${escapeHTML(status.browserInstallation.version)}` : ""}</span>
        ${status.browserInstallation.state === "ready"
          ? `<button id="refresh-browser" class="secondary" ${busy ? "disabled" : ""}>重新检查</button>`
          : status.browserInstallation.state === "installing" || status.browserInstallation.state === "checking"
            ? `<button class="secondary" disabled>${status.browserInstallation.state === "installing" ? "下载中，请稍候…" : "检查中…"}</button>`
            : `<button id="install-browser" class="primary" ${busy ? "disabled" : ""}>一键安装</button>`}
      </div>
      ${status.browserInstallation.error ? `<p class="browser-error">${escapeHTML(status.browserInstallation.error)}</p>` : ""}
      ${status.browserInstallation.state === "error" ? `<div class="manual-help"><span>一键安装失败时，可在终端运行官方安装命令。</span><button id="copy-browser-command" class="secondary">复制命令</button><button id="open-browser-help" class="text-button">查看安装说明</button></div>` : ""}
      <div class="browser-folders"><span>将文件放入交换区，复制完成后 Agent 即可列出；告诉 Agent 上传哪些文件，才会导入任务，不会自动上传。可一次放入多个文件，无需逐个添加。单文件最大 100 MiB；不包含子目录、隐藏文件或快捷链接。</span><button id="add-local-file" class="secondary" ${busy ? "disabled" : ""}>添加本机文件</button><button id="open-file-exchange" class="primary">打开文件交换区</button></div>
      ${exchangeNotice ? `<p class="exchange-notice ${exchangeError ? "browser-error" : ""}" role="status">${escapeHTML(exchangeNotice)}</p>` : ""}
      <p class="browser-boundary">Chrome 安装完成不等于浏览器已对 Agent 开放；只有 TuGantry 下发经过审核的结构化浏览器能力后才会显示“本机 Chrome 已就绪”。Agent 可交互页面，但不会获得原始 CDP、Cookie 会话值或任意本机文件访问。</p>
    </section>
    <section class="card capabilities">
      <div class="card-title"><div><p class="eyebrow">CAPABILITIES</p><h2>本机能力</h2></div><small>由平台固定版本控制</small></div>
      <div class="capability-list">${status.capabilities.map((item) => `<article><span class="cap-icon">${item.id === "browser.chrome" ? "◎" : item.id === "knowledge.read" ? "▤" : "◇"}</span><div><strong>${escapeHTML(item.name)}</strong><p>${escapeHTML(item.description)}</p></div><span class="cap-state ${item.ready ? "ready" : "pending"}">${item.ready ? "已就绪" : item.enabled ? "未就绪" : "未启用"}</span></article>`).join("")}</div>
    </section>
    <footer><span>凭证由系统安全存储加密保存</span><span>更新于 ${new Date(status.updatedAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit" })}</span></footer>
  `;
  bindEvents();
}

function bindEvents(): void {
  document.querySelector("#save-server")?.addEventListener("click", () => {
    const input = document.querySelector<HTMLInputElement>("#server-url")!;
    const serverUrl = input.value.trim();
    void run(async () => { status = await tugantryConnector.configure({ serverUrl }); });
  });
  document.querySelector("#import-ca")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.importServerCa(); }));
  document.querySelector("#clear-ca")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.clearServerCa(); }));
  document.querySelector("#pair")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.pair(); }));
  document.querySelector("#cancel-pairing")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.cancelPairing(); }));
  document.querySelector("#disconnect")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.disconnect(); }));
  document.querySelector("#open-pairing")?.addEventListener("click", () => run(() => tugantryConnector.openVerificationPage()));
  document.querySelector<HTMLInputElement>("#launch-at-login")?.addEventListener("change", (event) => run(async () => { status = await tugantryConnector.setLaunchAtLogin((event.target as HTMLInputElement).checked); }));
  document.querySelector("#install-browser")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.installBrowser(); }));
  document.querySelector("#refresh-browser")?.addEventListener("click", () => run(async () => { status = await tugantryConnector.refreshBrowser(); }));
  document.querySelector("#copy-browser-command")?.addEventListener("click", () => run(() => tugantryConnector.copyBrowserInstallCommand()));
  document.querySelector("#export-diagnostics")?.addEventListener("click", exportDiagnostics);
  document.querySelector("#open-browser-help")?.addEventListener("click", () => run(() => tugantryConnector.openBrowserHelp()));
  document.querySelector("#open-file-exchange")?.addEventListener("click", () => run(() => tugantryConnector.openFileExchange()));
  document.querySelector("#add-local-file")?.addEventListener("click", () => exchangeAction(async () => {
    const transfer = await tugantryConnector.addLocalFile();
    // Keep the write receipt without a fallible follow-up request, so a failed
    // refresh cannot turn a completed add into an apparent failure and retry.
    exchangeNotice = transfer
      ? `已加入交换区：${transfer.filename}。请让小牛列出交换区并导入此文件；有效期 24 小时，原文件未修改。`
      : "已取消，未添加文件。";
  }));
}

async function exportDiagnostics(): Promise<void> {
  if (diagnosticBusy) return;
  diagnosticBusy = true;
  diagnosticNotice = "";
  render();
  try {
    const report = await tugantryConnector.exportDiagnostics();
    const location = report.folderOpened ? report.path.split(/[\\/]/).at(-1) : report.path;
    diagnosticNotice = `已保存${report.partial ? "部分" : ""}诊断日志到 ${location}`;
  } catch (error) {
    diagnosticNotice = displayError(error);
  } finally {
    diagnosticBusy = false;
    render();
  }
}

async function exchangeAction(action: () => Promise<void>): Promise<void> {
  if (busy) return;
  busy = true;
  exchangeError = false;
  exchangeNotice = "请选择文件，确认后将复制到交换区…";
  render();
  try { await action(); }
  catch (error) { exchangeError = true; exchangeNotice = displayError(error); }
  finally { busy = false; render(); }
}

async function run(action: () => Promise<void>): Promise<void> {
  if (busy) return;
  busy = true;
  render();
  try { await action(); }
  catch (error) {
    const message = displayError(error);
    try { status = await tugantryConnector.getStatus(); } catch { /* retain the latest local state */ }
    status = { ...status, phase: "error", error: message, updatedAt: new Date().toISOString() };
  }
  finally { busy = false; render(); }
}

function displayError(error: unknown): string {
  if (typeof error === "string" && error.trim()) return error.trim();
  if (error instanceof Error && error.message.trim()) return error.message.trim();
  if (typeof error === "object" && error !== null && "message" in error) {
    const message = (error as { message?: unknown }).message;
    if (typeof message === "string" && message.trim()) return message.trim();
  }
  return "操作失败，请导出日志";
}

tugantryConnector.onStatus((next) => { status = next; render(); });
tugantryConnector.getStatus().then((initial) => { status = initial; render(); });
