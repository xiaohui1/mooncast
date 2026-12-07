const FALLBACK_SUB_URL: &str =
    "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/endpoints.json";
const FALLBACK_UPDATE_URL: &str =
    "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/version.json";

fn resolve_env_url(key: &str, fallback: &str) -> String {
    match std::env::var(key) {
        Ok(raw) => {
            let trimmed = raw.trim();
            if trimmed.is_empty() || trimmed.to_ascii_lowercase().ends_with(".enc") {
                fallback.to_string()
            } else {
                trimmed.to_string()
            }
        }
        Err(_) => fallback.to_string(),
    }
}

fn main() {
    let sub_url = resolve_env_url("MOONCAST_DEFAULT_SUB_URL", FALLBACK_SUB_URL);
    let update_url = resolve_env_url("MOONCAST_DEFAULT_UPDATE_URL", FALLBACK_UPDATE_URL);
    let version_code = std::env::var("MOONCAST_VERSION_CODE")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "20010".to_string());
    let version_name = std::env::var("MOONCAST_VERSION_NAME")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| env!("CARGO_PKG_VERSION").to_string());

    println!("cargo:rustc-env=MOONCAST_DEFAULT_SUB_URL={sub_url}");
    println!("cargo:rustc-env=MOONCAST_DEFAULT_UPDATE_URL={update_url}");
    println!("cargo:rustc-env=MOONCAST_VERSION_CODE={version_code}");
    println!("cargo:rustc-env=MOONCAST_VERSION_NAME={version_name}");

    println!("cargo:rerun-if-env-changed=MOONCAST_DEFAULT_SUB_URL");
    println!("cargo:rerun-if-env-changed=MOONCAST_DEFAULT_UPDATE_URL");
    println!("cargo:rerun-if-env-changed=MOONCAST_VERSION_CODE");
    println!("cargo:rerun-if-env-changed=MOONCAST_VERSION_NAME");
    println!("cargo:rerun-if-changed=icons/icon.ico");
    println!("cargo:rerun-if-changed=../binaries/resources/scripts/mooncast_osc.lua");

    let attrs = tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "desktop_window_drag",
            "desktop_window_minimize",
            "desktop_window_toggle_maximize",
            "desktop_window_close",
            "desktop_bootstrap_resolve",
            "desktop_probe_url",
            "desktop_save_manual_url",
            "settings_get_state",
            "settings_save_prefs",
            "settings_set_local_log",
            "settings_clear_logs",
            "settings_reset_subscription",
            "settings_check_update",
            "settings_install_update",
            "settings_get_logs",
            "native_open_player",
            "native_open_player_hud",
            "native_open_settings",
            "native_check_update",
            "native_copy_diagnostic_logs",
            "native_write_clipboard",
            "native_sync_auth_token",
            "native_set_window_theme",
            "hud_get_state",
            "hud_toggle_pause",
            "hud_seek",
            "hud_set_speed",
            "hud_switch_episode",
            "hud_switch_quality",
            "hud_select_audio",
            "hud_select_subtitle",
            "hud_search_subtitles",
            "hud_add_subtitle",
            "hud_close_player",
            "hud_list_cached_subtitles",
            "hud_adopt_online_subtitle",
            "hud_load_cached_subtitle",
            "hud_load_local_subtitle",
            "hud_set_sub_delay",
            "hud_set_sub_scale",
        ]),
    );

    tauri_build::try_build(attrs).expect("failed to run tauri_build");
}
