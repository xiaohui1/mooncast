use serde::{Deserialize, Serialize};

pub const FALLBACK_SUB_URL: &str =
    "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/endpoints.json";
pub const FALLBACK_UPDATE_URL: &str =
    "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/version.json";

pub const DEFAULT_SUB_URL: &str = env!("MOONCAST_DEFAULT_SUB_URL");
pub const DEFAULT_UPDATE_URL: &str = env!("MOONCAST_DEFAULT_UPDATE_URL");

pub fn sanitize_endpoint_url<'a>(raw: &'a str, fallback: &'a str) -> &'a str {
    let trimmed = raw.trim();
    if trimmed.is_empty() || trimmed.to_ascii_lowercase().ends_with(".enc") {
        fallback
    } else {
        trimmed
    }
}

pub fn default_sub_url() -> &'static str {
    sanitize_endpoint_url(DEFAULT_SUB_URL, FALLBACK_SUB_URL)
}

pub fn default_update_url() -> &'static str {
    sanitize_endpoint_url(DEFAULT_UPDATE_URL, FALLBACK_UPDATE_URL)
}
pub const VERSION_NAME: &str = env!("MOONCAST_VERSION_NAME");
pub const VERSION_CODE_STR: &str = env!("MOONCAST_VERSION_CODE");

pub fn version_code() -> i64 {
    VERSION_CODE_STR.parse::<i64>().unwrap_or(20010)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum DecoderMode {
    #[default]
    Hardware,
    Software,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum DolbyVisionPolicy {
    #[default]
    Auto,
    ForceToneMap,
    Passthrough,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum ColorToneMode {
    #[default]
    Bright,
    Cinema,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EndpointItem {
    pub key: String,
    pub url: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct DesktopPrefs {
    pub active_base_url: String,
    pub manual_base_url: String,
    pub subscription_url: String,
    pub cached_endpoints: Vec<EndpointItem>,
    pub auth_token: String,
    pub cookie_header: String,
    pub decoder_mode: DecoderMode,
    pub dv_policy: DolbyVisionPolicy,
    pub color_tone_mode: ColorToneMode,
    pub volume: f64,
    pub subtitle_scale: f64,
    pub default_quality: String,
    pub proxy_threads: usize,
    pub last_update_check_ms: i64,
    pub ignored_version_code: i64,
    pub local_log_enabled: bool,
}

impl Default for DesktopPrefs {
    fn default() -> Self {
        Self {
            active_base_url: String::new(),
            manual_base_url: String::new(),
            subscription_url: default_sub_url().to_string(),
            cached_endpoints: Vec::new(),
            auth_token: String::new(),
            cookie_header: String::new(),
            decoder_mode: DecoderMode::Hardware,
            dv_policy: DolbyVisionPolicy::Auto,
            color_tone_mode: ColorToneMode::Bright,
            volume: 100.0,
            subtitle_scale: 1.0,
            default_quality: "original".to_string(),
            proxy_threads: 8,
            last_update_check_ms: 0,
            ignored_version_code: 0,
            local_log_enabled: true,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn default_urls_are_non_empty_https_and_not_enc() {
        let sub = default_sub_url();
        assert!(!sub.is_empty());
        assert!(sub.starts_with("https://"), "unexpected sub url: {sub}");
        assert!(
            !sub.to_ascii_lowercase().ends_with(".enc"),
            "sub url must not end with .enc: {sub}"
        );

        let upd = default_update_url();
        assert!(!upd.is_empty());
        assert!(upd.starts_with("https://"), "unexpected update url: {upd}");
        assert!(
            !upd.to_ascii_lowercase().ends_with(".enc"),
            "update url must not end with .enc: {upd}"
        );
    }

    #[test]
    fn sanitize_endpoint_url_rejects_empty_and_enc() {
        assert_eq!(sanitize_endpoint_url("", FALLBACK_SUB_URL), FALLBACK_SUB_URL);
        assert_eq!(sanitize_endpoint_url("   ", FALLBACK_SUB_URL), FALLBACK_SUB_URL);
        assert_eq!(
            sanitize_endpoint_url("https://example.com/endpoints.enc", FALLBACK_SUB_URL),
            FALLBACK_SUB_URL
        );
        assert_eq!(
            sanitize_endpoint_url("https://example.com/version.ENC", FALLBACK_UPDATE_URL),
            FALLBACK_UPDATE_URL
        );
        assert_eq!(
            sanitize_endpoint_url(" https://example.com/endpoints.json ", FALLBACK_SUB_URL),
            "https://example.com/endpoints.json"
        );
    }
}
