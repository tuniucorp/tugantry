mod adapters;
mod backend;
mod controller;
mod diagnostics;
mod frp;
mod model;
mod platform;
mod storage;

#[cfg(test)]
mod release_assets_tests;

use controller::{Runtime, copy_fixed_text, open_fixed_url};
use serde::Deserialize;
use std::{path::PathBuf, sync::Arc};
use tauri::{
    Manager, State, WindowEvent,
    menu::{Menu, MenuItem, PredefinedMenuItem},
    tray::TrayIconBuilder,
};
#[cfg(target_os = "macos")]
use tauri_plugin_autostart::MacosLauncher;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ConfigureInput {
    server_url: String,
    #[serde(default)]
    trusted_ca_pem: Option<String>,
}

#[tauri::command]
fn get_status(runtime: State<'_, Arc<Runtime>>) -> model::ConnectorStatus {
    runtime.get_status()
}

#[tauri::command]
async fn configure(
    input: ConfigureInput,
    runtime: State<'_, Arc<Runtime>>,
) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || {
        runtime.configure(input.server_url, input.trusted_ca_pem)
    })
    .await
    .map_err(|_| "连接器操作被中断".to_string())?
}

#[tauri::command]
async fn import_server_ca(
    runtime: State<'_, Arc<Runtime>>,
) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.import_server_ca())
        .await
        .map_err(|_| "导入证书操作被中断".to_string())?
}

#[tauri::command]
async fn clear_server_ca(
    runtime: State<'_, Arc<Runtime>>,
) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.clear_server_ca())
        .await
        .map_err(|_| "清除证书操作被中断".to_string())?
}
#[tauri::command]
async fn pair(runtime: State<'_, Arc<Runtime>>) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.clone().pair())
        .await
        .map_err(|_| "连接器操作被中断".to_string())?
}
#[tauri::command]
fn cancel_pairing(runtime: State<'_, Arc<Runtime>>) -> model::ConnectorStatus {
    runtime.cancel_pairing()
}
#[tauri::command]
async fn disconnect(runtime: State<'_, Arc<Runtime>>) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.disconnect())
        .await
        .map_err(|_| "连接器操作被中断".to_string())?
}
#[tauri::command]
fn set_launch_at_login(
    enabled: bool,
    runtime: State<'_, Arc<Runtime>>,
) -> Result<model::ConnectorStatus, String> {
    runtime.set_launch_at_login(enabled)
}
#[tauri::command]
fn open_verification_page(runtime: State<'_, Arc<Runtime>>) -> Result<(), String> {
    runtime.open_verification_page()
}
#[tauri::command]
async fn install_browser(
    runtime: State<'_, Arc<Runtime>>,
) -> Result<model::ConnectorStatus, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.clone().install_browser())
        .await
        .map_err(|_| "浏览器安装被中断".to_string())
}
#[tauri::command]
fn refresh_browser(runtime: State<'_, Arc<Runtime>>) -> model::ConnectorStatus {
    runtime.refresh_browser()
}
#[tauri::command]
fn open_browser_help() -> Result<(), String> {
    open_fixed_url(
        "https://github.com/vercel-labs/agent-browser/blob/main/docs/src/app/installation/page.mdx",
    )
}
#[tauri::command]
fn copy_browser_install_command() -> Result<(), String> {
    copy_fixed_text(if cfg!(windows) {
        "npm install -g agent-browser@0.34.0\nagent-browser install"
    } else {
        "brew install agent-browser\nagent-browser install"
    })
}
#[tauri::command]
async fn export_diagnostics(
    runtime: State<'_, Arc<Runtime>>,
) -> Result<controller::DiagnosticExport, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.export_diagnostics())
        .await
        .map_err(|_| "诊断导出被中断".to_string())?
}
#[tauri::command]
fn open_file_exchange(runtime: State<'_, Arc<Runtime>>) -> Result<(), String> {
    runtime.open_browser_directory("exchange")
}

// Local Tauri IPC only, with no path argument. The native picker is the
// employee's selection boundary; remote tasks cannot register host files.
#[tauri::command]
async fn add_local_file(runtime: State<'_, Arc<Runtime>>) -> Result<Option<adapters::FileTransfer>, String> {
    let runtime = runtime.inner().clone();
    tauri::async_runtime::spawn_blocking(move || runtime.add_local_file())
        .await.map_err(|_| "添加文件被中断；请让小牛先列出交换区核对结果，不要重复添加".to_string())?
}

fn sidecar_path(name: &str) -> PathBuf {
    let sibling = std::env::current_exe().ok().and_then(|path| {
        path.parent()
            .map(|parent| parent.join(platform::executable(name)))
    });
    if sibling.as_ref().is_some_and(|path| path.is_file()) {
        return sibling.unwrap();
    }
    let triple = platform::sidecar_target();
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("binaries")
        .join(platform::executable(&format!("{name}-{triple}")))
}

fn show_main(app: &tauri::AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.unminimize();
        let _ = window.set_focus();
    }
}

pub fn run() {
    let autostart = tauri_plugin_autostart::Builder::new();
    #[cfg(target_os = "macos")]
    let autostart = autostart.macos_launcher(MacosLauncher::LaunchAgent);
    let builder = tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| {
            show_main(app)
        }))
        .plugin(autostart.build())
        .plugin(tauri_plugin_dialog::init())
        .invoke_handler(tauri::generate_handler![
            get_status,
            configure,
            import_server_ca,
            clear_server_ca,
            pair,
            cancel_pairing,
            disconnect,
            set_launch_at_login,
            open_verification_page,
            install_browser,
            refresh_browser,
            open_browser_help,
            copy_browser_install_command,
            export_diagnostics,
            open_file_exchange,
            add_local_file
        ])
        .setup(|app| {
            let app_handle = app.handle().clone();
            let data = app.path().app_data_dir()?;
            let home = app.path().home_dir()?;
            std::fs::create_dir_all(&data)?;
            let status = MenuItem::with_id(app, "status", "未连接", false, None::<&str>)?;
            let runtime = Runtime::new(
                app_handle.clone(),
                data,
                home,
                sidecar_path("frpc"),
                sidecar_path("agent-browser"),
                status.clone(),
            );
            app.manage(runtime.clone());
            let open = MenuItem::with_id(app, "open", "打开 TuGantry 连接器", true, None::<&str>)?;
            let open_site =
                MenuItem::with_id(app, "open-site", "打开 TuGantry", true, None::<&str>)?;
            let quit = MenuItem::with_id(app, "quit", "退出", true, None::<&str>)?;
            let separator = PredefinedMenuItem::separator(app)?;
            let separator2 = PredefinedMenuItem::separator(app)?;
            let menu = Menu::with_items(
                app,
                &[&status, &separator, &open, &open_site, &separator2, &quit],
            )?;
            let mut tray = TrayIconBuilder::with_id("connector-tray")
                .tooltip("TuGantry 连接器 · 未连接")
                .menu(&menu)
                .on_menu_event(move |app, event| match event.id().as_ref() {
                    "open" => show_main(app),
                    "open-site" => {
                        let url = app
                            .try_state::<Arc<Runtime>>()
                            .map(|rt| rt.get_status().server_url)
                            .unwrap_or_default();
                        if !url.is_empty() {
                            let _ = open_fixed_url(&url);
                        } else {
                            show_main(app);
                        }
                    }
                    "quit" => {
                        if let Some(runtime) = app.try_state::<Arc<Runtime>>() {
                            runtime.shutdown();
                        }
                        app.exit(0);
                    }
                    _ => {}
                });
            if let Some(icon) = app.default_window_icon() {
                tray = tray.icon(icon.clone());
            }
            tray.on_tray_icon_event(|tray, event| {
                if matches!(event, tauri::tray::TrayIconEvent::Click { .. }) {
                    show_main(tray.app_handle());
                }
            })
            .build(app)?;
            if let Some(window) = app.get_webview_window("main") {
                let copy = window.clone();
                window.on_window_event(move |event| {
                    if let WindowEvent::CloseRequested { api, .. } = event {
                        api.prevent_close();
                        let _ = copy.hide();
                    }
                });
            }
            let hidden = std::env::args().any(|arg| arg == "--hidden");
            runtime.initialize();
            if !hidden {
                show_main(&app_handle);
            }
            Ok(())
        });
    builder
        .run(app_context())
        .expect("failed to run TuGantry Connector");
}

fn app_context() -> tauri::Context<tauri::Wry> {
    tauri::generate_context!()
}
