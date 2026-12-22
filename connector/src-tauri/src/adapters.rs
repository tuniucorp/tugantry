use base64::{Engine, engine::general_purpose::STANDARD as BASE64};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    fs,
    io::{Read, Write},
    net::{IpAddr, TcpListener, TcpStream},
    path::{Path, PathBuf},
    process::Stdio,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, AtomicUsize, Ordering},
    },
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};
use subtle::ConstantTimeEq;
use url::Url;
use uuid::Uuid;

use crate::{
    diagnostics::{Diagnostics, Event},
    model::BrowserInstallationStatus,
};

// 100 MiB encoded as Base64 plus the JSON envelope.
const REQUEST_LIMIT: usize = 140 * 1024 * 1024;
const OUTPUT_LIMIT: usize = 64 * 1024;
const MAX_QUEUED_COMMANDS: usize = 8;

struct LocalServer {
    stop: Arc<AtomicBool>,
    thread: Option<JoinHandle<()>>,
    port: u16,
}

impl LocalServer {
    fn stop(mut self) {
        self.stop.store(true, Ordering::SeqCst);
        let _ = TcpStream::connect(("127.0.0.1", self.port));
        if let Some(handle) = self.thread.take() {
            let _ = handle.join();
        }
    }
}

pub struct HealthAdapter {
    server: Option<LocalServer>,
}

impl HealthAdapter {
    pub fn new() -> Self {
        Self { server: None }
    }
    pub fn start(
        &mut self,
        token: String,
        connector_id: String,
        version: String,
    ) -> Result<(), String> {
        self.stop();
        let listener = TcpListener::bind(("127.0.0.1", 24870))
            .map_err(|_| "无法启动连接器诊断 Adapter".to_string())?;
        let stop = Arc::new(AtomicBool::new(false));
        let worker_stop = stop.clone();
        let handle = thread::spawn(move || {
            for stream in listener.incoming() {
                if worker_stop.load(Ordering::SeqCst) {
                    break;
                }
                if let Ok(mut stream) = stream {
                    let request = match read_http_request(&mut stream) {
                        Ok(request) => request,
                        Err(_) => {
                            write_json(&mut stream, 400, &json!({"error":"invalid_request"}));
                            continue;
                        }
                    };
                    let authorized = bearer(&request.headers)
                        .map(|value| constant_time_eq(value.as_bytes(), token.as_bytes()))
                        .unwrap_or(false);
                    if !authorized {
                        write_json(&mut stream, 401, &json!({"error":"unauthorized"}));
                    } else if request.method != "GET" || request.path != "/v1/health" {
                        write_json(&mut stream, 404, &json!({"error":"not_found"}));
                    } else {
                        write_json(
                            &mut stream,
                            200,
                            &json!({"ok":true,"connectorId":connector_id,"version":version}),
                        );
                    }
                }
            }
        });
        self.server = Some(LocalServer {
            stop,
            thread: Some(handle),
            port: 24870,
        });
        Ok(())
    }
    pub fn stop(&mut self) {
        if let Some(server) = self.server.take() {
            server.stop();
        }
    }
}

pub struct BrowserInstallation {
    agent_browser: PathBuf,
    home: PathBuf,
}

impl BrowserInstallation {
    pub fn new(agent_browser: PathBuf, home: PathBuf) -> Self {
        Self {
            agent_browser,
            home,
        }
    }
    pub fn inspect(&self) -> BrowserInstallationStatus {
        match chrome_installation(&self.home) {
            Ok(Some((version, _))) => BrowserInstallationStatus::ready(version),
            Ok(None) => BrowserInstallationStatus::missing(),
            Err(_) => BrowserInstallationStatus::error("无法检查 Chrome for Testing 安装状态"),
        }
    }
    pub fn install(&self) -> Result<BrowserInstallationStatus, String> {
        let current = self.inspect();
        if current.state == "ready" {
            return Ok(current);
        }
        let output = run_command(
            &self.agent_browser,
            &["install".into()],
            &install_environment(&self.home),
            Duration::from_secs(15 * 60),
            32 * 1024,
        )
        .map_err(|error| {
            if error == "timeout" {
                "Chrome for Testing 下载超时，请检查网络后重试".to_string()
            } else {
                "无法启动内置安装程序".to_string()
            }
        })?;
        if output.code != 0 {
            let hint = output
                .stderr
                .lines()
                .map(str::trim)
                .rfind(|line| !line.is_empty())
                .unwrap_or("");
            return Err(if hint.is_empty() {
                "Chrome for Testing 安装失败，请检查网络后重试".into()
            } else {
                format!(
                    "Chrome for Testing 安装失败：{}",
                    redact_urls(hint).chars().take(180).collect::<String>()
                )
            });
        }
        let status = self.inspect();
        if status.state != "ready" {
            Err("安装程序已结束，但没有找到完整的 Chrome for Testing".into())
        } else {
            Ok(status)
        }
    }
}

pub struct BrowserAdapter {
    diagnostics: Arc<Diagnostics>,
    agent_browser: PathBuf,
    home: PathBuf,
    profile: PathBuf,
    exchange: PathBuf,
    artifacts: PathBuf,
    socket: PathBuf,
    server: Option<LocalServer>,
}

#[derive(Clone, Debug, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct FileTransfer {
    success: bool,
    transfer_id: String,
    filename: String,
    size: u64,
    sha256: String,
    mime_type: String,
    created_at: u64,
    expires_at: u64,
}

pub struct FilesAdapter {
    exchange: PathBuf,
    server: Option<LocalServer>,
}

impl FilesAdapter {
    pub fn new(exchange: PathBuf) -> Self {
        Self {
            exchange,
            server: None,
        }
    }

    pub fn start(&mut self, token: String) -> Result<(), String> {
        self.stop();
        secure_directory(&self.exchange)?;
        let listener =
            TcpListener::bind(("127.0.0.1", 24872)).map_err(|_| "files_unavailable".to_string())?;
        let stop = Arc::new(AtomicBool::new(false));
        let worker_stop = stop.clone();
        let exchange = self.exchange.clone();
        let handle = thread::spawn(move || {
            for stream in listener.incoming() {
                if worker_stop.load(Ordering::SeqCst) {
                    break;
                }
                let Ok(mut stream) = stream else { continue };
                let result = handle_files_request(&mut stream, &token, &exchange);
                match result {
                    Ok(value) => write_json(&mut stream, 200, &success_envelope(value)),
                    Err((status, code)) => write_json(&mut stream, status, &json!({"error":code})),
                }
            }
        });
        self.server = Some(LocalServer {
            stop,
            thread: Some(handle),
            port: 24872,
        });
        Ok(())
    }

    pub fn prepare_exchange(&self) -> Result<(), String> {
        list_transfers(&self.exchange).map(|_| ())
    }

    // The path comes only from the native picker in the trusted Rust process.
    // Do not expose this method through the remote /v1/files Adapter or accept
    // paths from the renderer: selecting one file grants no directory access.
    pub fn add_local_file(&self, source: &Path) -> Result<FileTransfer, String> {
        secure_directory(&self.exchange)?;
        let filename = source.file_name().and_then(|v| v.to_str())
            .ok_or("invalid_browser_filename")?;
        validate_exchange_filename(filename)?;
        let metadata = fs::symlink_metadata(&source).map_err(|_| "file_transfer_not_found")?;
        if !metadata.is_file() || metadata.file_type().is_symlink() {
            return Err("invalid_file_transfer".into());
        }
        let mut options = fs::OpenOptions::new();
        options.read(true);
        // Reject a symlink/FIFO substituted after the picker closes. The
        // descriptor is checked again before reading; reads stay bounded even
        // when another application is still writing the selected file.
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
        }
        #[cfg(windows)]
        {
            use std::os::windows::fs::OpenOptionsExt;
            options.custom_flags(0x00200000); // FILE_FLAG_OPEN_REPARSE_POINT
        }
        let file = options.open(source).map_err(|_| "invalid_file_transfer")?;
        let opened = file.metadata().map_err(|_| "invalid_file_transfer")?;
        if !opened.is_file() || opened.len() == 0 || opened.len() > 100 * 1024 * 1024 {
            return Err("invalid_file_transfer".into());
        }
        #[cfg(windows)]
        {
            use std::os::windows::fs::MetadataExt;
            if opened.file_attributes() & 0x402 != 0 { // REPARSE_POINT | HIDDEN
                return Err("invalid_file_transfer".into());
            }
        }
        let mut data = Vec::new();
        file.take(100 * 1024 * 1024 + 1).read_to_end(&mut data)
            .map_err(|_| "invalid_file_transfer")?;
        if data.is_empty() || data.len() > 100 * 1024 * 1024 || data.len() as u64 != opened.len() {
            return Err("invalid_file_transfer".into());
        }
        // Preserve the user-owned source. A registered snapshot uses the same
        // checksum, expiry and collision rules as browser downloads. Long UTF-8
        // names are shortened only for the snapshot to retain the 120-byte wire
        // contract; its extension is preserved and the actual name is returned.
        let name = exchange_snapshot_filename(filename)?;
        let sha = format!("{:x}", Sha256::digest(&data));
        create_transfer(&self.exchange, &name, &data, &sha)
    }

    pub fn stop(&mut self) {
        if let Some(server) = self.server.take() {
            server.stop();
        }
    }
}

fn handle_files_request(
    stream: &mut TcpStream,
    token: &str,
    exchange: &Path,
) -> Result<Value, (u16, String)> {
    let request = read_http_request(stream).map_err(|code| (400, code))?;
    if !bearer(&request.headers)
        .map(|value| constant_time_eq(value.as_bytes(), token.as_bytes()))
        .unwrap_or(false)
    {
        return Err((401, "unauthorized".into()));
    }
    if request.method != "POST" || request.path != "/v1/files" {
        return Err((404, "not_found".into()));
    }
    let input: Value =
        serde_json::from_slice(&request.body).map_err(|_| (400, "invalid_files_request".into()))?;
    let object = input
        .as_object()
        .ok_or_else(|| (400, "invalid_files_request".into()))?;
    let operation = input
        .get("operation")
        .and_then(Value::as_str)
        .unwrap_or_default();
    match operation {
        "list" => {
            if object.len() != 1 {
                return Err((400, "invalid_files_request".into()));
            }
            let mut transfers = list_transfers(exchange).map_err(|code| (502, code))?;
            transfers.sort_by(|a, b| b.created_at.cmp(&a.created_at));
            Ok(json!({"transfers":transfers}))
        }
        "import" => {
            if object.len() != 2 || !object.contains_key("transferId") {
                return Err((400, "invalid_files_request".into()));
            }
            let id = validate_transfer_id(
                input
                    .get("transferId")
                    .and_then(Value::as_str)
                    .unwrap_or_default(),
            )
            .map_err(|code| (400, code))?;
            let (transfer, path) = load_transfer(exchange, &id).map_err(|code| (404, code))?;
            let data = read_exchange_file(&path).map_err(|code| (502, code))?;
            if data.len() as u64 != transfer.size
                || format!("{:x}", Sha256::digest(&data)) != transfer.sha256
            {
                return Err((502, "invalid_file_transfer".into()));
            }
            Ok(json!({"transfer":transfer,"data":BASE64.encode(data)}))
        }
        "export" => {
            if object.len() != 3 || !object.contains_key("filename") || !object.contains_key("data")
            {
                return Err((400, "invalid_files_request".into()));
            }
            let filename = validate_filename(
                input
                    .get("filename")
                    .and_then(Value::as_str)
                    .unwrap_or_default(),
            )
            .map_err(|code| (400, code))?;
            let encoded = input
                .get("data")
                .and_then(Value::as_str)
                .ok_or_else(|| (400, "invalid_files_request".into()))?;
            let data = BASE64
                .decode(encoded)
                .map_err(|_| (400, "invalid_files_request".into()))?;
            if data.is_empty() || data.len() > 100 * 1024 * 1024 {
                return Err((400, "invalid_files_request".into()));
            }
            let sha = format!("{:x}", Sha256::digest(&data));
            let transfer =
                create_transfer(exchange, &filename, &data, &sha).map_err(|code| (502, code))?;
            Ok(json!({"transfer":transfer}))
        }
        "remove" => {
            if object.len() != 2 || !object.contains_key("transferId") {
                return Err((400, "invalid_files_request".into()));
            }
            let id = validate_transfer_id(
                input
                    .get("transferId")
                    .and_then(Value::as_str)
                    .unwrap_or_default(),
            )
            .map_err(|code| (400, code))?;
            let (_, data_path) = load_transfer(exchange, &id).map_err(|code| (404, code))?;
            fs::remove_file(data_path).map_err(|_| (502, "invalid_file_transfer".into()))?;
            fs::remove_file(transfer_metadata_path(exchange, &id))
                .map_err(|_| (502, "invalid_file_transfer".into()))?;
            Ok(json!({"removed":true,"transferId":id}))
        }
        _ => Err((400, "invalid_files_request".into())),
    }
}

fn create_transfer(
    exchange: &Path,
    filename: &str,
    data: &[u8],
    sha256: &str,
) -> Result<FileTransfer, String> {
    secure_directory(exchange)?;
    let transfer_id = format!("tr_{}", Uuid::new_v4().simple());
    let filename = write_named_transfer_file(exchange, filename, data)?;
    match register_transfer(exchange, &filename, data.len() as u64, sha256, transfer_id) {
        Ok(transfer) => Ok(transfer),
        Err(error) => {
            let _ = fs::remove_file(exchange.join(filename));
            Err(error)
        }
    }
}

fn register_transfer(
    exchange: &Path, filename: &str, size: u64, sha256: &str, transfer_id: String,
) -> Result<FileTransfer, String> {
    let transfer = FileTransfer {
        success: true,
        transfer_id: transfer_id.clone(),
        filename: filename.into(),
        size,
        sha256: sha256.into(),
        mime_type: transfer_mime_type(&filename).into(),
        created_at: std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs(),
        expires_at: std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs()
            + 24 * 60 * 60,
    };
    secure_directory(&transfer_metadata_directory(exchange))?;
    let metadata = serde_json::to_vec(&transfer).map_err(|_| "files_unavailable".to_string())?;
    if fs::write(transfer_metadata_path(exchange, &transfer_id), metadata).is_err() {
        return Err("files_unavailable".into());
    }
    Ok(transfer)
}

fn write_named_transfer_file(
    exchange: &Path,
    filename: &str,
    data: &[u8],
) -> Result<String, String> {
    let filename = validate_filename(filename)?;
    for index in 0..10_000 {
        let candidate = collision_filename(&filename, index)?;
        let path = exchange.join(&candidate);
        match fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&path)
        {
            Ok(mut file) => {
                if file.write_all(data).is_err() || file.sync_all().is_err() {
                    let _ = fs::remove_file(path);
                    return Err("files_unavailable".into());
                }
                return Ok(candidate);
            }
            Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(_) => return Err("files_unavailable".into()),
        }
    }
    Err("files_unavailable".into())
}

fn collision_filename(filename: &str, index: usize) -> Result<String, String> {
    let filename = validate_filename(filename)?;
    if index == 0 {
        return Ok(filename);
    }
    let path = Path::new(&filename);
    let stem = path
        .file_stem()
        .and_then(|value| value.to_str())
        .unwrap_or(&filename);
    let extension = path.extension().and_then(|value| value.to_str());
    let suffix = format!(" ({index})");
    let extension = extension
        .map(|value| format!(".{value}"))
        .unwrap_or_default();
    let max_stem_bytes = 120usize.saturating_sub(suffix.len() + extension.len());
    let mut end = stem.len().min(max_stem_bytes);
    while !stem.is_char_boundary(end) {
        end -= 1;
    }
    let stem = &stem[..end];
    if stem.is_empty() {
        return Err("invalid_browser_filename".into());
    }
    validate_filename(&format!("{stem}{suffix}{extension}"))
}

fn list_transfers(exchange: &Path) -> Result<Vec<FileTransfer>, String> {
    // Finder's "open exchange" preparation and remote listing may overlap.
    static DISCOVERY_LOCK: Mutex<()> = Mutex::new(());
    let _discovery = DISCOVERY_LOCK.lock().map_err(|_| "files_unavailable")?;
    secure_directory(exchange)?;
    let mut result = Vec::new();
    // Include expired records here: listing must not silently renew their TTL.
    let mut registered = std::collections::HashSet::new();
    for directory in [
        transfer_metadata_directory(exchange),
        exchange.to_path_buf(),
    ] {
        let Ok(entries) = fs::read_dir(directory) else {
            continue;
        };
        for entry in entries.flatten() {
            let name = entry.file_name().to_string_lossy().into_owned();
            if let Some(id) = name.strip_suffix(".json")
                && validate_transfer_id(id).is_ok()
                && !result
                    .iter()
                    .any(|transfer: &FileTransfer| transfer.transfer_id == id)
            {
                if let Ok(data) = read_exchange_file(&entry.path())
                    && data.len() <= 16 * 1024
                    && let Ok(transfer) = serde_json::from_slice::<FileTransfer>(&data)
                {
                    registered.insert(transfer.filename);
                }
                if let Ok((transfer, _)) = load_transfer(exchange, id) {
                    registered.insert(transfer.filename.clone());
                    result.push(transfer);
                }
            }
        }
    }
    // Discovery grants references, never uploads bytes. Only top-level ordinary
    // files inside the employee-selected exchange directory are eligible.
    let entries = fs::read_dir(exchange).map_err(|_| "files_unavailable")?;
    let mut budget = 256 * 1024 * 1024u64;
    for entry in entries.flatten() {
        let Some(name) = entry.file_name().to_str().map(str::to_owned) else { continue };
        if registered.contains(&name) || validate_filename(&name).is_err()
            || name.strip_suffix(".bin").or_else(|| name.strip_suffix(".json"))
                .is_some_and(|id| validate_transfer_id(id).is_ok())
            || [".crdownload", ".part", ".tmp", ".download"].iter().any(|suffix| name.to_ascii_lowercase().ends_with(suffix))
        { continue; }
        let Ok(meta) = fs::symlink_metadata(entry.path()) else { continue };
        if !meta.is_file() || meta.file_type().is_symlink() || meta.len() == 0
            || meta.len() > 100 * 1024 * 1024 || meta.len() > budget
            || !meta.modified().ok().and_then(|time| time.elapsed().ok())
                .is_some_and(|age| age >= Duration::from_secs(2))
        { continue; }
        budget -= meta.len();
        let Ok(data) = read_exchange_file(&entry.path()) else { continue };
        let transfer = register_transfer(exchange, &name, data.len() as u64,
            &format!("{:x}", Sha256::digest(&data)), format!("tr_{}", Uuid::new_v4().simple()))?;
        result.push(transfer);
    }
    Ok(result)
}

// Bound reads and reject replaced symlinks/reparse points, even after listing.
fn read_exchange_file(path: &Path) -> Result<Vec<u8>, String> {
    let mut options = fs::OpenOptions::new();
    options.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
    }
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        options.custom_flags(0x00200000);
    }
    let mut file = options.open(path).map_err(|_| "invalid_file_transfer")?;
    let before = file.metadata().map_err(|_| "invalid_file_transfer")?;
    if !before.is_file() || before.len() == 0 || before.len() > 100 * 1024 * 1024 {
        return Err("invalid_file_transfer".into());
    }
    #[cfg(windows)]
    {
        use std::os::windows::fs::MetadataExt;
        if before.file_attributes() & 0x402 != 0 { return Err("invalid_file_transfer".into()); }
    }
    let mut data = Vec::new();
    (&mut file).take(100 * 1024 * 1024 + 1).read_to_end(&mut data).map_err(|_| "invalid_file_transfer")?;
    let after = file.metadata().map_err(|_| "invalid_file_transfer")?;
    if data.len() as u64 != before.len() || after.len() != before.len()
        || after.modified().ok() != before.modified().ok()
    { return Err("invalid_file_transfer".into()); }
    Ok(data)
}

fn load_transfer(exchange: &Path, transfer_id: &str) -> Result<(FileTransfer, PathBuf), String> {
    let id = validate_transfer_id(transfer_id)?;
    let current_metadata_path = transfer_metadata_path(exchange, &id);
    let legacy_metadata_path = legacy_transfer_metadata_path(exchange, &id);
    let metadata_path = if current_metadata_path.is_file() {
        current_metadata_path.clone()
    } else {
        legacy_metadata_path.clone()
    };
    let metadata =
        fs::symlink_metadata(&metadata_path).map_err(|_| "file_transfer_not_found".to_string())?;
    if !metadata.is_file() || metadata.file_type().is_symlink() {
        return Err("invalid_file_transfer".into());
    }
    let mut transfer: FileTransfer = serde_json::from_slice(
        &fs::read(&metadata_path).map_err(|_| "invalid_file_transfer".to_string())?,
    )
    .map_err(|_| "invalid_file_transfer".to_string())?;
    if transfer.transfer_id != id
        || validate_filename(&transfer.filename).is_err()
        || transfer.size < 1
        || transfer.size > 100 * 1024 * 1024
        || transfer.expires_at
            <= std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap_or_default()
                .as_secs()
    {
        return Err("invalid_file_transfer".into());
    }
    let mut data_path = exchange.join(&transfer.filename);
    let legacy_data_path = legacy_transfer_data_path(exchange, &id);
    if metadata_path == legacy_metadata_path && legacy_data_path.is_file() {
        let data = fs::read(&legacy_data_path).map_err(|_| "invalid_file_transfer".to_string())?;
        if data.len() as u64 != transfer.size
            || format!("{:x}", Sha256::digest(&data)) != transfer.sha256
        {
            return Err("invalid_file_transfer".into());
        }
        let filename = write_named_transfer_file(exchange, &transfer.filename, &data)?;
        data_path = exchange.join(&filename);
        transfer.filename = filename;
        secure_directory(&transfer_metadata_directory(exchange))?;
        let encoded = serde_json::to_vec(&transfer).map_err(|_| "files_unavailable".to_string())?;
        if fs::write(&current_metadata_path, encoded).is_err() {
            let _ = fs::remove_file(&data_path);
            return Err("files_unavailable".into());
        }
        let _ = fs::remove_file(&legacy_data_path);
        let _ = fs::remove_file(&legacy_metadata_path);
    }
    let data_metadata =
        fs::symlink_metadata(&data_path).map_err(|_| "file_transfer_not_found".to_string())?;
    if !data_metadata.is_file()
        || data_metadata.file_type().is_symlink()
        || data_metadata.len() != transfer.size
    {
        return Err("invalid_file_transfer".into());
    }
    Ok((transfer, data_path))
}

fn validate_transfer_id(value: &str) -> Result<String, String> {
    if value.len() == 35
        && value.starts_with("tr_")
        && value[3..].bytes().all(|b| b.is_ascii_hexdigit())
    {
        Ok(value.into())
    } else {
        Err("invalid_file_transfer".into())
    }
}
fn legacy_transfer_data_path(exchange: &Path, id: &str) -> PathBuf {
    exchange.join(format!("{id}.bin"))
}
fn transfer_metadata_directory(exchange: &Path) -> PathBuf {
    exchange.join(".tugantry-transfers")
}
fn transfer_metadata_path(exchange: &Path, id: &str) -> PathBuf {
    transfer_metadata_directory(exchange).join(format!("{id}.json"))
}
fn legacy_transfer_metadata_path(exchange: &Path, id: &str) -> PathBuf {
    exchange.join(format!("{id}.json"))
}
fn transfer_mime_type(filename: &str) -> &'static str {
    match Path::new(filename)
        .extension()
        .and_then(|value| value.to_str())
        .unwrap_or("")
        .to_ascii_lowercase()
        .as_str()
    {
        "csv" => "text/csv",
        "json" => "application/json",
        "pdf" => "application/pdf",
        "png" => "image/png",
        "jpg" | "jpeg" => "image/jpeg",
        "xlsx" => "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
        "docx" => "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        "mp4" => "video/mp4",
        _ => "application/octet-stream",
    }
}

impl BrowserAdapter {
    pub fn new(
        agent_browser: PathBuf,
        home: PathBuf,
        profile: PathBuf,
        diagnostics: Arc<Diagnostics>,
    ) -> Self {
        let browser_files = profile.parent().unwrap_or(&profile).join("browser-files");
        #[cfg(unix)]
        let socket = PathBuf::from(format!("/tmp/tugantry-browser-{}", unsafe {
            libc::getuid()
        }));
        #[cfg(windows)]
        let socket = browser_files.join("browser-session");
        Self {
            agent_browser,
            home,
            profile,
            exchange: browser_files.join("exchange"),
            artifacts: browser_files.join("artifacts"),
            diagnostics,
            socket,
            server: None,
        }
    }

    pub fn start(&mut self, token: String) -> Result<(), String> {
        self.stop(false);
        for path in [&self.profile, &self.exchange, &self.artifacts, &self.socket] {
            secure_directory(path)?;
        }
        let listener = TcpListener::bind(("127.0.0.1", 24871))
            .map_err(|_| "browser_unavailable".to_string())?;
        let stop = Arc::new(AtomicBool::new(false));
        let worker_stop = stop.clone();
        let pending = Arc::new(AtomicUsize::new(0));
        let command_lock = Arc::new(Mutex::new(()));
        let diagnostics = self.diagnostics.clone();
        let context = Arc::new(BrowserContext {
            agent_browser: self.agent_browser.clone(),
            home: self.home.clone(),
            profile: self.profile.clone(),
            exchange: self.exchange.clone(),
            artifacts: self.artifacts.clone(),
            socket: self.socket.clone(),
        });
        let handle = thread::spawn(move || {
            for stream in listener.incoming() {
                if worker_stop.load(Ordering::SeqCst) {
                    break;
                }
                let Ok(mut stream) = stream else { continue };
                if pending.fetch_add(1, Ordering::SeqCst) >= MAX_QUEUED_COMMANDS {
                    pending.fetch_sub(1, Ordering::SeqCst);
                    write_json(&mut stream, 429, &json!({"error":"browser_busy"}));
                    continue;
                }
                let token = token.clone();
                let pending = pending.clone();
                let command_lock = command_lock.clone();
                let diagnostics = diagnostics.clone();
                let context = context.clone();
                thread::spawn(move || {
                    let started = Instant::now();
                    let response =
                        handle_browser_request(&mut stream, &token, &context, &command_lock);
                    match response {
                        Ok(value) => write_json(&mut stream, 200, &success_envelope(value)),
                        Err((status, code)) => {
                            if status >= 409 {
                                diagnostics.record(Event::BrowserRequestFailed {
                                    status,
                                    elapsed_ms: started.elapsed().as_millis() as u64,
                                });
                            }
                            write_json(&mut stream, status, &json!({"error":code}))
                        }
                    }
                    pending.fetch_sub(1, Ordering::SeqCst);
                });
            }
        });
        self.server = Some(LocalServer {
            stop,
            thread: Some(handle),
            port: 24871,
        });
        Ok(())
    }

    pub fn stop(&mut self, close_browser: bool) {
        if let Some(server) = self.server.take() {
            server.stop();
        }
        if close_browser {
            let context = BrowserContext {
                agent_browser: self.agent_browser.clone(),
                home: self.home.clone(),
                profile: self.profile.clone(),
                exchange: self.exchange.clone(),
                artifacts: self.artifacts.clone(),
                socket: self.socket.clone(),
            };
            let _ = context.run(&["close".into()]);
        }
    }
}

fn success_envelope(result: Value) -> Value {
    json!({"ok":true,"result":result})
}

struct BrowserContext {
    agent_browser: PathBuf,
    home: PathBuf,
    profile: PathBuf,
    exchange: PathBuf,
    artifacts: PathBuf,
    socket: PathBuf,
}

impl BrowserContext {
    fn run(&self, command: &[String]) -> Result<Value, String> {
        let (_, chrome) =
            chrome_installation(&self.home)?.ok_or_else(|| "browser_not_installed".to_string())?;
        let mut args = vec![
            "--session".into(),
            "tugantry-local-browser".into(),
            "--namespace".into(),
            "tugantry-connector".into(),
            "--profile".into(),
            self.profile.to_string_lossy().into_owned(),
            "--executable-path".into(),
            chrome.to_string_lossy().into_owned(),
            "--headed".into(),
            "--json".into(),
        ];
        args.extend_from_slice(command);
        let mut env = install_environment(&self.home);
        env.insert("AGENT_BROWSER_IDLE_TIMEOUT_MS".into(), "0".into());
        env.insert(
            "AGENT_BROWSER_SOCKET_DIR".into(),
            self.socket.to_string_lossy().into_owned(),
        );
        let output = run_command(
            &self.agent_browser,
            &args,
            &env,
            Duration::from_secs(35),
            OUTPUT_LIMIT,
        )
        .map_err(|code| -> String {
            match code.as_str() {
                "timeout" => "browser_timeout".into(),
                "spawn_failed" => "browser_launch_failed".into(),
                _ => "browser_command_failed".into(),
            }
        })?;
        parse_browser_output(&output)
    }
}

// agent-browser --json reports failures on stdout, including when exit status is 0.
// Return fixed classifications only: upstream errors can contain selectors, page text or paths.
fn parse_browser_output(output: &CommandOutput) -> Result<Value, String> {
    if output.stdout_overflow {
        return Err("browser_output_too_large".into());
    }
    let parsed = serde_json::from_str::<Value>(&output.stdout);
    if let Ok(value) = &parsed
        && value["success"] == false
    {
        return Err(classify_browser_error(value["error"].as_str().unwrap_or_default()).into());
    }
    if output.code != 0 {
        return Err(classify_browser_error(&output.stderr).into());
    }
    let value = parsed.map_err(|_| "invalid_browser_response".to_string())?;
    if value["success"] != true {
        return Err("invalid_browser_response".into());
    }
    Ok(value)
}

fn classify_browser_error(error: &str) -> &'static str {
    let lower = error.trim().to_lowercase();
    // Locator misses echo arbitrary selector text. Check their anchored prefix first.
    if lower.starts_with("element not found")
        || lower.starts_with("no element found")
        || lower.starts_with("no element at index")
        || lower.starts_with("unknown ref")
    {
        "browser_element_not_found"
    } else if lower.starts_with("element matched multiple results")
        || lower.starts_with("strict mode violation")
    {
        "browser_element_ambiguous"
    } else if lower.starts_with("element exists but is not visible")
        || lower.starts_with("element is not visible")
    {
        "browser_element_not_visible"
    } else if lower.starts_with("another element is covering")
        || (lower.starts_with("element '")
            && lower.contains("' is covered by <")
            && lower.ends_with("> at its click point, so the input would land on that element instead. dismiss or interact with the covering element first (it is often a dialog, banner, or sticky header)."))
    {
        "browser_element_covered"
    } else if lower.starts_with("invalid selector") || lower.starts_with("syntaxerror:") {
        "browser_selector_invalid"
    } else if lower.starts_with("operation timed out") || lower.starts_with("timeout") {
        "browser_timeout"
    } else if lower.starts_with("chrome not found") || lower.starts_with("browser not installed") {
        "browser_not_installed"
    } else if lower.starts_with("target closed")
        || lower.starts_with("target page, context or browser has been closed")
    {
        "browser_target_closed"
    } else if lower.starts_with("daemon failed to start") || lower.starts_with("failed to launch") {
        "browser_launch_failed"
    } else {
        "browser_command_failed"
    }
}

fn handle_browser_request(
    stream: &mut TcpStream,
    token: &str,
    context: &BrowserContext,
    command_lock: &Mutex<()>,
) -> Result<Value, (u16, String)> {
    let request = read_http_request(stream).map_err(|code| (400, code))?;
    if !bearer(&request.headers)
        .map(|value| constant_time_eq(value.as_bytes(), token.as_bytes()))
        .unwrap_or(false)
    {
        return Err((401, "unauthorized".into()));
    }
    if request.method != "POST" || request.path != "/v1/browser" {
        return Err((404, "not_found".into()));
    }
    let input: Value = serde_json::from_slice(&request.body)
        .map_err(|_| (400, "invalid_browser_request".into()))?;
    let command = validate_browser_request(&input).map_err(|code| (400, code))?;
    let _guard = command_lock
        .lock()
        .map_err(|_| (503, "browser_unavailable".into()))?;
    execute_browser_command(context, &input, &command)
        .map_err(|code| (if code == "browser_busy" { 429 } else { 502 }, code))
}

fn execute_browser_command(
    context: &BrowserContext,
    input: &Value,
    command: &[String],
) -> Result<Value, String> {
    let operation = input["operation"].as_str().unwrap_or_default();
    if operation == "upload" {
        let files = input["files"]
            .as_array()
            .ok_or_else(|| "invalid_browser_upload".to_string())?;
        let mut paths = Vec::new();
        for file in files {
            let transfer_id = validate_transfer_id(file.as_str().unwrap_or_default())?;
            let (transfer, path) = load_transfer(&context.exchange, &transfer_id)?;
            let metadata =
                fs::symlink_metadata(&path).map_err(|_| "invalid_browser_upload".to_string())?;
            if metadata.file_type().is_symlink() || metadata.len() != transfer.size {
                return Err("invalid_browser_upload".into());
            }
            paths.push(path.to_string_lossy().into_owned());
        }
        let mut args = vec!["upload".into(), input["selector"].as_str().unwrap().into()];
        args.extend(paths);
        context.run(&args)?;
        return Ok(json!({"success":true,"files":files}));
    }
    if operation == "download" {
        let name = validate_filename(input["filename"].as_str().unwrap_or_default())?;
        let temporary = context
            .exchange
            .join(format!(".download-{}", Uuid::new_v4()));
        if let Ok(metadata) = fs::symlink_metadata(&temporary)
            && (!metadata.is_file() || metadata.file_type().is_symlink())
        {
            return Err("invalid_browser_download".into());
        }
        context.run(&[
            "download".into(),
            input["selector"].as_str().unwrap().into(),
            temporary.to_string_lossy().into_owned(),
        ])?;
        let metadata =
            fs::symlink_metadata(&temporary).map_err(|_| "invalid_browser_download".to_string())?;
        if !metadata.is_file()
            || metadata.file_type().is_symlink()
            || metadata.len() < 1
            || metadata.len() > 100 * 1024 * 1024
        {
            return Err("invalid_browser_download".into());
        }
        let data = fs::read(&temporary).map_err(|_| "invalid_browser_download".to_string())?;
        let sha = format!("{:x}", Sha256::digest(&data));
        let transfer = create_transfer(&context.exchange, &name, &data, &sha)?;
        let _ = fs::remove_file(&temporary);
        return Ok(
            serde_json::to_value(transfer).map_err(|_| "invalid_browser_download".to_string())?
        );
    }
    if operation == "screenshot" {
        let path = context.artifacts.join(format!("{}.png", Uuid::new_v4()));
        let mut args = vec!["screenshot".into(), path.to_string_lossy().into_owned()];
        if input["full"].as_bool() == Some(true) {
            args.push("--full".into());
        }
        if input["annotate"].as_bool() == Some(true) {
            args.push("--annotate".into());
        }
        context.run(&args)?;
        let data = fs::read(&path).map_err(|_| "browser_result_too_large".to_string())?;
        let _ = fs::remove_file(&path);
        if data.is_empty() || data.len() > 7 * 1024 * 1024 {
            return Err("browser_result_too_large".into());
        }
        return Ok(
            json!({"mimeType":"image/png","filename":"local-browser-screenshot.png","data":BASE64.encode(data)}),
        );
    }
    if operation == "cookies_metadata" {
        return Ok(redact_cookie_values(context.run(command)?));
    }
    if operation == "cookies_clear" {
        context.run(command)?;
        return Ok(json!({"cleared":true}));
    }
    if operation == "devtools" {
        context.run(command)?;
        return Ok(json!({"opened":true}));
    }
    context.run(command)
}

fn validate_browser_request(input: &Value) -> Result<Vec<String>, String> {
    let object = input
        .as_object()
        .ok_or_else(|| "invalid_browser_request".to_string())?;
    let operation = object
        .get("operation")
        .and_then(Value::as_str)
        .ok_or_else(|| "invalid_browser_request".to_string())?;
    let exact = |keys: &[&str]| -> Result<(), String> {
        if object.len() != keys.len() || !keys.iter().all(|key| object.contains_key(*key)) {
            Err("invalid_browser_request".into())
        } else {
            Ok(())
        }
    };
    let selector = || validate_text_field(object.get("selector"), 512, "invalid_browser_selector");
    match operation {
        "open" => {
            exact(&["operation", "url"])?;
            Ok(vec!["open".into(), validate_url(object.get("url"))?])
        }
        "snapshot" | "read" => {
            exact(&["operation"])?;
            Ok(vec![operation.into()])
        }
        "get_url" => {
            exact(&["operation"])?;
            Ok(vec!["get".into(), "url".into()])
        }
        "get_title" => {
            exact(&["operation"])?;
            Ok(vec!["get".into(), "title".into()])
        }
        "tabs" => {
            exact(&["operation"])?;
            Ok(vec!["tab".into(), "list".into()])
        }
        "select_tab" => {
            exact(&["operation", "tab"])?;
            let tab = validate_text_field(object.get("tab"), 5, "invalid_browser_tab")?;
            if !tab.starts_with('t') || !tab[1..].bytes().all(|b| b.is_ascii_digit()) {
                return Err("invalid_browser_tab".into());
            }
            Ok(vec!["tab".into(), tab])
        }
        "click" | "dblclick" | "hover" | "focus" | "check" | "uncheck" => {
            exact(&["operation", "selector"])?;
            Ok(vec![operation.into(), selector()?])
        }
        "fill" | "type" => {
            exact(&["operation", "selector", "text"])?;
            Ok(vec![
                operation.into(),
                selector()?,
                validate_text_field(object.get("text"), 16 * 1024, "invalid_browser_text")?,
            ])
        }
        "press" => {
            exact(&["operation", "key"])?;
            let key = validate_text_field(object.get("key"), 64, "invalid_browser_key")?;
            if !key
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"+_-".contains(&b))
            {
                return Err("invalid_browser_key".into());
            }
            Ok(vec!["press".into(), key])
        }
        "select" => {
            exact(&["operation", "selector", "values"])?;
            let mut result = vec!["select".into(), selector()?];
            result.extend(validate_string_list(
                object.get("values"),
                20,
                256,
                "invalid_browser_values",
            )?);
            Ok(result)
        }
        "scroll" => {
            exact(&["operation", "direction", "pixels"])?;
            let direction = object
                .get("direction")
                .and_then(Value::as_str)
                .filter(|v| matches!(*v, "up" | "down" | "left" | "right"))
                .ok_or_else(|| "invalid_browser_scroll".to_string())?;
            let pixels = object
                .get("pixels")
                .and_then(Value::as_u64)
                .filter(|v| *v >= 1 && *v <= 10000)
                .ok_or_else(|| "invalid_browser_scroll".to_string())?;
            Ok(vec!["scroll".into(), direction.into(), pixels.to_string()])
        }
        "upload" => {
            exact(&["operation", "selector", "files"])?;
            validate_string_list(object.get("files"), 4, 120, "invalid_browser_upload")?
                .iter()
                .try_for_each(|id| validate_transfer_id(id).map(|_| ()))?;
            Ok(vec![])
        }
        "download" => {
            exact(&["operation", "selector", "filename"])?;
            selector()?;
            validate_filename(
                object
                    .get("filename")
                    .and_then(Value::as_str)
                    .unwrap_or_default(),
            )?;
            Ok(vec![])
        }
        "screenshot" => {
            exact(&["operation", "full", "annotate"])?;
            if !object.get("full").is_some_and(Value::is_boolean)
                || !object.get("annotate").is_some_and(Value::is_boolean)
            {
                return Err("invalid_browser_screenshot".into());
            }
            Ok(vec![])
        }
        "cookies_metadata" => {
            exact(&["operation"])?;
            Ok(vec!["cookies".into()])
        }
        "cookies_clear" => {
            exact(&["operation"])?;
            Ok(vec!["cookies".into(), "clear".into()])
        }
        "devtools" => {
            exact(&["operation"])?;
            Ok(vec!["inspect".into()])
        }
        "dom_get" => {
            exact(&["operation", "selector", "property"])?;
            let property = object
                .get("property")
                .and_then(Value::as_str)
                .filter(|v| matches!(*v, "text" | "html" | "value" | "href" | "visible_text"))
                .ok_or_else(|| "invalid_browser_property".to_string())?;
            Ok(if property == "href" {
                vec!["get".into(), "attr".into(), selector()?, "href".into()]
            } else {
                vec!["get".into(), if property == "visible_text" { "visible-text" } else { property }.into(), selector()?]
            })
        }
        _ => Err("invalid_browser_request".into()),
    }
}

fn validate_text_field(value: Option<&Value>, max: usize, code: &str) -> Result<String, String> {
    let value = value
        .and_then(Value::as_str)
        .ok_or_else(|| code.to_string())?;
    if value.is_empty()
        || value.len() > max
        || value
            .chars()
            .any(|c| c == '\0' || (c.is_control() && c != '\n' && c != '\t'))
    {
        Err(code.into())
    } else {
        Ok(value.into())
    }
}
fn validate_string_list(
    value: Option<&Value>,
    max_items: usize,
    max_len: usize,
    code: &str,
) -> Result<Vec<String>, String> {
    let values = value
        .and_then(Value::as_array)
        .ok_or_else(|| code.to_string())?;
    if values.is_empty() || values.len() > max_items {
        return Err(code.into());
    }
    values
        .iter()
        .map(|v| validate_text_field(Some(v), max_len, code))
        .collect()
}
fn validate_filename(value: &str) -> Result<String, String> {
    validate_filename_length(value, 120)
}

fn validate_exchange_filename(value: &str) -> Result<String, String> {
    validate_filename_length(value, 255)
}

fn exchange_snapshot_filename(value: &str) -> Result<String, String> {
    validate_exchange_filename(value)?;
    if value.len() <= 120 {
        return Ok(value.into());
    }
    let path = Path::new(value);
    let extension = path.extension().and_then(|v| v.to_str())
        .map(|v| format!(".{v}")).unwrap_or_default();
    let stem = path.file_stem().and_then(|v| v.to_str()).ok_or("invalid_browser_filename")?;
    let mut end = stem.len().min(120usize.saturating_sub(extension.len()));
    while !stem.is_char_boundary(end) { end -= 1; }
    validate_filename(&format!("{}{}", &stem[..end], extension))
}

fn validate_filename_length(value: &str, max_bytes: usize) -> Result<String, String> {
    if value.is_empty()
        || value.starts_with('.')
        || value.len() > max_bytes
        || value.contains(['/', '\\'])
        || Path::new(value).file_name().and_then(|v| v.to_str()) != Some(value)
        || value
            .chars()
            .any(|c| matches!(c, ':' | '<' | '>' | '"' | '|' | '?' | '*'))
        || value.ends_with(['.', ' '])
        || windows_device_name(value)
        || value.chars().any(char::is_control)
    {
        Err("invalid_browser_filename".into())
    } else {
        Ok(value.into())
    }
}
fn windows_device_name(value: &str) -> bool {
    let stem = value.split('.').next().unwrap_or("").to_ascii_uppercase();
    matches!(
        stem.as_str(),
        "CON" | "PRN" | "AUX" | "NUL" | "CONIN$" | "CONOUT$"
    ) || ["COM", "LPT"].iter().any(|prefix| {
        stem.strip_prefix(prefix).is_some_and(|n| {
            matches!(
                n,
                "1" | "2" | "3" | "4" | "5" | "6" | "7" | "8" | "9" | "¹" | "²" | "³"
            )
        })
    })
}
fn validate_url(value: Option<&Value>) -> Result<String, String> {
    let raw = value
        .and_then(Value::as_str)
        .filter(|v| v.len() <= 2048)
        .ok_or_else(|| "invalid_browser_url".to_string())?;
    let parsed = Url::parse(raw).map_err(|_| "invalid_browser_url".to_string())?;
    if !matches!(parsed.scheme(), "http" | "https")
        || !parsed.username().is_empty()
        || parsed.password().is_some()
        || parsed.host_str().is_none_or(local_only_host)
    {
        Err("invalid_browser_url".into())
    } else {
        Ok(parsed.to_string())
    }
}
fn local_only_host(host: &str) -> bool {
    let lower = host.to_lowercase();
    if lower == "localhost" || lower.ends_with(".localhost") || lower == "0.0.0.0" {
        return true;
    }
    match lower.parse::<IpAddr>() {
        Ok(IpAddr::V4(ip)) => ip.is_loopback() || ip.is_link_local(),
        Ok(IpAddr::V6(ip)) => ip.is_loopback() || ip.is_unicast_link_local(),
        Err(_) => false,
    }
}
fn redact_cookie_values(value: Value) -> Value {
    match value {
        Value::Array(items) => Value::Array(items.into_iter().map(redact_cookie_values).collect()),
        Value::Object(items) => Value::Object(
            items
                .into_iter()
                .filter(|(key, _)| {
                    !matches!(
                        key.to_lowercase().as_str(),
                        "value" | "cookie" | "authorization" | "token"
                    )
                })
                .map(|(key, value)| (key, redact_cookie_values(value)))
                .collect(),
        ),
        other => other,
    }
}

fn chrome_installation(home: &Path) -> Result<Option<(String, PathBuf)>, String> {
    let root = home.join(".agent-browser/browsers");
    let entries = match fs::read_dir(&root) {
        Ok(entries) => entries,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(_) => return Err("browser_unavailable".into()),
    };
    let mut candidates = Vec::new();
    for entry in entries.flatten() {
        let name = entry.file_name().to_string_lossy().into_owned();
        if let Some(version) = name.strip_prefix("chrome-").filter(|v| {
            v.split('.')
                .all(|part| !part.is_empty() && part.bytes().all(|b| b.is_ascii_digit()))
        }) {
            candidates.push((version.to_string(), entry.path()));
        }
    }
    candidates.sort_by(|a, b| version_parts(&b.0).cmp(&version_parts(&a.0)));
    for (version, path) in candidates {
        let executable = path.join(if cfg!(windows) {
            "chrome.exe"
        } else {
            "Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing"
        });
        if executable.is_file() {
            return Ok(Some((version, executable)));
        }
        #[cfg(windows)]
        {
            let nested = path.join("chrome-win64/chrome.exe");
            if nested.is_file() {
                return Ok(Some((version, nested)));
            }
        }
    }
    Ok(None)
}
fn version_parts(value: &str) -> Vec<u64> {
    value.split('.').map(|v| v.parse().unwrap_or(0)).collect()
}
fn install_environment(home: &Path) -> HashMap<String, String> {
    let mut env = crate::platform::environment(home);
    for name in [
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "NO_PROXY",
        "http_proxy",
        "https_proxy",
        "no_proxy",
    ] {
        if let Ok(value) = std::env::var(name) {
            env.insert(name.into(), value);
        }
    }
    env
}

struct CommandOutput {
    code: i32,
    stdout: String,
    stderr: String,
    stdout_overflow: bool,
}
fn run_command(
    binary: &Path,
    args: &[String],
    env: &HashMap<String, String>,
    timeout: Duration,
    limit: usize,
) -> Result<CommandOutput, String> {
    let mut child = crate::platform::command(binary)
        .args(args)
        .env_clear()
        .envs(env)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| "spawn_failed".to_string())?;
    let stdout = child.stdout.take();
    let stderr = child.stderr.take();
    let out = thread::spawn(move || read_limited(stdout, limit));
    let err = thread::spawn(move || read_limited(stderr, limit));
    let started = Instant::now();
    let status = loop {
        if let Some(status) = child.try_wait().map_err(|_| "process_failed".to_string())? {
            break status;
        }
        if started.elapsed() > timeout {
            let _ = child.kill();
            let _ = child.wait();
            return Err("timeout".into());
        }
        thread::sleep(Duration::from_millis(50));
    };
    let mut stdout = out.join().unwrap_or_default();
    let mut stderr = err.join().unwrap_or_default();
    let stdout_overflow = stdout.len() > limit;
    stdout.truncate(limit);
    stderr.truncate(limit);
    Ok(CommandOutput {
        code: status.code().unwrap_or(-1),
        stdout: String::from_utf8_lossy(&stdout).into_owned(),
        stderr: String::from_utf8_lossy(&stderr).into_owned(),
        stdout_overflow,
    })
}
fn read_limited<R: Read>(reader: Option<R>, limit: usize) -> Vec<u8> {
    let mut output = Vec::new();
    if let Some(reader) = reader {
        let _ = reader.take(limit as u64 + 1).read_to_end(&mut output);
        // Detect overflow in bytes before lossy UTF-8 decoding. run_command still
        // returns at most limit bytes, including for the browser installer.
    }
    output
}

struct HttpRequest {
    method: String,
    path: String,
    headers: HashMap<String, String>,
    body: Vec<u8>,
}
fn read_http_request(stream: &mut TcpStream) -> Result<HttpRequest, String> {
    stream.set_read_timeout(Some(Duration::from_secs(5))).ok();
    let mut data = Vec::new();
    let mut buf = [0u8; 4096];
    let header_end = loop {
        let count = stream
            .read(&mut buf)
            .map_err(|_| "invalid_browser_request".to_string())?;
        if count == 0 {
            return Err("invalid_browser_request".into());
        }
        data.extend_from_slice(&buf[..count]);
        if data.len() > REQUEST_LIMIT {
            return Err("invalid_browser_request".into());
        }
        if let Some(pos) = data.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos + 4;
        }
    };
    let header = String::from_utf8(data[..header_end].to_vec())
        .map_err(|_| "invalid_browser_request".to_string())?;
    let mut lines = header.split("\r\n");
    let request_line = lines
        .next()
        .ok_or_else(|| "invalid_browser_request".to_string())?;
    let mut parts = request_line.split_whitespace();
    let method = parts.next().unwrap_or("").into();
    let path = parts.next().unwrap_or("").into();
    let mut headers: HashMap<String, String> = HashMap::new();
    for line in lines.filter(|v| !v.is_empty()) {
        if let Some((name, value)) = line.split_once(':') {
            headers.insert(name.trim().to_lowercase(), value.trim().into());
        }
    }
    let content_length = headers
        .get("content-length")
        .and_then(|v| v.parse::<usize>().ok())
        .unwrap_or(0);
    if content_length > REQUEST_LIMIT - header_end {
        return Err("invalid_browser_request".into());
    }
    while data.len() < header_end + content_length {
        let count = stream
            .read(&mut buf)
            .map_err(|_| "invalid_browser_request".to_string())?;
        if count == 0 {
            break;
        }
        data.extend_from_slice(&buf[..count]);
    }
    if data.len() != header_end + content_length {
        return Err("invalid_browser_request".into());
    }
    Ok(HttpRequest {
        method,
        path,
        headers,
        body: data[header_end..].to_vec(),
    })
}
fn bearer(headers: &HashMap<String, String>) -> Option<&str> {
    headers
        .get("authorization")?
        .strip_prefix("Bearer ")
        .or_else(|| headers.get("authorization")?.strip_prefix("bearer "))
}
fn constant_time_eq(left: &[u8], right: &[u8]) -> bool {
    left.len() == right.len() && bool::from(left.ct_eq(right))
}
fn write_json(stream: &mut TcpStream, status: u16, value: &Value) {
    let body = value.to_string();
    let reason = match status {
        200 => "OK",
        400 => "Bad Request",
        401 => "Unauthorized",
        404 => "Not Found",
        429 => "Too Many Requests",
        _ => "Bad Gateway",
    };
    let response = format!(
        "HTTP/1.1 {status} {reason}\r\nContent-Type: application/json\r\nCache-Control: no-store\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{body}",
        body.len()
    );
    let _ = stream.write_all(response.as_bytes());
}
pub(crate) fn secure_directory(path: &Path) -> Result<(), String> {
    fs::create_dir_all(path).map_err(|_| "browser_unavailable".to_string())?;
    let metadata = fs::symlink_metadata(path).map_err(|_| "browser_unavailable".to_string())?;
    if !metadata.is_dir() || metadata.file_type().is_symlink() {
        return Err("browser_unavailable".into());
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(path, fs::Permissions::from_mode(0o700))
            .map_err(|_| "browser_unavailable".to_string())?;
    }
    #[cfg(windows)]
    crate::platform::restrict_directory(path)?;
    Ok(())
}
fn redact_urls(value: &str) -> String {
    regex::Regex::new(r"https?://\S+")
        .unwrap()
        .replace_all(value, "[下载地址]")
        .into_owned()
}

#[cfg(test)]
mod tests {
    #[test]
    fn browser_failures_use_json_stdout_and_never_echo_page_data() {
        for code in [0, 1] {
            let output = CommandOutput {
                code,
                stdout: json!({"success":false,"error":"Element not found: #timeout-secret"}).to_string(),
                stderr: "browser not something unrelated".into(),
                stdout_overflow: false,
            };
            assert_eq!(parse_browser_output(&output).unwrap_err(), "browser_element_not_found");
        }
        let output = CommandOutput { code: 1, stdout: "".into(), stderr: "secret https://private/?token=value".into(), stdout_overflow: false };
        assert_eq!(parse_browser_output(&output).unwrap_err(), "browser_command_failed");
        assert_eq!(classify_browser_error("Operation timed out. The page may still be loading or the element may not exist."), "browser_timeout");
    }

    #[test]
    fn browser_error_classification_uses_known_prefixes_only() {
        for (message, expected) in [
            ("Unknown ref: @e1", "browser_element_not_found"),
            ("Element matched multiple results. Use a more specific selector.", "browser_element_ambiguous"),
            ("Element exists but is not visible", "browser_element_not_visible"),
            ("Another element is covering the target", "browser_element_covered"),
            ("Invalid selector: [", "browser_selector_invalid"),
            ("SyntaxError: invalid selector", "browser_selector_invalid"),
            ("Operation timed out", "browser_timeout"),
            ("Chrome not found", "browser_not_installed"),
            ("Target page, context or browser has been closed", "browser_target_closed"),
            ("Failed to launch browser", "browser_launch_failed"),
            ("Unexpected error mentioning timeout and browser not installed", "browser_command_failed"),
        ] {
            assert_eq!(classify_browser_error(message), expected);
        }
    }

    #[test]
    fn patched_cdp_failures_are_classified_and_valid_empty_text_is_preserved() {
        for (error, expected) in [
            ("SyntaxError: browser evaluation failed", "browser_selector_invalid"),
            ("Browser evaluation failed", "browser_command_failed"),
        ] {
            let output = CommandOutput { code: 1, stdout: json!({"success":false,"error":error}).to_string(), stderr: String::new(), stdout_overflow: false };
            assert_eq!(parse_browser_output(&output).unwrap_err(), expected);
        }
        let output = CommandOutput { code: 0, stdout: json!({"success":true,"data":{"text":""}}).to_string(), stderr: String::new(), stdout_overflow: false };
        assert_eq!(parse_browser_output(&output).unwrap()["data"]["text"], "");
    }

    #[test]
    fn native_stale_and_covered_errors_keep_safe_classification() {
        let covered = "Element '@e1' is covered by <div.synthetic-private-page inside div#synthetic-comments> at its click point, so the input would land on that element instead. Dismiss or interact with the covering element first (it is often a dialog, banner, or sticky header).";
        for (message, expected) in [
            (covered, "browser_element_covered"),
            ("Element not found: stale reference; take a new snapshot", "browser_element_not_found"),
            ("Element is not visible", "browser_element_not_visible"),
            ("Element '@e1' is covered by <incomplete>", "browser_command_failed"),
            ("Unexpected error: Element '@e1' is covered by <private>", "browser_command_failed"),
        ] {
            for code in [0, 1] {
                let output = CommandOutput { code, stdout: json!({"success":false,"error":message}).to_string(), stderr: String::new(), stdout_overflow: false };
                assert_eq!(parse_browser_output(&output).unwrap_err(), expected);
            }
        }
        assert_eq!(classify_browser_error(&format!("Element not found: {covered}")), "browser_element_not_found");
    }

    #[test]
    fn oversized_browser_json_is_reported_as_overflow_not_unavailable() {
        let full = json!({"success":true,"data":{"html":"x".repeat(OUTPUT_LIMIT)}}).to_string();
        let captured = read_limited(Some(std::io::Cursor::new(full.as_bytes())), OUTPUT_LIMIT);
        assert_eq!(captured.len(), OUTPUT_LIMIT + 1);
        let output = CommandOutput { code: 0, stdout: String::from_utf8(captured[..OUTPUT_LIMIT].to_vec()).unwrap(), stderr: "".into(), stdout_overflow: true };
        assert_eq!(parse_browser_output(&output).unwrap_err(), "browser_output_too_large");
        let malformed = CommandOutput { code: 0, stdout: "{broken".into(), stderr: "".into(), stdout_overflow: false };
        assert_eq!(parse_browser_output(&malformed).unwrap_err(), "invalid_browser_response");
    }

    #[test]
    fn browser_json_limit_counts_raw_bytes_and_accepts_exactly_64_kib() {
        let overhead = json!({"success":true,"data":{"html":""}}).to_string().len();
        for bytes in [OUTPUT_LIMIT - 1, OUTPUT_LIMIT, OUTPUT_LIMIT + 1] {
            let full = json!({"success":true,"data":{"html":"x".repeat(bytes - overhead)}}).to_string();
            assert_eq!(full.len(), bytes);
            let mut captured = read_limited(Some(std::io::Cursor::new(full.as_bytes())), OUTPUT_LIMIT);
            let stdout_overflow = captured.len() > OUTPUT_LIMIT;
            captured.truncate(OUTPUT_LIMIT);
            let output = CommandOutput { code: 0, stdout: String::from_utf8(captured).unwrap(), stderr: String::new(), stdout_overflow };
            if bytes <= OUTPUT_LIMIT {
                assert_eq!(parse_browser_output(&output).unwrap()["data"]["html"], "x".repeat(bytes - overhead));
            } else {
                assert_eq!(parse_browser_output(&output).unwrap_err(), "browser_output_too_large");
            }
        }
    }

    #[cfg(unix)]
    #[test]
    fn process_capture_keeps_existing_output_bound_and_reports_overflow() {
        for bytes in [OUTPUT_LIMIT, OUTPUT_LIMIT + 1] {
            let output = run_command(
                Path::new("/bin/sh"),
                &["-c".into(), format!("printf '%{bytes}s' x")],
                &HashMap::new(), Duration::from_secs(2), OUTPUT_LIMIT,
            ).unwrap();
            assert_eq!(output.code, 0);
            assert_eq!(output.stdout.len(), OUTPUT_LIMIT);
            assert_eq!(output.stdout_overflow, bytes > OUTPUT_LIMIT);
        }
    }

    #[test]
    fn visible_dom_read_is_fixed_and_old_properties_keep_their_arguments() {
        let command = |property: &str| validate_browser_request(&json!({"operation":"dom_get", "selector":"@e3", "property":property}));
        assert_eq!(command("visible_text").unwrap(), vec!["get", "visible-text", "@e3"]);
        for property in ["text", "html", "value"] {
            assert_eq!(command(property).unwrap(), vec!["get", property, "@e3"]);
        }
        assert_eq!(command("href").unwrap(), vec!["get", "attr", "@e3", "href"]);
        for property in ["visible-text", "evaluate", "innerText", "document.cookie"] {
            assert_eq!(command(property).unwrap_err(), "invalid_browser_property");
        }
        assert!(validate_browser_request(&json!({"operation":"dom_get", "selector":"body", "property":"visible_text", "script":"private"})).is_err());
    }

    #[test]
    fn browser_snapshot_preserves_existing_arguments_and_result() {
        assert_eq!(validate_browser_request(&json!({"operation":"snapshot"})).unwrap(), vec!["snapshot"]);
        let output = CommandOutput { code: 0, stdout: json!({"success":true,"data":{"text":"完整原文\n附件说明"}}).to_string(), stderr: "".into(), stdout_overflow: false };
        assert_eq!(parse_browser_output(&output).unwrap()["data"]["text"], "完整原文\n附件说明");
    }

    #[test]
    fn windows_file_names_cannot_address_devices_or_alternate_streams() {
        for name in [
            "CON",
            "nul.txt",
            "COM1.log",
            "LPT9",
            "x.txt:secret",
            "file.",
            "file ",
        ] {
            assert!(super::validate_filename(name).is_err(), "accepted {name}");
        }
        assert_eq!(
            super::validate_filename("报价 单.pdf").unwrap(),
            "报价 单.pdf"
        );
    }

    use super::*;

    fn test_directory() -> PathBuf {
        let path = std::env::temp_dir().join(format!("tugantry-transfer-test-{}", Uuid::new_v4()));
        fs::create_dir_all(&path).unwrap();
        path
    }
    #[test]
    fn blocks_local_browser_targets() {
        assert!(validate_url(Some(&json!("http://127.0.0.1:8080"))).is_err());
        assert!(validate_url(Some(&json!("https://example.com"))).is_ok());
    }
    #[test]
    fn browser_schema_is_closed() {
        assert!(validate_browser_request(&json!({"operation":"click","selector":"@e1"})).is_ok());
        assert!(
            validate_browser_request(&json!({"operation":"evaluate","javascript":"alert(1)"}))
                .is_err()
        );
    }
    #[test]
    fn browser_read_operations_use_agent_browser_subcommands() {
        assert_eq!(
            validate_browser_request(&json!({"operation":"get_url"})).unwrap(),
            vec!["get", "url"]
        );
        assert_eq!(
            validate_browser_request(&json!({"operation":"get_title"})).unwrap(),
            vec!["get", "title"]
        );
        assert_eq!(
            validate_browser_request(&json!({"operation":"tabs"})).unwrap(),
            vec!["tab", "list"]
        );
        assert_eq!(
            validate_browser_request(&json!({"operation":"select_tab","tab":"t12"})).unwrap(),
            vec!["tab", "t12"]
        );
    }
    #[test]
    fn bearer_comparison_is_exact() {
        assert!(constant_time_eq(b"same", b"same"));
        assert!(!constant_time_eq(b"same", b"different"));
    }
    #[test]
    fn browser_success_uses_backend_protocol_envelope() {
        assert_eq!(
            success_envelope(json!({"success":true,"data":{"url":"https://example.com/"}})),
            json!({"ok":true,"result":{"success":true,"data":{"url":"https://example.com/"}}})
        );
    }

    #[test]
    fn transfer_files_keep_readable_names_and_number_collisions() {
        let exchange = test_directory();
        let first_data = b"first";
        let second_data = b"second";
        let first = create_transfer(
            &exchange,
            "客服明细.csv",
            first_data,
            &format!("{:x}", Sha256::digest(first_data)),
        )
        .unwrap();
        let second = create_transfer(
            &exchange,
            "客服明细.csv",
            second_data,
            &format!("{:x}", Sha256::digest(second_data)),
        )
        .unwrap();

        assert_eq!(first.filename, "客服明细.csv");
        assert_eq!(second.filename, "客服明细 (1).csv");
        assert_eq!(
            fs::read(exchange.join(&first.filename)).unwrap(),
            first_data
        );
        assert_eq!(
            fs::read(exchange.join(&second.filename)).unwrap(),
            second_data
        );
        assert!(!legacy_transfer_data_path(&exchange, &first.transfer_id).exists());
        assert!(transfer_metadata_path(&exchange, &first.transfer_id).is_file());
        assert_eq!(list_transfers(&exchange).unwrap().len(), 2);

        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn picker_keeps_a_registered_snapshot_of_a_recent_file() {
        let exchange = test_directory();
        let source_dir = test_directory();
        let source = source_dir.join("手动文件.docx");
        let data = b"manual document bytes";
        fs::write(&source, data).unwrap();
        // A file still being copied is not discovered yet; the picker remains
        // available for an explicit snapshot.
        assert!(list_transfers(&exchange).unwrap().is_empty());
        let adapter = FilesAdapter::new(exchange.clone());
        let transfer = adapter.add_local_file(&source).unwrap();
        assert_eq!(transfer.filename, "手动文件.docx");
        assert_eq!(list_transfers(&exchange).unwrap().len(), 1);
        let (loaded, snapshot) = load_transfer(&exchange, &transfer.transfer_id).unwrap();
        assert_eq!(loaded.sha256, format!("{:x}", Sha256::digest(data)));
        assert!((86400..=86401).contains(&(loaded.expires_at - loaded.created_at)));
        assert_eq!(fs::read(&source).unwrap(), data);
        fs::write(&source, b"edited original").unwrap();
        assert_eq!(fs::read(snapshot).unwrap(), data);
        fs::remove_dir_all(source_dir).unwrap();
        fs::remove_dir_all(exchange).unwrap();
    }

    fn settled_file(path: &Path, data: &[u8]) {
        fs::write(path, data).unwrap();
        fs::File::options().write(true).open(path).unwrap().set_times(
            fs::FileTimes::new().set_modified(std::time::SystemTime::now() - Duration::from_secs(3))
        ).unwrap();
    }

    #[test]
    fn exchange_discovers_multiple_files_in_place_without_duplicate_or_ttl_renewal() {
        let exchange = test_directory();
        settled_file(&exchange.join("订单.xlsx"), b"sheet");
        settled_file(&exchange.join("report.pdf"), b"pdf");
        let first = list_transfers(&exchange).unwrap();
        assert_eq!(first.len(), 2);
        let second = list_transfers(&exchange).unwrap();
        for transfer in &first {
            assert!(second.iter().any(|item| item.transfer_id == transfer.transfer_id));
            let (_, path) = load_transfer(&exchange, &transfer.transfer_id).unwrap();
            assert_eq!(path, exchange.join(&transfer.filename));
        }
        let mut expired = first[0].clone();
        expired.expires_at = 1;
        fs::write(transfer_metadata_path(&exchange, &expired.transfer_id), serde_json::to_vec(&expired).unwrap()).unwrap();
        assert_eq!(list_transfers(&exchange).unwrap().len(), 1);
        assert!(exchange.join(&expired.filename).exists());
        assert_eq!(fs::read_dir(&exchange).unwrap().count(), 3); // two originals + metadata
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn exchange_discovery_skips_incomplete_unsafe_and_oversized_files() {
        let exchange = test_directory();
        for name in [".hidden", "pending.crdownload", "pending.part", "pending.tmp", "empty.txt"] {
            settled_file(&exchange.join(name), if name == "empty.txt" { b"" } else { b"data" });
        }
        fs::write(exchange.join("recent.txt"), b"copying").unwrap();
        fs::File::options().write(true).open(exchange.join("recent.txt")).unwrap()
            .set_times(fs::FileTimes::new().set_modified(std::time::SystemTime::now() + Duration::from_secs(600))).unwrap();
        fs::create_dir(exchange.join("folder")).unwrap();
        settled_file(&exchange.join("folder/nested.txt"), b"nested");
        let big = fs::File::create(exchange.join("large.bin")).unwrap();
        big.set_len(100 * 1024 * 1024 + 1).unwrap();
        #[cfg(unix)]
        {
            std::os::unix::fs::symlink("folder/nested.txt", exchange.join("link.txt")).unwrap();
            assert!(read_exchange_file(&exchange.join("link.txt")).is_err());
        }
        assert!(list_transfers(&exchange).unwrap().is_empty());
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn exchange_accepts_exactly_100_mib_and_rejects_one_byte_more() {
        let exchange = test_directory();
        let path = exchange.join("large.bin");
        let file = fs::File::create(&path).unwrap();
        file.set_len(100 * 1024 * 1024).unwrap();
        file.set_times(fs::FileTimes::new().set_modified(
            std::time::SystemTime::now() - Duration::from_secs(3))).unwrap();
        let transfers = list_transfers(&exchange).unwrap();
        assert_eq!(transfers.len(), 1);
        assert_eq!(transfers[0].size, 100 * 1024 * 1024);
        assert!(load_transfer(&exchange, &transfers[0].transfer_id).is_ok());
        let data = read_exchange_file(&path).unwrap();
        assert_eq!(data.len(), 100 * 1024 * 1024);
        assert!(data.len().div_ceil(3) * 4 + 4096 < REQUEST_LIMIT);
        drop(data);
        file.set_len(100 * 1024 * 1024 + 1).unwrap();
        assert!(read_exchange_file(&path).is_err());
        assert!(load_transfer(&exchange, &transfers[0].transfer_id).is_err());
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn local_file_long_chinese_name_preserves_extension_and_source() {
        let source_dir = test_directory();
        let exchange = test_directory();
        let name = format!("{}.docx", "长中文行程标题".repeat(8));
        let source = source_dir.join(&name);
        fs::write(&source, b"document").unwrap();
        let adapter = FilesAdapter::new(exchange.clone());
        let first = adapter.add_local_file(&source).unwrap();
        let second = adapter.add_local_file(&source).unwrap();
        assert!(first.filename.len() <= 120);
        assert!(second.filename.len() <= 120);
        assert!(first.filename.ends_with(".docx"));
        assert!(second.filename.ends_with(" (1).docx"));
        assert_ne!(first.filename, second.filename);
        assert_eq!(fs::read(source).unwrap(), b"document");
        assert_eq!(list_transfers(&exchange).unwrap().len(), 2);
        fs::remove_dir_all(source_dir).unwrap();
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn local_file_rejects_unsafe_or_oversized_sources_without_registering() {
        let source_dir = test_directory();
        let exchange = test_directory();
        let adapter = FilesAdapter::new(exchange.clone());
        for name in [".hidden", "empty.txt", "bad:name.txt", "bad\\name.txt"] {
            let path = source_dir.join(name);
            if fs::write(&path, if name == "empty.txt" { &b""[..] } else { &b"data"[..] }).is_ok() {
                assert!(adapter.add_local_file(&path).is_err(), "accepted {name}");
            }
        }
        let large = source_dir.join("large.bin");
        fs::File::create(&large).unwrap().set_len(100 * 1024 * 1024 + 1).unwrap();
        assert!(adapter.add_local_file(&large).is_err());
        assert!(adapter.add_local_file(&source_dir).is_err());
        assert!(adapter.add_local_file(&source_dir.join("missing.txt")).is_err());
        #[cfg(unix)]
        {
            let target = source_dir.join("target.txt");
            let link = source_dir.join("link.txt");
            fs::write(&target, b"private").unwrap();
            std::os::unix::fs::symlink(&target, &link).unwrap();
            assert!(adapter.add_local_file(&link).is_err());
        }
        assert!(list_transfers(&exchange).unwrap().is_empty());
        fs::remove_dir_all(source_dir).unwrap();
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn selected_file_uses_existing_authenticated_list_and_import_protocol() {
        fn request(exchange: &Path, token: &str, body: Value) -> Value {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let mut client = TcpStream::connect(listener.local_addr().unwrap()).unwrap();
            client.set_read_timeout(Some(Duration::from_secs(45))).unwrap();
            let exchange = exchange.to_path_buf();
            let worker = thread::spawn(move || {
                let (mut stream, _) = listener.accept().unwrap();
                let value = handle_files_request(&mut stream, "test-files-token", &exchange);
                match value {
                    Ok(result) => write_json(&mut stream, 200, &success_envelope(result)),
                    Err((status, code)) => write_json(&mut stream, status, &json!({"error":code})),
                }
            });
            let body = body.to_string();
            write!(client, "POST /v1/files HTTP/1.1\r\nAuthorization: Bearer {token}\r\nContent-Length: {}\r\n\r\n{body}", body.len()).unwrap();
            let mut response = String::new();
            client.read_to_string(&mut response).unwrap();
            worker.join().unwrap();
            serde_json::from_str(response.split_once("\r\n\r\n").unwrap().1).unwrap()
        }
        let exchange = test_directory();
        let source_dir = test_directory();
        let source = source_dir.join("example.txt");
        fs::write(&source, b"selected document").unwrap();
        let transfer = FilesAdapter::new(exchange.clone()).add_local_file(&source).unwrap();
        let listed = request(&exchange, "test-files-token", json!({"operation":"list"}));
        assert_eq!(listed["result"]["transfers"][0]["transferId"], transfer.transfer_id);
        let imported = request(&exchange, "test-files-token", json!({"operation":"import","transferId":transfer.transfer_id}));
        assert_eq!(BASE64.decode(imported["result"]["data"].as_str().unwrap()).unwrap(), b"selected document");
        assert_eq!(request(&exchange, "wrong-token", json!({"operation":"list"}))["error"], "unauthorized");
        assert!(request(&exchange, "test-files-token", json!({"operation":"add_local_file","path":"/private/file"})).get("error").is_some());
        settled_file(&exchange.join("dragged.txt"), b"dragged document");
        let discovered = request(&exchange, "test-files-token", json!({"operation":"list"}));
        let item = discovered["result"]["transfers"].as_array().unwrap().iter()
            .find(|item| item["filename"] == "dragged.txt").unwrap();
        assert!(item.get("data").is_none());
        let id = item["transferId"].as_str().unwrap();
        let imported = request(&exchange, "test-files-token", json!({"operation":"import","transferId":id}));
        assert_eq!(BASE64.decode(imported["result"]["data"].as_str().unwrap()).unwrap(), b"dragged document");
        assert!(exchange.join("dragged.txt").exists());
        fs::write(exchange.join("dragged.txt"), b"changed content!").unwrap();
        assert!(request(&exchange, "test-files-token", json!({"operation":"import","transferId":id})).get("error").is_some());
        fs::remove_dir_all(source_dir).unwrap();
        fs::remove_dir_all(exchange).unwrap();
    }

    #[test]
    fn legacy_hash_named_transfer_is_migrated_when_loaded() {
        let exchange = test_directory();
        let transfer_id = "tr_0123456789abcdef0123456789abcdef";
        let data = b"legacy";
        let transfer = FileTransfer {
            success: true,
            transfer_id: transfer_id.into(),
            filename: "report.pdf".into(),
            size: data.len() as u64,
            sha256: format!("{:x}", Sha256::digest(data)),
            mime_type: "application/pdf".into(),
            created_at: 1,
            expires_at: std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_secs()
                + 3600,
        };
        fs::write(legacy_transfer_data_path(&exchange, transfer_id), data).unwrap();
        fs::write(
            legacy_transfer_metadata_path(&exchange, transfer_id),
            serde_json::to_vec(&transfer).unwrap(),
        )
        .unwrap();

        let (loaded, path) = load_transfer(&exchange, transfer_id).unwrap();
        assert_eq!(loaded.filename, "report.pdf");
        assert_eq!(path, exchange.join("report.pdf"));
        assert!(!legacy_transfer_data_path(&exchange, transfer_id).exists());
        assert!(!legacy_transfer_metadata_path(&exchange, transfer_id).exists());
        assert!(transfer_metadata_path(&exchange, transfer_id).is_file());

        fs::remove_dir_all(exchange).unwrap();
    }
}
