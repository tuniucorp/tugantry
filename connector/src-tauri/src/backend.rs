use crate::model::{
    CONNECTOR_VERSION, DeviceAuthorization, DeviceToken, StoredCredential, TunnelLease,
    normalize_server_url, validate_lease, validate_trusted_ca_pem, validate_verification_url,
};
use reqwest::Certificate;
use reqwest::blocking::{Client, RequestBuilder};
use serde::de::DeserializeOwned;
use serde_json::{Value, json};
use std::time::Duration;

pub(crate) const INVALID_CONNECTOR_CREDENTIAL_MESSAGE: &str = "设备连接授权已失效，请重新连接";

#[derive(Debug)]
pub struct ApiError {
    pub code: String,
}

pub struct BackendClient {
    base_url: String,
    client: Client,
}

impl BackendClient {
    pub fn validate_ca_pem(raw_pem: &str) -> Result<Option<String>, String> {
        let Some(normalized) = validate_trusted_ca_pem(raw_pem)? else {
            return Ok(None);
        };
        let certs = Certificate::from_pem_bundle(normalized.as_bytes())
            .map_err(|_| "无法解析服务端 CA 证书（PEM 格式无效）".to_string())?;
        if certs.is_empty() {
            return Err("CA 证书文件中未找到有效证书".into());
        }
        Ok(Some(normalized))
    }

    pub fn new(server_url: &str, trusted_ca_pem: Option<&str>) -> Result<Self, String> {
        let mut builder = Client::builder()
            .timeout(Duration::from_secs(15))
            .user_agent(format!("TuGantry-Connector/{CONNECTOR_VERSION}"));
        if let Some(raw_pem) = trusted_ca_pem
            && let Some(normalized) = validate_trusted_ca_pem(raw_pem)?
        {
            let certs = Certificate::from_pem_bundle(normalized.as_bytes())
                .map_err(|_| "无法解析服务端 CA 证书（PEM 格式无效）".to_string())?;
            for cert in certs {
                builder = builder.add_root_certificate(cert);
            }
        }
        Ok(Self {
            base_url: normalize_server_url(server_url)?,
            client: builder
                .build()
                .map_err(|_| "无法初始化安全网络客户端".to_string())?,
        })
    }

    pub fn start_device_authorization(&self) -> Result<DeviceAuthorization, String> {
        let mut result: DeviceAuthorization = self.request(self.client.post(self.url("/api/v1/connectors/device-authorizations"))
            .json(&json!({"client":{"name":"TuGantry Connector","version":CONNECTOR_VERSION,"platform":crate::platform::name(),"arch":connector_arch()}})))
            .map_err(display_api_error)?;
        if result.device_code.len() < 24
            || result.user_code.is_empty()
            || result.interval_seconds == 0
        {
            return Err("服务器返回了无效的配对信息".into());
        }
        result.verification_uri =
            validate_verification_url(&result.verification_uri, &self.base_url)?;
        if let Some(url) = &result.verification_uri_complete {
            result.verification_uri_complete =
                Some(validate_verification_url(url, &self.base_url)?);
        }
        Ok(result)
    }

    pub fn poll_device_token(&self, device_code: &str) -> Result<DeviceToken, ApiError> {
        self.request(
            self.client
                .post(self.url("/api/v1/connectors/device-token"))
                .json(&json!({"deviceCode":device_code})),
        )
    }

    pub fn fetch_lease(&self, credential: &StoredCredential) -> Result<TunnelLease, String> {
        let lease = self
            .request(self.auth(
                self.client.get(self.url("/api/v1/connectors/lease")),
                credential,
            ))
            .map_err(display_api_error)?;
        validate_lease(lease)
    }

    pub fn heartbeat(&self, credential: &StoredCredential) -> Result<(), String> {
        self.request_empty(
            self.auth(
                self.client
                    .post(self.url("/api/v1/connectors/heartbeat"))
                    .timeout(Duration::from_secs(5)),
                credential,
            ),
        )
        .map_err(display_api_error)
    }

    pub fn release_lease(&self, credential: &StoredCredential) -> Result<(), String> {
        match self.request_empty(
            self.auth(
                self.client
                    .delete(self.url("/api/v1/connectors/lease"))
                    .timeout(Duration::from_secs(2)),
                credential,
            ),
        ) {
            Ok(()) => Ok(()),
            Err(error) if error.code == "invalid_connector_token" => Ok(()),
            Err(error) => Err(display_api_error(error)),
        }
    }

    pub fn revoke(&self, credential: &StoredCredential) -> Result<(), String> {
        match self.request_empty(self.auth(
            self.client.delete(self.url("/api/v1/connectors/current")),
            credential,
        )) {
            Ok(()) => Ok(()),
            Err(error) if error.code == "invalid_connector_token" => Ok(()),
            Err(error) => Err(display_api_error(error)),
        }
    }

    fn url(&self, path: &str) -> String {
        format!("{}{}", self.base_url, path)
    }
    fn auth(&self, builder: RequestBuilder, credential: &StoredCredential) -> RequestBuilder {
        builder.bearer_auth(&credential.connector_token)
    }

    fn request<T: DeserializeOwned>(&self, builder: RequestBuilder) -> Result<T, ApiError> {
        let response = builder
            .header("Accept", "application/json")
            .send()
            .map_err(|_| ApiError {
                code: "network_unavailable".into(),
            })?;
        let status = response.status();
        let value: Value = response.json().unwrap_or_else(|_| json!({}));
        if status.as_u16() == 428
            && value.get("error").and_then(Value::as_str) == Some("authorization_pending")
        {
            return Err(ApiError {
                code: "authorization_pending".into(),
            });
        }
        if !status.is_success() {
            return Err(ApiError {
                code: value
                    .get("error")
                    .and_then(Value::as_str)
                    .unwrap_or("connector_service_unavailable")
                    .to_string(),
            });
        }
        serde_json::from_value(value).map_err(|_| ApiError {
            code: "invalid_server_response".into(),
        })
    }

    fn request_empty(&self, builder: RequestBuilder) -> Result<(), ApiError> {
        let response = builder
            .header("Accept", "application/json")
            .send()
            .map_err(|_| ApiError {
                code: "network_unavailable".into(),
            })?;
        let status = response.status();
        if status.is_success() {
            return Ok(());
        }
        let value: Value = response.json().unwrap_or_else(|_| json!({}));
        Err(ApiError {
            code: value
                .get("error")
                .and_then(Value::as_str)
                .unwrap_or("connector_service_unavailable")
                .to_string(),
        })
    }
}

fn connector_arch() -> &'static str {
    match std::env::consts::ARCH {
        "aarch64" => "arm64",
        "x86_64" => "x64",
        _ => "unsupported",
    }
}

pub(crate) fn display_api_error(error: ApiError) -> String {
    match error.code.as_str() {
        "network_unavailable" => "无法连接 TuGantry 服务器，请检查网络与地址后重试".into(),
        "invalid_connector_token" => INVALID_CONNECTOR_CREDENTIAL_MESSAGE.into(),
        "invalid_connector_client" => "当前连接器版本或架构不受服务器支持".into(),
        "connector_service_unavailable" => "当前 TuGantry 服务器尚未启用连接器或服务端域名未配置".into(),
        "connector_pairing_unavailable" => "TuGantry 暂时无法创建连接授权".into(),
        "invalid_server_response" => "TuGantry 返回了无法识别的连接响应".into(),
        _ => "TuGantry Connector 服务暂时不可用".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_rust_arch_to_connector_protocol_arch() {
        let expected = if cfg!(target_arch = "aarch64") {
            "arm64"
        } else if cfg!(target_arch = "x86_64") {
            "x64"
        } else {
            "unsupported"
        };
        assert_eq!(connector_arch(), expected);
    }

    #[test]
    fn exposes_safe_actionable_api_errors() {
        assert_eq!(
            display_api_error(ApiError {
                code: "network_unavailable".into()
            }),
            "无法连接 TuGantry 服务器，请检查网络与地址后重试"
        );
        assert_eq!(
            display_api_error(ApiError {
                code: "connector_service_unavailable".into()
            }),
            "当前 TuGantry 服务器尚未启用连接器或服务端域名未配置"
        );
    }

    #[test]
    fn validates_ca_pem_and_builds_client() {
        const TEST_CA_PEM: &str = "-----BEGIN CERTIFICATE-----\n\
MIIDITCCAgmgAwIBAgIUW1miYdl9zPiFZM6b/kcSNW7Bf/gwDQYJKoZIhvcNAQEL\n\
BQAwIDEeMBwGA1UEAwwVVHVHYW50cnkgVW5pdCBUZXN0IENBMB4XDTI2MTIyMjE0\n\
NDEwM1oXDTM2MTIxOTE0NDEwM1owIDEeMBwGA1UEAwwVVHVHYW50cnkgVW5pdCBU\n\
ZXN0IENBMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAvXNVLnv18+uc\n\
eEM/9Je20z+ZF4RpXFxr/0KBMMJ70DZ6rDumib0qOGcwnHAID5zzhC/UCvLInn8o\n\
N2UtHnCjczJN7Ik57UPGrFvUcFu6pDL5Fdc5VJadsviz3eNn9KAC9SWA3NXjhxVr\n\
9lZmcExXF5CkHvsEIvnoKwYig1nIOmWf9fBUkxpTyEaG7oOEntADL5fnthExWRNq\n\
wX1CsQefXzjhygl7pXVZaw7PRRgiukpCv3Gdk7a/y9En65WtCVUuJLsBitPkavvl\n\
WUA4+hmHRk0yGles89v88CAtNMXgWPizJibsFocgr8oRkqhu7VqGhGW8R17uTPok\n\
inGivFrQrwIDAQABo1MwUTAdBgNVHQ4EFgQUH1kFePc3ZgcUVuELwUKhdRSPZAww\n\
HwYDVR0jBBgwFoAUH1kFePc3ZgcUVuELwUKhdRSPZAwwDwYDVR0TAQH/BAUwAwEB\n\
/zANBgkqhkiG9w0BAQsFAAOCAQEACyAakuwgxElyjZETvKzf36jIJl9GUB6FFhxP\n\
jFIQAgnjz8uPFpBDf6Hw3Uu//45DYdRmmNM3XQd5AaD3qEAlMihkTaotVUPRVrIX\n\
xhRExoAHlakmwtH9zKdPZTe4s+HAWJLBOnT1SMqQm+08i17tPLFB/RPAgaiSH604\n\
gmW8HgtAZlBssE8LLVZpxj0EPpShQF9IqnvXeOyRujLjeFUW/qhcK4Be2z/WQgZh\n\
tN7O7Dq1PFD+JmomoaX5uzR6isnJblOvnk5cnKgsTxtTEmOm2dlLKsY5bCCwojvM\n\
w8an+auIyfefscMp6Rxy83qCVyUfWdnvwWzqALm8Qsnv6rlM/w==\n\
-----END CERTIFICATE-----";

        assert!(BackendClient::validate_ca_pem(TEST_CA_PEM).unwrap().is_some());
        assert!(BackendClient::new("https://203.0.113.10", Some(TEST_CA_PEM)).is_ok());
        assert!(BackendClient::new("https://203.0.113.10", None).is_ok());

        let invalid_der = "-----BEGIN CERTIFICATE-----\nnot-valid-base64!!\n-----END CERTIFICATE-----";
        assert!(BackendClient::validate_ca_pem(invalid_der).is_err());
        assert!(BackendClient::new("https://203.0.113.10", Some(invalid_der)).is_err());
    }
}
