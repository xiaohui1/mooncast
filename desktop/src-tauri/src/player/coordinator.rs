use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use serde_json::Value;
use tauri::{AppHandle, Manager};
use tokio::sync::{mpsc, oneshot, Mutex, RwLock};
use tokio::task::JoinHandle;

use crate::config::{ColorToneMode, DecoderMode, DolbyVisionPolicy, PrefsStore};
use crate::debug::DiagnosticLog;
use crate::network::{
    save_subtitle_to_temp, CachedSubtitleRec, HistoryReportRequest, MoonCastApiClient,
    OnlineSubtitleItem, PlayInfoResponse,
};
use crate::player::local_proxy::{LocalMultiThreadProxy, ProxyTarget, RefreshTargetFn};
use crate::player::models::{
    PlaybackState, PlayerClosedPayload, PlayerEpisodeArg, PlayerLaunchArgs, QualityOption, TrackInfo,
};
use crate::player::mpv_ipc::{MpvEvent, MpvIpcClient};
use crate::player::mpv_process::{MpvLaunchOptions, MpvProcessManager};
use crate::player::redirect_resolver::StreamRedirectResolver;
use crate::room::{RoomSyncManager, RoomSyncOptions};
use crate::ui::{MainWindowController, SubtitleSearchWindow};

const PREWARM_DELAY_SECS: u64 = 3;
const PREWARM_TTL_SECS: u64 = 180;

#[derive(Debug, Clone)]
struct SettledEpisode {
    index: usize,
    fid: String,
    episode_name: String,
    file_name: String,
}

#[derive(Debug, Clone)]
struct PrewarmedEpisode {
    index: usize,
    fid: String,
    stream_url: String,
    content_length: u64,
    headers: HashMap<String, String>,
    qualities: Vec<QualityOption>,
    file_name: String,
    resolved_fid: String,
    resolved_at: Instant,
}

#[derive(Clone)]
struct EpisodeSwitchCtx {
    api: Arc<MoonCastApiClient>,
    redirect_resolver: Arc<StreamRedirectResolver>,
    local_proxy: Arc<LocalMultiThreadProxy>,
    prefs: Arc<PrefsStore>,
    diag: Arc<DiagnosticLog>,
    ipc: Arc<MpvIpcClient>,
    state: Arc<RwLock<PlaybackState>>,
    episodes: Arc<RwLock<Vec<PlayerEpisodeArg>>>,
    session_id: Arc<RwLock<Option<String>>>,
    stream_id: Arc<Mutex<String>>,
    original_headers: Arc<RwLock<HashMap<String, String>>>,
    args: PlayerLaunchArgs,
    switch_gen: Arc<AtomicU64>,
    episode_switch_task: Arc<Mutex<Option<JoinHandle<()>>>>,
    prewarm_task: Arc<Mutex<Option<JoinHandle<()>>>>,
    prewarm_cache: Arc<Mutex<Option<PrewarmedEpisode>>>,
    settled_episode: Arc<Mutex<SettledEpisode>>,
    room_sync: Arc<RwLock<Option<Arc<RoomSyncManager>>>>,
    remote_switching: Arc<AtomicBool>,
}

struct ActiveSession {
    app: AppHandle,
    args: PlayerLaunchArgs,
    session_id: Arc<RwLock<Option<String>>>,
    stream_id: Arc<Mutex<String>>,
    original_headers: Arc<RwLock<HashMap<String, String>>>,
    source_302_url: String,
    ipc: Arc<MpvIpcClient>,
    room_sync: Option<Arc<RoomSyncManager>>,
    bg_tasks: Vec<JoinHandle<()>>,
    state: Arc<RwLock<PlaybackState>>,
    switch_ctx: EpisodeSwitchCtx,
    closed_by_us: Arc<AtomicBool>,
}

pub struct PlaybackSessionCoordinator {
    prefs: Arc<PrefsStore>,
    diag: Arc<DiagnosticLog>,
    api: Arc<MoonCastApiClient>,
    redirect_resolver: Arc<StreamRedirectResolver>,
    local_proxy: Arc<LocalMultiThreadProxy>,
    active: Arc<Mutex<Option<ActiveSession>>>,
}

impl PlaybackSessionCoordinator {
    pub fn new(
        prefs: Arc<PrefsStore>,
        diag: Arc<DiagnosticLog>,
        api: Arc<MoonCastApiClient>,
        redirect_resolver: Arc<StreamRedirectResolver>,
        local_proxy: Arc<LocalMultiThreadProxy>,
    ) -> Self {
        Self {
            prefs,
            diag,
            api,
            redirect_resolver,
            local_proxy,
            active: Arc::new(Mutex::new(None)),
        }
    }

    pub async fn open(&self, app: AppHandle, mut args: PlayerLaunchArgs) -> Result<(), String> {
        self.close().await?;

        if let Some(tok) = args.auth_token.as_ref().filter(|t| !t.trim().is_empty()) {
            let clean = tok.trim().to_string();
            let _ = self.prefs.update(|p| {
                p.auth_token = clean;
            });
        }

        let current_ep = args.episodes.get(args.current_index);
        let fid = current_ep
            .map(|e| e.fid.clone())
            .filter(|f| !f.is_empty())
            .unwrap_or_else(|| args.fid.clone());
        let episode_id = current_ep.and_then(|e| e.episode_id.or(e.id));
        let episode_name = current_ep
            .map(|e| e.name.clone())
            .unwrap_or_else(|| args.title.clone());

        self.diag.info(
            "player",
            &format!("opening fid={fid} mode={} title={}", args.mode, args.title),
        );

        let (stream_url, source_302_url, resolved_len, extra_headers, qualities, file_name) = self
            .resolve_original_play_target(
                &fid,
                args.room_id.as_deref(),
                episode_id,
                &args.server_origin,
                args.auth_token.as_deref(),
            )
            .await
            .map_err(|e| {
                self.diag.error("player", &format!("resolve play failed: {e}"));
                e
            })?;
        let effective_file_name = if !file_name.trim().is_empty() {
            file_name
        } else {
            current_ep
                .and_then(|e| e.file_name.clone())
                .unwrap_or_else(|| episode_name.clone())
        };

        let snap = self.prefs.snapshot();
        let original_headers_arc = Arc::new(RwLock::new(extra_headers.clone()));
        let (
            direct_mpv_url,
            proxy_target_url,
            proxy_content_len,
            proxy_headers,
            chosen_quality_id,
            chosen_is_original,
        ) = select_preferred_stream_target(
            &snap.default_quality,
            stream_url,
            resolved_len,
            extra_headers,
            &qualities,
            &self.redirect_resolver,
        )
        .await;
        let refresh_cb = if chosen_is_original {
            Some(build_original_refresh_cb(
                self.api.clone(),
                self.redirect_resolver.clone(),
                self.diag.clone(),
                fid.clone(),
                args.room_id.clone(),
                episode_id,
                args.server_origin.clone(),
                args.auth_token.clone(),
            ))
        } else {
            None
        };
        let (stream_id, proxy_url) = self.local_proxy.register_stream(ProxyTarget {
            target_url: proxy_target_url,
            content_length: proxy_content_len,
            headers: proxy_headers,
            threads: snap.proxy_threads,
            refresh_cb,
        });
        let initial_mpv_url = if direct_mpv_url.is_empty() {
            proxy_url
        } else {
            direct_mpv_url
        };

        let ipc_path = MpvProcessManager::generate_ipc_path();
        let title = if episode_name.is_empty() || episode_name == args.title {
            args.title.clone()
        } else {
            format!("{} - {}", args.title, episode_name)
        };

        let res_dir = MpvProcessManager::resolve_resources_dir();
        let osc_script_path = MpvProcessManager::resolve_or_extract_osc_script(res_dir.as_ref());

        let mut proc_mgr = MpvProcessManager::spawn(&MpvLaunchOptions {
            ipc_path: ipc_path.clone(),
            stream_url: initial_mpv_url,
            title,
            decoder_mode: snap.decoder_mode,
            dv_policy: snap.dv_policy,
            color_tone_mode: snap.color_tone_mode,
            volume: snap.volume,
            subtitle_scale: snap.subtitle_scale,
            resume_sec: args.resume_sec,
            target_platform: MpvProcessManager::current_platform(),
            config_dir: res_dir,
            osc_script_path,
        })
        .map_err(|e| {
            self.local_proxy.unregister_stream(&stream_id);
            self.diag.error("mpv", &e);
            e
        })?;

        let ipc = match MpvIpcClient::connect(
            &ipc_path,
            Duration::from_secs(8),
            self.diag.clone(),
            Some(&mut proc_mgr),
        )
        .await
        {
            Ok(client) => client,
            Err(err) => {
                proc_mgr.kill().await;
                self.local_proxy.unregister_stream(&stream_id);
                self.diag.error("mpv", &err);
                return Err(err);
            }
        };
        let _ = ipc.observe_properties().await;

        for sub in &args.subtitles {
            if !sub.url.trim().is_empty() {
                let _ = ipc.add_external_subtitle(&sub.url).await;
            }
        }

        let decoder_label = match snap.decoder_mode {
            DecoderMode::Hardware => "硬件解码".to_string(),
            DecoderMode::Software => "软件解码".to_string(),
        };

        let initial_ep_id = args
            .episode_id
            .or_else(|| {
                args.episodes
                    .get(args.current_index)
                    .and_then(|e| e.episode_id.or(e.id))
            })
            .unwrap_or(0);

        let pb_state = Arc::new(RwLock::new(PlaybackState {
            active: true,
            title: args.title.clone(),
            current_fid: fid.clone(),
            episode_id: initial_ep_id,
            episode_name: episode_name.clone(),
            file_name: effective_file_name.clone(),
            current_index: args.current_index,
            position_sec: args.resume_sec.unwrap_or(0.0),
            duration_sec: 0.0,
            paused: false,
            volume: snap.volume,
            speed: 1.0,
            decoder_mode: decoder_label,
            active_quality: chosen_quality_id,
            episodes: args.episodes.clone(),
            qualities,
            audio_tracks: Vec::new(),
            subtitle_tracks: Vec::new(),
            proxy_speed_bps: 0,
        }));

        let episodes_arc = Arc::new(RwLock::new(args.episodes.clone()));
        let session_id_arc = Arc::new(RwLock::new(args.session_id.clone()));
        let stream_id_arc = Arc::new(Mutex::new(stream_id.clone()));

        let switch_gen = Arc::new(AtomicU64::new(0));
        let episode_switch_task = Arc::new(Mutex::new(None));
        let prewarm_task = Arc::new(Mutex::new(None));
        let prewarm_cache = Arc::new(Mutex::new(None));
        let settled_episode = Arc::new(Mutex::new(SettledEpisode {
            index: args.current_index,
            fid: fid.clone(),
            episode_name: episode_name.clone(),
            file_name: effective_file_name.clone(),
        }));
        let room_sync_holder: Arc<RwLock<Option<Arc<RoomSyncManager>>>> =
            Arc::new(RwLock::new(None));
        let remote_switching = Arc::new(AtomicBool::new(false));
        let switch_ctx = EpisodeSwitchCtx {
            api: self.api.clone(),
            redirect_resolver: self.redirect_resolver.clone(),
            local_proxy: self.local_proxy.clone(),
            prefs: self.prefs.clone(),
            diag: self.diag.clone(),
            ipc: ipc.clone(),
            state: pb_state.clone(),
            episodes: episodes_arc.clone(),
            session_id: session_id_arc.clone(),
            stream_id: stream_id_arc.clone(),
            original_headers: original_headers_arc.clone(),
            args: args.clone(),
            switch_gen,
            episode_switch_task,
            prewarm_task,
            prewarm_cache,
            settled_episode,
            room_sync: room_sync_holder.clone(),
            remote_switching: remote_switching.clone(),
        };

        let closed_by_us = Arc::new(AtomicBool::new(false));
        let mut bg_tasks = Vec::new();

        // Schedule background prewarm for the next episode once initial playback stabilizes.
        schedule_prewarm(&switch_ctx, args.current_index, 0).await;

        // 1. Event listener task (property changes + mooncast_osc client-message actions)
        let mut ev_rx = ipc.subscribe_events();
        let state_ev = pb_state.clone();
        let proxy_ev = self.local_proxy.clone();
        let ipc_ev = ipc.clone();
        let api_ev = self.api.clone();
        let redirect_ev = self.redirect_resolver.clone();
        let prefs_ev = self.prefs.clone();
        let diag_ev = self.diag.clone();
        let episodes_ev = episodes_arc.clone();
        let stream_id_ev = stream_id_arc.clone();
        let orig_headers_ev = original_headers_arc.clone();
        let switch_ctx_ev = switch_ctx.clone();
        let app_ev = app.clone();
        bg_tasks.push(tokio::spawn(async move {
            // Prefetch cached subtitle recommendations for current video
            {
                let (title_c, file_c) = {
                    let st = state_ev.read().await;
                    (st.title.clone(), st.file_name.clone())
                };
                if let Ok(recs) = api_ev.list_cached_subtitles(&title_c, &file_c).await {
                    let payload = serde_json::json!({ "cachedSubs": recs }).to_string();
                    let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                }
            }
            while let Ok(ev) = ev_rx.recv().await {
                match ev {
                    MpvEvent::PropertyChange { name, data } => {
                        let mut st = state_ev.write().await;
                        match name.as_str() {
                            "time-pos" => {
                                if let Some(v) = data.as_f64() {
                                    st.position_sec = v;
                                }
                            }
                            "duration" => {
                                if let Some(v) = data.as_f64() {
                                    st.duration_sec = v;
                                }
                            }
                            "pause" => {
                                if let Some(v) = data.as_bool() {
                                    st.paused = v;
                                }
                            }
                            "volume" => {
                                if let Some(v) = data.as_f64() {
                                    st.volume = v;
                                }
                            }
                            "track-list" => {
                                let (audio, subs) = parse_track_list(&data);
                                st.audio_tracks = audio;
                                st.subtitle_tracks = subs;
                            }
                            _ => {}
                        }
                        st.proxy_speed_bps = proxy_ev.current_speed_bps();
                    }
                    MpvEvent::ClientMessage { args: msg_args } => {
                        if msg_args.first().map(String::as_str) == Some("mc-action") {
                            let action = msg_args.get(1).map(String::as_str).unwrap_or("");
                            let a1 = msg_args.get(2).cloned().unwrap_or_default();
                            let a2 = msg_args.get(3).cloned().unwrap_or_default();
                            match action {
                                "switch_episode" | "prev_episode" | "next_episode" => {
                                    let cur = state_ev.read().await.current_index;
                                    let total = episodes_ev.read().await.len();
                                    let target_idx = if action == "prev_episode" {
                                        if cur == 0 {
                                            let payload = serde_json::json!({ "toast": "已经是第一集" }).to_string();
                                            let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                                            None
                                        } else {
                                            Some(cur - 1)
                                        }
                                    } else if action == "next_episode" {
                                        if cur + 1 >= total {
                                            let payload = serde_json::json!({ "toast": "已经是最后一集" }).to_string();
                                            let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                                            None
                                        } else {
                                            Some(cur + 1)
                                        }
                                    } else {
                                        a1.parse::<usize>().ok().filter(|&i| i < total)
                                    };
                                    if let Some(idx) = target_idx {
                                        if let Err(err) = request_episode_switch(switch_ctx_ev.clone(), idx).await {
                                            diag_ev.error("player", &format!("switch_episode failed: {err}"));
                                            let err_payload = serde_json::json!({ "toast": format!("切集失败: {err}") }).to_string();
                                            let _ = ipc_ev.send_script_message("mc-sync", &err_payload).await;
                                        }
                                    }
                                }
                                "switch_quality" => {
                                    if let Err(err) = apply_quality_switch(
                                        &a1,
                                        &a2,
                                        &ipc_ev,
                                        &state_ev,
                                        &redirect_ev,
                                        &proxy_ev,
                                        &stream_id_ev,
                                        &orig_headers_ev,
                                        &prefs_ev,
                                        &diag_ev,
                                    )
                                    .await
                                    {
                                        diag_ev.error("player", &format!("switch_quality failed: {err}"));
                                        let payload = serde_json::json!({
                                            "toast": format!("切换画质失败: {err}")
                                        })
                                        .to_string();
                                        let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                                    }
                                }
                                "search_online_subs" => {
                                    let (title_q, file_q) = {
                                        let st = state_ev.read().await;
                                        (st.title.clone(), st.file_name.clone())
                                    };
                                    let kw = if a1.trim().is_empty() { title_q.as_str() } else { a1.trim() };
                                    match api_ev.search_online_subtitles(kw, &file_q, &title_q).await {
                                        Ok(items) => {
                                            let payload = serde_json::json!({
                                                "onlineSubs": items,
                                                "onlineSearchDone": true,
                                                "onlineSearchError": ""
                                            })
                                            .to_string();
                                            let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                                        }
                                        Err(err) => {
                                            let payload = serde_json::json!({
                                                "onlineSearchDone": true,
                                                "onlineSearchError": err
                                            })
                                            .to_string();
                                            let _ = ipc_ev.send_script_message("mc-sync", &payload).await;
                                        }
                                    }
                                }
                                "adopt_online_sub" => {
                                    if let Ok(item) = serde_json::from_str::<OnlineSubtitleItem>(&a1) {
                                        let (title_q, file_q) = {
                                            let st = state_ev.read().await;
                                            (st.title.clone(), st.file_name.clone())
                                        };
                                        let mounted = match api_ev
                                            .adopt_online_subtitle(&item, &title_q, &file_q, 0.0)
                                            .await
                                        {
                                            Ok(adopted) if !adopted.content.trim().is_empty() => {
                                                match save_subtitle_to_temp(&adopted.subtitle_name, &adopted.ext, &adopted.content) {
                                                    Ok(path) => {
                                                        let res = ipc_ev.add_external_subtitle(&path.to_string_lossy()).await;
                                                        if res.is_ok() && adopted.offset_sec.abs() >= 0.05 {
                                                            let _ = ipc_ev.set_sub_delay(adopted.offset_sec).await;
                                                        }
                                                        res.is_ok()
                                                    }
                                                    Err(_) => false,
                                                }
                                            }
                                            _ => false,
                                        };
                                        if !mounted && !item.url.trim().is_empty() {
                                            let _ = ipc_ev.add_external_subtitle(&item.url).await;
                                        }
                                    }
                                }
                                "load_cached_sub" => {
                                    if let Ok(rec_id) = a1.trim().parse::<i64>() {
                                        if let Ok(adopted) = api_ev.get_cached_subtitle_content(rec_id).await {
                                            if let Ok(path) = save_subtitle_to_temp(&adopted.subtitle_name, &adopted.ext, &adopted.content) {
                                                if ipc_ev.add_external_subtitle(&path.to_string_lossy()).await.is_ok() {
                                                    if adopted.offset_sec.abs() >= 0.05 {
                                                        let _ = ipc_ev.set_sub_delay(adopted.offset_sec).await;
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                                "add_online_sub" => {
                                    if !a1.trim().is_empty() {
                                        let _ = ipc_ev.add_external_subtitle(&a1).await;
                                    }
                                }
                                "open_subtitle_search" => {
                                    let _ = SubtitleSearchWindow::open_or_focus(&app_ev);
                                }
                                "save_sub_scale" => {
                                    if let Ok(sc) = a1.trim().parse::<f64>() {
                                        let clamped = sc.clamp(0.5, 2.5);
                                        let _ = prefs_ev.update(|p| {
                                            p.subtitle_scale = clamped;
                                        });
                                    }
                                }
                                _ => {}
                            }
                        }
                    }
                    MpvEvent::Disconnected => break,
                    _ => {}
                }
            }
        }));

        // 1b. Sync state to built-in mooncast_osc.lua every 1s
        let state_osc = pb_state.clone();
        let proxy_osc = self.local_proxy.clone();
        let ipc_osc = ipc.clone();
        bg_tasks.push(tokio::spawn(async move {
            let mut interval = tokio::time::interval(Duration::from_secs(1));
            loop {
                interval.tick().await;
                let st = state_osc.read().await.clone();
                if !st.active {
                    break;
                }
                let is_original = st
                    .qualities
                    .iter()
                    .find(|q| q.id == st.active_quality)
                    .map(|q| q.is_original)
                    .unwrap_or_else(|| st.active_quality.eq_ignore_ascii_case("original"));
                let payload = serde_json::json!({
                    "title": st.title,
                    "episodeName": st.episode_name,
                    "currentIndex": st.current_index,
                    "decoderMode": st.decoder_mode,
                    "activeQuality": st.active_quality,
                    "isOriginal": is_original,
                    "proxySpeedBps": proxy_osc.current_speed_bps(),
                    "episodes": st.episodes,
                    "qualities": st.qualities,
                })
                .to_string();
                if ipc_osc.send_script_message("mc-sync", &payload).await.is_err() {
                    break;
                }
            }
        }));

        // 2. 15-second cloud history sync
        let state_hist = pb_state.clone();
        let api_hist = self.api.clone();
        let args_hist = args.clone();
        bg_tasks.push(tokio::spawn(async move {
            let mut interval = tokio::time::interval(Duration::from_secs(15));
            interval.tick().await;
            loop {
                interval.tick().await;
                let st = state_hist.read().await.clone();
                if !st.active || st.position_sec <= 1.0 {
                    continue;
                }
                let cur_share_fid = st
                    .episodes
                    .get(st.current_index)
                    .and_then(|e| e.share_fid.clone())
                    .unwrap_or_default();
                let _ = api_hist
                    .report_history(
                        &HistoryReportRequest {
                            media_key: args_hist.media_key.clone(),
                            title: args_hist.title.clone(),
                            quark_fid: st.current_fid.clone(),
                            episode_name: st.episode_name.clone(),
                            position_sec: st.position_sec,
                            duration_sec: st.duration_sec,
                            poster_path: args_hist.poster_path.clone().unwrap_or_default(),
                            share_url: args_hist.share_url.clone().unwrap_or_default(),
                            share_pwd: args_hist.share_pwd.clone().unwrap_or_default(),
                            share_fid: cur_share_fid,
                        },
                        Some(&args_hist.server_origin),
                        args_hist.auth_token.as_deref(),
                    )
                    .await;
            }
        }));

        // 3. Preview 30s heartbeat if mode == "preview"
        if args.mode.eq_ignore_ascii_case("preview") {
            let api_hb = self.api.clone();
            let origin_hb = args.server_origin.clone();
            let token_hb = args.auth_token.clone();
            let session_hb = session_id_arc.clone();
            bg_tasks.push(tokio::spawn(async move {
                let mut interval = tokio::time::interval(Duration::from_secs(30));
                interval.tick().await;
                loop {
                    interval.tick().await;
                    let sess_id = session_hb.read().await.clone().unwrap_or_default();
                    if sess_id.is_empty() {
                        continue;
                    }
                    let _ = api_hb
                        .preview_heartbeat(&sess_id, Some(&origin_hb), token_hb.as_deref())
                        .await;
                }
            }));

            // 3b. Backfill sibling episodes from share folder when launched with <= 1 episode
            if args.episodes.len() <= 1 {
                if let Some(share_url) = args.share_url.clone().filter(|s| !s.trim().is_empty()) {
                    let api_bf = self.api.clone();
                    let diag_bf = self.diag.clone();
                    let ipc_bf = ipc.clone();
                    let state_bf = pb_state.clone();
                    let episodes_bf = episodes_arc.clone();
                    let share_pwd_bf = args.share_pwd.clone().unwrap_or_default();
                    let origin_bf = args.server_origin.clone();
                    let token_bf = args.auth_token.clone();
                    let fallback_fid_bf = fid.clone();
                    bg_tasks.push(tokio::spawn(async move {
                        let Ok(all_files) = api_bf
                            .inspect_share(
                                &share_url,
                                &share_pwd_bf,
                                Some(&origin_bf),
                                token_bf.as_deref(),
                            )
                            .await
                        else {
                            return;
                        };
                        let videos: Vec<_> =
                            all_files.into_iter().filter(|f| f.is_video).collect();
                        if videos.len() <= 1 {
                            return;
                        }
                        let (cur_name, cur_fid, cur_share_fid) = {
                            let st = state_bf.read().await;
                            let eps = episodes_bf.read().await;
                            if !st.active || eps.len() > 1 {
                                return;
                            }
                            let ep0 = eps.first();
                            let name = ep0
                                .and_then(|e| e.file_name.as_deref())
                                .map(str::trim)
                                .filter(|s| !s.is_empty())
                                .map(str::to_string)
                                .unwrap_or_else(|| {
                                    if !st.file_name.trim().is_empty() {
                                        st.file_name.clone()
                                    } else {
                                        st.episode_name.clone()
                                    }
                                });
                            let sfid = ep0
                                .and_then(|e| e.share_fid.as_deref())
                                .unwrap_or("")
                                .trim()
                                .to_string();
                            let active_fid = if !st.current_fid.trim().is_empty() {
                                st.current_fid.clone()
                            } else {
                                fallback_fid_bf
                            };
                            (name, active_fid, sfid)
                        };
                        let dir_of = |rel: &str| -> String {
                            rel.rsplit_once('/')
                                .map(|(d, _)| d.to_string())
                                .unwrap_or_default()
                        };
                        let matched_dir = videos
                            .iter()
                            .find(|v| {
                                (!cur_share_fid.is_empty() && v.fid == cur_share_fid)
                                    || (!cur_name.is_empty() && v.file_name == cur_name)
                            })
                            .or_else(|| videos.first())
                            .map(|v| dir_of(&v.rel_path))
                            .unwrap_or_default();
                        let same_dir: Vec<_> = videos
                            .iter()
                            .filter(|v| dir_of(&v.rel_path) == matched_dir)
                            .cloned()
                            .collect();
                        let chosen = if same_dir.is_empty() { videos } else { same_dir };
                        if chosen.len() <= 1 {
                            return;
                        }
                        let rebuilt: Vec<PlayerEpisodeArg> = chosen
                            .into_iter()
                            .map(|sf| {
                                let is_cur = (!cur_share_fid.is_empty() && sf.fid == cur_share_fid)
                                    || (!cur_name.is_empty() && sf.file_name == cur_name);
                                PlayerEpisodeArg {
                                    fid: if is_cur {
                                        cur_fid.clone()
                                    } else {
                                        String::new()
                                    },
                                    share_fid: Some(sf.fid),
                                    name: sf.file_name.clone(),
                                    file_name: Some(sf.file_name),
                                    size: Some(sf.size),
                                    episode_id: None,
                                    id: None,
                                }
                            })
                            .collect();
                        let matched_idx = rebuilt
                            .iter()
                            .position(|e| !e.fid.is_empty())
                            .unwrap_or(0);
                        {
                            let mut eps = episodes_bf.write().await;
                            if eps.len() > 1 {
                                return;
                            }
                            *eps = rebuilt.clone();
                        }
                        {
                            let mut st = state_bf.write().await;
                            st.episodes = rebuilt.clone();
                            st.current_index = matched_idx;
                        }
                        let payload = serde_json::json!({
                            "currentIndex": matched_idx,
                            "episodes": rebuilt,
                        })
                        .to_string();
                        let _ = ipc_bf.send_script_message("mc-sync", &payload).await;
                        diag_bf.info(
                            "player",
                            &format!("backfilled {} preview episodes via inspect_share", rebuilt.len()),
                        );
                    }));
                }
            }
        }

        // 4. RoomSyncManager if mode == "room"
        let room_sync = if args.mode.eq_ignore_ascii_case("room") {
            if let Some(rid) = args.room_id.clone().filter(|r| !r.is_empty()) {
                let (ep_tx, mut ep_rx) = mpsc::unbounded_channel::<i64>();
                let mgr = RoomSyncManager::start(
                    self.prefs.clone(),
                    self.diag.clone(),
                    RoomSyncOptions {
                        room_id: rid,
                        is_host: args.is_host.unwrap_or(false),
                        allow_member_control: args.allow_member_control.unwrap_or(true),
                        current_user_id: args.current_user_id.unwrap_or(0),
                        switch_tx: Some(ep_tx),
                    },
                    ipc.clone(),
                    pb_state.clone(),
                )
                .await;
                *room_sync_holder.write().await = Some(mgr.clone());

                let switch_ctx_remote = switch_ctx.clone();
                let episodes_remote = episodes_arc.clone();
                let remote_flag = remote_switching.clone();
                bg_tasks.push(tokio::spawn(async move {
                    while let Some(target_ep_id) = ep_rx.recv().await {
                        let target_idx = {
                            let eps = episodes_remote.read().await;
                            eps.iter()
                                .position(|e| e.episode_id.or(e.id) == Some(target_ep_id))
                        };
                        if let Some(idx) = target_idx {
                            remote_flag.store(true, Ordering::Relaxed);
                            let _ = request_episode_switch(switch_ctx_remote.clone(), idx).await;
                            let flag_reset = remote_flag.clone();
                            tokio::spawn(async move {
                                tokio::time::sleep(Duration::from_millis(1200)).await;
                                flag_reset.store(false, Ordering::Relaxed);
                            });
                        }
                    }
                }));

                Some(mgr)
            } else {
                None
            }
        } else {
            None
        };

        // 5. Watch mpv process exit -> cleanup & notify Web
        let active_ref = self.active.clone();
        let prefs_exit = self.prefs.clone();
        let api_exit = self.api.clone();
        let proxy_exit = self.local_proxy.clone();
        let diag_exit = self.diag.clone();
        let app_exit = app.clone();
        let closed_flag = closed_by_us.clone();
        let args_exit = args.clone();
        let state_exit = pb_state.clone();
        tokio::spawn(async move {
            let status = proc_mgr.wait().await;
            let out_tail = proc_mgr.stderr_tail_string();
            if !status.as_ref().map(|s| s.success()).unwrap_or(false) && !out_tail.is_empty() {
                diag_exit.warn("mpv", &format!("mpv process exited ({status:?}) output: {out_tail}"));
            } else {
                diag_exit.info("mpv", &format!("mpv process exited: {status:?}"));
            }
            if closed_flag.load(Ordering::SeqCst) {
                return;
            }
            let session_opt = {
                let mut guard = active_ref.lock().await;
                guard.take()
            };
            let mut active_sess_id = args_exit.session_id.clone();
            if let Some(sess) = session_opt {
                for task in sess.bg_tasks {
                    task.abort();
                }
                abort_session_switch_tasks(&sess.switch_ctx).await;
                if let Some(rs) = sess.room_sync {
                    rs.stop().await;
                }
                let sid = sess.stream_id.lock().await.clone();
                proxy_exit.unregister_stream(&sid);
                if let Some(live_sid) = sess.session_id.read().await.clone() {
                    active_sess_id = Some(live_sid);
                }
            }
            let st = state_exit.read().await.clone();
            let _ = prefs_exit.update(|p| {
                p.volume = st.volume;
            });
            let cur_share_fid = st
                .episodes
                .get(st.current_index)
                .and_then(|e| e.share_fid.clone())
                .unwrap_or_default();
            let _ = api_exit
                .report_history(
                    &HistoryReportRequest {
                        media_key: args_exit.media_key.clone(),
                        title: args_exit.title.clone(),
                        quark_fid: st.current_fid.clone(),
                        episode_name: st.episode_name.clone(),
                        position_sec: st.position_sec,
                        duration_sec: st.duration_sec,
                        poster_path: args_exit.poster_path.clone().unwrap_or_default(),
                        share_url: args_exit.share_url.clone().unwrap_or_default(),
                        share_pwd: args_exit.share_pwd.clone().unwrap_or_default(),
                        share_fid: cur_share_fid,
                    },
                    Some(&args_exit.server_origin),
                    args_exit.auth_token.as_deref(),
                )
                .await;

            if args_exit.mode.eq_ignore_ascii_case("preview") {
                if let Some(sess_id) = active_sess_id.as_ref().filter(|s| !s.is_empty()) {
                    let _ = api_exit
                        .destroy_preview(
                            sess_id,
                            Some(&args_exit.server_origin),
                            args_exit.auth_token.as_deref(),
                        )
                        .await;
                    if let Some(win) = app_exit.get_webview_window("main") {
                        let _ = MainWindowController::dispatch_native_callback(
                            &win,
                            "onPreviewDestroyed",
                            &serde_json::json!({ "sessionId": sess_id }),
                        );
                    }
                }
            }

            if let Some(win) = app_exit.get_webview_window("main") {
                let _ = MainWindowController::dispatch_native_callback(
                    &win,
                    "onPlayerClosed",
                    &PlayerClosedPayload {
                        media_key: args_exit.media_key,
                        position_sec: st.position_sec,
                        duration_sec: st.duration_sec,
                        episode_name: st.episode_name,
                    },
                );
            }
            SubtitleSearchWindow::close_if_open(&app_exit);
        });

        args.fid = fid;
        let mut guard = self.active.lock().await;
        *guard = Some(ActiveSession {
            app,
            args,
            session_id: session_id_arc,
            stream_id: stream_id_arc,
            original_headers: original_headers_arc,
            source_302_url,
            ipc,
            room_sync,
            bg_tasks,
            state: pb_state,
            switch_ctx,
            closed_by_us,
        });

        Ok(())
    }

    async fn resolve_original_play_target(
        &self,
        fid: &str,
        room_id: Option<&str>,
        episode_id: Option<i64>,
        server_origin: &str,
        auth_token: Option<&str>,
    ) -> Result<(String, String, u64, HashMap<String, String>, Vec<QualityOption>, String), String> {
        resolve_original_play_target_with(
            &self.api,
            &self.redirect_resolver,
            fid,
            room_id,
            episode_id,
            server_origin,
            auth_token,
        )
        .await
    }

    pub async fn switch_episode(&self, index: usize) -> Result<(), String> {
        let ctx = {
            let guard = self.active.lock().await;
            let Some(sess) = guard.as_ref() else {
                return Err("当前没有活动播放会话".to_string());
            };
            sess.switch_ctx.clone()
        };
        let done_rx = request_episode_switch(ctx, index).await?;
        match done_rx.await {
            Ok(res) => res,
            Err(_) => Ok(()),
        }
    }

    pub async fn switch_quality(&self, quality_id: &str, quality_url: &str) -> Result<(), String> {
        let (stream_id_arc, orig_headers_arc, ipc, state_arc) = {
            let guard = self.active.lock().await;
            let Some(sess) = guard.as_ref() else {
                return Err("当前没有活动播放会话".to_string());
            };
            (
                sess.stream_id.clone(),
                sess.original_headers.clone(),
                sess.ipc.clone(),
                sess.state.clone(),
            )
        };
        apply_quality_switch(
            quality_id,
            quality_url,
            &ipc,
            &state_arc,
            &self.redirect_resolver,
            &self.local_proxy,
            &stream_id_arc,
            &orig_headers_arc,
            &self.prefs,
            &self.diag,
        )
        .await
        .map_err(|err| {
            self.diag.error("player", &format!("switch_quality failed: {err}"));
            let payload = serde_json::json!({
                "toast": format!("切换画质失败: {err}")
            })
            .to_string();
            let ipc_toast = ipc.clone();
            tokio::spawn(async move {
                let _ = ipc_toast.send_script_message("mc-sync", &payload).await;
            });
            err
        })
    }

    pub async fn toggle_pause(&self) -> Result<bool, String> {
        let (ipc, state_arc) = self.require_active_ipc().await?;
        let next = !state_arc.read().await.paused;
        ipc.set_pause(next).await?;
        state_arc.write().await.paused = next;
        Ok(next)
    }

    pub async fn seek(&self, sec: f64) -> Result<(), String> {
        let (ipc, state_arc) = self.require_active_ipc().await?;
        ipc.seek(sec).await?;
        state_arc.write().await.position_sec = sec.max(0.0);
        Ok(())
    }

    pub async fn set_speed(&self, speed: f64) -> Result<(), String> {
        let (ipc, state_arc) = self.require_active_ipc().await?;
        let clamped = speed.clamp(0.25, 4.0);
        ipc.set_speed(clamped).await?;
        state_arc.write().await.speed = clamped;
        Ok(())
    }

    pub async fn select_audio_track(&self, id: i64) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        ipc.set_audio_track(id).await
    }

    pub async fn select_subtitle_track(&self, id: i64) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        ipc.set_subtitle_track(id).await
    }

    pub async fn add_external_subtitle(&self, url: &str) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        ipc.add_external_subtitle(url).await
    }

    pub async fn search_online_subtitles(&self, kw: &str) -> Result<Vec<OnlineSubtitleItem>, String> {
        let (title, file_name) = {
            let guard = self.active.lock().await;
            if let Some(sess) = guard.as_ref() {
                let st = sess.state.read().await;
                (st.title.clone(), st.file_name.clone())
            } else {
                (String::new(), String::new())
            }
        };
        let query = if kw.trim().is_empty() {
            title.as_str()
        } else {
            kw.trim()
        };
        self.api
            .search_online_subtitles(query, &file_name, &title)
            .await
    }

    pub async fn list_cached_subtitles(&self) -> Result<Vec<CachedSubtitleRec>, String> {
        let (title, file_name) = {
            let guard = self.active.lock().await;
            if let Some(sess) = guard.as_ref() {
                let st = sess.state.read().await;
                (st.title.clone(), st.file_name.clone())
            } else {
                (String::new(), String::new())
            }
        };
        self.api.list_cached_subtitles(&title, &file_name).await
    }

    pub async fn adopt_online_subtitle(&self, item: OnlineSubtitleItem) -> Result<(), String> {
        let (ipc, state_arc) = self.require_active_ipc().await?;
        let (title, file_name) = {
            let st = state_arc.read().await;
            (st.title.clone(), st.file_name.clone())
        };
        match self.api.adopt_online_subtitle(&item, &title, &file_name, 0.0).await {
            Ok(adopted) if !adopted.content.trim().is_empty() => {
                let path = save_subtitle_to_temp(&adopted.subtitle_name, &adopted.ext, &adopted.content)?;
                ipc.add_external_subtitle(&path.to_string_lossy()).await?;
                if adopted.offset_sec.abs() >= 0.05 {
                    let _ = ipc.set_sub_delay(adopted.offset_sec).await;
                }
                let _ = ipc.show_osd_text(&format!("已挂载字幕: {}", adopted.subtitle_name), 2200).await;
                Ok(())
            }
            _ => {
                if item.url.trim().is_empty() {
                    return Err("字幕下载链接为空".to_string());
                }
                ipc.add_external_subtitle(&item.url).await?;
                let _ = ipc.show_osd_text(&format!("已挂载字幕: {}", item.name), 2200).await;
                Ok(())
            }
        }
    }

    pub async fn load_cached_subtitle(&self, id: i64) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        let adopted = self.api.get_cached_subtitle_content(id).await?;
        if adopted.content.trim().is_empty() {
            return Err("缓存字幕内容为空".to_string());
        }
        let path = save_subtitle_to_temp(&adopted.subtitle_name, &adopted.ext, &adopted.content)?;
        ipc.add_external_subtitle(&path.to_string_lossy()).await?;
        if adopted.offset_sec.abs() >= 0.05 {
            let _ = ipc.set_sub_delay(adopted.offset_sec).await;
        }
        let _ = ipc.show_osd_text(&format!("已挂载缓存字幕: {}", adopted.subtitle_name), 2200).await;
        Ok(())
    }

    pub async fn load_local_subtitle_text(&self, file_name: String, content: String) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        let ext = file_name
            .rsplit('.')
            .next()
            .unwrap_or("srt");
        let path = save_subtitle_to_temp(&file_name, ext, &content)?;
        ipc.add_external_subtitle(&path.to_string_lossy()).await?;
        let _ = ipc.show_osd_text(&format!("已加载本地字幕: {file_name}"), 2200).await;
        Ok(())
    }

    pub async fn set_sub_delay(&self, sec: f64) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        ipc.set_sub_delay(sec).await
    }

    pub async fn set_sub_scale(&self, scale: f64) -> Result<(), String> {
        let (ipc, _state_arc) = self.require_active_ipc().await?;
        let clamped = scale.clamp(0.5, 2.5);
        ipc.set_sub_scale(clamped).await?;
        let _ = self.prefs.update(|p| {
            p.subtitle_scale = clamped;
        });
        Ok(())
    }

    async fn require_active_ipc(&self) -> Result<(Arc<MpvIpcClient>, Arc<RwLock<PlaybackState>>), String> {
        let guard = self.active.lock().await;
        let Some(sess) = guard.as_ref() else {
            return Err("当前没有正在播放的视频".to_string());
        };
        Ok((sess.ipc.clone(), sess.state.clone()))
    }

    pub async fn get_state(&self) -> PlaybackState {
        let guard = self.active.lock().await;
        if let Some(sess) = guard.as_ref() {
            let mut st = sess.state.read().await.clone();
            st.proxy_speed_bps = self.local_proxy.current_speed_bps();
            st
        } else {
            PlaybackState::default()
        }
    }

    pub async fn apply_color_tone_mode(
        &self,
        mode: ColorToneMode,
        dv_policy: DolbyVisionPolicy,
    ) -> Result<(), String> {
        let ipc = {
            let guard = self.active.lock().await;
            guard.as_ref().map(|s| s.ipc.clone())
        };
        let Some(ipc) = ipc else {
            return Ok(());
        };
        let (tm, hint, label) = match mode {
            ColorToneMode::Bright => {
                let h = if dv_policy == DolbyVisionPolicy::Passthrough {
                    "yes"
                } else {
                    "no"
                };
                ("spline", h, "色彩映射: 明亮模式 (Spline)")
            }
            ColorToneMode::Cinema => {
                let h = if dv_policy == DolbyVisionPolicy::ForceToneMap {
                    "no"
                } else {
                    "yes"
                };
                ("bt.2446a", h, "色彩映射: 影院模式 (BT.2446a)")
            }
        };
        let _ = ipc.set_string_property("tone-mapping", tm).await;
        let _ = ipc.set_string_property("target-colorspace-hint", hint).await;
        let _ = ipc.show_osd_text(label, 2000).await;
        Ok(())
    }

    pub async fn close(&self) -> Result<(), String> {
        let session_opt = {
            let mut guard = self.active.lock().await;
            guard.take()
        };
        let Some(sess) = session_opt else {
            return Ok(());
        };
        sess.closed_by_us.store(true, Ordering::SeqCst);
        for task in sess.bg_tasks {
            task.abort();
        }
        abort_session_switch_tasks(&sess.switch_ctx).await;
        if let Some(rs) = sess.room_sync {
            rs.stop().await;
        }
        let st = sess.state.read().await.clone();
        let _ = self.prefs.update(|p| {
            p.volume = st.volume;
        });
        let cur_share_fid = st
            .episodes
            .get(st.current_index)
            .and_then(|e| e.share_fid.clone())
            .unwrap_or_default();
        let _ = self
            .api
            .report_history(
                &HistoryReportRequest {
                    media_key: sess.args.media_key.clone(),
                    title: sess.args.title.clone(),
                    quark_fid: st.current_fid.clone(),
                    episode_name: st.episode_name.clone(),
                    position_sec: st.position_sec,
                    duration_sec: st.duration_sec,
                    poster_path: sess.args.poster_path.clone().unwrap_or_default(),
                    share_url: sess.args.share_url.clone().unwrap_or_default(),
                    share_pwd: sess.args.share_pwd.clone().unwrap_or_default(),
                    share_fid: cur_share_fid,
                },
                Some(&sess.args.server_origin),
                sess.args.auth_token.as_deref(),
            )
            .await;

        let _ = sess.ipc.quit().await;
        SubtitleSearchWindow::close_if_open(&sess.app);
        let sid = sess.stream_id.lock().await.clone();
        self.local_proxy.unregister_stream(&sid);
        let _ = sess.source_302_url;
        Ok(())
    }
}

async fn resolve_play_info_target(
    info: PlayInfoResponse,
    redirect_resolver: &StreamRedirectResolver,
) -> Result<(String, u64, HashMap<String, String>, Vec<QualityOption>, String, String), String> {
    let mut qualities = Vec::new();
    let orig = info
        .original
        .ok_or_else(|| "服务端未返回原画流信息".to_string())?;
    let orig_url_for_list = if !orig.stream_302_url.trim().is_empty() {
        orig.stream_302_url.clone()
    } else {
        orig.direct_url.clone()
    };
    qualities.push(QualityOption {
        id: "original".to_string(),
        label: "4K 原画".to_string(),
        url: orig_url_for_list,
        is_original: true,
    });
    for tc in info.transcodes {
        let url = pick_transcode_quality_url(&tc.stream_302_url, &tc.m3u8_url);
        if url.is_empty() {
            continue;
        }
        let label = if tc.label.trim().is_empty() {
            tc.resolution.clone()
        } else {
            tc.label.clone()
        };
        qualities.push(QualityOption {
            id: tc.resolution,
            label,
            url,
            is_original: false,
        });
    }

    if !orig.direct_url.trim().is_empty() {
        return Ok((
            orig.direct_url,
            info.file_size.max(0) as u64,
            orig.direct_headers,
            qualities,
            info.file_name,
            info.file_id,
        ));
    }
    if !orig.stream_302_url.trim().is_empty() {
        let resolved = redirect_resolver
            .resolve(&orig.stream_302_url, &orig.direct_headers)
            .await?;
        let len = if resolved.content_length > 0 {
            resolved.content_length
        } else {
            info.file_size.max(0) as u64
        };
        return Ok((
            resolved.final_url,
            len,
            orig.direct_headers,
            qualities,
            info.file_name,
            info.file_id,
        ));
    }
    Err("服务端未返回原画 302 直链".to_string())
}

fn is_redundant_preview_fid(mode: &str, ep: &PlayerEpisodeArg) -> bool {
    let fid = ep.fid.trim();
    if fid.is_empty() {
        return true;
    }
    if mode.eq_ignore_ascii_case("preview") {
        if let Some(sfid) = ep.share_fid.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
            return fid == sfid;
        }
    }
    false
}

/// Only prewarm episodes whose `fid` is already resolved on the server (library/room or an
/// already-transferred preview file). Un-transferred preview episodes require `switch_share_file`,
/// which mutates server-side `PrimaryFID` and triggers Quark temp transfer, so they must not be
/// speculatively invoked in the background.
fn is_episode_safe_to_prewarm(mode: &str, ep: &PlayerEpisodeArg) -> bool {
    !is_redundant_preview_fid(mode, ep)
}

async fn abort_session_switch_tasks(ctx: &EpisodeSwitchCtx) {
    if let Some(handle) = ctx.episode_switch_task.lock().await.take() {
        handle.abort();
    }
    if let Some(handle) = ctx.prewarm_task.lock().await.take() {
        handle.abort();
    }
}

async fn schedule_prewarm(ctx: &EpisodeSwitchCtx, current_index: usize, gen: u64) {
    let next_idx = current_index + 1;
    let next_ep = {
        let eps = ctx.episodes.read().await;
        eps.get(next_idx).cloned()
    };
    let Some(next_ep) = next_ep else {
        return;
    };
    if !is_episode_safe_to_prewarm(&ctx.args.mode, &next_ep) {
        return;
    }
    let next_fid = next_ep.fid.trim().to_string();
    let task_ctx = ctx.clone();

    let mut pw_guard = ctx.prewarm_task.lock().await;
    if let Some(prev) = pw_guard.take() {
        prev.abort();
    }
    if ctx.switch_gen.load(Ordering::Acquire) != gen {
        return;
    }
    let handle = tokio::spawn(async move {
        tokio::time::sleep(Duration::from_secs(PREWARM_DELAY_SECS)).await;
        if task_ctx.switch_gen.load(Ordering::Acquire) != gen {
            return;
        }
        if !task_ctx.state.read().await.active {
            return;
        }
        {
            let cache = task_ctx.prewarm_cache.lock().await;
            if let Some(hit) = cache.as_ref() {
                if hit.index == next_idx
                    && hit.fid == next_fid
                    && hit.resolved_at.elapsed() < Duration::from_secs(PREWARM_TTL_SECS)
                {
                    return;
                }
            }
        }
        let ep_id = next_ep.episode_id.or(next_ep.id);
        let Ok(info) = task_ctx
            .api
            .get_play_info(
                &next_fid,
                task_ctx.args.room_id.as_deref(),
                ep_id,
                Some(&task_ctx.args.server_origin),
                task_ctx.args.auth_token.as_deref(),
            )
            .await
        else {
            return;
        };
        if task_ctx.switch_gen.load(Ordering::Acquire) != gen {
            return;
        }
        let Ok((stream_url, content_length, headers, qualities, file_name, resolved_fid)) =
            resolve_play_info_target(info, &task_ctx.redirect_resolver).await
        else {
            return;
        };
        if task_ctx.switch_gen.load(Ordering::Acquire) != gen {
            return;
        }
        *task_ctx.prewarm_cache.lock().await = Some(PrewarmedEpisode {
            index: next_idx,
            fid: next_fid,
            stream_url,
            content_length,
            headers,
            qualities,
            file_name,
            resolved_fid,
            resolved_at: Instant::now(),
        });
        task_ctx.diag.info(
            "player",
            &format!("prewarmed next episode idx={next_idx} name={}", next_ep.name),
        );
    });
    *pw_guard = Some(handle);
}

async fn request_episode_switch(
    ctx: EpisodeSwitchCtx,
    index: usize,
) -> Result<oneshot::Receiver<Result<(), String>>, String> {
    let target_ep = {
        let eps = ctx.episodes.read().await;
        eps.get(index)
            .cloned()
            .ok_or_else(|| "选集索引越界".to_string())?
    };

    let (done_tx, done_rx) = oneshot::channel();

    let mut task_guard = ctx.episode_switch_task.lock().await;
    if let Some(prev) = task_guard.take() {
        prev.abort();
    }
    let gen = ctx.switch_gen.fetch_add(1, Ordering::AcqRel) + 1;
    if let Some(pw) = ctx.prewarm_task.lock().await.take() {
        pw.abort();
    }

    // Immediately reflect target index & episode name so 1s mc-sync and rapid clicks stay consistent.
    {
        let mut st = ctx.state.write().await;
        st.current_index = index;
        st.episode_name = target_ep.name.clone();
        st.position_sec = 0.0;
    }

    let task_ctx = ctx.clone();
    let handle = tokio::spawn(async move {
        if task_ctx.switch_gen.load(Ordering::Acquire) != gen {
            let _ = done_tx.send(Ok(()));
            return;
        }
        let res = perform_episode_switch(&task_ctx, index, gen).await;
        if task_ctx.switch_gen.load(Ordering::Acquire) != gen {
            let _ = done_tx.send(Ok(()));
            return;
        }
        match res {
            Ok(()) => {
                schedule_prewarm(&task_ctx, index, gen).await;
                let _ = done_tx.send(Ok(()));
            }
            Err(err) => {
                task_ctx
                    .diag
                    .error("player", &format!("switch_episode failed: {err}"));
                let settled = task_ctx.settled_episode.lock().await.clone();
                {
                    let mut st = task_ctx.state.write().await;
                    st.current_index = settled.index;
                    st.current_fid = settled.fid;
                    st.episode_name = settled.episode_name.clone();
                    st.file_name = settled.file_name;
                }
                let rollback_payload = serde_json::json!({
                    "episodeName": settled.episode_name,
                    "currentIndex": settled.index,
                    "loading": false,
                    "resetPosPending": false,
                    "toast": format!("切集失败: {err}"),
                })
                .to_string();
                let _ = task_ctx
                    .ipc
                    .send_script_message("mc-sync", &rollback_payload)
                    .await;
                let _ = done_tx.send(Err(err));
            }
        }
    });
    *task_guard = Some(handle);
    Ok(done_rx)
}

async fn perform_episode_switch(
    ctx: &EpisodeSwitchCtx,
    index: usize,
    gen: u64,
) -> Result<(), String> {
    let ep = {
        let eps = ctx.episodes.read().await;
        eps.get(index)
            .cloned()
            .ok_or_else(|| "选集索引越界".to_string())?
    };

    let cached_hit = {
        let mut cache_guard = ctx.prewarm_cache.lock().await;
        if let Some(entry) = cache_guard.as_ref() {
            if entry.index == index
                && !ep.fid.trim().is_empty()
                && entry.fid == ep.fid.trim()
                && entry.resolved_at.elapsed() < Duration::from_secs(PREWARM_TTL_SECS)
            {
                cache_guard.take()
            } else {
                None
            }
        } else {
            None
        }
    };

    let (stream_url, resolved_len, headers, qualities, file_name, resolved_fid) =
        if let Some(hit) = cached_hit {
            ctx.diag.info(
                "player",
                &format!("using prewarmed target for episode idx={index}"),
            );
            (
                hit.stream_url,
                hit.content_length,
                hit.headers,
                hit.qualities,
                hit.file_name,
                hit.resolved_fid,
            )
        } else {
            let ep_id = ep.episode_id.or(ep.id);
            let mut resolved_info: Option<PlayInfoResponse> = None;

            if !is_redundant_preview_fid(&ctx.args.mode, &ep) {
                match ctx
                    .api
                    .get_play_info(
                        &ep.fid,
                        ctx.args.room_id.as_deref(),
                        ep_id,
                        Some(&ctx.args.server_origin),
                        ctx.args.auth_token.as_deref(),
                    )
                    .await
                {
                    Ok(info) => resolved_info = Some(info),
                    Err(err) => {
                        ctx.diag.warn(
                            "player",
                            &format!("direct get_play_info failed for fid={}: {err}", ep.fid),
                        );
                    }
                }
            }

            if ctx.switch_gen.load(Ordering::Acquire) != gen {
                return Ok(());
            }

            if resolved_info.is_none() {
                let mut share_fid = ep.share_fid.as_deref().unwrap_or("").trim().to_string();
                if share_fid.is_empty() && ctx.args.mode.eq_ignore_ascii_case("preview") {
                    let fallback_fid = ep.fid.trim();
                    if !fallback_fid.is_empty() {
                        share_fid = fallback_fid.to_string();
                        ctx.diag.info(
                            "player",
                            &format!("preview fallback: treating fid={} as share_fid", share_fid),
                        );
                    }
                }
                if share_fid.is_empty() {
                    return Err("该集缺少可用播放文件标识".to_string());
                }
                let cur_sess_id = ctx.session_id.read().await.clone().unwrap_or_default();
                let switch_res = if !cur_sess_id.is_empty() {
                    Some(
                        ctx.api
                            .switch_share_file(
                                &cur_sess_id,
                                &share_fid,
                                ep.file_name.as_deref().unwrap_or(&ep.name),
                                Some(&ctx.args.server_origin),
                                ctx.args.auth_token.as_deref(),
                            )
                            .await,
                    )
                } else {
                    None
                };
                if ctx.switch_gen.load(Ordering::Acquire) != gen {
                    return Ok(());
                }
                let (info, next_sid) = match switch_res {
                    Some(Ok(ok)) => ok,
                    fallback_reason => {
                        if let Some(surl) =
                            ctx.args.share_url.as_deref().filter(|s| !s.trim().is_empty())
                        {
                            if let Some(Err(err)) = &fallback_reason {
                                ctx.diag.warn(
                                    "player",
                                    &format!(
                                        "switch_share_file failed ({err}), falling back to prepare_preview"
                                    ),
                                );
                            }
                            ctx.api
                                .prepare_preview(
                                    surl,
                                    ctx.args.share_pwd.as_deref().unwrap_or(""),
                                    &[share_fid],
                                    &ctx.args.title,
                                    Some(&ctx.args.server_origin),
                                    ctx.args.auth_token.as_deref(),
                                )
                                .await?
                        } else if let Some(Err(err)) = fallback_reason {
                            return Err(err);
                        } else {
                            return Err("临时预览会话已过期，请从列表重新打开".to_string());
                        }
                    }
                };
                if let Some(ns) = next_sid {
                    *ctx.session_id.write().await = Some(ns);
                }
                resolved_info = Some(info);
            }

            if ctx.switch_gen.load(Ordering::Acquire) != gen {
                return Ok(());
            }

            let info = resolved_info.ok_or_else(|| "无法解析目标剧集播放信息".to_string())?;
            resolve_play_info_target(info, &ctx.redirect_resolver).await?
        };

    if ctx.switch_gen.load(Ordering::Acquire) != gen {
        return Ok(());
    }

    let final_fid = if !resolved_fid.trim().is_empty() {
        resolved_fid
    } else {
        ep.fid.clone()
    };
    if !final_fid.is_empty() {
        let mut eps = ctx.episodes.write().await;
        if let Some(target_ep) = eps.get_mut(index) {
            target_ep.fid = final_fid.clone();
        }
    }

    let snap = ctx.prefs.snapshot();
    let threads = snap.proxy_threads;
    let headers_for_orig = headers.clone();
    let (
        direct_mpv_url,
        proxy_target_url,
        proxy_content_len,
        proxy_headers,
        chosen_quality_id,
        chosen_is_original,
    ) = select_preferred_stream_target(
        &snap.default_quality,
        stream_url,
        resolved_len,
        headers,
        &qualities,
        &ctx.redirect_resolver,
    )
    .await;
    let refresh_cb = if chosen_is_original && !final_fid.is_empty() {
        Some(build_original_refresh_cb(
            ctx.api.clone(),
            ctx.redirect_resolver.clone(),
            ctx.diag.clone(),
            final_fid.clone(),
            ctx.args.room_id.clone(),
            ep.episode_id.or(ep.id),
            ctx.args.server_origin.clone(),
            ctx.args.auth_token.clone(),
        ))
    } else {
        None
    };
    let (new_stream_id, proxy_url) = ctx.local_proxy.register_stream(ProxyTarget {
        target_url: proxy_target_url,
        content_length: proxy_content_len,
        headers: proxy_headers,
        threads,
        refresh_cb,
    });
    let target_mpv_url = if direct_mpv_url.is_empty() {
        proxy_url
    } else {
        direct_mpv_url
    };

    if ctx.switch_gen.load(Ordering::Acquire) != gen {
        ctx.local_proxy.unregister_stream(&new_stream_id);
        return Ok(());
    }

    if let Err(err) = ctx.ipc.load_file(&target_mpv_url, None).await {
        ctx.local_proxy.unregister_stream(&new_stream_id);
        return Err(err);
    }

    let old_stream_id = {
        let mut guard = ctx.stream_id.lock().await;
        let old = guard.clone();
        *guard = new_stream_id;
        old
    };
    if !old_stream_id.is_empty() {
        ctx.local_proxy.unregister_stream(&old_stream_id);
    }

    if ctx.switch_gen.load(Ordering::Acquire) != gen {
        return Ok(());
    }

    *ctx.original_headers.write().await = headers_for_orig;
    let updated_eps = ctx.episodes.read().await.clone();
    let effective_file_name = if !file_name.trim().is_empty() {
        file_name.clone()
    } else {
        ep.file_name.clone().unwrap_or_else(|| ep.name.clone())
    };
    *ctx.settled_episode.lock().await = SettledEpisode {
        index,
        fid: final_fid.clone(),
        episode_name: ep.name.clone(),
        file_name: effective_file_name.clone(),
    };
    let switched_ep_id = ep.episode_id.or(ep.id).unwrap_or(0);
    let current_speed_for_room = {
        let mut st = ctx.state.write().await;
        st.current_index = index;
        if switched_ep_id > 0 {
            st.episode_id = switched_ep_id;
        }
        if !final_fid.is_empty() {
            st.current_fid = final_fid;
        }
        st.episode_name = ep.name.clone();
        if !file_name.trim().is_empty() {
            st.file_name = file_name;
        }
        st.position_sec = 0.0;
        st.active_quality = chosen_quality_id.clone();
        st.qualities = qualities.clone();
        st.episodes = updated_eps.clone();
        st.speed
    };

    if switched_ep_id > 0 && !ctx.remote_switching.load(Ordering::Relaxed) {
        if let Some(rs) = ctx.room_sync.read().await.as_ref().cloned() {
            if rs.can_control() {
                rs.publish_local_state(true, 0.0, current_speed_for_room, switched_ep_id, "episode")
                    .await;
            }
        }
    }

    let sync_payload = serde_json::json!({
        "episodeName": ep.name,
        "currentIndex": index,
        "activeQuality": chosen_quality_id,
        "isOriginal": chosen_is_original,
        "episodes": updated_eps,
        "qualities": qualities,
        "onlineSubs": [],
        "cachedSubs": [],
        "onlineSearchDone": false,
        "onlineSearchError": "",
        "toast": format!("已切换: {}", ep.name),
    })
    .to_string();
    let _ = ctx.ipc.send_script_message("mc-sync", &sync_payload).await;

    // Async refresh cached subtitle recommendations for the newly switched episode
    let api_sub = ctx.api.clone();
    let ipc_sub = ctx.ipc.clone();
    let gen_sub = ctx.switch_gen.clone();
    let title_sub = ctx.args.title.clone();
    let file_sub = effective_file_name;
    tokio::spawn(async move {
        if let Ok(recs) = api_sub.list_cached_subtitles(&title_sub, &file_sub).await {
            if gen_sub.load(Ordering::Acquire) == gen {
                let payload = serde_json::json!({ "cachedSubs": recs }).to_string();
                let _ = ipc_sub.send_script_message("mc-sync", &payload).await;
            }
        }
    });
    Ok(())
}

/// 转码画质 URL：优先 0 NAS 带宽 302 直连 CDN，否则回退 m3u8_url。
fn pick_transcode_quality_url(stream_302_url: &str, m3u8_url: &str) -> String {
    let direct = stream_302_url.trim();
    if !direct.is_empty() {
        direct.to_string()
    } else {
        m3u8_url.trim().to_string()
    }
}

/// 判断 URL 是否为 HLS / 转码流入口（不区分大小写）。
fn is_hls_url(url: &str) -> bool {
    let lower = url.to_ascii_lowercase();
    lower.contains(".m3u8") || lower.contains("/stream/m3u8/") || lower.contains("mode=transcode")
}

/// 判断 Content-Type 是否为 HLS（不区分大小写）。
fn is_hls_content_type(ct: &str) -> bool {
    let lower = ct.to_ascii_lowercase();
    lower.contains("mpegurl") || lower.contains("m3u8")
}

#[allow(clippy::too_many_arguments)]
async fn apply_quality_switch(
    quality_id: &str,
    quality_url: &str,
    ipc: &Arc<MpvIpcClient>,
    state: &Arc<RwLock<PlaybackState>>,
    redirect_resolver: &Arc<StreamRedirectResolver>,
    local_proxy: &Arc<LocalMultiThreadProxy>,
    stream_id: &Arc<Mutex<String>>,
    original_headers: &Arc<RwLock<HashMap<String, String>>>,
    prefs: &Arc<PrefsStore>,
    diag: &Arc<DiagnosticLog>,
) -> Result<(), String> {
    let quality_url = quality_url.trim();
    if quality_url.is_empty() {
        return Err("画质地址为空".to_string());
    }

    let cur_pos = state.read().await.position_sec;
    let is_orig = quality_id.eq_ignore_ascii_case("original");

    if is_orig {
        let cur_sid = stream_id.lock().await.clone();
        let hdrs = original_headers.read().await.clone();
        let r = redirect_resolver.resolve(quality_url, &hdrs).await?;
        local_proxy.update_stream(
            &cur_sid,
            ProxyTarget {
                target_url: r.final_url,
                content_length: r.content_length,
                headers: hdrs,
                threads: prefs.snapshot().proxy_threads,
                refresh_cb: None,
            },
        );
        let purl = format!("http://127.0.0.1:{}/stream/{cur_sid}", local_proxy.port());
        ipc.load_file(&purl, Some(cur_pos)).await?;
    } else {
        // 转码流严禁携带原画 PC Cookie / Referer，且 HLS 清单禁止进入 LocalMultiThreadProxy。
        let lower = quality_url.to_ascii_lowercase();
        if lower.contains(".m3u8") || lower.contains("/stream/m3u8/") {
            local_proxy.reset_speed();
            ipc.load_file(quality_url, Some(cur_pos)).await?;
        } else {
            let empty_hdrs = HashMap::new();
            let r = redirect_resolver.resolve(quality_url, &empty_hdrs).await?;
            if is_hls_url(&r.final_url) || is_hls_content_type(&r.content_type) {
                local_proxy.reset_speed();
                ipc.load_file(&r.final_url, Some(cur_pos)).await?;
            } else {
                let cur_sid = stream_id.lock().await.clone();
                local_proxy.update_stream(
                    &cur_sid,
                    ProxyTarget {
                        target_url: r.final_url,
                        content_length: r.content_length,
                        headers: empty_hdrs,
                        threads: prefs.snapshot().proxy_threads,
                        refresh_cb: None,
                    },
                );
                let purl = format!("http://127.0.0.1:{}/stream/{cur_sid}", local_proxy.port());
                ipc.load_file(&purl, Some(cur_pos)).await?;
            }
        }
    }

    state.write().await.active_quality = quality_id.to_string();
    let payload = serde_json::json!({
        "activeQuality": quality_id,
        "isOriginal": is_orig,
    })
    .to_string();
    let _ = ipc.send_script_message("mc-sync", &payload).await;
    diag.info("player", &format!("quality switched to {quality_id}"));
    Ok(())
}

fn parse_track_list(val: &Value) -> (Vec<TrackInfo>, Vec<TrackInfo>) {
    let mut audio = Vec::new();
    let mut subs = Vec::new();
    let Some(arr) = val.as_array() else {
        return (audio, subs);
    };
    for item in arr {
        let kind = item
            .get("type")
            .and_then(|v| v.as_str())
            .unwrap_or_default();
        let info = TrackInfo {
            id: item.get("id").and_then(|v| v.as_i64()).unwrap_or(0),
            kind: kind.to_string(),
            title: item
                .get("title")
                .and_then(|v| v.as_str())
                .unwrap_or_default()
                .to_string(),
            lang: item
                .get("lang")
                .and_then(|v| v.as_str())
                .unwrap_or_default()
                .to_string(),
            codec: item
                .get("codec")
                .and_then(|v| v.as_str())
                .unwrap_or_default()
                .to_string(),
            selected: item
                .get("selected")
                .and_then(|v| v.as_bool())
                .unwrap_or(false),
        };
        if kind == "audio" {
            audio.push(info);
        } else if kind == "sub" {
            subs.push(info);
        }
    }
    (audio, subs)
}

async fn resolve_original_play_target_with(
    api: &MoonCastApiClient,
    redirect_resolver: &StreamRedirectResolver,
    fid: &str,
    room_id: Option<&str>,
    episode_id: Option<i64>,
    server_origin: &str,
    auth_token: Option<&str>,
) -> Result<(String, String, u64, HashMap<String, String>, Vec<QualityOption>, String), String> {
    let info: PlayInfoResponse = api
        .get_play_info(fid, room_id, episode_id, Some(server_origin), auth_token)
        .await?;

    let mut qualities = Vec::new();
    let orig = info
        .original
        .ok_or_else(|| "服务端未返回原画流信息".to_string())?;

    let orig_entry_url = if !orig.stream_302_url.trim().is_empty() {
        orig.stream_302_url.clone()
    } else {
        orig.direct_url.clone()
    };
    qualities.push(QualityOption {
        id: "original".to_string(),
        label: "4K 原画".to_string(),
        url: orig_entry_url,
        is_original: true,
    });

    for tc in &info.transcodes {
        let url = pick_transcode_quality_url(&tc.stream_302_url, &tc.m3u8_url);
        if url.is_empty() {
            continue;
        }
        let label = if !tc.label.trim().is_empty() {
            tc.label.clone()
        } else if !tc.resolution.trim().is_empty() {
            tc.resolution.clone()
        } else {
            "转码".to_string()
        };
        qualities.push(QualityOption {
            id: tc.resolution.clone(),
            label,
            url,
            is_original: false,
        });
    }

    // Strictly prefer direct_url or stream_302_url; NEVER fall back to NAS /api/v1/stream/original
    if !orig.direct_url.trim().is_empty() {
        return Ok((
            orig.direct_url,
            orig.stream_302_url,
            info.file_size.max(0) as u64,
            orig.direct_headers,
            qualities,
            info.file_name,
        ));
    }
    if !orig.stream_302_url.trim().is_empty() {
        let resolved = redirect_resolver
            .resolve(&orig.stream_302_url, &orig.direct_headers)
            .await?;
        let len = if resolved.content_length > 0 {
            resolved.content_length
        } else {
            info.file_size.max(0) as u64
        };
        return Ok((
            resolved.final_url,
            orig.stream_302_url,
            len,
            orig.direct_headers,
            qualities,
            info.file_name,
        ));
    }

    Err("服务端未返回原画 302 直链（已禁止回退飞牛 NAS 转发）".to_string())
}

#[allow(clippy::too_many_arguments)]
fn build_original_refresh_cb(
    api: Arc<MoonCastApiClient>,
    redirect_resolver: Arc<StreamRedirectResolver>,
    diag: Arc<DiagnosticLog>,
    fid: String,
    room_id: Option<String>,
    episode_id: Option<i64>,
    server_origin: String,
    auth_token: Option<String>,
) -> RefreshTargetFn {
    Arc::new(move || {
        let api = api.clone();
        let redirect_resolver = redirect_resolver.clone();
        let diag = diag.clone();
        let fid = fid.clone();
        let room_id = room_id.clone();
        let server_origin = server_origin.clone();
        let auth_token = auth_token.clone();
        Box::pin(async move {
            diag.warn(
                "proxy",
                &format!("upstream 401/403 -> refreshing play target for fid={fid}"),
            );
            let (new_url, _s302, _len, new_headers, _qualities, _fname) =
                resolve_original_play_target_with(
                    &api,
                    &redirect_resolver,
                    &fid,
                    room_id.as_deref(),
                    episode_id,
                    &server_origin,
                    auth_token.as_deref(),
                )
                .await?;
            Ok((new_url, new_headers))
        })
    })
}

async fn select_preferred_stream_target(
    default_quality: &str,
    orig_stream_url: String,
    orig_len: u64,
    orig_headers: HashMap<String, String>,
    qualities: &[QualityOption],
    redirect_resolver: &StreamRedirectResolver,
) -> (String, String, u64, HashMap<String, String>, String, bool) {
    let dq = default_quality.trim().to_ascii_lowercase();
    if dq == "4k" || dq == "1080p" {
        let needle = if dq == "4k" { "4k" } else { "1080" };
        if let Some(q) = qualities.iter().find(|q| {
            !q.is_original
                && !q.url.trim().is_empty()
                && (q.id.to_ascii_lowercase().contains(needle)
                    || q.label.to_ascii_lowercase().contains(needle))
        }) {
            let qurl = q.url.trim();
            if is_hls_url(qurl) {
                return (
                    qurl.to_string(),
                    orig_stream_url,
                    orig_len,
                    orig_headers,
                    q.id.clone(),
                    false,
                );
            }
            let empty_hdrs = HashMap::new();
            if let Ok(r) = redirect_resolver.resolve(qurl, &empty_hdrs).await {
                if is_hls_url(&r.final_url) || is_hls_content_type(&r.content_type) {
                    return (
                        r.final_url,
                        orig_stream_url,
                        orig_len,
                        orig_headers,
                        q.id.clone(),
                        false,
                    );
                }
                return (
                    String::new(),
                    r.final_url,
                    r.content_length,
                    empty_hdrs,
                    q.id.clone(),
                    false,
                );
            }
        }
    }
    (
        String::new(),
        orig_stream_url,
        orig_len,
        orig_headers,
        "original".to_string(),
        true,
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn mk_ep(fid: &str, share_fid: Option<&str>) -> PlayerEpisodeArg {
        PlayerEpisodeArg {
            fid: fid.to_string(),
            share_fid: share_fid.map(str::to_string),
            name: "第 1 集".to_string(),
            file_name: None,
            size: None,
            episode_id: None,
            id: None,
        }
    }

    #[test]
    fn prewarm_skips_untransferred_preview_episodes_to_avoid_server_mutation() {
        assert!(!is_episode_safe_to_prewarm("preview", &mk_ep("", Some("sf1"))));
        assert!(!is_episode_safe_to_prewarm("preview", &mk_ep("sf1", Some("sf1"))));
        assert!(is_episode_safe_to_prewarm("preview", &mk_ep("saved_fid_1", Some("sf1"))));
        assert!(is_episode_safe_to_prewarm("library", &mk_ep("lib_fid_1", None)));
        assert!(is_episode_safe_to_prewarm("room", &mk_ep("room_fid_1", None)));
    }

    #[test]
    fn pick_transcode_prefers_stream_302_url_over_m3u8_url() {
        assert_eq!(
            pick_transcode_quality_url("https://cdn.example/media.m3u8", "https://nas/tc.m3u8"),
            "https://cdn.example/media.m3u8"
        );
        assert_eq!(
            pick_transcode_quality_url("", "https://nas/tc.m3u8"),
            "https://nas/tc.m3u8"
        );
        assert_eq!(
            pick_transcode_quality_url("  ", "https://fallback.m3u8"),
            "https://fallback.m3u8"
        );
    }

    #[test]
    fn is_hls_url_positive_and_negative_cases() {
        assert!(is_hls_url("https://cdn.example.com/video.m3u8"));
        assert!(is_hls_url("https://cdn.example.com/VIDEO.M3U8?token=1"));
        assert!(is_hls_url("https://api.example.com/api/v1/stream/m3u8/abc123"));
        assert!(is_hls_url("https://tv.example.com/api/v1/stream/302/abc?mode=transcode&fid=x"));
        assert!(is_hls_url("https://tv.example.com/play?MODE=TRANSCODE"));

        assert!(!is_hls_url("https://cdn.example.com/video.mp4"));
        assert!(!is_hls_url("https://cdn.example.com/video.mkv"));
        assert!(!is_hls_url("https://cdn.example.com/play?mode=original"));
        assert!(!is_hls_url(""));
    }

    #[test]
    fn is_hls_content_type_positive_and_negative_cases() {
        assert!(is_hls_content_type("application/vnd.apple.mpegurl"));
        assert!(is_hls_content_type("APPLICATION/X-MPEGURL"));
        assert!(is_hls_content_type("application/m3u8"));

        assert!(!is_hls_content_type("video/mp4"));
        assert!(!is_hls_content_type("application/octet-stream"));
        assert!(!is_hls_content_type(""));
    }
}
