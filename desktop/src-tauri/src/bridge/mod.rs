pub mod commands;

pub use commands::*;

#[cfg(test)]
mod tests {
    use crate::ui::MainWindowController;

    #[test]
    fn init_script_contains_all_seven_bridge_methods_and_origin_guard() {
        let origin = "http://127.0.0.1:5220";
        let script = MainWindowController::build_init_script(origin);
        assert!(script.contains("window.location.origin.toLowerCase() !== TRUSTED_ORIGIN.toLowerCase()"));
        assert!(script.contains("mooncast:native-ready"));
        assert!(script.contains("\"http://127.0.0.1:5220\""));
        for method in [
            "getCapabilities",
            "openPlayer",
            "openServerSettings",
            "checkUpdate",
            "copyDiagnosticLogs",
            "syncAuthToken",
            "setStatusBarDarkIcons",
        ] {
            assert!(script.contains(method), "missing bridge method: {method}");
        }
    }
}
