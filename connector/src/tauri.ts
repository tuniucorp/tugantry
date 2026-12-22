import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";

export type ConnectorStatus = {
  phase: "unconfigured" | "disconnected" | "pairing" | "connecting" | "connected" | "error";
  serverUrl: string;
  trustedCaFingerprint?: string;
  connectorId?: string;
  employeeDisplayName?: string;
  error?: string;
  pairing?: { userCode: string; verificationUri: string; expiresAt: string };
  launchAtLogin: boolean;
  frpVersion: string;
  browserInstallation: { state: "checking" | "missing" | "installing" | "ready" | "error"; version?: string; error?: string };
  capabilities: Array<{ id: string; name: string; description: string; enabled: boolean; ready: boolean; reason?: string }>;
  updatedAt: string;
};

export type RegisteredFile = { transferId: string; filename: string; size: number; expiresAt: number };

export const tugantryConnector = Object.freeze({
  getStatus: () => invoke<ConnectorStatus>("get_status"),
  configure: (input: { serverUrl: string; trustedCaPem?: string }) => invoke<ConnectorStatus>("configure", { input }),
  importServerCa: () => invoke<ConnectorStatus>("import_server_ca"),
  clearServerCa: () => invoke<ConnectorStatus>("clear_server_ca"),
  pair: () => invoke<ConnectorStatus>("pair"),
  cancelPairing: () => invoke<ConnectorStatus>("cancel_pairing"),
  disconnect: () => invoke<ConnectorStatus>("disconnect"),
  setLaunchAtLogin: (enabled: boolean) => invoke<ConnectorStatus>("set_launch_at_login", { enabled }),
  openVerificationPage: () => invoke<void>("open_verification_page"),
  installBrowser: () => invoke<ConnectorStatus>("install_browser"),
  refreshBrowser: () => invoke<ConnectorStatus>("refresh_browser"),
  openBrowserHelp: () => invoke<void>("open_browser_help"),
  copyBrowserInstallCommand: () => invoke<void>("copy_browser_install_command"),
  exportDiagnostics: () => invoke<{ path: string; folderOpened: boolean; partial: boolean }>("export_diagnostics"),
  openFileExchange: () => invoke<void>("open_file_exchange"),
  addLocalFile: () => invoke<RegisteredFile | null>("add_local_file"),
  onStatus(listener: (status: ConnectorStatus) => void): () => void {
    let disposed = false;
    let unlisten: (() => void) | undefined;
    void listen<ConnectorStatus>("connector-status", (event) => listener(event.payload)).then((value) => {
      if (disposed) value();
      else unlisten = value;
    });
    return () => { disposed = true; unlisten?.(); };
  },
});
