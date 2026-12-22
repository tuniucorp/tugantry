//! Fixed native operations; never exposed as a general command interface.
use std::{collections::HashMap, path::Path};

pub const fn name() -> &'static str {
    if cfg!(target_os = "windows") {
        "win32"
    } else {
        "darwin"
    }
}
pub const fn sidecar_target() -> &'static str {
    if cfg!(target_os = "windows") {
        "x86_64-pc-windows-msvc"
    } else if cfg!(target_arch = "aarch64") {
        "aarch64-apple-darwin"
    } else {
        "x86_64-apple-darwin"
    }
}
pub fn executable(name: &str) -> String {
    format!("{name}{}", if cfg!(windows) { ".exe" } else { "" })
}
pub fn environment(home: &Path) -> HashMap<String, String> {
    let mut env = HashMap::from([
        ("HOME".into(), home.to_string_lossy().into_owned()),
        ("LANG".into(), "zh_CN.UTF-8".into()),
    ]);
    #[cfg(not(windows))]
    env.insert("PATH".into(), "/usr/bin:/bin:/usr/sbin:/sbin".into());
    #[cfg(windows)]
    {
        // Only OS/runtime locations, never application credentials or arbitrary PATH.
        for key in [
            "SystemRoot",
            "WINDIR",
            "TEMP",
            "TMP",
            "LOCALAPPDATA",
            "APPDATA",
        ] {
            if let Ok(value) = std::env::var(key) {
                env.insert(key.into(), value);
            }
        }
        env.insert("USERPROFILE".into(), home.to_string_lossy().into_owned());
        if let Ok(root) = std::env::var("SystemRoot") {
            env.insert(
                "PATH".into(),
                format!("{root}\\System32;{root}\\System32\\WindowsPowerShell\\v1.0"),
            );
        }
    }
    env
}

#[cfg(windows)]
pub fn powershell(script: &'static str, input: &str) -> Result<String, String> {
    use base64::{Engine, engine::general_purpose::STANDARD};
    use std::{
        io::{Read, Write},
        os::windows::process::CommandExt,
        process::{Command, Stdio},
    };
    let root = std::env::var_os("SystemRoot").ok_or("Windows 系统目录不可用")?;
    let binary =
        std::path::PathBuf::from(root).join("System32/WindowsPowerShell/v1.0/powershell.exe");
    let encoded: Vec<u8> = script.encode_utf16().flat_map(u16::to_le_bytes).collect();
    let home = std::env::var_os("USERPROFILE")
        .map(std::path::PathBuf::from)
        .ok_or("Windows 用户目录不可用")?;
    let mut child = Command::new(binary)
        .args([
            "-NoLogo",
            "-NoProfile",
            "-NonInteractive",
            "-EncodedCommand",
            &STANDARD.encode(encoded),
        ])
        .env_clear()
        .envs(environment(&home))
        .creation_flags(0x08000000)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "无法执行系统操作")?;
    child
        .stdin
        .take()
        .ok_or("系统输入不可用")?
        .write_all(input.as_bytes())
        .map_err(|_| "无法传递系统输入")?;
    let mut stdout = child.stdout.take().ok_or("系统输出不可用")?;
    let reader = std::thread::spawn(move || {
        let mut bytes = Vec::new();
        stdout.read_to_end(&mut bytes).map(|_| bytes)
    });
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(45);
    let status = loop {
        if let Some(status) = child.try_wait().map_err(|_| "系统操作未完成")? {
            break status;
        }
        if std::time::Instant::now() >= deadline {
            let _ = child.kill();
            let _ = child.wait();
            return Err("系统操作超时".into());
        }
        std::thread::sleep(std::time::Duration::from_millis(50));
    };
    let output = reader
        .join()
        .map_err(|_| "系统输出未完成")?
        .map_err(|_| "系统输出读取失败")?;
    if !status.success() {
        return Err("系统操作失败".into());
    }
    Ok(String::from_utf8_lossy(&output).trim().to_string())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn child_environment_does_not_inherit_credentials() {
        let env = environment(Path::new("/test-user"));
        for key in [
            "VAULT_TOKEN",
            "CONNECTOR_TOKEN",
            "TUGANTRY_MODEL_API_KEY",
            "AWS_SECRET_ACCESS_KEY",
        ] {
            assert!(!env.contains_key(key));
        }
    }
}

pub fn command(binary: impl AsRef<std::ffi::OsStr>) -> std::process::Command {
    let mut command = std::process::Command::new(binary);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    #[cfg(not(windows))]
    let _ = &mut command;
    command
}

#[cfg(windows)]
fn system32_binary(name: &str) -> Result<std::path::PathBuf, String> {
    let root = std::env::var_os("SystemRoot").ok_or("Windows 系统目录不可用")?;
    Ok(std::path::PathBuf::from(root).join("System32").join(name))
}

#[cfg(windows)]
fn current_user_sid() -> Result<String, String> {
    static USER_SID: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    if let Some(sid) = USER_SID.get() {
        return Ok(sid.clone());
    }
    use std::os::windows::process::CommandExt;
    use std::process::{Command, Stdio};
    let binary = system32_binary("whoami.exe")?;
    let home = std::env::var_os("USERPROFILE")
        .map(std::path::PathBuf::from)
        .ok_or("Windows 用户目录不可用")?;
    let output = Command::new(binary)
        .args(["/user", "/fo", "csv", "/nh"])
        .env_clear()
        .envs(environment(&home))
        .creation_flags(0x08000000)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .output()
        .map_err(|_| "无法获取当前用户标识")?;
    if !output.status.success() {
        return Err("无法获取当前用户标识".into());
    }
    let text = String::from_utf8_lossy(&output.stdout);
    let sid = text
        .trim()
        .rsplit(',')
        .next()
        .unwrap_or_default()
        .trim()
        .trim_matches('"')
        .to_string();
    if !sid.starts_with("S-1-")
        || !sid
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-')
    {
        return Err("当前用户标识无效".into());
    }
    let _ = USER_SID.set(sid.clone());
    Ok(sid)
}

#[cfg(windows)]
pub fn restrict_directory(path: &Path) -> Result<(), String> {
    use std::os::windows::process::CommandExt;
    use std::process::{Command, Stdio};
    let sid = current_user_sid()?;
    let binary = system32_binary("icacls.exe")?;
    let home = std::env::var_os("USERPROFILE")
        .map(std::path::PathBuf::from)
        .ok_or("Windows 用户目录不可用")?;
    let raw = path.to_string_lossy();
    let target = if raw.len() > 3 {
        raw.trim_end_matches(['\\', '/'])
    } else {
        raw.as_ref()
    };
    if target.is_empty() {
        return Err("目录路径无效".into());
    }
    let user_grant = format!("*{sid}:(OI)(CI)F");
    let status = Command::new(binary)
        .args([
            target,
            "/inheritance:r",
            "/grant:r",
            user_grant.as_str(),
            "/grant:r",
            "*S-1-5-18:(OI)(CI)F",
            "/Q",
        ])
        .env_clear()
        .envs(environment(&home))
        .creation_flags(0x08000000)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status()
        .map_err(|_| "无法保护目录权限")?;
    if !status.success() {
        return Err("无法保护目录权限".into());
    }
    Ok(())
}
