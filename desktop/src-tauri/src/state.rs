use std::path::Path;
use std::sync::{Arc, RwLock};

use crate::config::PrefsStore;
use crate::debug::DiagnosticLog;
use crate::network::{EndpointResolver, MoonCastApiClient};
use crate::player::{
    LocalMultiThreadProxy, PlaybackSessionCoordinator, StreamRedirectResolver,
};
use crate::update::AppUpdateManager;

pub struct AppState {
    pub prefs: Arc<PrefsStore>,
    pub diag: Arc<DiagnosticLog>,
    pub resolver: Arc<EndpointResolver>,
    pub api: Arc<MoonCastApiClient>,
    pub redirect_resolver: Arc<StreamRedirectResolver>,
    pub local_proxy: Arc<LocalMultiThreadProxy>,
    pub coordinator: Arc<PlaybackSessionCoordinator>,
    pub updater: Arc<AppUpdateManager>,
    pub trusted_origin: Arc<RwLock<Option<String>>>,
}

impl AppState {
    pub async fn init(app_data_dir: &Path) -> Result<Self, String> {
        let prefs = Arc::new(PrefsStore::load(app_data_dir));
        let diag = Arc::new(DiagnosticLog::new());
        diag.configure_file_logging(
            app_data_dir.join("logs"),
            prefs.snapshot().local_log_enabled,
        );
        let resolver = Arc::new(EndpointResolver::new(prefs.clone(), diag.clone()));
        let api = Arc::new(MoonCastApiClient::new(prefs.clone(), diag.clone()));
        let redirect_resolver = Arc::new(StreamRedirectResolver::new(diag.clone()));
        let local_proxy = LocalMultiThreadProxy::start(diag.clone()).await?;
        let coordinator = Arc::new(PlaybackSessionCoordinator::new(
            prefs.clone(),
            diag.clone(),
            api.clone(),
            redirect_resolver.clone(),
            local_proxy.clone(),
        ));
        let updater = Arc::new(AppUpdateManager::new(prefs.clone(), diag.clone()));

        Ok(Self {
            prefs,
            diag,
            resolver,
            api,
            redirect_resolver,
            local_proxy,
            coordinator,
            updater,
            trusted_origin: Arc::new(RwLock::new(None)),
        })
    }

    pub fn set_trusted_origin(&self, origin: Option<String>) {
        if let Ok(mut guard) = self.trusted_origin.write() {
            *guard = origin;
        }
    }

    pub fn get_trusted_origin(&self) -> Option<String> {
        self.trusted_origin.read().ok().and_then(|g| g.clone())
    }
}
