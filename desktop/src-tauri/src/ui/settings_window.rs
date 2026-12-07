use tauri::{AppHandle, Manager, WebviewUrl, WebviewWindowBuilder};

pub struct NativeSettingsWindow;

impl NativeSettingsWindow {
    pub fn open_or_focus(app: &AppHandle) -> Result<(), String> {
        if let Some(existing) = app.get_webview_window("settings") {
            let _ = existing.show();
            let _ = existing.set_focus();
            return Ok(());
        }

        WebviewWindowBuilder::new(app, "settings", WebviewUrl::App("settings.html".into()))
            .title("月映 · 客户端设置")
            .inner_size(500.0, 680.0)
            .min_inner_size(440.0, 560.0)
            .resizable(true)
            .center()
            .build()
            .map_err(|e| format!("无法打开设置窗口: {e}"))?;
        Ok(())
    }
}

pub struct PlayerHudWindow;

impl PlayerHudWindow {
    pub fn open_or_focus(app: &AppHandle) -> Result<(), String> {
        if let Some(existing) = app.get_webview_window("player-hud") {
            let _ = existing.show();
            let _ = existing.set_focus();
            return Ok(());
        }

        WebviewWindowBuilder::new(app, "player-hud", WebviewUrl::App("player-hud.html".into()))
            .title("月映 · 影院控制面板")
            .inner_size(460.0, 640.0)
            .min_inner_size(400.0, 520.0)
            .resizable(true)
            .center()
            .build()
            .map_err(|e| format!("无法打开影院控制面板: {e}"))?;
        Ok(())
    }
}

pub struct SubtitleSearchWindow;

impl SubtitleSearchWindow {
    pub fn open_or_focus(app: &AppHandle) -> Result<(), String> {
        if let Some(existing) = app.get_webview_window("subtitle-search") {
            let _ = existing.show();
            let _ = existing.set_focus();
            return Ok(());
        }

        WebviewWindowBuilder::new(
            app,
            "subtitle-search",
            WebviewUrl::App("subtitle-search.html".into()),
        )
        .title("月映 · 在线字幕搜索")
        .inner_size(430.0, 540.0)
        .min_inner_size(360.0, 440.0)
        .decorations(false)
        .always_on_top(true)
        .resizable(true)
        .center()
        .build()
        .map_err(|e| format!("无法打开在线字幕搜索窗: {e}"))?;
        Ok(())
    }

    pub fn close_if_open(app: &AppHandle) {
        if let Some(existing) = app.get_webview_window("subtitle-search") {
            let _ = existing.close();
        }
    }
}
