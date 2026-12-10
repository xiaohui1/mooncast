use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use futures_util::{SinkExt, StreamExt};
use serde_json::{json, Value};
use tokio::sync::{mpsc, RwLock};
use tokio_tungstenite::connect_async;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::Message;

use crate::config::PrefsStore;
use crate::debug::DiagnosticLog;
use crate::network::api_client::encode_uri_component;
use crate::player::models::PlaybackState;
use crate::player::mpv_ipc::{MpvEvent, MpvIpcClient};

pub struct RoomSyncOptions {
    pub room_id: String,
    pub is_host: bool,
    pub allow_member_control: bool,
    pub current_user_id: i64,
    pub switch_tx: Option<mpsc::UnboundedSender<i64>>,
}

pub struct RoomSyncManager {
    stopped: Arc<AtomicBool>,
    applying_remote: Arc<AtomicBool>,
    catching_up: Arc<AtomicBool>,
    is_host: Arc<AtomicBool>,
    allow_member_control: Arc<AtomicBool>,
    current_user_id: i64,
    clock_offset_ms: Arc<AtomicI64>,
    last_remote_episode_id: Arc<AtomicI64>,
    out_tx: mpsc::Sender<String>,
    diag: Arc<DiagnosticLog>,
}

impl RoomSyncManager {
    pub async fn start(
        prefs: Arc<PrefsStore>,
        diag: Arc<DiagnosticLog>,
        opts: RoomSyncOptions,
        ipc: Arc<MpvIpcClient>,
        state: Arc<RwLock<PlaybackState>>,
    ) -> Arc<Self> {
        let stopped = Arc::new(AtomicBool::new(false));
        let applying_remote = Arc::new(AtomicBool::new(false));
        let catching_up = Arc::new(AtomicBool::new(false));
        let is_host = Arc::new(AtomicBool::new(opts.is_host));
        let allow_member_control = Arc::new(AtomicBool::new(opts.allow_member_control));
        let clock_offset_ms = Arc::new(AtomicI64::new(0));
        let last_remote_episode_id = Arc::new(AtomicI64::new(0));
        let (out_tx, mut out_rx) = mpsc::channel::<String>(64);
        let room_id = opts.room_id;

        let mgr = Arc::new(Self {
            stopped: stopped.clone(),
            applying_remote: applying_remote.clone(),
            catching_up: catching_up.clone(),
            is_host: is_host.clone(),
            allow_member_control: allow_member_control.clone(),
            current_user_id: opts.current_user_id,
            clock_offset_ms: clock_offset_ms.clone(),
            last_remote_episode_id: last_remote_episode_id.clone(),
            out_tx: out_tx.clone(),
            diag: diag.clone(),
        });

        let mgr_ws = mgr.clone();
        let ipc_ws = ipc.clone();
        let state_ws = state.clone();
        let switch_tx_ws = opts.switch_tx;
        let room_id_ws = room_id.clone();

        tokio::spawn(async move {
            let mut attempt = 0u32;
            while !mgr_ws.stopped.load(Ordering::Relaxed) {
                let snap = prefs.snapshot();
                let http_base = if !snap.active_base_url.is_empty() {
                    snap.active_base_url
                } else {
                    snap.manual_base_url
                };
                if http_base.is_empty() || room_id_ws.is_empty() {
                    break;
                }
                let ws_base = if let Some(rest) = http_base.strip_prefix("https://") {
                    format!("wss://{rest}")
                } else if let Some(rest) = http_base.strip_prefix("http://") {
                    format!("ws://{rest}")
                } else {
                    format!("ws://{http_base}")
                };
                let url = format!(
                    "{}/api/v1/rooms/{}/ws",
                    ws_base.trim_end_matches('/'),
                    encode_uri_component(&room_id_ws)
                );

                let mut req = match url.into_client_request() {
                    Ok(r) => r,
                    Err(e) => {
                        mgr_ws
                            .diag
                            .warn("room", &format!("invalid room ws url: {e}"));
                        break;
                    }
                };
                if !snap.auth_token.is_empty() {
                    if let Ok(val) = format!("Bearer {}", snap.auth_token).parse() {
                        req.headers_mut().insert("Authorization", val);
                    }
                }
                if !snap.cookie_header.is_empty() {
                    if let Ok(val) = snap.cookie_header.parse() {
                        req.headers_mut().insert("Cookie", val);
                    }
                }

                match connect_async(req).await {
                    Ok((ws_stream, _)) => {
                        attempt = 0;
                        mgr_ws
                            .diag
                            .info("room", &format!("connected to room {room_id_ws}"));
                        let (mut ws_sink, mut ws_source) = ws_stream.split();

                        // Send initial sync_ping immediately for clock offset calibration
                        let init_ping = json!({
                            "type": "sync_ping",
                            "client_ts_ms": now_ms()
                        })
                        .to_string();
                        let _ = ws_sink.send(Message::Text(init_ping)).await;

                        let mut ping_interval = tokio::time::interval(Duration::from_secs(25));
                        ping_interval.tick().await;

                        loop {
                            if mgr_ws.stopped.load(Ordering::Relaxed) {
                                let _ = ws_sink.close().await;
                                return;
                            }
                            tokio::select! {
                                _ = ping_interval.tick() => {
                                    let ping = json!({
                                        "type": "sync_ping",
                                        "client_ts_ms": now_ms()
                                    }).to_string();
                                    if ws_sink.send(Message::Text(ping)).await.is_err() {
                                        break;
                                    }
                                }
                                Some(outbound) = out_rx.recv() => {
                                    if ws_sink.send(Message::Text(outbound)).await.is_err() {
                                        break;
                                    }
                                }
                                msg_opt = ws_source.next() => {
                                    match msg_opt {
                                        Some(Ok(Message::Text(txt))) => {
                                            mgr_ws.handle_message(&txt, &ipc_ws, &state_ws, switch_tx_ws.as_ref()).await;
                                        }
                                        Some(Ok(Message::Close(_))) | Some(Err(_)) | None => break,
                                        _ => {}
                                    }
                                }
                            }
                        }
                    }
                    Err(e) => {
                        mgr_ws
                            .diag
                            .warn("room", &format!("room ws connect failed: {e}"));
                    }
                }

                if mgr_ws.stopped.load(Ordering::Relaxed) {
                    break;
                }
                let backoff_sec = (1u64 << attempt.min(4)).min(30);
                attempt += 1;
                tokio::time::sleep(Duration::from_secs(backoff_sec)).await;
            }
        });

        // 1. Forward local pause / speed / seek changes to room when not applying remote state
        let mut ev_rx = ipc.subscribe_events();
        let mgr_ev = mgr.clone();
        let state_ev = state.clone();
        tokio::spawn(async move {
            let mut last_paused: Option<bool> = None;
            let mut last_speed: Option<f64> = None;
            let mut last_pos_sec: Option<f64> = None;
            let mut last_pos_ms: i64 = 0;
            let mut last_seek_report_ms: i64 = 0;

            while let Ok(ev) = ev_rx.recv().await {
                if mgr_ev.stopped.load(Ordering::Relaxed) {
                    break;
                }
                if mgr_ev.applying_remote.load(Ordering::Relaxed) {
                    // Keep tracking baselines so ending remote sync won't trigger a false seek
                    if let MpvEvent::PropertyChange { name, data } = ev {
                        if name == "time-pos" {
                            if let Some(p) = data.as_f64() {
                                last_pos_sec = Some(p);
                                last_pos_ms = now_ms();
                            }
                        } else if name == "pause" {
                            if let Some(paused) = data.as_bool() {
                                last_paused = Some(paused);
                            }
                        }
                    }
                    continue;
                }
                if let MpvEvent::PropertyChange { name, data } = ev {
                    match name.as_str() {
                        "pause" => {
                            if let Some(paused) = data.as_bool() {
                                if last_paused != Some(paused) {
                                    last_paused = Some(paused);
                                    if !mgr_ev.can_control() {
                                        continue;
                                    }
                                    let st = state_ev.read().await.clone();
                                    mgr_ev
                                        .publish_local_state(
                                            !paused,
                                            st.position_sec,
                                            st.speed,
                                            st.episode_id,
                                            if paused { "pause" } else { "play" },
                                        )
                                        .await;
                                }
                            }
                        }
                        "speed" => {
                            if mgr_ev.catching_up.load(Ordering::Relaxed) {
                                continue;
                            }
                            if let Some(sp) = data.as_f64() {
                                if last_speed.map(|s| (s - sp).abs() > 0.04).unwrap_or(false) {
                                    last_speed = Some(sp);
                                    if !mgr_ev.can_control() {
                                        continue;
                                    }
                                    let st = state_ev.read().await.clone();
                                    mgr_ev
                                        .publish_local_state(
                                            !st.paused,
                                            st.position_sec,
                                            sp,
                                            st.episode_id,
                                            "rate",
                                        )
                                        .await;
                                } else if last_speed.is_none() {
                                    last_speed = Some(sp);
                                }
                            }
                        }
                        "time-pos" => {
                            if let Some(pos) = data.as_f64() {
                                let now = now_ms();
                                if let Some(prev_pos) = last_pos_sec {
                                    let st = state_ev.read().await.clone();
                                    let dt = ((now - last_pos_ms).max(0) as f64) / 1000.0;
                                    let expected_step = if st.paused { 0.0 } else { dt * st.speed };
                                    let jump = (pos - prev_pos - expected_step).abs();
                                    if jump > 2.2 && now - last_seek_report_ms > 600 {
                                        last_seek_report_ms = now;
                                        if mgr_ev.can_control() && st.episode_id > 0 {
                                            mgr_ev
                                                .publish_local_state(
                                                    !st.paused,
                                                    pos,
                                                    st.speed,
                                                    st.episode_id,
                                                    "seek",
                                                )
                                                .await;
                                        }
                                    }
                                }
                                last_pos_sec = Some(pos);
                                last_pos_ms = now;
                            }
                        }
                        _ => {}
                    }
                }
            }
        });

        // 2. Host 8s heartbeat to keep members calibrated
        let mgr_hb = mgr.clone();
        let state_hb = state;
        tokio::spawn(async move {
            let mut hb_interval = tokio::time::interval(Duration::from_secs(8));
            hb_interval.tick().await;
            loop {
                hb_interval.tick().await;
                if mgr_hb.stopped.load(Ordering::Relaxed) {
                    break;
                }
                if !mgr_hb.is_host.load(Ordering::Relaxed) {
                    continue;
                }
                if mgr_hb.applying_remote.load(Ordering::Relaxed) {
                    continue;
                }
                let st = state_hb.read().await.clone();
                if st.active && !st.paused && st.episode_id > 0 {
                    mgr_hb
                        .publish_local_state(true, st.position_sec, st.speed, st.episode_id, "heartbeat")
                        .await;
                }
            }
        });

        mgr
    }

    pub fn can_control(&self) -> bool {
        self.is_host.load(Ordering::Relaxed) || self.allow_member_control.load(Ordering::Relaxed)
    }

    pub async fn stop(&self) {
        self.stopped.store(true, Ordering::Relaxed);
    }

    pub async fn publish_local_state(
        &self,
        playing: bool,
        position_sec: f64,
        playback_rate: f64,
        episode_id: i64,
        action: &str,
    ) {
        if self.applying_remote.load(Ordering::Relaxed) {
            return;
        }
        if episode_id <= 0 {
            return;
        }
        let msg = json!({
            "type": "ctrl_state",
            "action": action,
            "playing": playing,
            "position_sec": position_sec.max(0.0),
            "playback_rate": playback_rate.clamp(0.25, 4.0),
            "episode_id": episode_id,
            "client_ts_ms": now_ms(),
        })
        .to_string();
        let _ = self.out_tx.send(msg).await;
    }

    async fn handle_message(
        &self,
        text: &str,
        ipc: &Arc<MpvIpcClient>,
        state: &Arc<RwLock<PlaybackState>>,
        switch_tx: Option<&mpsc::UnboundedSender<i64>>,
    ) {
        let Ok(msg) = serde_json::from_str::<Value>(text) else {
            return;
        };
        let msg_type = msg.get("type").and_then(|v| v.as_str()).unwrap_or_default();
        match msg_type {
            "sync_pong" => {
                let client_ts = msg.get("client_ts_ms").and_then(|v| v.as_i64()).unwrap_or(0);
                let server_ts = msg
                    .get("server_time_ms")
                    .and_then(|v| v.as_i64())
                    .unwrap_or(0);
                if client_ts > 0 && server_ts > 0 {
                    let now = now_ms();
                    let rtt = (now - client_ts).max(0);
                    self.clock_offset_ms
                        .store(server_ts + rtt / 2 - now, Ordering::Relaxed);
                }
            }
            "welcome" | "state_sync" => {
                if msg_type == "welcome" {
                    if let Some(role) = msg.get("role").and_then(|v| v.as_str()) {
                        self.is_host.store(role == "host", Ordering::Relaxed);
                    }
                }
                let Some(st_obj) = msg.get("state") else {
                    return;
                };
                if let Some(allow) = st_obj.get("allow_member_control").and_then(|v| v.as_bool()) {
                    self.allow_member_control.store(allow, Ordering::Relaxed);
                }
                let action = msg.get("action").and_then(|v| v.as_str()).unwrap_or("");
                let updated_by = st_obj
                    .get("updated_by_user_id")
                    .and_then(|v| v.as_i64())
                    .unwrap_or(0);

                // Filter out own echo except initial welcome
                if msg_type != "welcome"
                    && self.current_user_id > 0
                    && updated_by == self.current_user_id
                {
                    return;
                }

                let remote_ep_id = st_obj.get("episode_id").and_then(|v| v.as_i64()).unwrap_or(0);
                let cur = state.read().await.clone();

                // Switch episode if remote episode differs from local episode
                if remote_ep_id > 0 && cur.episode_id > 0 && remote_ep_id != cur.episode_id {
                    let prev_remote = self.last_remote_episode_id.swap(remote_ep_id, Ordering::Relaxed);
                    if prev_remote != remote_ep_id {
                        if let Some(tx) = switch_tx {
                            let _ = tx.send(remote_ep_id);
                        }
                    }
                    return;
                }

                let playing = st_obj
                    .get("playing")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false);
                let base_pos = st_obj
                    .get("position_sec")
                    .and_then(|v| v.as_f64())
                    .unwrap_or(0.0);
                let rate = st_obj
                    .get("playback_rate")
                    .and_then(|v| v.as_f64())
                    .unwrap_or(1.0)
                    .clamp(0.25, 4.0);
                let server_ts = msg
                    .get("server_time_ms")
                    .and_then(|v| v.as_i64())
                    .unwrap_or_else(now_ms);
                let updated_at = st_obj
                    .get("updated_at_ms")
                    .and_then(|v| v.as_i64())
                    .unwrap_or(server_ts);

                let expected = if playing {
                    let elapsed = ((now_ms() + self.clock_offset_ms.load(Ordering::Relaxed)
                        - updated_at)
                        .max(0)) as f64
                        / 1000.0;
                    base_pos + elapsed * rate
                } else {
                    base_pos
                };

                self.applying_remote.store(true, Ordering::Relaxed);
                if cur.paused == playing {
                    let _ = ipc.set_pause(!playing).await;
                }

                let diff = expected - cur.position_sec;
                let abs_diff = diff.abs();
                let is_heartbeat = action == "heartbeat";

                if is_heartbeat {
                    if abs_diff >= 3.0 {
                        let _ = ipc.seek(expected.max(0.0)).await;
                    } else if abs_diff >= 0.8 && playing && !self.catching_up.load(Ordering::Relaxed) {
                        let nudge = if diff > 0.0 { 1.03 } else { 0.97 };
                        self.catching_up.store(true, Ordering::Relaxed);
                        let _ = ipc.set_speed((rate * nudge).clamp(0.5, 2.5)).await;
                        let ipc_restore = ipc.clone();
                        let catch_flag = self.catching_up.clone();
                        tokio::spawn(async move {
                            tokio::time::sleep(Duration::from_millis(3500)).await;
                            let _ = ipc_restore.set_speed(rate).await;
                            catch_flag.store(false, Ordering::Relaxed);
                        });
                    }
                } else {
                    if (cur.speed - rate).abs() > 0.04 {
                        let _ = ipc.set_speed(rate).await;
                    }
                    if abs_diff >= 0.35 {
                        let _ = ipc.seek(expected.max(0.0)).await;
                    }
                }

                let flag = self.applying_remote.clone();
                tokio::spawn(async move {
                    tokio::time::sleep(Duration::from_millis(900)).await;
                    flag.store(false, Ordering::Relaxed);
                });
            }
            "permission_update" => {
                let allow = msg
                    .get("allow_member_control")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(true);
                self.allow_member_control.store(allow, Ordering::Relaxed);
                let tip = if allow {
                    "房主已开启成员控制权限"
                } else {
                    "房主已关闭成员控制（仅房主可控制）"
                };
                let _ = ipc.show_osd_text(tip, 3000).await;
            }
            "room_dissolved" => {
                self.diag.info("room", "room dissolved by host");
                let _ = ipc.show_osd_text("房间已解散", 3500).await;
                self.stop().await;
            }
            "error" => {
                let err_msg = msg
                    .get("message")
                    .and_then(|v| v.as_str())
                    .unwrap_or("room error");
                self.diag.warn("room", err_msg);
            }
            _ => {}
        }
    }
}

fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}
