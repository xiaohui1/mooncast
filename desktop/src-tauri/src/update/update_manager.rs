use std::fs::File;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use futures_util::StreamExt;
use reqwest::Client;
use serde::Serialize;
use serde_json::Value;
use sha2::{Digest, Sha256};

use crate::config::models::{default_update_url, version_code, VERSION_NAME};
use crate::config::PrefsStore;
use crate::debug::DiagnosticLog;
use crate::network::endpoint_resolver::{decode_gitee_api_content, gitee_contents_api_url};
use crate::update::models::{DesktopReleaseNode, UpdateCheckResult};

const CHECK_INTERVAL_MS: i64 = 24 * 60 * 60 * 1000;
const PROGRESS_THROTTLE_MS: u128 = 120;

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct OtaDownloadProgress {
    pub phase: String,
    pub downloaded: u64,
    pub total: u64,
    pub percent: f64,
    pub speed_bps: u64,
    pub source_index: usize,
    pub source_total: usize,
    pub source_label: String,
}

pub struct AppUpdateManager {
    prefs: Arc<PrefsStore>,
    diag: Arc<DiagnosticLog>,
    manifest_client: Client,
    download_client: Client,
    direct_download_client: Client,
}

impl AppUpdateManager {
    pub fn new(prefs: Arc<PrefsStore>, diag: Arc<DiagnosticLog>) -> Self {
        let ua = format!("MoonCastDesktop/{VERSION_NAME}");
        let manifest_client = Client::builder()
            .timeout(Duration::from_secs(12))
            .user_agent(ua.clone())
            .build()
            .unwrap_or_else(|_| Client::new());
        let download_client = Client::builder()
            .connect_timeout(Duration::from_secs(15))
            .read_timeout(Duration::from_secs(30))
            .user_agent(ua.clone())
            .build()
            .unwrap_or_else(|_| Client::new());
        let direct_download_client = Client::builder()
            .connect_timeout(Duration::from_secs(15))
            .read_timeout(Duration::from_secs(30))
            .no_proxy()
            .user_agent(ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        Self {
            prefs,
            diag,
            manifest_client,
            download_client,
            direct_download_client,
        }
    }

    pub fn current_platform_key() -> &'static str {
        #[cfg(target_os = "windows")]
        {
            "windows"
        }
        #[cfg(all(target_os = "macos", target_arch = "aarch64"))]
        {
            "macos_arm64"
        }
        #[cfg(all(target_os = "macos", target_arch = "x86_64"))]
        {
            "macos_x64"
        }
        #[cfg(not(any(target_os = "windows", target_os = "macos")))]
        {
            "windows"
        }
    }

    pub async fn check(&self, manual: bool) -> UpdateCheckResult {
        self.check_against_url(default_update_url(), manual).await
    }

    pub async fn check_against_url(&self, manifest_url: &str, manual: bool) -> UpdateCheckResult {
        let cur_code = version_code();
        let cur_name = VERSION_NAME.to_string();
        let now_ms = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_millis() as i64)
            .unwrap_or(0);

        let snap = self.prefs.snapshot();
        if !manual {
            let elapsed = now_ms - snap.last_update_check_ms;
            if (0..CHECK_INTERVAL_MS).contains(&elapsed) {
                return UpdateCheckResult::UpToDate {
                    current_name: cur_name,
                    current_code: cur_code,
                    note: None,
                };
            }
        }
        let _ = self.prefs.update(|p| {
            p.last_update_check_ms = now_ms;
        });

        let url = manifest_url.trim();
        if url.is_empty() {
            return UpdateCheckResult::UpToDate {
                current_name: cur_name,
                current_code: cur_code,
                note: None,
            };
        }

        let body = match self.fetch_manifest_json(url).await {
            ManifestFetch::Ok(b) => b,
            ManifestFetch::NotFound => {
                return UpdateCheckResult::UpToDate {
                    current_name: cur_name,
                    current_code: cur_code,
                    note: if manual {
                        Some("暂未发布在线更新清单".to_string())
                    } else {
                        None
                    },
                };
            }
            ManifestFetch::Error(msg) => {
                if !manual {
                    return UpdateCheckResult::UpToDate {
                        current_name: cur_name,
                        current_code: cur_code,
                        note: None,
                    };
                }
                return UpdateCheckResult::Failed { reason: msg };
            }
        };

        let key = Self::current_platform_key();
        let Some(node) = parse_desktop_node(&body, key) else {
            if !manual {
                return UpdateCheckResult::UpToDate {
                    current_name: cur_name,
                    current_code: cur_code,
                    note: None,
                };
            }
            return UpdateCheckResult::UpToDate {
                current_name: cur_name,
                current_code: cur_code,
                note: Some(format!("更新清单暂未包含 {key} 桌面端节点")),
            };
        };

        if node.version_code <= cur_code {
            return UpdateCheckResult::UpToDate {
                current_name: cur_name,
                current_code: cur_code,
                note: if manual {
                    Some("当前已是最新版本".to_string())
                } else {
                    None
                },
            };
        }

        if !manual && !node.force && node.version_code == snap.ignored_version_code {
            return UpdateCheckResult::UpToDate {
                current_name: cur_name,
                current_code: cur_code,
                note: None,
            };
        }

        if node.download_url.is_empty() && node.fallback_urls.is_empty() {
            return UpdateCheckResult::UpToDate {
                current_name: cur_name,
                current_code: cur_code,
                note: if manual {
                    Some("暂未发布可下载的安装包".to_string())
                } else {
                    None
                },
            };
        }

        self.diag.info(
            "ota",
            &format!("update available: {} ({})", node.version_name, node.version_code),
        );
        UpdateCheckResult::Available { info: node }
    }

    pub async fn download_and_install<F>(
        &self,
        info: &DesktopReleaseNode,
        mut on_progress: F,
    ) -> Result<PathBuf, String>
    where
        F: FnMut(OtaDownloadProgress),
    {
        let urls = collect_download_urls(info);
        if urls.is_empty() {
            return Err("没有可用的更新下载地址".to_string());
        }

        let ext = installer_extension();
        let dest = std::env::temp_dir().join(format!("mooncast-update-{}.{}", info.version_code, ext));
        let part =
            std::env::temp_dir().join(format!("mooncast-update-{}.{}.part", info.version_code, ext));

        let source_total = urls.len();
        let (source_index, source_label, actual_bytes) = self
            .download_to_temp_with_progress(info, &dest, &part, source_total, &mut on_progress)
            .await?;

        let total = if info.size_bytes > 0 {
            info.size_bytes
        } else {
            actual_bytes
        };
        on_progress(make_progress(
            "launching",
            total,
            total,
            0,
            source_index,
            source_total,
            &source_label,
        ));
        launch_installer(&dest)?;
        on_progress(make_progress(
            "done",
            total,
            total,
            0,
            source_index,
            source_total,
            &source_label,
        ));
        Ok(dest)
    }

    async fn download_to_temp_with_progress<F>(
        &self,
        info: &DesktopReleaseNode,
        dest: &Path,
        part: &Path,
        source_total: usize,
        on_progress: &mut F,
    ) -> Result<(usize, String, u64), String>
    where
        F: FnMut(OtaDownloadProgress),
    {
        let urls = collect_download_urls(info);
        let mut last_err = String::from("下载失败");

        for (idx, url) in urls.iter().enumerate() {
            let source_index = idx + 1;
            let source_label = source_label_from_url(url);

            match self
                .download_one(
                    url,
                    part,
                    info.size_bytes,
                    source_index,
                    source_total,
                    &source_label,
                    on_progress,
                )
                .await
            {
                Ok(downloaded_bytes) => {
                    let total = if info.size_bytes > 0 {
                        info.size_bytes
                    } else {
                        downloaded_bytes
                    };
                    on_progress(make_progress(
                        "verifying",
                        downloaded_bytes,
                        total,
                        0,
                        source_index,
                        source_total,
                        &source_label,
                    ));

                    if !info.sha256.trim().is_empty() && !verify_sha256_file(part, &info.sha256)? {
                        let _ = std::fs::remove_file(part);
                        last_err = format!("{source_label} 安装包 SHA-256 完整性校验失败");
                        self.diag.warn("ota", &last_err);
                        continue;
                    }
                    if dest.exists() {
                        let _ = std::fs::remove_file(dest);
                    }
                    std::fs::rename(part, dest).map_err(|e| e.to_string())?;
                    return Ok((source_index, source_label, downloaded_bytes));
                }
                Err(err) => {
                    let _ = std::fs::remove_file(part);
                    last_err = format!("{source_label}: {err}");
                    self.diag.warn("ota", &format!("download source failed: {last_err}"));
                }
            }
        }
        Err(last_err)
    }

    async fn download_one<F>(
        &self,
        url: &str,
        part_path: &Path,
        known_total: u64,
        source_index: usize,
        source_total: usize,
        source_label: &str,
        on_progress: &mut F,
    ) -> Result<u64, String>
    where
        F: FnMut(OtaDownloadProgress),
    {
        let client = if use_direct_download_client(url) {
            &self.direct_download_client
        } else {
            &self.download_client
        };

        on_progress(make_progress(
            "downloading",
            0,
            known_total,
            0,
            source_index,
            source_total,
            source_label,
        ));

        let resp = client.get(url).send().await.map_err(|e| e.to_string())?;
        if !resp.status().is_success() {
            return Err(format!("HTTP {}", resp.status().as_u16()));
        }
        let total = if known_total > 0 {
            known_total
        } else {
            resp.content_length().unwrap_or(0)
        };

        let mut file = File::create(part_path).map_err(|e| e.to_string())?;
        let mut stream = resp.bytes_stream();
        let mut downloaded = 0u64;
        let started = Instant::now();
        let mut last_emit = Instant::now();

        while let Some(chunk_res) = stream.next().await {
            let chunk = chunk_res.map_err(|e| e.to_string())?;
            file.write_all(&chunk).map_err(|e| e.to_string())?;
            downloaded += chunk.len() as u64;

            if last_emit.elapsed().as_millis() >= PROGRESS_THROTTLE_MS {
                let speed_bps = calc_speed_bps(downloaded, started);
                on_progress(make_progress(
                    "downloading",
                    downloaded,
                    total,
                    speed_bps,
                    source_index,
                    source_total,
                    source_label,
                ));
                last_emit = Instant::now();
            }
        }
        file.flush().map_err(|e| e.to_string())?;

        let speed_bps = calc_speed_bps(downloaded, started);
        on_progress(make_progress(
            "downloading",
            downloaded,
            total,
            speed_bps,
            source_index,
            source_total,
            source_label,
        ));
        Ok(downloaded)
    }

    async fn fetch_manifest_json(&self, raw_url: &str) -> ManifestFetch {
        match self.manifest_client.get(raw_url).send().await {
            Ok(resp) => {
                if resp.status().as_u16() == 404 {
                    return ManifestFetch::NotFound;
                }
                if resp.status().is_success() {
                    if let Ok(txt) = resp.text().await {
                        if txt.trim_start().starts_with('{') {
                            return ManifestFetch::Ok(txt);
                        }
                    }
                }
            }
            Err(err) => {
                self.diag.warn("ota", &format!("raw manifest fail: {err}"));
            }
        }

        if let Some(api_url) = gitee_contents_api_url(raw_url) {
            if let Ok(resp) = self.manifest_client.get(&api_url).send().await {
                if resp.status().as_u16() == 404 {
                    return ManifestFetch::NotFound;
                }
                if resp.status().is_success() {
                    if let Ok(raw) = resp.text().await {
                        if let Ok(decoded) = decode_gitee_api_content(&raw) {
                            if decoded.trim_start().starts_with('{') {
                                return ManifestFetch::Ok(decoded);
                            }
                        }
                    }
                }
            }
        }

        ManifestFetch::Error("无法拉取更新清单，请检查网络".to_string())
    }
}

enum ManifestFetch {
    Ok(String),
    NotFound,
    Error(String),
}

fn collect_download_urls(info: &DesktopReleaseNode) -> Vec<String> {
    let mut urls = Vec::new();
    if !info.download_url.trim().is_empty() {
        urls.push(info.download_url.trim().to_string());
    }
    for u in &info.fallback_urls {
        if !u.trim().is_empty() {
            urls.push(u.trim().to_string());
        }
    }
    urls
}

fn installer_extension() -> &'static str {
    if cfg!(target_os = "macos") {
        "dmg"
    } else {
        "exe"
    }
}

fn use_direct_download_client(url: &str) -> bool {
    let lower = url.to_ascii_lowercase();
    lower.contains("gitee.com") || lower.contains("ghfast.top") || lower.contains("gh-proxy.com")
}

fn source_label_from_url(url: &str) -> String {
    let lower = url.to_ascii_lowercase();
    if lower.contains("gitee.com") {
        "Gitee 国内直链".to_string()
    } else if lower.contains("ghfast.top") {
        "ghfast 加速镜".to_string()
    } else if lower.contains("gh-proxy.com") {
        "gh-proxy 加速镜".to_string()
    } else {
        "GitHub 源".to_string()
    }
}

fn calc_speed_bps(downloaded: u64, started: Instant) -> u64 {
    let secs = started.elapsed().as_secs_f64();
    if secs > 0.0 {
        (downloaded as f64 / secs) as u64
    } else {
        0
    }
}

fn make_progress(
    phase: &str,
    downloaded: u64,
    total: u64,
    speed_bps: u64,
    source_index: usize,
    source_total: usize,
    source_label: &str,
) -> OtaDownloadProgress {
    let percent = if total > 0 {
        ((downloaded as f64 / total as f64) * 100.0).clamp(0.0, 100.0)
    } else if matches!(phase, "verifying" | "launching" | "done") {
        100.0
    } else {
        0.0
    };
    OtaDownloadProgress {
        phase: phase.to_string(),
        downloaded,
        total,
        percent,
        speed_bps,
        source_index,
        source_total,
        source_label: source_label.to_string(),
    }
}

pub fn parse_desktop_node(json_body: &str, platform_key: &str) -> Option<DesktopReleaseNode> {
    let root: Value = serde_json::from_str(json_body.trim()).ok()?;
    let node = root.get(platform_key)?;
    if node.is_null() {
        return None;
    }
    let download_url = node
        .get("download_url")
        .or_else(|| node.get("apk_url"))
        .and_then(|v| v.as_str())
        .unwrap_or_default()
        .trim()
        .to_string();
    let fallback_urls = node
        .get("fallback_urls")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|v| v.as_str().map(|s| s.trim().to_string()))
                .filter(|s| !s.is_empty())
                .collect()
        })
        .unwrap_or_default();

    Some(DesktopReleaseNode {
        version_code: node
            .get("version_code")
            .and_then(|v| v.as_i64())
            .unwrap_or(0),
        version_name: node
            .get("version_name")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string(),
        force: node.get("force").and_then(|v| v.as_bool()).unwrap_or(false),
        changelog: node
            .get("changelog")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string(),
        download_url,
        fallback_urls,
        sha256: node
            .get("sha256")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .trim()
            .to_ascii_lowercase(),
        size_bytes: node
            .get("size_bytes")
            .and_then(|v| v.as_u64())
            .unwrap_or(0),
    })
}

pub fn verify_sha256_bytes(data: &[u8], expected_hex: &str) -> bool {
    let mut hasher = Sha256::new();
    hasher.update(data);
    let actual = hex::encode(hasher.finalize());
    actual.eq_ignore_ascii_case(expected_hex.trim())
}

pub fn verify_sha256_file(path: &Path, expected_hex: &str) -> Result<bool, String> {
    let bytes = std::fs::read(path).map_err(|e| e.to_string())?;
    Ok(verify_sha256_bytes(&bytes, expected_hex))
}

fn launch_installer(path: &Path) -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        std::process::Command::new("open")
            .arg(path)
            .spawn()
            .map_err(|e| format!("无法打开安装包: {e}"))?;
        return Ok(());
    }
    #[cfg(target_os = "windows")]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x08000000;
        std::process::Command::new("cmd")
            .args(["/C", "start", ""])
            .arg(path)
            .creation_flags(CREATE_NO_WINDOW)
            .spawn()
            .map_err(|e| format!("无法启动安装程序: {e}"))?;
        return Ok(());
    }
    #[cfg(not(any(target_os = "windows", target_os = "macos")))]
    {
        let _ = path;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Mutex;
    use tempfile::tempdir;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    #[test]
    fn parses_windows_and_macos_nodes_and_verifies_sha256() {
        let manifest = r#"{
            "version_code": 20020,
            "version_name": "1.5.0",
            "windows": {
                "version_code": 20020,
                "version_name": "1.5.0",
                "force": false,
                "changelog": "4K HDR",
                "download_url": "https://example.com/mooncast.exe",
                "fallback_urls": ["https://mirror.example.com/mooncast.exe"],
                "sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
                "size_bytes": 1024
            },
            "macos_arm64": {
                "version_code": 20020,
                "version_name": "1.5.0",
                "download_url": "https://example.com/mooncast-arm64.dmg",
                "sha256": "abc"
            }
        }"#;

        let win = parse_desktop_node(manifest, "windows").unwrap();
        assert_eq!(win.version_code, 20020);
        assert_eq!(win.download_url, "https://example.com/mooncast.exe");
        assert_eq!(win.fallback_urls.len(), 1);

        let mac = parse_desktop_node(manifest, "macos_arm64").unwrap();
        assert_eq!(mac.download_url, "https://example.com/mooncast-arm64.dmg");

        assert!(verify_sha256_bytes(b"abc", &win.sha256));
        assert!(!verify_sha256_bytes(b"abcd", &win.sha256));
    }

    #[tokio::test]
    async fn handles_404_manifest_gracefully() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let srv = tokio::spawn(async move {
            if let Ok((mut sock, _)) = listener.accept().await {
                let mut buf = [0u8; 512];
                let _ = sock.read(&mut buf).await;
                let _ = sock
                    .write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                    .await;
            }
        });

        let dir = tempdir().unwrap();
        let prefs = Arc::new(PrefsStore::load(dir.path()));
        let diag = Arc::new(DiagnosticLog::new());
        let mgr = AppUpdateManager::new(prefs, diag);
        let res = mgr
            .check_against_url(&format!("http://{addr}/version.json"), true)
            .await;
        match res {
            UpdateCheckResult::UpToDate { note, .. } => {
                assert_eq!(note.as_deref(), Some("暂未发布在线更新清单"));
            }
            other => panic!("expected UpToDate 404 note, got {other:?}"),
        }
        srv.abort();
    }

    #[tokio::test]
    async fn falls_back_to_second_source_on_http_500() {
        let body: &[u8] = b"abc";
        let sha256 = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let body_vec = body.to_vec();

        let srv = tokio::spawn(async move {
            for _ in 0..2 {
                if let Ok((mut sock, _)) = listener.accept().await {
                    let mut buf = vec![0u8; 2048];
                    let n = sock.read(&mut buf).await.unwrap_or(0);
                    let req = String::from_utf8_lossy(&buf[..n]);
                    let response = if req.contains("/fail") {
                        b"HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
                            .to_vec()
                    } else {
                        let header = format!(
                            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                            body_vec.len()
                        );
                        let mut out = header.into_bytes();
                        out.extend_from_slice(&body_vec);
                        out
                    };
                    let _ = sock.write_all(&response).await;
                }
            }
        });

        let dir = tempdir().unwrap();
        let prefs = Arc::new(PrefsStore::load(dir.path()));
        let diag = Arc::new(DiagnosticLog::new());
        let mgr = AppUpdateManager::new(prefs, diag);

        let info = DesktopReleaseNode {
            version_code: 99999,
            version_name: "test".to_string(),
            force: false,
            changelog: String::new(),
            download_url: format!("http://{addr}/fail"),
            fallback_urls: vec![format!("http://{addr}/ok")],
            sha256: sha256.to_string(),
            size_bytes: body.len() as u64,
        };

        let ext = installer_extension();
        let dest = dir.path().join(format!("mooncast-update-test-{}.{}", info.version_code, ext));
        let part = dir.path().join(format!(
            "mooncast-update-test-{}.{}.part",
            info.version_code, ext
        ));

        let phases = Arc::new(Mutex::new(Vec::<String>::new()));
        let phases_cap = phases.clone();
        let source_total = 2usize;

        let result = mgr
            .download_to_temp_with_progress(&info, &dest, &part, source_total, &mut |p| {
                phases_cap.lock().unwrap().push(p.phase.clone());
            })
            .await;

        assert!(result.is_ok(), "expected download success, got {result:?}");
        let (source_index, _, actual_bytes) = result.unwrap();
        assert_eq!(source_index, 2, "should succeed from 1-based fallback source #2");
        assert_eq!(actual_bytes, body.len() as u64);
        assert!(dest.exists());
        assert!(verify_sha256_file(&dest, sha256).unwrap());

        let recorded = phases.lock().unwrap();
        assert!(
            recorded.iter().any(|p| p == "downloading"),
            "missing downloading phase, got {recorded:?}"
        );
        assert!(
            recorded.iter().any(|p| p == "verifying"),
            "missing verifying phase, got {recorded:?}"
        );

        srv.abort();
    }
}
