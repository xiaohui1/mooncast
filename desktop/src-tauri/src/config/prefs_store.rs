use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, RwLock};
use thiserror::Error;
use url::Url;

use super::models::{default_sub_url, DesktopPrefs};

#[derive(Debug, Error)]
pub enum PrefsError {
    #[error("I/O error: {0}")]
    Io(#[from] std::io::Error),
    #[error("JSON error: {0}")]
    Json(#[from] serde_json::Error),
}

pub type PrefsResult<T> = Result<T, PrefsError>;

pub struct PrefsStore {
    file_path: PathBuf,
    inner: Arc<RwLock<DesktopPrefs>>,
}

impl PrefsStore {
    pub fn load(app_data_dir: &Path) -> Self {
        let file_path = app_data_dir.join("prefs.json");
        let mut prefs = fs::read_to_string(&file_path)
            .ok()
            .and_then(|raw| serde_json::from_str::<DesktopPrefs>(&raw).ok())
            .unwrap_or_default();

        let mut migrated = false;
        let sub_trimmed = prefs.subscription_url.trim().to_string();
        if sub_trimmed.is_empty() || sub_trimmed.to_ascii_lowercase().ends_with(".enc") {
            prefs.subscription_url = default_sub_url().to_string();
            migrated = true;
        }
        prefs.active_base_url = normalize_base_url(&prefs.active_base_url);
        prefs.manual_base_url = normalize_base_url(&prefs.manual_base_url);
        prefs.proxy_threads = prefs.proxy_threads.clamp(4, 16);
        prefs.volume = prefs.volume.clamp(0.0, 130.0);
        prefs.subtitle_scale = prefs.subtitle_scale.clamp(0.5, 2.5);
        prefs.default_quality = normalize_default_quality(&prefs.default_quality);

        let store = Self {
            file_path,
            inner: Arc::new(RwLock::new(prefs)),
        };
        if migrated {
            let _ = store.persist_current();
        }
        store
    }

    pub fn snapshot(&self) -> DesktopPrefs {
        self.inner
            .read()
            .map(|guard| guard.clone())
            .unwrap_or_default()
    }

    pub fn update<F>(&self, f: F) -> PrefsResult<()>
    where
        F: FnOnce(&mut DesktopPrefs),
    {
        let mut guard = self
            .inner
            .write()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        f(&mut guard);
        guard.active_base_url = normalize_base_url(&guard.active_base_url);
        guard.manual_base_url = normalize_base_url(&guard.manual_base_url);
        guard.proxy_threads = guard.proxy_threads.clamp(4, 16);
        guard.volume = guard.volume.clamp(0.0, 130.0);
        guard.subtitle_scale = guard.subtitle_scale.clamp(0.5, 2.5);
        guard.default_quality = normalize_default_quality(&guard.default_quality);
        Self::write_atomic(&self.file_path, &guard)
    }

    pub fn clear_session(&self) -> PrefsResult<()> {
        self.update(|p| {
            p.auth_token.clear();
            p.cookie_header.clear();
        })
    }

    fn persist_current(&self) -> PrefsResult<()> {
        let guard = self
            .inner
            .read()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        Self::write_atomic(&self.file_path, &guard)
    }

    fn write_atomic(file_path: &Path, prefs: &DesktopPrefs) -> PrefsResult<()> {
        if let Some(parent) = file_path.parent() {
            fs::create_dir_all(parent)?;
        }
        let json = serde_json::to_string_pretty(prefs)?;
        let tmp_name = format!(
            ".{}.tmp.{}",
            file_path
                .file_name()
                .and_then(|n| n.to_str())
                .unwrap_or("prefs.json"),
            std::process::id()
        );
        let tmp_path = file_path.with_file_name(tmp_name);
        fs::write(&tmp_path, json)?;
        if file_path.exists() {
            let _ = fs::remove_file(file_path);
        }
        fs::rename(&tmp_path, file_path)?;
        Ok(())
    }
}

pub fn normalize_default_quality(raw: &str) -> String {
    match raw.trim().to_ascii_lowercase().as_str() {
        "4k" => "4k".to_string(),
        "1080p" => "1080p".to_string(),
        _ => "original".to_string(),
    }
}

pub fn normalize_base_url(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let with_scheme = if trimmed.starts_with("http://") || trimmed.starts_with("https://") {
        trimmed.to_string()
    } else {
        format!("http://{trimmed}")
    };
    with_scheme.trim_end_matches('/').to_string()
}

pub fn origin_of(raw_url: &str) -> Option<String> {
    let parsed = Url::parse(raw_url).ok()?;
    let scheme = parsed.scheme();
    let host = parsed.host_str()?;
    match parsed.port() {
        Some(port) => Some(format!("{scheme}://{host}:{port}")),
        None => Some(format!("{scheme}://{host}")),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    #[test]
    fn loads_defaults_and_persists_atomically() {
        let dir = tempdir().unwrap();
        let store = PrefsStore::load(dir.path());
        assert_eq!(store.snapshot().proxy_threads, 8);

        store
            .update(|p| {
                p.manual_base_url = " http://127.0.0.1:5220/ ".to_string();
                p.proxy_threads = 20; // should clamp to 16
            })
            .unwrap();

        let reloaded = PrefsStore::load(dir.path());
        let snap = reloaded.snapshot();
        assert_eq!(snap.manual_base_url, "http://127.0.0.1:5220");
        assert_eq!(snap.proxy_threads, 16);
    }

    #[test]
    fn migrates_legacy_enc_subscription_url() {
        let dir = tempdir().unwrap();
        let legacy = DesktopPrefs {
            subscription_url: "https://example.com/endpoints.enc".to_string(),
            ..Default::default()
        };
        fs::write(
            dir.path().join("prefs.json"),
            serde_json::to_string_pretty(&legacy).unwrap(),
        )
        .unwrap();

        let store = PrefsStore::load(dir.path());
        assert_eq!(store.snapshot().subscription_url, default_sub_url());
    }

    #[test]
    fn normalizes_urls_and_clears_session() {
        assert_eq!(normalize_base_url("127.0.0.1:5220/"), "http://127.0.0.1:5220");
        assert_eq!(
            origin_of("https://example.com:8443/path?a=1"),
            Some("https://example.com:8443".to_string())
        );

        let dir = tempdir().unwrap();
        let store = PrefsStore::load(dir.path());
        store
            .update(|p| {
                p.auth_token = "sample_token_value".to_string();
                p.cookie_header = "sid=sample".to_string();
            })
            .unwrap();
        store.clear_session().unwrap();
        let snap = store.snapshot();
        assert!(snap.auth_token.is_empty());
        assert!(snap.cookie_header.is_empty());
    }
}
