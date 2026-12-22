use crate::{
    adapters::{BrowserAdapter, BrowserInstallation, FilesAdapter, HealthAdapter},
    backend::{BackendClient, INVALID_CONNECTOR_CREDENTIAL_MESSAGE},
    diagnostics::{Diagnostics, Event},
    frp::{FrpSupervisor, build_frp_config},
    model::{
        BrowserInstallationStatus, CONNECTOR_VERSION, ConnectorStatus, DeviceAuthorization,
        PairingView, StoredCredential, StoredSettings, ca_fingerprint, capability_statuses,
    },
    storage::{CredentialStore, SettingsStore},
};
use chrono::{DateTime, Utc};
use std::{
    collections::HashSet,
    path::PathBuf,
    sync::{
        Arc, Mutex, Weak,
        atomic::{AtomicU64, Ordering},
    },
    thread,
    time::Duration,
};
#[cfg(not(windows))]
use std::{
    io::Write,
    process::{Command, Stdio},
};
use tauri::{AppHandle, Emitter, Manager, Wry, menu::MenuItem};
use tauri_plugin_autostart::ManagerExt;

pub struct Runtime {
    app: AppHandle,
    status: Mutex<ConnectorStatus>,
    settings: SettingsStore,
    trusted_ca_pem: Mutex<Option<String>>,
    credentials: CredentialStore,
    credential: Mutex<Option<StoredCredential>>,
    pairing: Mutex<Option<DeviceAuthorization>>,
    pairing_generation: AtomicU64,
    connection_generation: AtomicU64,
    browser_installation: BrowserInstallation,
    frp: Mutex<FrpSupervisor>,
    health: Mutex<HealthAdapter>,
    browser: Mutex<BrowserAdapter>,
    files: Mutex<FilesAdapter>,
    diagnostics: Arc<Diagnostics>,
    tray_status: MenuItem<Wry>,
}

#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct DiagnosticExport {
    path: String,
    folder_opened: bool,
    partial: bool,
}

impl Runtime {
    pub fn new(
        app: AppHandle,
        data: PathBuf,
        home: PathBuf,
        frpc: PathBuf,
        agent_browser: PathBuf,
        tray_status: MenuItem<Wry>,
    ) -> Arc<Self> {
        Arc::new_cyclic(|weak: &Weak<Self>| {
            let exit_weak = weak.clone();
            let runtime = data.join("runtime");
            let diagnostics = Arc::new(Diagnostics::new(data.join("diagnostics")));
            let browser_profile = data.join("chrome-profile");
            Self {
                app,
                status: Mutex::new(ConnectorStatus::disconnected(
                    String::new(),
                    None,
                    false,
                    BrowserInstallationStatus::checking(),
                )),
                settings: SettingsStore::new(data.join("settings.json")),
                trusted_ca_pem: Mutex::new(None),
                credentials: CredentialStore,
                credential: Mutex::new(None),
                pairing: Mutex::new(None),
                pairing_generation: AtomicU64::new(0),
                connection_generation: AtomicU64::new(0),
                browser_installation: BrowserInstallation::new(agent_browser.clone(), home.clone()),
                frp: Mutex::new(FrpSupervisor::new(
                    frpc,
                    runtime,
                    Arc::new(move |message| {
                        if let Some(runtime) = exit_weak.upgrade() {
                            runtime.handle_tunnel_exit(message);
                        }
                    }),
                )),
                health: Mutex::new(HealthAdapter::new()),
                browser: Mutex::new(BrowserAdapter::new(
                    agent_browser,
                    home,
                    browser_profile,
                    diagnostics.clone(),
                )),
                files: Mutex::new(FilesAdapter::new(
                    data.join("browser-files").join("exchange"),
                )),
                diagnostics,
                tray_status,
            }
        })
    }

    pub fn initialize(self: &Arc<Self>) {
        self.diagnostics.record(Event::ApplicationStarted);
        let settings = self.settings.load();
        let trusted_ca_pem = settings.trusted_ca_pem.clone();
        let ca_fp = trusted_ca_pem.as_deref().map(ca_fingerprint);
        *self.trusted_ca_pem.lock().unwrap() = trusted_ca_pem;
        let launch = self.app.autolaunch().is_enabled().unwrap_or(false);
        let browser = self.browser_installation.inspect();
        *self.status.lock().unwrap() =
            ConnectorStatus::disconnected(settings.server_url, ca_fp, launch, browser);
        match self.credentials.load() {
            Ok(credential) => {
                *self.credential.lock().unwrap() = credential.clone();
                if let Some(credential) = credential {
                    self.patch(|status| {
                        status.connector_id = Some(credential.connector_id.clone());
                        status.employee_display_name =
                            Some(credential.employee_display_name.clone());
                    });
                    let runtime = self.clone();
                    thread::spawn(move || runtime.connect());
                } else {
                    self.publish();
                }
            }
            Err(error) => self.fail(error),
        }
    }

    pub fn get_status(&self) -> ConnectorStatus {
        self.status.lock().unwrap().clone()
    }

    pub fn configure(
        &self,
        server_url: String,
        trusted_ca_pem: Option<String>,
    ) -> Result<ConnectorStatus, String> {
        if self.credential.lock().unwrap().is_some() {
            return Err("请先断开当前设备，再修改服务器".into());
        }
        let normalized = crate::model::normalize_server_url(&server_url)?;
        let next_ca = match trusted_ca_pem {
            Some(raw) => BackendClient::validate_ca_pem(&raw)?,
            None => self.trusted_ca_pem.lock().unwrap().clone(),
        };
        self.settings.save(&StoredSettings {
            server_url: normalized.clone(),
            trusted_ca_pem: next_ca.clone(),
        })?;
        *self.trusted_ca_pem.lock().unwrap() = next_ca.clone();
        let launch = self.app.autolaunch().is_enabled().unwrap_or(false);
        let browser = self.browser_installation.inspect();
        *self.status.lock().unwrap() = ConnectorStatus::disconnected(
            normalized,
            next_ca.as_deref().map(ca_fingerprint),
            launch,
            browser,
        );
        self.publish();
        Ok(self.get_status())
    }

    pub fn import_server_ca(&self) -> Result<ConnectorStatus, String> {
        use tauri_plugin_dialog::DialogExt;
        if self.credential.lock().unwrap().is_some() {
            return Err("请先断开当前设备，再导入 CA 证书".into());
        }
        let Some(selected) = self
            .app
            .dialog()
            .file()
            .set_title("选择 TuGantry 服务端 CA 证书（tugantry-ca.crt / .pem）")
            .blocking_pick_file()
        else {
            return Ok(self.get_status());
        };
        let path = selected
            .into_path()
            .map_err(|_| "无法读取所选证书文件".to_string())?;
        let raw = std::fs::read(&path).map_err(|_| "无法读取证书文件内容".to_string())?;
        if raw.len() > 65_536 {
            return Err("CA 证书文件超过 64 KiB 上限".into());
        }
        let pem = String::from_utf8(raw).map_err(|_| "CA 证书必须是 PEM 文本格式".to_string())?;
        let validated = BackendClient::validate_ca_pem(&pem)?
            .ok_or_else(|| "CA 证书文件为空".to_string())?;
        let current_url = self.status.lock().unwrap().server_url.clone();
        if !current_url.is_empty() {
            self.settings.save(&StoredSettings {
                server_url: current_url,
                trusted_ca_pem: Some(validated.clone()),
            })?;
        }
        let fp = ca_fingerprint(&validated);
        *self.trusted_ca_pem.lock().unwrap() = Some(validated);
        self.patch(|status| status.trusted_ca_fingerprint = Some(fp));
        Ok(self.get_status())
    }

    pub fn clear_server_ca(&self) -> Result<ConnectorStatus, String> {
        if self.credential.lock().unwrap().is_some() {
            return Err("请先断开当前设备，再清除 CA 证书".into());
        }
        let current_url = self.status.lock().unwrap().server_url.clone();
        if !current_url.is_empty() {
            self.settings.save(&StoredSettings {
                server_url: current_url,
                trusted_ca_pem: None,
            })?;
        }
        *self.trusted_ca_pem.lock().unwrap() = None;
        self.patch(|status| status.trusted_ca_fingerprint = None);
        Ok(self.get_status())
    }

    pub fn pair(self: &Arc<Self>) -> Result<ConnectorStatus, String> {
        if self.credential.lock().unwrap().is_some()
            || self.status.lock().unwrap().phase == "pairing"
        {
            return Ok(self.get_status());
        }
        let server = self.status.lock().unwrap().server_url.clone();
        let trusted_ca = self.trusted_ca_pem.lock().unwrap().clone();
        self.diagnostics.record(Event::DeviceAuthorizationStarted);
        let client = BackendClient::new(&server, trusted_ca.as_deref()).map_err(|error| {
            self.fail(error.clone());
            error
        })?;
        let pairing = client.start_device_authorization().map_err(|error| {
            self.fail(error.clone());
            error
        })?;
        *self.pairing.lock().unwrap() = Some(pairing.clone());
        self.patch(|status| {
            status.phase = "pairing".into();
            status.error = None;
            status.pairing = Some(PairingView {
                user_code: pairing.user_code.clone(),
                verification_uri: pairing.verification_uri.clone(),
                expires_at: pairing.expires_at.clone(),
            });
        });
        self.open_verification_page()?;
        let generation = self.pairing_generation.fetch_add(1, Ordering::SeqCst) + 1;
        let runtime = self.clone();
        thread::spawn(move || runtime.poll_pairing(client, pairing, generation));
        Ok(self.get_status())
    }
    pub fn open_verification_page(&self) -> Result<(), String> {
        let pairing = self
            .pairing
            .lock()
            .unwrap()
            .clone()
            .ok_or_else(|| "当前没有等待完成的配对".to_string())?;
        open_external(
            pairing
                .verification_uri_complete
                .as_deref()
                .unwrap_or(&pairing.verification_uri),
        )
    }
    pub fn cancel_pairing(&self) -> ConnectorStatus {
        self.pairing_generation.fetch_add(1, Ordering::SeqCst);
        *self.pairing.lock().unwrap() = None;
        let server = self.status.lock().unwrap().server_url.clone();
        let ca_fp = self
            .trusted_ca_pem
            .lock()
            .unwrap()
            .as_deref()
            .map(ca_fingerprint);
        let launch = self.app.autolaunch().is_enabled().unwrap_or(false);
        let browser = self.browser_installation.inspect();
        *self.status.lock().unwrap() = ConnectorStatus::disconnected(server, ca_fp, launch, browser);
        self.publish();
        self.get_status()
    }

    pub fn disconnect(&self) -> Result<ConnectorStatus, String> {
        self.pairing_generation.fetch_add(1, Ordering::SeqCst);
        self.connection_generation.fetch_add(1, Ordering::SeqCst);
        self.frp.lock().unwrap().stop();
        self.health.lock().unwrap().stop();
        self.browser.lock().unwrap().stop(true);
        self.files.lock().unwrap().stop();
        let credential = self.credential.lock().unwrap().clone();
        if let Some(ref credential) = credential {
            let server = self.status.lock().unwrap().server_url.clone();
            let trusted_ca = self.trusted_ca_pem.lock().unwrap().clone();
            if BackendClient::new(&server, trusted_ca.as_deref())?
                .revoke(credential)
                .is_err()
            {
                self.fail("服务端尚未确认撤销，设备凭证已保留，请联网后重试".into());
                return Ok(self.get_status());
            }
        }
        self.credentials.clear()?;
        *self.credential.lock().unwrap() = None;
        *self.pairing.lock().unwrap() = None;
        let server = self.status.lock().unwrap().server_url.clone();
        let ca_fp = self
            .trusted_ca_pem
            .lock()
            .unwrap()
            .as_deref()
            .map(ca_fingerprint);
        let launch = self.app.autolaunch().is_enabled().unwrap_or(false);
        let browser = self.browser_installation.inspect();
        *self.status.lock().unwrap() = ConnectorStatus::disconnected(server, ca_fp, launch, browser);
        self.publish();
        Ok(self.get_status())
    }

    pub fn set_launch_at_login(&self, enabled: bool) -> Result<ConnectorStatus, String> {
        if enabled {
            self.app
                .autolaunch()
                .enable()
                .map_err(|_| "无法启用登录时自动启动".to_string())?
        } else {
            self.app
                .autolaunch()
                .disable()
                .map_err(|_| "无法关闭登录时自动启动".to_string())?
        }
        let actual = self.app.autolaunch().is_enabled().unwrap_or(enabled);
        self.patch(|status| status.launch_at_login = actual);
        Ok(self.get_status())
    }
    pub fn refresh_browser(&self) -> ConnectorStatus {
        self.patch(|status| status.browser_installation = BrowserInstallationStatus::checking());
        let inspected = self.browser_installation.inspect();
        self.patch(|status| status.browser_installation = inspected);
        self.get_status()
    }
    pub fn install_browser(self: &Arc<Self>) -> ConnectorStatus {
        self.patch(|status| {
            status.browser_installation = BrowserInstallationStatus {
                state: "installing".into(),
                version: None,
                error: None,
            }
        });
        match self.browser_installation.install() {
            Ok(installed) => {
                self.patch(|status| status.browser_installation = installed);
                if self.credential.lock().unwrap().is_some() {
                    let runtime = self.clone();
                    thread::spawn(move || runtime.connect());
                }
            }
            Err(error) => self.patch(|status| {
                status.browser_installation = BrowserInstallationStatus::error(error)
            }),
        }
        self.get_status()
    }

    pub fn shutdown(&self) {
        self.diagnostics.record(Event::ApplicationStopped);
        self.connection_generation.fetch_add(1, Ordering::SeqCst);
        self.pairing_generation.fetch_add(1, Ordering::SeqCst);
        self.frp.lock().unwrap().stop();
        self.health.lock().unwrap().stop();
        self.browser.lock().unwrap().stop(true);
        self.files.lock().unwrap().stop();
        let trusted_ca = self.trusted_ca_pem.lock().unwrap().clone();
        if let Some(credential) = self.credential.lock().unwrap().clone()
            && let Ok(client) =
                BackendClient::new(&self.status.lock().unwrap().server_url, trusted_ca.as_deref())
        {
            let _ = client.release_lease(&credential);
        }
    }

    pub fn export_diagnostics(&self) -> Result<DiagnosticExport, String> {
        let report = self
            .diagnostics
            .export()
            .map_err(|_| "无法保存诊断 ZIP，请检查连接器数据目录的权限和可用空间".to_string())?;
        let folder_opened = report
            .path
            .parent()
            .and_then(|path| path.to_str())
            .is_some_and(|path| open_external(path).is_ok());
        Ok(DiagnosticExport {
            path: report.path.to_string_lossy().into_owned(),
            folder_opened,
            partial: report.partial,
        })
    }

    pub fn open_browser_directory(&self, name: &str) -> Result<(), String> {
        if name == "exchange" {
            self.files.lock().unwrap().prepare_exchange()?;
        }
        let directory = self
            .app
            .path()
            .app_data_dir()
            .map_err(|_| "无法定位连接器数据目录".to_string())?
            .join("browser-files")
            .join(name);
        secure_directory(&directory)?;
        open_external(&directory.to_string_lossy())
    }

    pub fn add_local_file(&self) -> Result<Option<crate::adapters::FileTransfer>, String> {
        use tauri_plugin_dialog::DialogExt;
        // No filesystem path crosses IPC. Cancel is a no-op; hold the adapter
        // lock only while copying, never while waiting for the employee's choice.
        let Some(selected) = self.app.dialog().file()
            .set_title("添加本机文件到交换区（最大 100 MiB）")
            .blocking_pick_file() else { return Ok(None); };
        let path = selected.into_path().map_err(|_| "无法读取所选文件".to_string())?;
        self.files.lock().unwrap().add_local_file(&path).map(Some)
            .map_err(|_| "添加失败：请选择已复制完成的普通文件，大小须为 1 字节至 100 MiB；不支持隐藏文件、快捷链接或非法文件名".into())
    }

    fn poll_pairing(
        self: Arc<Self>,
        client: BackendClient,
        pairing: DeviceAuthorization,
        generation: u64,
    ) {
        let expires = DateTime::parse_from_rfc3339(&pairing.expires_at)
            .ok()
            .map(|value| value.with_timezone(&Utc));
        loop {
            thread::sleep(Duration::from_secs(pairing.interval_seconds.max(2)));
            if self.pairing_generation.load(Ordering::SeqCst) != generation {
                return;
            }
            if expires.is_some_and(|value| Utc::now() >= value) {
                self.fail("配对码已过期，请重新连接".into());
                return;
            }
            match client.poll_device_token(&pairing.device_code) {
                Ok(token) => {
                    self.diagnostics.record(Event::DeviceAuthorized);
                    let credential = StoredCredential {
                        connector_token: token.connector_token,
                        connector_id: token.connector_id,
                        employee_display_name: token.employee_display_name,
                    };
                    if let Err(error) = self.credentials.save(&credential) {
                        self.fail(error);
                        return;
                    }
                    *self.credential.lock().unwrap() = Some(credential);
                    *self.pairing.lock().unwrap() = None;
                    self.connect();
                    return;
                }
                Err(error) if error.code == "authorization_pending" => continue,
                Err(error) => {
                    let message = crate::backend::display_api_error(error);
                    self.fail(message);
                    return;
                }
            }
        }
    }

    fn connect(self: &Arc<Self>) {
        let generation = self.connection_generation.fetch_add(1, Ordering::SeqCst) + 1;
        let Some(credential) = self.credential.lock().unwrap().clone() else {
            return;
        };
        let server = self.status.lock().unwrap().server_url.clone();
        let trusted_ca = self.trusted_ca_pem.lock().unwrap().clone();
        self.patch(|status| {
            status.phase = "connecting".into();
            status.error = None;
            status.pairing = None;
            status.connector_id = Some(credential.connector_id.clone());
            status.employee_display_name = Some(credential.employee_display_name.clone());
        });
        let result = (|| -> Result<(chrono::DateTime<Utc>, BackendClient), String> {
            let client = BackendClient::new(&server, trusted_ca.as_deref())?;
            self.diagnostics.record(Event::LeaseRequested);
            let lease = client.fetch_lease(&credential)?;
            self.diagnostics.record(Event::LeaseGranted);
            let health = lease
                .capabilities
                .iter()
                .find(|item| item.id == "connector.health")
                .ok_or_else(|| "服务器没有下发连接器诊断能力".to_string())?;
            self.health.lock().unwrap().start(
                health.adapter_token.clone(),
                credential.connector_id.clone(),
                CONNECTOR_VERSION.into(),
            )?;
            self.browser.lock().unwrap().stop(false);
            self.files.lock().unwrap().stop();
            let mut ready = HashSet::from(["connector.health".to_string()]);
            if let Some(files) = lease
                .capabilities
                .iter()
                .find(|item| item.id == "computer.files")
            {
                self.files
                    .lock()
                    .unwrap()
                    .start(files.adapter_token.clone())?;
                ready.insert("computer.files".into());
                self.diagnostics.record(Event::FilesAdapterReady);
            }
            let browser_status = self.browser_installation.inspect();
            self.patch(|status| status.browser_installation = browser_status.clone());
            if let Some(browser) = lease
                .capabilities
                .iter()
                .find(|item| item.id == "browser.chrome")
                && browser_status.state == "ready"
            {
                self.browser
                    .lock()
                    .unwrap()
                    .start(browser.adapter_token.clone())?;
                ready.insert("browser.chrome".into());
                self.diagnostics.record(Event::BrowserAdapterReady);
            }
            self.frp.lock().unwrap().assert_available()?;
            let ca_path = self.frp.lock().unwrap().ca_path();
            let (config, expected) = build_frp_config(lease.clone(), &ready, &ca_path)?;
            self.frp
                .lock()
                .unwrap()
                .start(&config, &lease.trusted_ca_pem, &expected)?;
            self.diagnostics.record(Event::TunnelConnected);
            let enabled = lease
                .capabilities
                .iter()
                .map(|item| item.id.clone())
                .collect();
            self.patch(|status| {
                status.phase = "connected".into();
                status.error = None;
                status.capabilities = capability_statuses(&enabled, &ready);
            });
            let expires = DateTime::parse_from_rfc3339(&lease.expires_at)
                .map_err(|_| "无效的连接租约期限".to_string())?
                .with_timezone(&Utc);
            Ok((expires, client))
        })();
        match result {
            Ok((expires, client)) => {
                let runtime = self.clone();
                thread::spawn(move || {
                    runtime.maintain_connection(client, credential, expires, generation)
                });
            }
            Err(error) => {
                self.frp.lock().unwrap().stop();
                self.health.lock().unwrap().stop();
                self.browser.lock().unwrap().stop(false);
                self.files.lock().unwrap().stop();
                if error == INVALID_CONNECTOR_CREDENTIAL_MESSAGE {
                    let _ = self.credentials.clear();
                    *self.credential.lock().unwrap() = None;
                    self.patch(|status| {
                        status.connector_id = None;
                        status.employee_display_name = None;
                    });
                }
                self.fail(error);
            }
        }
    }

    fn maintain_connection(
        self: Arc<Self>,
        client: BackendClient,
        credential: StoredCredential,
        expires: DateTime<Utc>,
        generation: u64,
    ) {
        loop {
            if self.connection_generation.load(Ordering::SeqCst) != generation {
                return;
            }
            let refresh_at = expires - chrono::Duration::minutes(5);
            if Utc::now() >= refresh_at {
                self.connect();
                return;
            }
            let _ = client.heartbeat(&credential);
            for _ in 0..30 {
                thread::sleep(Duration::from_secs(1));
                if self.connection_generation.load(Ordering::SeqCst) != generation {
                    return;
                }
            }
        }
    }
    fn handle_tunnel_exit(self: &Arc<Self>, message: String) {
        self.diagnostics.record(Event::TunnelExited);
        if self.status.lock().unwrap().phase != "connected"
            || self.credential.lock().unwrap().is_none()
        {
            return;
        }
        self.connection_generation.fetch_add(1, Ordering::SeqCst);
        self.patch(|status| {
            status.phase = "connecting".into();
            status.error = Some(message);
        });
        let runtime = self.clone();
        thread::spawn(move || {
            thread::sleep(Duration::from_secs(2));
            runtime.connect();
        });
    }

    fn patch(&self, update: impl FnOnce(&mut ConnectorStatus)) {
        let mut status = self.status.lock().unwrap();
        update(&mut status);
        status.updated_at = Utc::now().to_rfc3339();
        drop(status);
        self.publish();
    }
    fn fail(&self, error: String) {
        self.diagnostics.record(Event::ConnectionFailed);
        self.patch(|status| {
            status.phase = "error".into();
            status.error = Some(error);
            status.pairing = None;
        });
    }
    fn publish(&self) {
        let status = self.get_status();
        let summary = match status.phase.as_str() {
            "unconfigured" => "未配置",
            "connected" => "已连接",
            "connecting" => "正在连接",
            "pairing" => "等待配对",
            "error" => "连接异常",
            _ => "未连接",
        };
        let _ = self.tray_status.set_text(summary);
        if let Some(tray) = self.app.tray_by_id("connector-tray") {
            let _ = tray.set_tooltip(Some(format!("TuGantry 连接器 · {summary}")));
        }
        let _ = self.app.emit("connector-status", status);
    }
}

#[cfg(not(windows))]
fn open_external(value: &str) -> Result<(), String> {
    Command::new("/usr/bin/open")
        .arg(value)
        .env_clear()
        .env("PATH", "/usr/bin:/bin")
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "无法打开目标".to_string())?;
    Ok(())
}
#[cfg(not(windows))]
fn copy_clipboard(value: &str) -> Result<(), String> {
    let mut child = Command::new("/usr/bin/pbcopy")
        .env_clear()
        .env("PATH", "/usr/bin:/bin")
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "无法访问剪贴板".to_string())?;
    child
        .stdin
        .take()
        .ok_or_else(|| "无法访问剪贴板".to_string())?
        .write_all(value.as_bytes())
        .map_err(|_| "无法写入剪贴板".to_string())?;
    if child
        .wait()
        .map_err(|_| "无法写入剪贴板".to_string())?
        .success()
    {
        Ok(())
    } else {
        Err("无法写入剪贴板".into())
    }
}
fn secure_directory(path: &std::path::Path) -> Result<(), String> {
    std::fs::create_dir_all(path).map_err(|_| "无法创建浏览器文件目录".to_string())?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o700))
            .map_err(|_| "无法保护浏览器文件目录".to_string())?;
    }
    #[cfg(windows)]
    crate::platform::restrict_directory(path)?;
    Ok(())
}

pub fn open_fixed_url(url: &str) -> Result<(), String> {
    open_external(url)
}
pub fn copy_fixed_text(value: &str) -> Result<(), String> {
    copy_clipboard(value)
}

#[cfg(windows)]
fn open_external(value: &str) -> Result<(), String> {
    crate::platform::powershell("$ErrorActionPreference='Stop'; [Console]::InputEncoding=[Text.Encoding]::UTF8; $v=[Console]::In.ReadToEnd(); Start-Process -FilePath $v", value).map(|_| ())
}
#[cfg(windows)]
fn copy_clipboard(value: &str) -> Result<(), String> {
    crate::platform::powershell("$ErrorActionPreference='Stop'; [Console]::InputEncoding=[Text.Encoding]::UTF8; Set-Clipboard -Value ([Console]::In.ReadToEnd())", value).map(|_| ())
}
