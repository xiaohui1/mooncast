use std::collections::VecDeque;
use std::path::PathBuf;
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::process::{Child, Command};
use tokio::sync::Notify;
use uuid::Uuid;

use crate::config::{ColorToneMode, DecoderMode, DolbyVisionPolicy};

const STDERR_RING_CAPACITY: usize = 4096;

const EMBEDDED_OSC_LUA: &str =
    include_str!("../../../binaries/resources/scripts/mooncast_osc.lua");

#[derive(Debug, Clone)]
pub struct MpvLaunchOptions {
    pub ipc_path: String,
    pub stream_url: String,
    pub title: String,
    pub decoder_mode: DecoderMode,
    pub dv_policy: DolbyVisionPolicy,
    pub color_tone_mode: ColorToneMode,
    pub volume: f64,
    pub subtitle_scale: f64,
    pub resume_sec: Option<f64>,
    pub target_platform: &'static str,
    pub config_dir: Option<PathBuf>,
    pub osc_script_path: Option<PathBuf>,
}

pub struct MpvProcessManager {
    child: Child,
    pub ipc_path: String,
    output_tail: Arc<Mutex<VecDeque<u8>>>,
    stdout_eof: Arc<AtomicBool>,
    stderr_eof: Arc<AtomicBool>,
    output_notify: Arc<Notify>,
}

impl MpvProcessManager {
    pub fn generate_ipc_path() -> String {
        let id = Uuid::new_v4().simple().to_string();
        #[cfg(windows)]
        {
            format!(r"\\.\pipe\mooncast-mpv-{id}")
        }
        #[cfg(not(windows))]
        {
            format!("/tmp/mc-{}.sock", &id[..8])
        }
    }

    pub fn current_platform() -> &'static str {
        #[cfg(target_os = "macos")]
        {
            "macos"
        }
        #[cfg(not(target_os = "macos"))]
        {
            "windows"
        }
    }

    pub fn resolve_mpv_binary() -> PathBuf {
        let mut candidates: Vec<PathBuf> = Vec::new();
        if let Ok(exe) = std::env::current_exe() {
            if let Some(dir) = exe.parent() {
                #[cfg(target_os = "windows")]
                {
                    candidates.push(dir.join("mpv-x86_64-pc-windows-msvc.exe"));
                    candidates.push(dir.join("mpv.exe"));
                    candidates.push(dir.join("binaries").join("mpv-x86_64-pc-windows-msvc.exe"));
                }
                #[cfg(target_os = "macos")]
                {
                    candidates.push(dir.join("mpv-aarch64-apple-darwin"));
                    candidates.push(dir.join("mpv-x86_64-apple-darwin"));
                    candidates.push(dir.join("mpv"));
                }
                #[cfg(all(not(target_os = "windows"), not(target_os = "macos")))]
                {
                    candidates.push(dir.join("mpv"));
                }
            }
        }
        if let Ok(_cwd) = std::env::current_dir() {
            #[cfg(target_os = "windows")]
            candidates.push(_cwd.join("binaries").join("mpv-x86_64-pc-windows-msvc.exe"));
            #[cfg(target_os = "macos")]
            {
                candidates.push(_cwd.join("binaries").join("mpv-aarch64-apple-darwin"));
                candidates.push(_cwd.join("binaries").join("mpv-x86_64-apple-darwin"));
            }
        }
        for c in candidates {
            if c.exists() {
                return c;
            }
        }
        #[cfg(target_os = "windows")]
        {
            PathBuf::from("mpv.exe")
        }
        #[cfg(not(target_os = "windows"))]
        {
            PathBuf::from("mpv")
        }
    }

    pub fn resolve_resources_dir() -> Option<PathBuf> {
        if let Ok(exe) = std::env::current_exe() {
            if let Some(dir) = exe.parent() {
                for rel in [
                    "resources",
                    "_up_/binaries/resources",
                    "../Resources/resources",
                    "../Resources/_up_/binaries/resources",
                ] {
                    let p = dir.join(rel);
                    if p.exists() {
                        return Some(p);
                    }
                }
            }
        }
        if let Ok(cwd) = std::env::current_dir() {
            let local = cwd.join("binaries").join("resources");
            if local.exists() {
                return Some(local);
            }
        }
        None
    }

    pub fn resolve_or_extract_osc_script(config_dir: Option<&PathBuf>) -> Option<PathBuf> {
        if let Some(dir) = config_dir {
            let candidate = dir.join("scripts").join("mooncast_osc.lua");
            if candidate.exists() {
                return Some(candidate);
            }
        }
        let fallback = std::env::temp_dir().join("mooncast_osc.lua");
        if std::fs::write(&fallback, EMBEDDED_OSC_LUA).is_ok() {
            Some(fallback)
        } else {
            None
        }
    }

    /// Builds mpv CLI arguments. Note: never includes skip-intro / skip-outro flags.
    pub fn build_launch_args(opts: &MpvLaunchOptions) -> Vec<String> {
        let mut args = vec![
            "--no-config".to_string(),
            "--load-scripts=no".to_string(),
            format!("--input-ipc-server={}", opts.ipc_path),
            "--vo=gpu-next,gpu".to_string(),
            "--hdr-compute-peak=yes".to_string(),
            "--scale=spline36".to_string(),
            "--cscale=spline36".to_string(),
            "--dscale=mitchell".to_string(),
            "--correct-downscaling=yes".to_string(),
            "--linear-downscaling=yes".to_string(),
            "--cache=yes".to_string(),
            "--demuxer-max-bytes=512MiB".to_string(),
            "--demuxer-max-back-bytes=64MiB".to_string(),
            "--cache-secs=90".to_string(),
            "--demuxer-readahead-secs=90".to_string(),
            "--sub-auto=fuzzy".to_string(),
            "--slang=zh,chi,zho,chs,cht,zh-cn,zh-tw".to_string(),
            "--alang=zh,chi,zho,cmn,yue,eng".to_string(),
            "--force-window=immediate".to_string(),
            "--keep-open=yes".to_string(),
            "--idle=yes".to_string(),
            "--border=yes".to_string(),
            "--window-dragging=yes".to_string(),
            "--geometry=1152x648".to_string(),
            "--auto-window-resize=no".to_string(),
            "--keepaspect-window=no".to_string(),
            "--osc=no".to_string(),
            "--osd-bar=no".to_string(),
            format!(
                "--user-agent={}",
                crate::player::redirect_resolver::BROWSER_USER_AGENT
            ),
            format!("--volume={:.0}", opts.volume.clamp(0.0, 130.0)),
            format!("--sub-scale={:.2}", opts.subtitle_scale.clamp(0.5, 2.5)),
            format!("--title={}", opts.title),
        ];

        match opts.color_tone_mode {
            ColorToneMode::Bright => {
                args.push("--tone-mapping=spline".to_string());
                match opts.dv_policy {
                    DolbyVisionPolicy::Passthrough => {
                        args.push("--target-colorspace-hint=yes".to_string());
                    }
                    DolbyVisionPolicy::Auto | DolbyVisionPolicy::ForceToneMap => {
                        args.push("--target-colorspace-hint=no".to_string());
                    }
                }
            }
            ColorToneMode::Cinema => {
                args.push("--tone-mapping=bt.2446a".to_string());
                match opts.dv_policy {
                    DolbyVisionPolicy::ForceToneMap => {
                        args.push("--target-colorspace-hint=no".to_string());
                    }
                    DolbyVisionPolicy::Auto | DolbyVisionPolicy::Passthrough => {
                        args.push("--target-colorspace-hint=yes".to_string());
                    }
                }
            }
        }

        if opts.target_platform == "macos" {
            args.push("--gpu-api=auto".to_string());
            match opts.decoder_mode {
                DecoderMode::Hardware => args.push("--hwdec=videotoolbox-copy".to_string()),
                DecoderMode::Software => args.push("--hwdec=no".to_string()),
            }
        } else {
            if opts.target_platform == "windows" {
                args.push("--title-bar=no".to_string());
            }
            args.push("--gpu-api=d3d11".to_string());
            match opts.decoder_mode {
                DecoderMode::Hardware => args.push("--hwdec=d3d11va-copy".to_string()),
                DecoderMode::Software => args.push("--hwdec=no".to_string()),
            }
        }

        if let Some(sec) = opts.resume_sec.filter(|&s| s > 1.0) {
            args.push(format!("--start={sec:.1}"));
        }

        if let Some(res_dir) = &opts.config_dir {
            let mpv_conf = res_dir.join("mpv.conf");
            if mpv_conf.exists() {
                args.push(format!("--include={}", mpv_conf.to_string_lossy()));
            }
            let input_conf = res_dir.join("input.conf");
            if input_conf.exists() {
                args.push(format!("--input-conf={}", input_conf.to_string_lossy()));
            }
        }

        if let Some(osc_path) = &opts.osc_script_path {
            args.push(format!("--script={}", osc_path.to_string_lossy()));
        }

        args.push(opts.stream_url.clone());
        args
    }

    pub fn spawn(opts: &MpvLaunchOptions) -> Result<Self, String> {
        let bin = Self::resolve_mpv_binary();
        let args = Self::build_launch_args(opts);
        let mut cmd = Command::new(&bin);
        cmd.args(&args)
            .env_remove("MPV_HOME")
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped());

        #[cfg(windows)]
        {
            const CREATE_NO_WINDOW: u32 = 0x08000000;
            cmd.creation_flags(CREATE_NO_WINDOW);
        }

        #[cfg(target_os = "macos")]
        {
            if let Some(icd_path) = Self::resolve_macos_moltenvk_icd(&bin) {
                cmd.env("VK_DRIVER_FILES", &icd_path);
                cmd.env("VK_ICD_FILENAMES", &icd_path);
            }
        }

        let mut child = cmd
            .spawn()
            .map_err(|e| format!("启动 mpv 失败 ({}): {e}", bin.to_string_lossy()))?;

        let output_tail = Arc::new(Mutex::new(VecDeque::with_capacity(STDERR_RING_CAPACITY)));
        let stdout_eof = Arc::new(AtomicBool::new(false));
        let stderr_eof = Arc::new(AtomicBool::new(false));
        let output_notify = Arc::new(Notify::new());

        spawn_pipe_reader(
            child.stdout.take(),
            b"[stdout] ",
            output_tail.clone(),
            stdout_eof.clone(),
            output_notify.clone(),
        );
        spawn_pipe_reader(
            child.stderr.take(),
            b"[stderr] ",
            output_tail.clone(),
            stderr_eof.clone(),
            output_notify.clone(),
        );

        Ok(Self {
            child,
            ipc_path: opts.ipc_path.clone(),
            output_tail,
            stdout_eof,
            stderr_eof,
            output_notify,
        })
    }

    #[cfg(target_os = "macos")]
    fn resolve_macos_moltenvk_icd(mpv_bin: &std::path::Path) -> Option<PathBuf> {
        let mut candidates = Vec::new();
        if let Some(bin_dir) = mpv_bin.parent() {
            candidates.push(bin_dir.join("../Frameworks/libMoltenVK.dylib"));
            candidates.push(bin_dir.join("Frameworks/libMoltenVK.dylib"));
        }
        if let Ok(exe) = std::env::current_exe() {
            if let Some(exe_dir) = exe.parent() {
                candidates.push(exe_dir.join("../Frameworks/libMoltenVK.dylib"));
            }
        }
        let dylib_path = candidates.into_iter().find(|p| p.exists())?;
        let canonical = std::fs::canonicalize(&dylib_path).unwrap_or(dylib_path);
        let manifest = format_moltenvk_icd_json(&canonical.to_string_lossy());
        let icd_path = std::env::temp_dir().join("mooncast_moltenvk_icd.json");
        std::fs::write(&icd_path, manifest).ok()?;
        Some(icd_path)
    }

    pub fn stderr_tail_string(&self) -> String {
        let guard = self
            .output_tail
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        let bytes: Vec<u8> = guard.iter().copied().collect();
        String::from_utf8_lossy(&bytes).trim().to_string()
    }

    pub async fn check_early_exit_async(&mut self) -> Option<String> {
        match self.child.try_wait() {
            Ok(Some(status)) => {
                let deadline = tokio::time::Instant::now() + Duration::from_millis(150);
                while !(self.stdout_eof.load(Ordering::Acquire)
                    && self.stderr_eof.load(Ordering::Acquire))
                {
                    let now = tokio::time::Instant::now();
                    if now >= deadline {
                        break;
                    }
                    let slice = (deadline - now).min(Duration::from_millis(25));
                    let _ = tokio::time::timeout(slice, self.output_notify.notified()).await;
                }
                let tail = self.stderr_tail_string();
                if tail.is_empty() {
                    Some(format!("mpv 启动后提前退出 ({status})"))
                } else {
                    Some(format!("mpv 启动后提前退出 ({status}): {tail}"))
                }
            }
            Ok(None) => None,
            Err(err) => Some(format!("检测 mpv 进程状态失败: {err}")),
        }
    }

    pub async fn wait(&mut self) -> Result<std::process::ExitStatus, std::io::Error> {
        self.child.wait().await
    }

    pub fn try_wait(&mut self) -> Result<Option<std::process::ExitStatus>, std::io::Error> {
        self.child.try_wait()
    }

    pub async fn kill(&mut self) {
        let _ = self.child.kill().await;
        #[cfg(not(windows))]
        {
            let _ = std::fs::remove_file(&self.ipc_path);
        }
    }
}

impl Drop for MpvProcessManager {
    fn drop(&mut self) {
        #[cfg(not(windows))]
        {
            let _ = std::fs::remove_file(&self.ipc_path);
        }
    }
}

fn spawn_pipe_reader<R>(
    reader_opt: Option<R>,
    prefix: &'static [u8],
    tail_ref: Arc<Mutex<VecDeque<u8>>>,
    eof_ref: Arc<AtomicBool>,
    notify_ref: Arc<Notify>,
) where
    R: tokio::io::AsyncRead + Unpin + Send + 'static,
{
    let Some(reader) = reader_opt else {
        eof_ref.store(true, Ordering::Release);
        notify_ref.notify_waiters();
        return;
    };
    let Ok(handle) = tokio::runtime::Handle::try_current() else {
        eof_ref.store(true, Ordering::Release);
        notify_ref.notify_waiters();
        return;
    };
    handle.spawn(async move {
        let mut buf_reader = BufReader::new(reader);
        let mut line = Vec::with_capacity(256);
        loop {
            line.clear();
            match buf_reader.read_until(b'\n', &mut line).await {
                Ok(0) | Err(_) => break,
                Ok(_) => {
                    if !line.is_empty() {
                        push_ring_labeled_line(&tail_ref, prefix, &line, STDERR_RING_CAPACITY);
                    }
                }
            }
        }
        eof_ref.store(true, Ordering::Release);
        notify_ref.notify_waiters();
    });
}

fn push_ring_labeled_line(
    ring: &Mutex<VecDeque<u8>>,
    prefix: &[u8],
    line: &[u8],
    capacity: usize,
) {
    let needs_nl = !line.ends_with(b"\n");
    let mut combined = Vec::with_capacity(prefix.len() + line.len() + usize::from(needs_nl));
    combined.extend_from_slice(prefix);
    combined.extend_from_slice(line);
    if needs_nl {
        combined.push(b'\n');
    }
    push_ring_bytes(ring, &combined, capacity);
}

fn push_ring_bytes(ring: &Mutex<VecDeque<u8>>, chunk: &[u8], capacity: usize) {
    let mut guard = ring
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    if chunk.len() >= capacity {
        guard.clear();
        guard.extend(chunk[chunk.len() - capacity..].iter().copied());
        return;
    }
    let overflow = (guard.len() + chunk.len()).saturating_sub(capacity);
    for _ in 0..overflow {
        guard.pop_front();
    }
    guard.extend(chunk.iter().copied());
}

#[cfg(any(target_os = "macos", test))]
fn format_moltenvk_icd_json(dylib_path: &str) -> String {
    serde_json::json!({
        "file_format_version": "1.0.0",
        "ICD": {
            "library_path": dylib_path,
            "api_version": "1.2.0",
            "is_portability_driver": true
        }
    })
    .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn builds_windows_and_macos_hwdec_args_without_skip_intro_outro() {
        let win_args = MpvProcessManager::build_launch_args(&MpvLaunchOptions {
            ipc_path: r"\\.\pipe\mooncast-test".to_string(),
            stream_url: "http://127.0.0.1:9000/stream/1".to_string(),
            title: "Test Movie".to_string(),
            decoder_mode: DecoderMode::Hardware,
            dv_policy: DolbyVisionPolicy::Auto,
            color_tone_mode: ColorToneMode::Bright,
            volume: 100.0,
            subtitle_scale: 1.0,
            resume_sec: Some(42.5),
            target_platform: "windows",
            config_dir: None,
            osc_script_path: Some(PathBuf::from("/tmp/mooncast_osc.lua")),
        });
        assert!(win_args.contains(&"--no-config".to_string()));
        assert!(win_args.contains(&"--load-scripts=no".to_string()));
        assert!(win_args.contains(&"--vo=gpu-next,gpu".to_string()));
        assert!(win_args.contains(&"--tone-mapping=spline".to_string()));
        assert!(win_args.contains(&"--target-colorspace-hint=no".to_string()));
        assert!(win_args.contains(&"--scale=spline36".to_string()));
        assert!(win_args.contains(&"--gpu-api=d3d11".to_string()));
        assert!(win_args.contains(&"--hwdec=d3d11va-copy".to_string()));
        assert!(win_args.contains(&"--border=yes".to_string()));
        assert!(win_args.contains(&"--title-bar=no".to_string()));
        assert!(win_args.contains(&"--geometry=1152x648".to_string()));
        assert!(win_args.contains(&"--auto-window-resize=no".to_string()));
        assert!(win_args.contains(&"--osc=no".to_string()));
        assert!(win_args.contains(&"--keep-open=yes".to_string()));
        assert!(win_args.contains(&"--idle=yes".to_string()));
        assert!(!win_args.iter().any(|a| a == "--keep-open=no"));
        assert!(win_args.iter().any(|a| a.starts_with("--user-agent=")
            && a.contains(crate::player::redirect_resolver::BROWSER_USER_AGENT)));
        assert!(win_args.contains(&"--script=/tmp/mooncast_osc.lua".to_string()));
        assert!(win_args.contains(&"--start=42.5".to_string()));
        assert!(!win_args.iter().any(|a| a.contains("intro") || a.contains("outro")));

        let mac_args = MpvProcessManager::build_launch_args(&MpvLaunchOptions {
            ipc_path: "/tmp/mooncast-test.sock".to_string(),
            stream_url: "http://127.0.0.1:9000/stream/1".to_string(),
            title: "Test Movie".to_string(),
            decoder_mode: DecoderMode::Hardware,
            dv_policy: DolbyVisionPolicy::ForceToneMap,
            color_tone_mode: ColorToneMode::Cinema,
            volume: 85.0,
            subtitle_scale: 1.2,
            resume_sec: None,
            target_platform: "macos",
            config_dir: None,
            osc_script_path: None,
        });
        assert!(mac_args.contains(&"--no-config".to_string()));
        assert!(mac_args.contains(&"--load-scripts=no".to_string()));
        assert!(mac_args.contains(&"--vo=gpu-next,gpu".to_string()));
        assert!(mac_args.contains(&"--tone-mapping=bt.2446a".to_string()));
        assert!(mac_args.contains(&"--gpu-api=auto".to_string()));
        assert!(mac_args.contains(&"--border=yes".to_string()));
        assert!(!mac_args.contains(&"--title-bar=no".to_string()));
        assert!(!mac_args.contains(&"--gpu-api=d3d11".to_string()));
        assert!(!mac_args.contains(&"--hwdec=d3d11va-copy".to_string()));
        assert!(mac_args.contains(&"--demuxer-max-bytes=512MiB".to_string()));
        assert!(mac_args.contains(&"--demuxer-readahead-secs=90".to_string()));
        assert!(!mac_args.contains(&"--cache-on-disk=yes".to_string()));
        assert!(mac_args.contains(&"--hwdec=videotoolbox-copy".to_string()));
        assert!(mac_args.contains(&"--target-colorspace-hint=no".to_string()));
        assert!(mac_args.contains(&"--keep-open=yes".to_string()));
        assert!(mac_args.contains(&"--idle=yes".to_string()));
        assert!(!mac_args.iter().any(|a| a == "--keep-open=no"));
        assert!(mac_args.iter().any(|a| a.starts_with("--user-agent=")));
    }

    #[test]
    fn ring_buffer_retains_latest_4kb() {
        let ring = Mutex::new(VecDeque::with_capacity(STDERR_RING_CAPACITY));
        let first = vec![b'a'; 3000];
        let second = vec![b'b'; 2000];
        push_ring_bytes(&ring, &first, STDERR_RING_CAPACITY);
        push_ring_bytes(&ring, &second, STDERR_RING_CAPACITY);
        let guard = ring.lock().unwrap();
        assert_eq!(guard.len(), STDERR_RING_CAPACITY);
        let collected: Vec<u8> = guard.iter().copied().collect();
        assert!(collected[..2096].iter().all(|&b| b == b'a'));
        assert!(collected[2096..].iter().all(|&b| b == b'b'));
    }

    #[test]
    fn merges_stdout_and_stderr_lines_with_prefixes() {
        let ring = Mutex::new(VecDeque::with_capacity(STDERR_RING_CAPACITY));
        push_ring_labeled_line(
            &ring,
            b"[stdout] ",
            b"Error parsing option title-bar (option not found)\n",
            STDERR_RING_CAPACITY,
        );
        push_ring_labeled_line(
            &ring,
            b"[stderr] ",
            b"Exiting... (Fatal error)",
            STDERR_RING_CAPACITY,
        );
        let guard = ring.lock().unwrap();
        let bytes: Vec<u8> = guard.iter().copied().collect();
        let text = String::from_utf8_lossy(&bytes);
        assert!(text.contains("[stdout] Error parsing option title-bar"));
        assert!(text.contains("[stderr] Exiting... (Fatal error)\n"));
    }

    #[test]
    fn embedded_mpv_conf_has_no_windows_only_title_bar_or_hardcoded_vo() {
        let conf = include_str!("../../../binaries/resources/mpv.conf");
        let has_active_title_bar = conf.lines().any(|line| {
            let trimmed = line.trim();
            !trimmed.is_empty() && !trimmed.starts_with('#') && trimmed.starts_with("title-bar")
        });
        assert!(!has_active_title_bar);
        let has_active_vo = conf.lines().any(|line| {
            let trimmed = line.trim();
            !trimmed.is_empty() && !trimmed.starts_with('#') && trimmed.starts_with("vo=")
        });
        assert!(!has_active_vo);
    }

    #[test]
    fn formats_valid_moltenvk_icd_manifest() {
        let json_str = format_moltenvk_icd_json("/Applications/MoonCast.app/Contents/Frameworks/libMoltenVK.dylib");
        let parsed: serde_json::Value = serde_json::from_str(&json_str).unwrap();
        assert_eq!(parsed["file_format_version"], "1.0.0");
        assert_eq!(
            parsed["ICD"]["library_path"],
            "/Applications/MoonCast.app/Contents/Frameworks/libMoltenVK.dylib"
        );
        assert_eq!(parsed["ICD"]["is_portability_driver"], true);
    }
}
