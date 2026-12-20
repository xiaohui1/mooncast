pub mod bridge;
pub mod config;
pub mod debug;
pub mod network;
pub mod player;
pub mod room;
pub mod state;
pub mod ui;
pub mod update;

use std::time::Duration;

use tauri::webview::PageLoadEvent;
use tauri::{Manager, WebviewWindow, WindowEvent};

use crate::state::AppState;
use crate::ui::{MainWindowController, TrayManager};

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| {
            if let Some(win) = app.get_webview_window("main") {
                let _ = win.unminimize();
                let _ = win.show();
                let _ = win.set_focus();
            }
        }))
        .setup(|app| {
            let app_data_dir = app
                .path()
                .app_data_dir()
                .unwrap_or_else(|_| std::env::temp_dir().join("mooncast-desktop"));
            let state = tauri::async_runtime::block_on(AppState::init(&app_data_dir))
                .map_err(|e| std::io::Error::new(std::io::ErrorKind::Other, e))?;
            state.diag.info("boot", "MoonCast Desktop initialized");
            app.manage(state);

            if let Err(err) = TrayManager::setup(app.handle()) {
                if let Some(st) = app.try_state::<AppState>() {
                    st.diag.warn("tray", &err);
                }
            }
            #[cfg(target_os = "macos")]
            if let Some(win) = app.get_webview_window("main") {
                let _ = win.set_decorations(true);
                let _ = win.set_title_bar_style(tauri::TitleBarStyle::Visible);
            }
            Ok(())
        })
        .on_window_event(|window, event| {
            if window.label() == "main" {
                if let WindowEvent::CloseRequested { api, .. } = event {
                    api.prevent_close();
                    let app_handle = window.app_handle().clone();
                    tauri::async_runtime::spawn(async move {
                        if let Some(state) = app_handle.try_state::<AppState>() {
                            let _ = state.coordinator.close().await;
                        }
                        app_handle.exit(0);
                    });
                }
            }
        })
        .on_page_load(|webview, payload| {
            if webview.label() != "main" {
                return;
            }
            let app_handle = webview.app_handle().clone();
            match payload.event() {
                PageLoadEvent::Started => {
                    // Proactively inject before slow external images delay PageLoadEvent::Finished.
                    tauri::async_runtime::spawn(async move {
                        for delay_ms in [250_u64, 700, 1600] {
                            tokio::time::sleep(Duration::from_millis(delay_ms)).await;
                            if let (Some(state), Some(main_win)) = (
                                app_handle.try_state::<AppState>(),
                                app_handle.get_webview_window("main"),
                            ) {
                                if let Ok(cur_url) = main_win.url() {
                                    inject_on_main_window(&main_win, &state, &cur_url);
                                }
                            }
                        }
                    });
                }
                PageLoadEvent::Finished => {
                    if let (Some(state), Some(main_win)) = (
                        app_handle.try_state::<AppState>(),
                        app_handle.get_webview_window("main"),
                    ) {
                        inject_on_main_window(&main_win, &state, payload.url());
                    }
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            bridge::desktop_window_drag,
            bridge::desktop_window_minimize,
            bridge::desktop_window_toggle_maximize,
            bridge::desktop_window_close,
            bridge::desktop_bootstrap_resolve,
            bridge::desktop_probe_url,
            bridge::desktop_save_manual_url,
            bridge::settings_get_state,
            bridge::settings_save_prefs,
            bridge::settings_set_local_log,
            bridge::settings_clear_logs,
            bridge::settings_reset_subscription,
            bridge::settings_check_update,
            bridge::settings_install_update,
            bridge::settings_get_logs,
            bridge::native_open_player,
            bridge::native_open_player_hud,
            bridge::native_open_settings,
            bridge::native_check_update,
            bridge::native_copy_diagnostic_logs,
            bridge::native_write_clipboard,
            bridge::native_sync_auth_token,
            bridge::native_set_window_theme,
            bridge::hud_get_state,
            bridge::hud_toggle_pause,
            bridge::hud_seek,
            bridge::hud_set_speed,
            bridge::hud_switch_episode,
            bridge::hud_switch_quality,
            bridge::hud_select_audio,
            bridge::hud_select_subtitle,
            bridge::hud_search_subtitles,
            bridge::hud_add_subtitle,
            bridge::hud_close_player,
            bridge::hud_list_cached_subtitles,
            bridge::hud_adopt_online_subtitle,
            bridge::hud_load_cached_subtitle,
            bridge::hud_load_local_subtitle,
            bridge::hud_set_sub_delay,
            bridge::hud_set_sub_scale,
        ])
        .run(tauri::generate_context!())
        .expect("error while running MoonCast Desktop");
}

fn inject_on_main_window(window: &WebviewWindow, state: &AppState, url: &tauri::Url) {
    MainWindowController::inject_bridge_if_trusted(window, state, url);
}
