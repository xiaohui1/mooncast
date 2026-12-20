use std::time::Duration;

use serde::Serialize;
use tauri::{Url, WebviewWindow};

use crate::config::models::{version_code, VERSION_NAME};
use crate::config::origin_of;
use crate::state::AppState;

const INIT_SCRIPT_TEMPLATE: &str = include_str!("../bridge/init_script.js");

pub struct MainWindowController;

impl MainWindowController {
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

    pub fn build_init_script(trusted_origin: &str) -> String {
        let origin_json = serde_json::to_string(trusted_origin).unwrap_or_else(|_| "\"\"".into());
        let platform_json =
            serde_json::to_string(Self::current_platform()).unwrap_or_else(|_| "\"windows\"".into());
        let version_name_json =
            serde_json::to_string(VERSION_NAME).unwrap_or_else(|_| "\"1.4.6\"".into());
        let code = version_code();

        INIT_SCRIPT_TEMPLATE
            .replace("__MOONCAST_TRUSTED_ORIGIN__", &origin_json)
            .replace("__MOONCAST_PLATFORM__", &platform_json)
            .replace("__MOONCAST_VERSION_CODE__", &code.to_string())
            .replace("__MOONCAST_VERSION_NAME__", &version_name_json)
    }

    pub fn navigate_to_server(
        window: &WebviewWindow,
        state: &AppState,
        base_url: &str,
    ) -> Result<(), String> {
        let origin = origin_of(base_url).ok_or_else(|| format!("无效服务器地址: {base_url}"))?;
        state.set_trusted_origin(Some(origin.clone()));

        let parsed = Url::parse(base_url).map_err(|e| format!("URL 解析失败: {e}"))?;
        window
            .navigate(parsed)
            .map_err(|e| format!("主窗口导航失败: {e}"))?;
        Ok(())
    }

    /// Safely reads WebView cookies (including HttpOnly) from an async background thread with a 2s timeout.
    /// NEVER call `cookies_for_url` synchronously inside `on_page_load` (causes WebView2 UI deadlock).
    pub async fn sync_webview_cookies_async(window: WebviewWindow, state: &AppState) {
        let res = tokio::time::timeout(
            Duration::from_secs(2),
            tokio::task::spawn_blocking(move || {
                let url = window.url().ok()?;
                let cookies = window.cookies_for_url(url).ok()?;
                if cookies.is_empty() {
                    return None;
                }
                let count = cookies.len();
                let header = cookies
                    .iter()
                    .map(|c| format!("{}={}", c.name(), c.value()))
                    .collect::<Vec<_>>()
                    .join("; ");
                Some((count, header))
            }),
        )
        .await;

        if let Ok(Ok(Some((count, header)))) = res {
            let _ = state.prefs.update(|p| {
                p.cookie_header = header;
            });
            state
                .diag
                .info("auth", &format!("synced {count} WebView cookies"));
        }
    }

    pub fn is_trusted_or_https_upgrade(trusted: &str, page_origin: &str) -> bool {
        if page_origin.eq_ignore_ascii_case(trusted) {
            return true;
        }
        // Allow safe same-host http -> https reverse-proxy upgrade (never downgrade https -> http).
        let Some(trusted_rest) = trusted
            .strip_prefix("http://")
            .or_else(|| trusted.strip_prefix("HTTP://"))
        else {
            return false;
        };
        let Some(page_rest) = page_origin
            .strip_prefix("https://")
            .or_else(|| page_origin.strip_prefix("HTTPS://"))
        else {
            return false;
        };
        !trusted_rest.is_empty() && page_rest.eq_ignore_ascii_case(trusted_rest)
    }

    pub fn inject_bridge_if_trusted(window: &WebviewWindow, state: &AppState, page_url: &Url) {
        let Some(trusted) = state.get_trusted_origin() else {
            return;
        };
        let Some(page_origin) = origin_of(page_url.as_str()) else {
            return;
        };
        if Self::is_trusted_or_https_upgrade(&trusted, &page_origin) {
            let effective_origin = if page_origin.eq_ignore_ascii_case(&trusted) {
                trusted
            } else {
                state.set_trusted_origin(Some(page_origin.clone()));
                state.diag.info(
                    "bridge",
                    &format!("upgraded trusted origin to HTTPS: {page_origin}"),
                );
                page_origin
            };
            let script = Self::build_init_script(&effective_origin);
            if let Err(err) = window.eval(&script) {
                state
                    .diag
                    .warn("bridge", &format!("failed to inject MoonCastNative: {err}"));
            } else {
                state.diag.info(
                    "bridge",
                    &format!("injected MoonCastNative for {effective_origin}"),
                );
            }
        }
    }

    pub fn dispatch_native_callback<T: Serialize>(
        window: &WebviewWindow,
        event_name: &str,
        payload: &T,
    ) -> Result<(), String> {
        let event_json = serde_json::to_string(event_name).map_err(|e| e.to_string())?;
        let payload_json = serde_json::to_string(payload).map_err(|e| e.to_string())?;
        let js = format!(
            "if (typeof window.__mooncastNativeCallback === 'function') {{ window.__mooncastNativeCallback({event_json}, {payload_json}); }}"
        );
        window.eval(&js).map_err(|e| e.to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::MainWindowController;

    #[test]
    fn trusted_origin_allows_exact_and_same_host_https_upgrade() {
        assert!(MainWindowController::is_trusted_or_https_upgrade(
            "http://127.0.0.1:5220",
            "http://127.0.0.1:5220"
        ));
        assert!(MainWindowController::is_trusted_or_https_upgrade(
            "http://nas.example.com",
            "https://nas.example.com"
        ));
        assert!(!MainWindowController::is_trusted_or_https_upgrade(
            "https://nas.example.com",
            "http://nas.example.com"
        ));
        assert!(!MainWindowController::is_trusted_or_https_upgrade(
            "http://nas.example.com",
            "https://evil.example.com"
        ));
        assert!(!MainWindowController::is_trusted_or_https_upgrade(
            "http://nas.example.com:5220",
            "https://nas.example.com:5221"
        ));
    }
}
