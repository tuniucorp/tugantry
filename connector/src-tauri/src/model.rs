use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::HashSet;
use url::Url;

pub const FRP_VERSION: &str = "0.71.0";
pub const CONNECTOR_VERSION: &str = env!("CARGO_PKG_VERSION");

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase")]
pub struct CapabilityStatus {
    pub id: String,
    pub name: String,
    pub description: String,
    pub enabled: bool,
    pub ready: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PairingView {
    pub user_code: String,
    pub verification_uri: String,
    pub expires_at: String,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase")]
pub struct BrowserInstallationStatus {
    pub state: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub version: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

impl BrowserInstallationStatus {
    pub fn checking() -> Self {
        Self {
            state: "checking".into(),
            version: None,
            error: None,
        }
    }
    pub fn missing() -> Self {
        Self {
            state: "missing".into(),
            version: None,
            error: None,
        }
    }
    pub fn ready(version: String) -> Self {
        Self {
            state: "ready".into(),
            version: Some(version),
            error: None,
        }
    }
    pub fn error(message: impl Into<String>) -> Self {
        Self {
            state: "error".into(),
            version: None,
            error: Some(message.into()),
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ConnectorStatus {
    pub phase: String,
    pub server_url: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub trusted_ca_fingerprint: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub connector_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub employee_display_name: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pairing: Option<PairingView>,
    pub launch_at_login: bool,
    pub frp_version: String,
    pub browser_installation: BrowserInstallationStatus,
    pub capabilities: Vec<CapabilityStatus>,
    pub updated_at: String,
}

impl ConnectorStatus {
    pub fn disconnected(
        server_url: String,
        trusted_ca_fingerprint: Option<String>,
        launch_at_login: bool,
        browser_installation: BrowserInstallationStatus,
    ) -> Self {
        let phase = if server_url.trim().is_empty() {
            "unconfigured"
        } else {
            "disconnected"
        };
        Self {
            phase: phase.into(),
            server_url,
            trusted_ca_fingerprint,
            connector_id: None,
            employee_display_name: None,
            error: None,
            pairing: None,
            launch_at_login,
            frp_version: FRP_VERSION.into(),
            browser_installation,
            capabilities: capability_statuses(&HashSet::new(), &HashSet::new()),
            updated_at: Utc::now().to_rfc3339(),
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DeviceAuthorization {
    pub device_code: String,
    pub user_code: String,
    pub verification_uri: String,
    #[serde(default)]
    pub verification_uri_complete: Option<String>,
    pub expires_at: String,
    pub interval_seconds: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DeviceToken {
    pub connector_token: String,
    pub connector_id: String,
    pub employee_display_name: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct LeaseCapability {
    pub id: String,
    pub proxy_name: String,
    pub remote_port: u16,
    pub adapter_token: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct TunnelLease {
    pub lease_id: String,
    pub expires_at: String,
    pub server_addr: String,
    pub server_port: u16,
    pub server_name: String,
    #[serde(rename = "trustedCaPEM")]
    pub trusted_ca_pem: String,
    pub lease_token: String,
    pub capabilities: Vec<LeaseCapability>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct StoredSettings {
    pub server_url: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub trusted_ca_pem: Option<String>,
}

pub fn validate_trusted_ca_pem(raw: &str) -> Result<Option<String>, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok(None);
    }
    if trimmed.len() > 65_536 || trimmed.contains("PRIVATE KEY") {
        return Err("CA 证书大小或内容无效，且不能包含私钥".into());
    }
    if !trimmed.contains("-----BEGIN CERTIFICATE-----")
        || !trimmed.contains("-----END CERTIFICATE-----")
    {
        return Err("请提供 PEM 格式的 CA 公钥证书".into());
    }
    Ok(Some(format!("{trimmed}\n")))
}

pub fn ca_fingerprint(pem: &str) -> String {
    let mut hasher = Sha256::new();
    hasher.update(pem.trim().as_bytes());
    let digest = hasher.finalize();
    digest[..8]
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct StoredCredential {
    pub connector_token: String,
    pub connector_id: String,
    pub employee_display_name: String,
}

pub fn capability_statuses(
    enabled: &HashSet<String>,
    ready: &HashSet<String>,
) -> Vec<CapabilityStatus> {
    [
        (
            "connector.health",
            "连接器诊断",
            "验证 TuGantry 与这台电脑之间的受控连接。",
            true,
        ),
        (
            "browser.chrome",
            "本机 Chrome",
            "使用专用 Chrome Profile 完成本机浏览器操作。",
            true,
        ),
        (
            "computer.files",
            "文件交换区",
            "在本机浏览器与当前 TuGantry 任务之间显式导入或导出文件。",
            true,
        ),
        (
            "knowledge.read",
            "内网知识库",
            "调用固定的只读知识库查询接口。",
            false,
        ),
    ]
    .into_iter()
    .map(|(id, name, description, implemented)| CapabilityStatus {
        id: id.into(),
        name: name.into(),
        description: description.into(),
        enabled: enabled.contains(id),
        ready: implemented && ready.contains(id),
        reason: if !implemented {
            Some("此 Adapter 尚未在首版启用".into())
        } else if enabled.contains(id) && !ready.contains(id) {
            Some("本机依赖未就绪".into())
        } else {
            None
        },
    })
    .collect()
}

pub fn capability_port(id: &str) -> Option<u16> {
    match id {
        "connector.health" => Some(24870),
        "browser.chrome" => Some(24871),
        "computer.files" => Some(24872),
        "knowledge.read" => Some(24873),
        _ => None,
    }
}

pub fn capability_implemented(id: &str) -> bool {
    matches!(id, "connector.health" | "browser.chrome" | "computer.files")
}

pub fn normalize_server_url(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err("请输入 TuGantry 服务器地址".into());
    }
    let url = Url::parse(trimmed).map_err(|_| "服务器地址无效".to_string())?;
    if !url.username().is_empty()
        || url.password().is_some()
        || url.query().is_some()
        || url.fragment().is_some()
        || !matches!(url.path(), "" | "/")
    {
        return Err("服务器地址只能包含协议和主机名".into());
    }
    let hostname = url.host_str().ok_or_else(|| "服务器地址无效".to_string())?;
    let local =
        hostname == "127.0.0.1" || hostname == "localhost" || hostname.ends_with(".local");
    if url.scheme() != "https" && !(local && url.scheme() == "http") {
        return Err("TuGantry 服务器必须使用 HTTPS（仅本机开发支持 HTTP）".into());
    }
    Ok(url.origin().ascii_serialization())
}

pub fn validate_verification_url(raw: &str, server_url: &str) -> Result<String, String> {
    let value = Url::parse(raw).map_err(|_| "配对地址无效".to_string())?;
    let server = Url::parse(server_url).map_err(|_| "服务器地址无效".to_string())?;
    if value.origin() != server.origin() || value.scheme() != server.scheme() {
        return Err("配对地址不属于当前 TuGantry 服务器".into());
    }
    Ok(value.to_string())
}

fn safe_identifier(value: &str, min: usize, max: usize) -> bool {
    value.len() >= min
        && value.len() <= max
        && value
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
}

fn safe_hostname(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 253
        && value
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'.' || b == b'-')
}

pub fn validate_lease(lease: TunnelLease) -> Result<TunnelLease, String> {
    if !safe_identifier(&lease.lease_id, 8, 120) {
        return Err("无效的连接租约".into());
    }
    if !safe_hostname(&lease.server_addr)
        || !safe_hostname(&lease.server_name)
        || lease.server_port == 0
    {
        return Err("无效的 FRP 服务地址".into());
    }
    if lease.trusted_ca_pem.len() > 65_536
        || !lease.trusted_ca_pem.contains("-----BEGIN CERTIFICATE-----")
        || lease.trusted_ca_pem.contains("PRIVATE KEY")
    {
        return Err("无效的 FRP 信任证书".into());
    }
    if lease.lease_token.len() < 32 {
        return Err("无效的 FRP 临时凭证".into());
    }
    let expires = DateTime::parse_from_rfc3339(&lease.expires_at)
        .map_err(|_| "无效的连接租约期限".to_string())?
        .with_timezone(&Utc);
    let now = Utc::now();
    if expires <= now + Duration::minutes(1) || expires > now + Duration::hours(24) {
        return Err("无效的连接租约期限".into());
    }
    if lease.capabilities.is_empty() || lease.capabilities.len() > 3 {
        return Err("无效的连接能力".into());
    }
    let mut seen = HashSet::new();
    for capability in &lease.capabilities {
        if capability_port(&capability.id).is_none() || !seen.insert(capability.id.as_str()) {
            return Err("连接租约包含未知能力".into());
        }
        if !safe_identifier(&capability.proxy_name, 3, 120)
            || capability.remote_port < 1024
            || capability.adapter_token.len() < 32
        {
            return Err("连接租约包含无效能力".into());
        }
    }
    Ok(lease)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_backend_lease_field_names() {
        let lease: TunnelLease = serde_json::from_value(serde_json::json!({
            "leaseId": "lease_12345678",
            "expiresAt": "2026-08-28T03:00:00Z",
            "serverAddr": "connector.example.test",
            "serverPort": 7000,
            "serverName": "connector.example.test",
            "trustedCaPEM": "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----",
            "leaseToken": "01234567890123456789012345678901",
            "capabilities": [{
                "id": "connector.health",
                "proxyName": "connector_health",
                "remotePort": 24870,
                "adapterToken": "01234567890123456789012345678901"
            }]
        }))
        .expect("backend lease fields should decode");
        assert!(lease.trusted_ca_pem.contains("BEGIN CERTIFICATE"));
    }

    #[test]
    fn accepts_https_and_local_origins() {
        assert_eq!(
            normalize_server_url("https://tugantry.example.com/").unwrap(),
            "https://tugantry.example.com"
        );
        assert_eq!(
            normalize_server_url("http://127.0.0.1:8080/").unwrap(),
            "http://127.0.0.1:8080"
        );
        assert!(normalize_server_url("http://example.com").is_err());
        assert!(normalize_server_url("https://tugantry.example.com/path").is_err());
    }

    #[test]
    fn capability_registry_is_closed() {
        assert!(capability_implemented("browser.chrome"));
        assert!(capability_implemented("computer.files"));
        assert!(!capability_implemented("knowledge.read"));
        assert_eq!(capability_port("shell.exec"), None);
    }

    #[test]
    fn trusted_ca_pem_validation_and_fingerprint() {
        assert_eq!(validate_trusted_ca_pem("   \n ").unwrap(), None);
        let sample = "  -----BEGIN CERTIFICATE-----\nABC\n-----END CERTIFICATE-----  ";
        let normalized = validate_trusted_ca_pem(sample).unwrap().unwrap();
        assert_eq!(
            normalized,
            "-----BEGIN CERTIFICATE-----\nABC\n-----END CERTIFICATE-----\n"
        );
        assert_eq!(ca_fingerprint(sample), ca_fingerprint(&normalized));
        assert_eq!(ca_fingerprint(&normalized).len(), 16);
        assert!(validate_trusted_ca_pem("not a cert").is_err());
        assert!(
            validate_trusted_ca_pem(
                "-----BEGIN CERTIFICATE-----\nA\n-----END CERTIFICATE-----\n-----BEGIN PRIVATE KEY-----"
            )
            .is_err()
        );
        let oversized = format!(
            "-----BEGIN CERTIFICATE-----\n{}\n-----END CERTIFICATE-----",
            "A".repeat(70_000)
        );
        assert!(validate_trusted_ca_pem(&oversized).is_err());
    }
}
