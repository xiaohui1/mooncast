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

pub struct RoomSyncManager {
    stopped: Arc<AtomicBool>,
    applying_remote: Arc<AtomicBool>,
    clock_offset_ms: Arc<AtomicI64>,
    out_tx: mpsc::Sender<String>,
    diag: Arc<DiagnosticLog>,
}

impl RoomSyncManager {
    pub async fn start(
        prefs: Arc<PrefsStore>,
        diag: Arc<DiagnosticLog>,
        room_id: String,
        ipc: Arc<MpvIpcClient>,
        state: Arc<RwLock<PlaybackState>>,
    ) -> Arc<Self> {
        let stopped = Arc::new(AtomicBool::new(false));
        let applying_remote = Arc::new(AtomicBool::new(false));
        let clock_offset_ms = Arc::new(AtomicI64::new(0));
        let (out_tx, mut out_rx) = mpsc::channel::<String>(64);

        let mgr = Arc::new(Self {
            stopped: stopped.clone(),
            applying_remote: applying_remote.clone(),
            clock_offset_ms: clock_offset_ms.clone(),
            out_tx: out_tx.clone(),
            diag: diag.clone(),
        });

        let mgr_ws = mgr.clone();
        let ipc_ws = ipc.clone();
        let state_ws = state.clone();
        tokio::spawn(async move {
            let mut attempt = 0u32;
            while !mgr_ws.stopped.load(Ordering::Relaxed) {
                let snap = prefs.snapshot();
                let http_base = if !snap.active_base_url.is_empty() {
                    snap.active_base_url
                } else {
                    snap.manual_base_url
                };
                if http_base.is_empty() || room_id.is_empty() {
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
                    encode_uri_component(&room_id)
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
                            .info("room", &format!("connected to room {room_id}"));
                        let (mut ws_sink, mut ws_source) = ws_stream.split();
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
                                            mgr_ws.handle_message(&txt, &ipc_ws, &state_ws).await;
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

        // Forward local pause/seek changes to room when not applying remote state
        let mut ev_rx = ipc.subscribe_events();
        let mgr_ev = mgr.clone();
        let state_ev = state;
        tokio::spawn(async move {
            let mut last_paused: Option<bool> = None;
            while let Ok(ev) = ev_rx.recv().await {
                if mgr_ev.stopped.load(Ordering::Relaxed) {
                    break;
                }
                if mgr_ev.applying_remote.load(Ordering::Relaxed) {
                    continue;
                }
                if let MpvEvent::PropertyChange { name, data } = ev {
                    if name == "pause" {
                        if let Some(paused) = data.as_bool() {
                            if last_paused != Some(paused) {
                                last_paused = Some(paused);
                                let st = state_ev.read().await.clone();
                                mgr_ev
                                    .publish_local_state(
                                        !paused,
                                        st.position_sec,
                                        1.0,
                                        0,
                                        if paused { "pause" } else { "play" },
                                    )
                                    .await;
                            }
                        }
                    }
                }
            }
        });

        mgr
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
        let msg = json!({
            "type": "ctrl_state",
            "action": action,
            "playing": playing,
            "position_sec": position_sec,
            "playback_rate": playback_rate,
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
                let Some(st_obj) = msg.get("state") else {
                    return;
                };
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
                    .unwrap_or(1.0);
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

                let cur = state.read().await.clone();
                self.applying_remote.store(true, Ordering::Relaxed);
                if cur.paused == playing {
                    let _ = ipc.set_pause(!playing).await;
                }
                if (cur.position_sec - expected).abs() > 2.0 {
                    let _ = ipc.seek(expected).await;
                }
                let flag = self.applying_remote.clone();
                tokio::spawn(async move {
                    tokio::time::sleep(Duration::from_millis(1500)).await;
                    flag.store(false, Ordering::Relaxed);
                });
            }
            "room_dissolved" => {
                self.diag.info("room", "room dissolved by host");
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
