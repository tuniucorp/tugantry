use crate::model::{TunnelLease, capability_implemented, capability_port, validate_lease};
use regex::Regex;
use serde::{Deserialize, Serialize};
#[cfg(not(windows))]
use std::process::Command;
use std::{
    collections::HashSet,
    fs,
    io::{BufRead, BufReader, Read},
    path::{Path, PathBuf},
    process::{Child, Stdio},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
        mpsc,
    },
    thread,
    time::Duration,
};

pub fn build_frp_config(
    raw: TunnelLease,
    ready: &HashSet<String>,
    ca_path: &Path,
) -> Result<(String, Vec<String>), String> {
    let lease = validate_lease(raw)?;
    let proxies: Vec<_> = lease
        .capabilities
        .iter()
        .filter(|item| capability_implemented(&item.id) && ready.contains(&item.id))
        .collect();
    if proxies.is_empty() {
        return Err("没有已就绪的本机能力，FRP 不会启动".into());
    }
    let quote = |value: &str| serde_json::to_string(value).unwrap();
    let mut lines = vec![
        format!("serverAddr = {}", quote(&lease.server_addr)),
        format!("serverPort = {}", lease.server_port),
        "loginFailExit = true".into(),
        "transport.tls.enable = true".into(),
        format!("transport.tls.serverName = {}", quote(&lease.server_name)),
        format!(
            "transport.tls.trustedCaFile = {}",
            quote(&ca_path.to_string_lossy())
        ),
        format!("user = {}", quote(&format!("connector_{}", lease.lease_id))),
        format!("metadatas.lease_token = {}", quote(&lease.lease_token)),
    ];
    let mut expected = Vec::new();
    for proxy in proxies {
        expected.push(proxy.proxy_name.clone());
        lines.extend([
            "".into(),
            "[[proxies]]".into(),
            format!("name = {}", quote(&proxy.proxy_name)),
            "type = \"tcp\"".into(),
            "localIP = \"127.0.0.1\"".into(),
            format!("localPort = {}", capability_port(&proxy.id).unwrap()),
            format!("remotePort = {}", proxy.remote_port),
            format!("metadatas.capability = {}", quote(&proxy.id)),
            "transport.useEncryption = true".into(),
            "transport.useCompression = false".into(),
        ]);
    }
    Ok((format!("{}\n", lines.join("\n")), expected))
}

pub struct FrpSupervisor {
    binary: PathBuf,
    runtime: PathBuf,
    child: Option<(Arc<Mutex<Child>>, Arc<AtomicBool>)>,
    on_exit: Arc<dyn Fn(String) + Send + Sync>,
}

impl FrpSupervisor {
    pub fn new(
        binary: PathBuf,
        runtime: PathBuf,
        on_exit: Arc<dyn Fn(String) + Send + Sync>,
    ) -> Self {
        Self {
            binary,
            runtime,
            child: None,
            on_exit,
        }
    }
    pub fn ca_path(&self) -> PathBuf {
        self.runtime.join("frps-ca.pem")
    }
    fn process_path(&self) -> PathBuf {
        self.runtime.join("frpc-process.json")
    }
    pub fn assert_available(&self) -> Result<(), String> {
        if self.binary.is_file() {
            Ok(())
        } else {
            Err("frpc 不可用".into())
        }
    }
    pub fn start(
        &mut self,
        config: &str,
        ca: &str,
        expected_names: &[String],
    ) -> Result<(), String> {
        self.stop();
        self.recover_stale_process()?;
        let mut expected: HashSet<String> = expected_names.iter().cloned().collect();
        if expected.is_empty() || expected.len() != expected_names.len() {
            return Err("FRP 代理清单无效".into());
        }
        secure_directory(&self.runtime)?;
        let config_path = self.runtime.join("frpc.toml");
        let ca_path = self.ca_path();
        secure_write(&ca_path, ca.as_bytes())?;
        secure_write(&config_path, config.as_bytes())?;
        let mut child = crate::platform::command(&self.binary)
            .arg("-c")
            .arg(&config_path)
            .current_dir(self.binary.parent().unwrap_or(Path::new("/")))
            .env_clear()
            .envs(crate::platform::environment(&self.runtime))
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|_| "无法启动 frpc".to_string())?;
        let process = FrpcProcess {
            pid: child.id(),
            binary: self.binary.to_string_lossy().into_owned(),
            config: config_path.to_string_lossy().into_owned(),
        };
        if let Err(error) = secure_write(
            &self.process_path(),
            &serde_json::to_vec(&process).map_err(|_| "无法记录 FRP 进程".to_string())?,
        ) {
            let _ = child.kill();
            let _ = child.wait();
            return Err(error);
        }
        let stdout = child.stdout.take();
        let stderr = child.stderr.take();
        let child = Arc::new(Mutex::new(child));
        let stopping = Arc::new(AtomicBool::new(false));
        self.child = Some((child.clone(), stopping.clone()));
        let (startup_tx, startup_rx) = mpsc::channel::<Result<(), String>>();
        let settled = Arc::new(AtomicBool::new(false));
        let expected = Arc::new(Mutex::new(std::mem::take(&mut expected)));
        if let Some(stdout) = stdout {
            attach_reader(
                stdout,
                expected.clone(),
                settled.clone(),
                startup_tx.clone(),
            );
        }
        if let Some(stderr) = stderr {
            attach_reader(
                stderr,
                expected.clone(),
                settled.clone(),
                startup_tx.clone(),
            );
        }
        let on_exit = self.on_exit.clone();
        let settled_watch = settled.clone();
        let process_path = self.process_path();
        let process_pid = process.pid;
        thread::spawn(move || {
            loop {
                thread::sleep(Duration::from_millis(100));
                let status = {
                    let mut child = child.lock().unwrap();
                    child.try_wait().ok().flatten()
                };
                if let Some(status) = status {
                    remove_process_record(&process_path, process_pid);
                    if !settled_watch.swap(true, Ordering::SeqCst) {
                        let _ = startup_tx.send(Err(format!(
                            "frpc exited during startup ({})",
                            status.code().unwrap_or(-1)
                        )));
                    } else if !stopping.load(Ordering::SeqCst) {
                        (on_exit)(format!("frpc exited ({})", status.code().unwrap_or(-1)));
                    }
                    break;
                }
            }
        });
        startup_rx
            .recv_timeout(Duration::from_secs(10))
            .map_err(|_| "frpc 代理注册超时".to_string())??;
        Ok(())
    }
    pub fn stop(&mut self) {
        if let Some((child, stopping)) = self.child.take() {
            stopping.store(true, Ordering::SeqCst);
            if let Ok(mut child) = child.lock() {
                let pid = child.id();
                let _ = child.kill();
                let _ = child.wait();
                remove_process_record(&self.process_path(), pid);
            }
        }
        let _ = fs::remove_file(self.runtime.join("frpc.toml"));
        let _ = fs::remove_file(self.ca_path());
    }

    fn recover_stale_process(&self) -> Result<(), String> {
        let config_path = self.runtime.join("frpc.toml");
        let mut candidates = Vec::new();
        if let Ok(raw) = fs::read(self.process_path())
            && let Ok(process) = serde_json::from_slice::<FrpcProcess>(&raw)
        {
            candidates.push(process);
        }
        candidates.extend(find_matching_processes(&self.binary, &config_path));
        candidates.sort_by_key(|process| process.pid);
        candidates.dedup_by_key(|process| process.pid);
        for process in candidates {
            if process.pid == std::process::id() || !process.matches_running_command() {
                continue;
            }
            terminate_process(process.pid)?;
        }
        let _ = fs::remove_file(self.process_path());
        Ok(())
    }
}

#[derive(Clone, Debug, Deserialize, Serialize)]
struct FrpcProcess {
    pid: u32,
    binary: String,
    config: String,
}

impl FrpcProcess {
    fn command(&self) -> String {
        if cfg!(windows) {
            let quote = |s: &str| {
                if s.contains(' ') {
                    format!("\"{s}\"")
                } else {
                    s.to_string()
                }
            };
            format!(
                "{} -c {}",
                format!("\"{}\"", self.binary),
                quote(&self.config)
            )
        } else {
            format!("{} -c {}", self.binary, self.config)
        }
    }

    fn matches_running_command(&self) -> bool {
        process_command(self.pid).is_some_and(|command| command == self.command())
    }
}

#[cfg(not(windows))]
fn process_command(pid: u32) -> Option<String> {
    let output = Command::new("/bin/ps")
        .args(["-ww", "-p", &pid.to_string(), "-o", "command="])
        .env_clear()
        .env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
        .env("LC_ALL", "en_US.UTF-8")
        .output()
        .ok()?;
    if !output.status.success() {
        return None;
    }
    let command = String::from_utf8(output.stdout).ok()?.trim().to_string();
    (!command.is_empty()).then_some(command)
}

#[cfg(not(windows))]
fn find_matching_processes(binary: &Path, config: &Path) -> Vec<FrpcProcess> {
    let process = FrpcProcess {
        pid: 0,
        binary: binary.to_string_lossy().into_owned(),
        config: config.to_string_lossy().into_owned(),
    };
    let expected = process.command();
    let Ok(output) = Command::new("/bin/ps")
        .args(["-ww", "-axo", "pid=,command="])
        .env_clear()
        .env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
        .env("LC_ALL", "en_US.UTF-8")
        .output()
    else {
        return Vec::new();
    };
    String::from_utf8_lossy(&output.stdout)
        .lines()
        .filter_map(|line| {
            let line = line.trim();
            let split = line.find(char::is_whitespace)?;
            let pid = line[..split].parse().ok()?;
            (line[split..].trim() == expected).then(|| FrpcProcess {
                pid,
                ..process.clone()
            })
        })
        .collect()
}

#[cfg(not(windows))]
fn terminate_process(pid: u32) -> Result<(), String> {
    let signal = |name: &str| {
        Command::new("/bin/kill")
            .args([name, &pid.to_string()])
            .env_clear()
            .env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
            .status()
            .is_ok_and(|status| status.success())
    };
    if !signal("-TERM") {
        return Err("无法回收上次遗留的 FRP 连接".into());
    }
    for _ in 0..20 {
        if process_command(pid).is_none() {
            return Ok(());
        }
        thread::sleep(Duration::from_millis(100));
    }
    if signal("-KILL") {
        Ok(())
    } else {
        Err("无法回收上次遗留的 FRP 连接".into())
    }
}

fn remove_process_record(path: &Path, pid: u32) {
    if let Ok(raw) = fs::read(path)
        && serde_json::from_slice::<FrpcProcess>(&raw).is_ok_and(|process| process.pid == pid)
    {
        let _ = fs::remove_file(path);
    }
}

fn attach_reader<R: Read + Send + 'static>(
    reader: R,
    expected: Arc<Mutex<HashSet<String>>>,
    settled: Arc<AtomicBool>,
    tx: mpsc::Sender<Result<(), String>>,
) {
    thread::spawn(move || {
        for line in BufReader::new(reader).lines().map_while(Result::ok) {
            let clean = redact(&strip_ansi(&line));
            let mut remaining = expected.lock().unwrap();
            let names: Vec<String> = remaining.iter().cloned().collect();
            for name in names {
                if clean.contains(&format!("[{name}] start error:")) {
                    if !settled.swap(true, Ordering::SeqCst) {
                        let _ = tx.send(Err(format!(
                            "frpc 代理注册失败：{name}（{}）",
                            clean
                                .split_once("start error:")
                                .map(|(_, reason)| reason.trim())
                                .unwrap_or("未知原因")
                                .chars()
                                .take(300)
                                .collect::<String>()
                        )));
                    }
                    return;
                }
                if clean.contains(&format!("[{name}] start proxy success")) {
                    remaining.remove(&name);
                }
            }
            if remaining.is_empty() && !settled.swap(true, Ordering::SeqCst) {
                let _ = tx.send(Ok(()));
            }
        }
    });
}

impl Drop for FrpSupervisor {
    fn drop(&mut self) {
        self.stop();
    }
}

fn strip_ansi(value: &str) -> String {
    Regex::new(r"\x1b\[[0-?]*[ -/]*[@-~]")
        .unwrap()
        .replace_all(value, "")
        .into_owned()
}
pub fn redact(input: &str) -> String {
    let mut value = input
        .chars()
        .filter(|c| !c.is_control() || matches!(*c, '\t' | '\n'))
        .collect::<String>();
    for pattern in [
        r#"(?i)(auth\.token\s*=\s*)\"[^\"]*\""#,
        r"(?i)(authorization:\s*bearer\s+)\S+",
        r"\bnp_vat_[A-Za-z0-9_-]+\b",
        r"\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b",
    ] {
        value = Regex::new(pattern)
            .unwrap()
            .replace_all(&value, "$1[REDACTED]")
            .into_owned();
    }
    value = Regex::new(r"(?i)[a-z]:\\Users\\[^\\\s]+\\")
        .unwrap()
        .replace_all(&value, "C:\\Users\\[user]\\")
        .into_owned();
    value = Regex::new(r"/Users/[^/\s]+/")
        .unwrap()
        .replace_all(&value, "~/")
        .into_owned();
    value.chars().take(2000).collect()
}
fn secure_directory(path: &Path) -> Result<(), String> {
    fs::create_dir_all(path).map_err(|_| "无法创建 FRP 运行目录".to_string())?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(path, fs::Permissions::from_mode(0o700))
            .map_err(|_| "无法保护 FRP 运行目录".to_string())?;
    }
    #[cfg(windows)]
    crate::platform::restrict_directory(path)?;
    Ok(())
}
fn secure_write(path: &Path, data: &[u8]) -> Result<(), String> {
    fs::write(path, data).map_err(|_| "无法写入 FRP 临时配置".to_string())?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(path, fs::Permissions::from_mode(0o600))
            .map_err(|_| "无法保护 FRP 临时配置".to_string())?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{LeaseCapability, TunnelLease};
    use chrono::{Duration, Utc};
    #[cfg(target_os = "macos")]
    #[test]
    fn process_inspection_preserves_chinese_application_paths() {
        let root = std::env::temp_dir().join(format!("tugantry-connector-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&root).unwrap();
        let binary = root.join("frpc");
        std::os::unix::fs::symlink("/bin/sleep", &binary).unwrap();
        let mut child = Command::new(&binary).arg("30").spawn().unwrap();
        let observed = process_command(child.id());
        let _ = child.kill();
        let _ = child.wait();
        fs::remove_dir_all(&root).unwrap();
        assert_eq!(observed, Some(format!("{} 30", binary.display())));
    }
    #[test]
    fn registration_error_preserves_server_reason() {
        let (tx, rx) = mpsc::channel();
        attach_reader(
            std::io::Cursor::new(b"[np_files] start error: port already used\n"),
            Arc::new(Mutex::new(HashSet::from(["np_files".into()]))),
            Arc::new(AtomicBool::new(false)),
            tx,
        );
        let error = rx
            .recv_timeout(std::time::Duration::from_secs(2))
            .unwrap()
            .unwrap_err();
        assert!(error.contains("port already used"));
        assert!(error.contains("np_files"));
    }
    #[test]
    fn config_only_exposes_ready_fixed_capabilities() {
        let lease = TunnelLease {
            lease_id: "lease_123456".into(),
            expires_at: (Utc::now() + Duration::hours(1)).to_rfc3339(),
            server_addr: "frp.example.com".into(),
            server_port: 7000,
            server_name: "frp.example.com".into(),
            trusted_ca_pem: "-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----".into(),
            lease_token: "x".repeat(40),
            capabilities: vec![
                LeaseCapability {
                    id: "connector.health".into(),
                    proxy_name: "health_123".into(),
                    remote_port: 24001,
                    adapter_token: "a".repeat(40),
                },
                LeaseCapability {
                    id: "browser.chrome".into(),
                    proxy_name: "browser_123".into(),
                    remote_port: 24002,
                    adapter_token: "b".repeat(40),
                },
            ],
        };
        let ready = HashSet::from(["connector.health".into()]);
        let (config, names) = build_frp_config(lease, &ready, Path::new("/tmp/ca.pem")).unwrap();
        assert!(config.contains("localPort = 24870"));
        assert!(!config.contains("24871"));
        assert_eq!(names, vec!["health_123"]);
    }
}

#[cfg(windows)]
fn windows_processes() -> Vec<(u32, String)> {
    let Ok(raw) = crate::platform::powershell(
        "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; ConvertTo-Json -Compress -InputObject @(Get-CimInstance Win32_Process -Filter \"Name='frpc.exe'\" | Select-Object ProcessId,CommandLine)",
        "",
    ) else {
        return Vec::new();
    };
    serde_json::from_str::<Vec<serde_json::Value>>(&raw)
        .unwrap_or_default()
        .into_iter()
        .filter_map(|p| {
            Some((
                p["ProcessId"].as_u64()? as u32,
                p["CommandLine"].as_str()?.into(),
            ))
        })
        .collect()
}
#[cfg(windows)]
fn process_command(pid: u32) -> Option<String> {
    windows_processes()
        .into_iter()
        .find(|p| p.0 == pid)
        .map(|p| p.1)
}
#[cfg(windows)]
fn find_matching_processes(binary: &Path, config: &Path) -> Vec<FrpcProcess> {
    let record = FrpcProcess {
        pid: 0,
        binary: binary.to_string_lossy().into_owned(),
        config: config.to_string_lossy().into_owned(),
    };
    windows_processes()
        .into_iter()
        .filter(|p| p.1 == record.command())
        .map(|p| FrpcProcess {
            pid: p.0,
            ..record.clone()
        })
        .collect()
}
#[cfg(windows)]
fn terminate_process(pid: u32) -> Result<(), String> {
    crate::platform::powershell("$ErrorActionPreference='Stop'; $idValue=[uint32]([Console]::In.ReadToEnd()); Stop-Process -Id $idValue -Force -ErrorAction Stop", &pid.to_string()).map(|_| ())
}
