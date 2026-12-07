use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager};

use crate::state::AppState;
use crate::ui::NativeSettingsWindow;

pub struct TrayManager;

impl TrayManager {
    pub fn setup(app: &AppHandle) -> Result<(), String> {
        let update_item =
            MenuItem::with_id(app, "tray_update", "检查在线更新", true, None::<&str>)
                .map_err(|e| e.to_string())?;
        let quit_item = MenuItem::with_id(app, "tray_quit", "退出 MoonCast", true, None::<&str>)
            .map_err(|e| e.to_string())?;

        let menu = Menu::with_items(app, &[&update_item, &quit_item]).map_err(|e| e.to_string())?;

        let mut builder = TrayIconBuilder::new()
            .menu(&menu)
            .tooltip("月映 · MoonCast")
            .on_menu_event(|app, event| match event.id.as_ref() {
                "tray_update" => {
                    let app_handle = app.clone();
                    tauri::async_runtime::spawn(async move {
                        if let Some(state) = app_handle.try_state::<AppState>() {
                            let _ = state.updater.check(true).await;
                        }
                        let _ = NativeSettingsWindow::open_or_focus(&app_handle);
                    });
                }
                "tray_quit" => {
                    let app_handle = app.clone();
                    tauri::async_runtime::spawn(async move {
                        if let Some(state) = app_handle.try_state::<AppState>() {
                            let _ = state.coordinator.close().await;
                        }
                        app_handle.exit(0);
                    });
                }
                _ => {}
            })
            .on_tray_icon_event(|tray, event| {
                if let TrayIconEvent::Click {
                    button: MouseButton::Left,
                    button_state: MouseButtonState::Up,
                    ..
                } = event
                {
                    let app = tray.app_handle();
                    if let Some(win) = app.get_webview_window("main") {
                        let _ = win.unminimize();
                        let _ = win.show();
                        let _ = win.set_focus();
                    }
                }
            });

        if let Some(icon) = app.default_window_icon() {
            builder = builder.icon(icon.clone());
        }

        builder
            .build(app)
            .map_err(|e| format!("初始化系统托盘失败: {e}"))?;
        Ok(())
    }
}
