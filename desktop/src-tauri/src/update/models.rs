use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DesktopReleaseNode {
    pub version_code: i64,
    pub version_name: String,
    pub force: bool,
    pub changelog: String,
    pub download_url: String,
    pub fallback_urls: Vec<String>,
    pub sha256: String,
    pub size_bytes: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "camelCase")]
pub enum UpdateCheckResult {
    UpToDate {
        current_name: String,
        current_code: i64,
        note: Option<String>,
    },
    Available {
        info: DesktopReleaseNode,
    },
    Failed {
        reason: String,
    },
}
