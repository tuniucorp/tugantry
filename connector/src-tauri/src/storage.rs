use crate::model::{
    StoredCredential, StoredSettings, normalize_server_url, validate_trusted_ca_pem,
};
use keyring::{Entry, Error as KeyringError};
use std::{fs, path::PathBuf};

const KEYCHAIN_SERVICE: &str = "org.tugantry.connector";
const KEYCHAIN_ACCOUNT: &str = "connector-device";

pub struct SettingsStore {
    path: PathBuf,
}

impl SettingsStore {
    pub fn new(path: PathBuf) -> Self {
        Self { path }
    }

    pub fn load(&self) -> StoredSettings {
        fs::read_to_string(&self.path)
            .ok()
            .and_then(|raw| serde_json::from_str::<StoredSettings>(&raw).ok())
            .and_then(|value| {
                let server_url = normalize_server_url(&value.server_url).ok()?;
                let trusted_ca_pem = value
                    .trusted_ca_pem
                    .as_deref()
                    .and_then(|pem| validate_trusted_ca_pem(pem).ok().flatten());
                Some(StoredSettings {
                    server_url,
                    trusted_ca_pem,
                })
            })
            .unwrap_or_else(|| StoredSettings {
                server_url: String::new(),
                trusted_ca_pem: None,
            })
    }

    pub fn save(&self, settings: &StoredSettings) -> Result<(), String> {
        let trusted_ca_pem = match settings.trusted_ca_pem.as_deref() {
            Some(pem) => validate_trusted_ca_pem(pem)?,
            None => None,
        };
        let normalized = StoredSettings {
            server_url: normalize_server_url(&settings.server_url)?,
            trusted_ca_pem,
        };
        let parent = self
            .path
            .parent()
            .ok_or_else(|| "连接器设置路径无效".to_string())?;
        fs::create_dir_all(parent).map_err(|_| "无法创建连接器设置目录".to_string())?;
        set_mode(parent, 0o700)?;
        let temporary = self.path.with_extension("json.tmp");
        fs::write(
            &temporary,
            format!(
                "{}\n",
                serde_json::to_string_pretty(&normalized)
                    .map_err(|_| "无法编码连接器设置".to_string())?
            ),
        )
        .map_err(|_| "无法保存连接器设置".to_string())?;
        set_mode(&temporary, 0o600)?;
        fs::rename(&temporary, &self.path).map_err(|_| "无法提交连接器设置".to_string())?;
        Ok(())
    }
}

pub struct CredentialStore;

impl CredentialStore {
    fn entry() -> Result<Entry, String> {
        Entry::new(KEYCHAIN_SERVICE, KEYCHAIN_ACCOUNT)
            .map_err(|_| "系统凭据存储不可用，无法访问连接凭证".into())
    }

    pub fn load(&self) -> Result<Option<StoredCredential>, String> {
        match Self::entry()?.get_password() {
            Ok(raw) => {
                let credential: StoredCredential =
                    serde_json::from_str(&raw).map_err(|_| "连接凭证无效".to_string())?;
                validate_credential(&credential)?;
                Ok(Some(credential))
            }
            Err(KeyringError::NoEntry) => Ok(None),
            Err(_) => Err("系统凭据存储不可用，无法读取连接凭证".into()),
        }
    }

    pub fn save(&self, credential: &StoredCredential) -> Result<(), String> {
        validate_credential(credential)?;
        let value =
            serde_json::to_string(credential).map_err(|_| "无法编码连接凭证".to_string())?;
        Self::entry()?
            .set_password(&value)
            .map_err(|_| "系统凭据存储不可用，无法保存连接凭证".into())
    }

    pub fn clear(&self) -> Result<(), String> {
        match Self::entry()?.delete_credential() {
            Ok(()) | Err(KeyringError::NoEntry) => Ok(()),
            Err(_) => Err("系统凭据存储不可用，无法删除连接凭证".into()),
        }
    }
}

fn validate_credential(value: &StoredCredential) -> Result<(), String> {
    if value.connector_token.len() < 32
        || value.connector_id.is_empty()
        || value.employee_display_name.is_empty()
    {
        Err("连接凭证无效".into())
    } else {
        Ok(())
    }
}

#[cfg(unix)]
fn set_mode(path: &std::path::Path, mode: u32) -> Result<(), String> {
    use std::os::unix::fs::PermissionsExt;
    fs::set_permissions(path, fs::Permissions::from_mode(mode))
        .map_err(|_| "无法设置安全文件权限".into())
}

#[cfg(not(unix))]
fn set_mode(_path: &std::path::Path, _mode: u32) -> Result<(), String> {
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    #[test]
    fn rejects_short_credentials_before_keychain_write() {
        let value = StoredCredential {
            connector_token: "short".into(),
            connector_id: "id".into(),
            employee_display_name: "员工".into(),
        };
        assert!(validate_credential(&value).is_err());
    }

    #[test]
    fn settings_store_roundtrips_trusted_ca_pem() {
        let nonce = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!(
            "tugantry-connector-test-{}-{nonce}",
            std::process::id()
        ));
        let store = SettingsStore::new(dir.join("settings.json"));
        let pem = "-----BEGIN CERTIFICATE-----\nTESTCA\n-----END CERTIFICATE-----\n";
        store
            .save(&StoredSettings {
                server_url: "https://203.0.113.10/".into(),
                trusted_ca_pem: Some(pem.into()),
            })
            .expect("save settings with trusted CA");
        let loaded = store.load();
        assert_eq!(loaded.server_url, "https://203.0.113.10");
        assert_eq!(loaded.trusted_ca_pem.as_deref(), Some(pem));

        assert!(
            store
                .save(&StoredSettings {
                    server_url: "https://203.0.113.10".into(),
                    trusted_ca_pem: Some("-----BEGIN PRIVATE KEY-----".into()),
                })
                .is_err()
        );

        store
            .save(&StoredSettings {
                server_url: "https://203.0.113.10".into(),
                trusted_ca_pem: None,
            })
            .expect("clear trusted CA");
        assert_eq!(store.load().trusted_ca_pem, None);

        let _ = fs::remove_dir_all(&dir);
    }
}
