use serde::Serialize;
use tauri::{Manager, State, Theme, WebviewWindow};

use crate::config::models::{version_code, ColorToneMode, VERSION_NAME};
use crate::config::{normalize_base_url, origin_of, DecoderMode, DolbyVisionPolicy};
use crate::network::{CachedSubtitleRec, OnlineSubtitleItem, ProbeReport, ResolveResult};
use crate::player::{PlaybackState, PlayerLaunchArgs};
use crate::state::AppState;
use crate::ui::{MainWindowController, NativeSettingsWindow, PlayerHudWindow};
use crate::update::{DesktopReleaseNode, UpdateCheckResult};

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BootstrapResponse {
    pub ok: bool,
    pub base_url: Option<String>,
    pub source: Option<String>,
    pub reason: Option<String>,
    pub probes: Vec<ProbeReport>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SettingsStateResponse {
    pub active_base_url: String,
    pub manual_base_url: String,
    pub decoder_mode: DecoderMode,
    pub dv_policy: DolbyVisionPolicy,
    pub color_tone_mode: ColorToneMode,
    pub proxy_threads: usize,
    pub subtitle_scale: f64,
    pub default_quality: String,
    pub local_log_enabled: bool,
    pub log_file_path: String,
    pub version_name: String,
    pub version_code: i64,
    pub log_count: usize,
}

fn ensure_trusted_origin(window: &WebviewWindow, state: &AppState) -> Result<(), String> {
    let url = window.url().map_err(|e| format!("无法获取窗口地址: {e}"))?;
    let current_origin =
        origin_of(url.as_str()).ok_or_else(|| "当前页面缺少有效 Origin".to_string())?;
    let trusted = state
        .get_trusted_origin()
        .ok_or_else(|| "尚未建立可信服务器 Origin".to_string())?;
    if !current_origin.eq_ignore_ascii_case(&trusted) {
        return Err("拒绝来自非可信 Origin 的原生桥接调用".to_string());
    }
    Ok(())
}

fn ensure_local_shell(window: &WebviewWindow) -> Result<(), String> {
    let url = window.url().map_err(|e| format!("无法获取窗口地址: {e}"))?;
    let scheme = url.scheme();
    let host = url.host_str().unwrap_or_default();
    let is_tauri_shell = scheme.eq_ignore_ascii_case("tauri")
        || host.eq_ignore_ascii_case("tauri.localhost")
        || host.eq_ignore_ascii_case("localhost");
    if !is_tauri_shell {
        return Err("仅允许本地壳页面调用此接口".to_string());
    }
    Ok(())
}

fn ensure_authorized_window(window: &WebviewWindow, state: &AppState) -> Result<(), String> {
    if ensure_local_shell(window).is_ok() || ensure_trusted_origin(window, state).is_ok() {
        Ok(())
    } else {
        Err("拒绝未授权窗口的控制请求".to_string())
    }
}

#[tauri::command]
pub async fn desktop_window_drag(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_authorized_window(&window, &state)?;
    window.start_dragging().map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn desktop_window_minimize(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_authorized_window(&window, &state)?;
    window.minimize().map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn desktop_window_toggle_maximize(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_authorized_window(&window, &state)?;
    let maximized = window.is_maximized().unwrap_or(false);
    if maximized {
        window.unmaximize().map_err(|e| e.to_string())
    } else {
        window.maximize().map_err(|e| e.to_string())
    }
}

#[tauri::command]
pub async fn desktop_window_close(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_authorized_window(&window, &state)?;
    if window.label() == "main" {
        let _ = state.coordinator.close().await;
        window.app_handle().exit(0);
        return Ok(());
    }
    window.close().map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn desktop_bootstrap_resolve(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<BootstrapResponse, String> {
    ensure_local_shell(&window)?;
    match state.resolver.resolve_best_endpoint().await {
        ResolveResult::Success {
            base_url,
            source,
            probes,
            ..
        } => {
            if let Some(main_win) = window.app_handle().get_webview_window("main") {
                MainWindowController::navigate_to_server(&main_win, &state, &base_url)?;
            }
            Ok(BootstrapResponse {
                ok: true,
                base_url: Some(base_url),
                source: Some(source),
                reason: None,
                probes,
            })
        }
        ResolveResult::AllFailed { reason, probes } => Ok(BootstrapResponse {
            ok: false,
            base_url: None,
            source: None,
            reason: Some(reason),
            probes,
        }),
    }
}

#[tauri::command]
pub async fn desktop_probe_url(
    window: WebviewWindow,
    state: State<'_, AppState>,
    base_url: String,
) -> Result<ProbeReport, String> {
    ensure_local_shell(&window)?;
    Ok(state.resolver.probe_single_url(&base_url).await)
}

#[tauri::command]
pub async fn desktop_save_manual_url(
    window: WebviewWindow,
    state: State<'_, AppState>,
    base_url: String,
) -> Result<BootstrapResponse, String> {
    ensure_local_shell(&window)?;
    let clean = normalize_base_url(&base_url);
    if clean.is_empty() {
        return Ok(BootstrapResponse {
            ok: false,
            base_url: None,
            source: None,
            reason: Some("请输入有效的服务器地址".to_string()),
            probes: Vec::new(),
        });
    }
    let report = state.resolver.probe_single_url(&clean).await;
    if !report.reachable {
        return Ok(BootstrapResponse {
            ok: false,
            base_url: None,
            source: None,
            reason: Some(report.error.clone()),
            probes: vec![report],
        });
    }
    state
        .prefs
        .update(|p| {
            p.manual_base_url = clean.clone();
            p.active_base_url = clean.clone();
        })
        .map_err(|e| e.to_string())?;
    if let Some(main_win) = window.app_handle().get_webview_window("main") {
        MainWindowController::navigate_to_server(&main_win, &state, &clean)?;
    }
    Ok(BootstrapResponse {
        ok: true,
        base_url: Some(clean),
        source: Some("manual".to_string()),
        reason: None,
        probes: vec![report],
    })
}

#[tauri::command]
pub async fn settings_get_state(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<SettingsStateResponse, String> {
    ensure_local_shell(&window)?;
    let snap = state.prefs.snapshot();
    Ok(SettingsStateResponse {
        active_base_url: snap.active_base_url,
        manual_base_url: snap.manual_base_url,
        decoder_mode: snap.decoder_mode,
        dv_policy: snap.dv_policy,
        color_tone_mode: snap.color_tone_mode,
        proxy_threads: snap.proxy_threads,
        subtitle_scale: snap.subtitle_scale,
        default_quality: snap.default_quality,
        local_log_enabled: state.diag.is_file_logging_enabled(),
        log_file_path: state.diag.log_file_path(),
        version_name: VERSION_NAME.to_string(),
        version_code: version_code(),
        log_count: state.diag.len(),
    })
}

#[tauri::command]
pub async fn settings_save_prefs(
    window: WebviewWindow,
    state: State<'_, AppState>,
    decoder_mode: DecoderMode,
    dv_policy: DolbyVisionPolicy,
    color_tone_mode: Option<ColorToneMode>,
    proxy_threads: usize,
    subtitle_scale: f64,
    default_quality: Option<String>,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    let next_tone = color_tone_mode.unwrap_or(ColorToneMode::Bright);
    state
        .prefs
        .update(|p| {
            p.decoder_mode = decoder_mode;
            p.dv_policy = dv_policy;
            p.color_tone_mode = next_tone;
            p.proxy_threads = proxy_threads.clamp(4, 16);
            p.subtitle_scale = subtitle_scale.clamp(0.5, 2.5);
            if let Some(dq) = default_quality {
                p.default_quality = dq;
            }
        })
        .map_err(|e| e.to_string())?;
    let _ = state.coordinator.apply_color_tone_mode(next_tone, dv_policy).await;
    Ok(())
}

#[tauri::command]
pub async fn settings_set_local_log(
    window: WebviewWindow,
    state: State<'_, AppState>,
    enabled: bool,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.diag.set_file_logging_enabled(enabled);
    state
        .prefs
        .update(|p| {
            p.local_log_enabled = enabled;
        })
        .map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn settings_clear_logs(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.diag.clear();
    Ok(())
}

#[tauri::command]
pub async fn settings_reset_subscription(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<BootstrapResponse, String> {
    ensure_local_shell(&window)?;
    state
        .prefs
        .update(|p| {
            p.manual_base_url.clear();
        })
        .map_err(|e| e.to_string())?;
    desktop_bootstrap_resolve(window, state).await
}

#[tauri::command]
pub async fn settings_check_update(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<UpdateCheckResult, String> {
    ensure_local_shell(&window)?;
    Ok(state.updater.check(true).await)
}

#[tauri::command]
pub async fn settings_install_update(
    window: WebviewWindow,
    state: State<'_, AppState>,
    info: DesktopReleaseNode,
) -> Result<String, String> {
    ensure_local_shell(&window)?;
    let win = window.clone();
    let path = state
        .updater
        .download_and_install(&info, move |progress| {
            if let Ok(json) = serde_json::to_string(&progress) {
                let _ = win.eval(&format!(
                    "window.__onOtaProgress && window.__onOtaProgress({json});"
                ));
            }
        })
        .await?;
    #[cfg(target_os = "windows")]
    {
        let app_handle = window.app_handle().clone();
        tauri::async_runtime::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_millis(800)).await;
            app_handle.exit(0);
        });
    }
    Ok(path.to_string_lossy().to_string())
}

#[tauri::command]
pub async fn settings_get_logs(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<String, String> {
    ensure_local_shell(&window)?;
    Ok(state.diag.export_text())
}

#[tauri::command]
pub async fn native_open_player(
    window: WebviewWindow,
    state: State<'_, AppState>,
    payload_json: String,
) -> Result<(), String> {
    ensure_trusted_origin(&window, &state)?;
    MainWindowController::sync_webview_cookies_async(window.clone(), &state).await;
    let args: PlayerLaunchArgs = serde_json::from_str(&payload_json).map_err(|e| {
        let msg = format!("解析播放参数失败: {e}");
        state.diag.error("player", &msg);
        msg
    })?;
    state.diag.info(
        "player",
        &format!("native_open_player mode={} title={}", args.mode, args.title),
    );
    state
        .coordinator
        .open(window.app_handle().clone(), args)
        .await
}

#[tauri::command]
pub async fn native_open_player_hud(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_trusted_origin(&window, &state)?;
    PlayerHudWindow::open_or_focus(window.app_handle())
}

#[tauri::command]
pub async fn native_open_settings(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_trusted_origin(&window, &state)?;
    NativeSettingsWindow::open_or_focus(window.app_handle())
}

#[tauri::command]
pub async fn native_check_update(
    window: WebviewWindow,
    state: State<'_, AppState>,
    manual: Option<bool>,
) -> Result<UpdateCheckResult, String> {
    ensure_trusted_origin(&window, &state)?;
    let res = state.updater.check(manual.unwrap_or(true)).await;
    if matches!(res, UpdateCheckResult::Available { .. }) {
        let _ = NativeSettingsWindow::open_or_focus(window.app_handle());
    }
    Ok(res)
}

async fn write_text_to_clipboard_async(text: String) -> Result<(), String> {
    tokio::task::spawn_blocking(move || write_text_to_clipboard(&text))
        .await
        .map_err(|e| format!("剪贴板写入任务异常: {e}"))?
}

fn write_text_to_clipboard(text: &str) -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        use std::io::Write;
        use std::process::{Command, Stdio};

        let mut child = Command::new("pbcopy")
            .stdin(Stdio::piped())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| format!("启动 pbcopy 失败: {e}"))?;
        if let Some(mut stdin) = child.stdin.take() {
            stdin
                .write_all(text.as_bytes())
                .map_err(|e| format!("写入 pbcopy 失败: {e}"))?;
        }
        let output = child
            .wait_with_output()
            .map_err(|e| format!("等待 pbcopy 失败: {e}"))?;
        if !output.status.success() {
            let err = String::from_utf8_lossy(&output.stderr);
            return Err(format!("pbcopy 返回失败: {}", err.trim()));
        }
        return Ok(());
    }

    #[cfg(target_os = "windows")]
    {
        use std::io::Write;
        use std::os::windows::process::CommandExt;
        use std::process::{Command, Stdio};

        const CREATE_NO_WINDOW: u32 = 0x08000000;
        if text.is_empty() {
            let output = Command::new("cmd")
                .args(["/C", "break|clip"])
                .creation_flags(CREATE_NO_WINDOW)
                .output()
                .map_err(|e| format!("清空剪贴板失败: {e}"))?;
            if !output.status.success() {
                return Err("清空剪贴板失败".to_string());
            }
            return Ok(());
        }
        let mut child = Command::new("powershell")
            .args([
                "-NoProfile",
                "-NonInteractive",
                "-Command",
                "[Console]::InputEncoding = [Text.Encoding]::UTF8; $v = [Console]::In.ReadToEnd(); if ($v.Length -gt 0) { Set-Clipboard -Value $v }",
            ])
            .creation_flags(CREATE_NO_WINDOW)
            .stdin(Stdio::piped())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| format!("启动剪贴板进程失败: {e}"))?;
        if let Some(mut stdin) = child.stdin.take() {
            stdin
                .write_all(text.as_bytes())
                .map_err(|e| format!("写入剪贴板数据失败: {e}"))?;
        }
        let output = child
            .wait_with_output()
            .map_err(|e| format!("等待剪贴板写入失败: {e}"))?;
        if !output.status.success() {
            let err = String::from_utf8_lossy(&output.stderr);
            return Err(format!("写入剪贴板失败: {}", err.trim()));
        }
        return Ok(());
    }

    #[cfg(not(any(target_os = "macos", target_os = "windows")))]
    {
        let _ = text;
        Err("当前平台暂不支持原生剪贴板写入".to_string())
    }
}

#[tauri::command]
pub async fn native_write_clipboard(
    window: WebviewWindow,
    state: State<'_, AppState>,
    text: String,
) -> Result<(), String> {
    ensure_authorized_window(&window, &state)?;
    write_text_to_clipboard_async(text).await
}

#[tauri::command]
pub async fn native_copy_diagnostic_logs(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<String, String> {
    ensure_trusted_origin(&window, &state)?;
    let logs = state.diag.export_text();
    let clip_text = if logs.trim().is_empty() {
        "(暂无日志)".to_string()
    } else {
        logs.clone()
    };
    write_text_to_clipboard_async(clip_text).await?;
    state.diag.info(
        "bridge",
        &format!("exported and copied {} log lines", state.diag.len()),
    );
    Ok(logs)
}

#[tauri::command]
pub async fn native_sync_auth_token(
    window: WebviewWindow,
    state: State<'_, AppState>,
    token: String,
) -> Result<(), String> {
    ensure_trusted_origin(&window, &state)?;
    let clean = token.trim().to_string();
    state
        .prefs
        .update(|p| {
            p.auth_token = clean.clone();
        })
        .map_err(|e| e.to_string())?;
    state.diag.info(
        "auth",
        if clean.is_empty() {
            "cleared auth_token from Web"
        } else {
            "synced auth_token from Web"
        },
    );
    Ok(())
}

#[tauri::command]
pub async fn native_set_window_theme(
    window: WebviewWindow,
    state: State<'_, AppState>,
    dark: bool,
) -> Result<(), String> {
    ensure_trusted_origin(&window, &state)?;
    let theme = if dark { Theme::Dark } else { Theme::Light };
    window.set_theme(Some(theme)).map_err(|e| e.to_string())?;
    Ok(())
}

#[tauri::command]
pub async fn hud_get_state(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<PlaybackState, String> {
    ensure_local_shell(&window)?;
    Ok(state.coordinator.get_state().await)
}

#[tauri::command]
pub async fn hud_toggle_pause(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<bool, String> {
    ensure_local_shell(&window)?;
    state.coordinator.toggle_pause().await
}

#[tauri::command]
pub async fn hud_seek(
    window: WebviewWindow,
    state: State<'_, AppState>,
    sec: f64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.seek(sec).await
}

#[tauri::command]
pub async fn hud_set_speed(
    window: WebviewWindow,
    state: State<'_, AppState>,
    speed: f64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.set_speed(speed).await
}

#[tauri::command]
pub async fn hud_switch_episode(
    window: WebviewWindow,
    state: State<'_, AppState>,
    index: usize,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.switch_episode(index).await
}

#[tauri::command]
pub async fn hud_switch_quality(
    window: WebviewWindow,
    state: State<'_, AppState>,
    quality_id: String,
    quality_url: String,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state
        .coordinator
        .switch_quality(&quality_id, &quality_url)
        .await
}

#[tauri::command]
pub async fn hud_select_audio(
    window: WebviewWindow,
    state: State<'_, AppState>,
    id: i64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.select_audio_track(id).await
}

#[tauri::command]
pub async fn hud_select_subtitle(
    window: WebviewWindow,
    state: State<'_, AppState>,
    id: i64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.select_subtitle_track(id).await
}

#[tauri::command]
pub async fn hud_search_subtitles(
    window: WebviewWindow,
    state: State<'_, AppState>,
    kw: String,
) -> Result<Vec<OnlineSubtitleItem>, String> {
    ensure_local_shell(&window)?;
    state.coordinator.search_online_subtitles(&kw).await
}

#[tauri::command]
pub async fn hud_add_subtitle(
    window: WebviewWindow,
    state: State<'_, AppState>,
    url: String,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.add_external_subtitle(&url).await
}

#[tauri::command]
pub async fn hud_close_player(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.close().await
}

#[tauri::command]
pub async fn hud_list_cached_subtitles(
    window: WebviewWindow,
    state: State<'_, AppState>,
) -> Result<Vec<CachedSubtitleRec>, String> {
    ensure_local_shell(&window)?;
    state.coordinator.list_cached_subtitles().await
}

#[tauri::command]
pub async fn hud_adopt_online_subtitle(
    window: WebviewWindow,
    state: State<'_, AppState>,
    item: OnlineSubtitleItem,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.adopt_online_subtitle(item).await
}

#[tauri::command]
pub async fn hud_load_cached_subtitle(
    window: WebviewWindow,
    state: State<'_, AppState>,
    id: i64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.load_cached_subtitle(id).await
}

#[tauri::command]
pub async fn hud_load_local_subtitle(
    window: WebviewWindow,
    state: State<'_, AppState>,
    file_name: String,
    content: String,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state
        .coordinator
        .load_local_subtitle_text(file_name, content)
        .await
}

#[tauri::command]
pub async fn hud_set_sub_delay(
    window: WebviewWindow,
    state: State<'_, AppState>,
    sec: f64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.set_sub_delay(sec).await
}

#[tauri::command]
pub async fn hud_set_sub_scale(
    window: WebviewWindow,
    state: State<'_, AppState>,
    scale: f64,
) -> Result<(), String> {
    ensure_local_shell(&window)?;
    state.coordinator.set_sub_scale(scale).await
}
