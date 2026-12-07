use std::collections::VecDeque;
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

const MAX_LOG_ENTRIES: usize = 500;
const MAX_LOG_FILE_BYTES: u64 = 2 * 1024 * 1024;

pub struct DiagnosticLog {
    entries: Mutex<VecDeque<String>>,
    file_enabled: AtomicBool,
    log_file: Mutex<Option<PathBuf>>,
}

impl Default for DiagnosticLog {
    fn default() -> Self {
        Self::new()
    }
}

impl DiagnosticLog {
    pub fn new() -> Self {
        Self {
            entries: Mutex::new(VecDeque::with_capacity(MAX_LOG_ENTRIES)),
            file_enabled: AtomicBool::new(false),
            log_file: Mutex::new(None),
        }
    }

    pub fn configure_file_logging(&self, log_dir: PathBuf, enabled: bool) {
        let path = log_dir.join("client.log");
        if enabled {
            let _ = fs::create_dir_all(&log_dir);
        }
        if let Ok(mut guard) = self.log_file.lock() {
            *guard = Some(path);
        }
        self.file_enabled.store(enabled, Ordering::Relaxed);
    }

    pub fn set_file_logging_enabled(&self, enabled: bool) {
        if enabled {
            if let Ok(guard) = self.log_file.lock() {
                if let Some(path) = guard.as_ref() {
                    if let Some(parent) = path.parent() {
                        let _ = fs::create_dir_all(parent);
                    }
                }
            }
        }
        self.file_enabled.store(enabled, Ordering::Relaxed);
        self.info(
            "diag",
            if enabled {
                "本地客户端日志记录已开启"
            } else {
                "本地客户端日志写入已关闭（仅保留内存环形缓冲）"
            },
        );
    }

    pub fn is_file_logging_enabled(&self) -> bool {
        self.file_enabled.load(Ordering::Relaxed)
    }

    pub fn log_file_path(&self) -> String {
        self.log_file
            .lock()
            .ok()
            .and_then(|g| g.as_ref().map(|p| p.to_string_lossy().to_string()))
            .unwrap_or_default()
    }

    pub fn info(&self, tag: &str, message: &str) {
        self.push("INFO", tag, message);
    }

    pub fn warn(&self, tag: &str, message: &str) {
        self.push("WARN", tag, message);
    }

    pub fn error(&self, tag: &str, message: &str) {
        self.push("ERROR", tag, message);
    }

    pub fn push(&self, level: &str, tag: &str, message: &str) {
        let ts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs())
            .unwrap_or(0);
        let clean = redact_sensitive(message);
        let line = format!("[{ts}] [{level}] [{tag}] {clean}");
        {
            let mut guard = self
                .entries
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            if guard.len() >= MAX_LOG_ENTRIES {
                guard.pop_front();
            }
            guard.push_back(line.clone());
        }
        if self.file_enabled.load(Ordering::Relaxed) {
            self.append_to_file(&line);
        }
    }

    fn append_to_file(&self, line: &str) {
        let path_opt = self.log_file.lock().ok().and_then(|g| g.clone());
        let Some(path) = path_opt else {
            return;
        };
        if let Ok(meta) = fs::metadata(&path) {
            if meta.len() >= MAX_LOG_FILE_BYTES {
                let rotated = path.with_extension("log.1");
                let _ = fs::remove_file(&rotated);
                let _ = fs::rename(&path, &rotated);
            }
        }
        if let Ok(mut file) = OpenOptions::new().create(true).append(true).open(&path) {
            let _ = writeln!(file, "{line}");
        }
    }

    pub fn clear(&self) {
        if let Ok(mut guard) = self.entries.lock() {
            guard.clear();
        }
        if let Ok(guard) = self.log_file.lock() {
            if let Some(path) = guard.as_ref() {
                let _ = fs::remove_file(path);
                let _ = fs::remove_file(path.with_extension("log.1"));
            }
        }
    }

    pub fn len(&self) -> usize {
        self.entries.lock().map(|g| g.len()).unwrap_or(0)
    }

    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }

    pub fn export_text(&self) -> String {
        let guard = self
            .entries
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        guard.iter().cloned().collect::<Vec<_>>().join("\n")
    }
}

/// Redacts Bearer tokens, Authorization/Cookie headers, and query `token=` parameters.
pub fn redact_sensitive(input: &str) -> String {
    let mut out = input.to_string();
    for marker in [
        "Bearer ",
        "bearer ",
        "Authorization:",
        "authorization:",
        "Cookie:",
        "cookie:",
        "token=",
        "cookie=",
    ] {
        out = redact_after_marker(&out, marker);
    }
    out
}

fn redact_after_marker(input: &str, marker: &str) -> String {
    let mut result = String::with_capacity(input.len());
    let mut rest = input;
    while let Some(idx) = rest.find(marker) {
        let (before, after_start) = rest.split_at(idx + marker.len());
        result.push_str(before);
        let after_ws = after_start.trim_start_matches(' ');
        let ws_len = after_start.len() - after_ws.len();
        result.push_str(&after_start[..ws_len]);

        let end = after_ws
            .find(|c: char| c.is_whitespace() || c == '&' || c == ';' || c == '"' || c == '\'')
            .unwrap_or(after_ws.len());
        if end > 0 {
            result.push_str("***");
        }
        rest = &after_ws[end..];
    }
    result.push_str(rest);
    result
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    #[test]
    fn ring_buffer_caps_at_500_entries() {
        let log = DiagnosticLog::new();
        for i in 0..550 {
            log.info("test", &format!("line {i}"));
        }
        assert_eq!(log.len(), 500);
        let text = log.export_text();
        assert!(!text.contains("line 0\n"));
        assert!(text.contains("line 549"));
    }

    #[test]
    fn redacts_tokens_and_cookies() {
        let log = DiagnosticLog::new();
        log.warn(
            "http",
            "GET /api/v1/stream/302/abc?mode=original&token=secret_val_123 Authorization: Bearer abc.def.ghi Cookie: sid=xyz",
        );
        let exported = log.export_text();
        assert!(!exported.contains("secret_val_123"));
        assert!(!exported.contains("abc.def.ghi"));
        assert!(!exported.contains("sid=xyz"));
        assert!(exported.contains("***"));
    }

    #[test]
    fn respects_local_log_file_toggle_and_clear() {
        let dir = tempdir().unwrap();
        let log = DiagnosticLog::new();
        log.configure_file_logging(dir.path().to_path_buf(), false);
        log.info("boot", "memory only entry");
        assert!(!dir.path().join("client.log").exists());

        log.set_file_logging_enabled(true);
        log.info("player", "disk logged entry");
        let content = fs::read_to_string(dir.path().join("client.log")).unwrap();
        assert!(content.contains("disk logged entry"));

        log.clear();
        assert!(!dir.path().join("client.log").exists());
        assert_eq!(log.len(), 0);
    }
}
