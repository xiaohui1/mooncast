use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use dashmap::DashMap;
use serde_json::{json, Value};
use tokio::io::{AsyncBufReadExt, AsyncRead, AsyncWrite, AsyncWriteExt, BufReader};
use tokio::sync::{broadcast, mpsc, oneshot};

use crate::debug::DiagnosticLog;
use crate::player::mpv_process::MpvProcessManager;

#[derive(Debug, Clone)]
pub enum MpvEvent {
    PropertyChange { name: String, data: Value },
    EndFile { reason: String },
    ClientMessage { args: Vec<String> },
    Disconnected,
}

pub struct MpvIpcClient {
    cmd_tx: mpsc::Sender<String>,
    pending: Arc<DashMap<i64, oneshot::Sender<Result<Value, String>>>>,
    events_tx: broadcast::Sender<MpvEvent>,
    next_id: AtomicI64,
}

impl MpvIpcClient {
    pub async fn connect(
        ipc_path: &str,
        timeout: Duration,
        diag: Arc<DiagnosticLog>,
        mut proc_mgr: Option<&mut MpvProcessManager>,
    ) -> Result<Arc<Self>, String> {
        let deadline = Instant::now() + timeout;
        let stream = loop {
            match connect_platform_ipc(ipc_path).await {
                Ok(s) => break s,
                Err(err) => {
                    if let Some(mgr) = proc_mgr.as_deref_mut() {
                        if let Some(exit_err) = mgr.check_early_exit_async().await {
                            return Err(exit_err);
                        }
                    }
                    if Instant::now() >= deadline {
                        let tail = proc_mgr
                            .as_deref()
                            .map(|m| m.stderr_tail_string())
                            .unwrap_or_default();
                        if tail.is_empty() {
                            return Err(format!("连接 mpv IPC 超时 ({ipc_path}): {err}"));
                        }
                        return Err(format!(
                            "连接 mpv IPC 超时 ({ipc_path}): {err} | mpv stderr: {tail}"
                        ));
                    }
                    tokio::time::sleep(Duration::from_millis(80)).await;
                }
            }
        };

        let (reader, mut writer) = tokio::io::split(stream);
        let (cmd_tx, mut cmd_rx) = mpsc::channel::<String>(128);
        let (events_tx, _) = broadcast::channel::<MpvEvent>(256);
        let pending: Arc<DashMap<i64, oneshot::Sender<Result<Value, String>>>> =
            Arc::new(DashMap::new());

        tokio::spawn(async move {
            while let Some(line) = cmd_rx.recv().await {
                if writer.write_all(line.as_bytes()).await.is_err() {
                    break;
                }
                if writer.flush().await.is_err() {
                    break;
                }
            }
        });

        let pending_reader = pending.clone();
        let events_reader = events_tx.clone();
        tokio::spawn(async move {
            let mut buf_reader = BufReader::new(reader);
            let mut line = String::new();
            loop {
                line.clear();
                match buf_reader.read_line(&mut line).await {
                    Ok(0) | Err(_) => {
                        let _ = events_reader.send(MpvEvent::Disconnected);
                        break;
                    }
                    Ok(_) => {
                        let trimmed = line.trim();
                        if trimmed.is_empty() {
                            continue;
                        }
                        if let Ok(val) = serde_json::from_str::<Value>(trimmed) {
                            if let Some(req_id) = val.get("request_id").and_then(|v| v.as_i64()) {
                                if let Some((_, tx)) = pending_reader.remove(&req_id) {
                                    let err = val
                                        .get("error")
                                        .and_then(|v| v.as_str())
                                        .unwrap_or("success");
                                    if err == "success" {
                                        let data = val.get("data").cloned().unwrap_or(Value::Null);
                                        let _ = tx.send(Ok(data));
                                    } else {
                                        let _ = tx.send(Err(err.to_string()));
                                    }
                                }
                                continue;
                            }

                            if let Some(event) = val.get("event").and_then(|v| v.as_str()) {
                                match event {
                                    "property-change" => {
                                        let name = val
                                            .get("name")
                                            .and_then(|v| v.as_str())
                                            .unwrap_or_default()
                                            .to_string();
                                        let data = val.get("data").cloned().unwrap_or(Value::Null);
                                        let _ = events_reader
                                            .send(MpvEvent::PropertyChange { name, data });
                                    }
                                    "end-file" => {
                                        let reason = val
                                            .get("reason")
                                            .and_then(|v| v.as_str())
                                            .unwrap_or_default()
                                            .to_string();
                                        let _ = events_reader.send(MpvEvent::EndFile { reason });
                                    }
                                    "client-message" => {
                                        let args = val
                                            .get("args")
                                            .and_then(|v| v.as_array())
                                            .map(|arr| {
                                                arr.iter()
                                                    .filter_map(|x| x.as_str().map(String::from))
                                                    .collect::<Vec<_>>()
                                            })
                                            .unwrap_or_default();
                                        let _ = events_reader.send(MpvEvent::ClientMessage { args });
                                    }
                                    _ => {}
                                }
                            }
                        }
                    }
                }
            }
        });

        let client = Arc::new(Self {
            cmd_tx,
            pending,
            events_tx,
            next_id: AtomicI64::new(1),
        });
        diag.info("mpv", &format!("connected to mpv IPC: {ipc_path}"));
        Ok(client)
    }

    pub fn subscribe_events(&self) -> broadcast::Receiver<MpvEvent> {
        self.events_tx.subscribe()
    }

    pub async fn command(&self, args: Value) -> Result<Value, String> {
        let req_id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let (tx, rx) = oneshot::channel();
        self.pending.insert(req_id, tx);

        let payload = json!({
            "command": args,
            "request_id": req_id
        });
        let mut line = serde_json::to_string(&payload).map_err(|e| e.to_string())?;
        line.push('\n');

        if self.cmd_tx.send(line).await.is_err() {
            self.pending.remove(&req_id);
            return Err("mpv IPC 通道已关闭".to_string());
        }

        match tokio::time::timeout(Duration::from_secs(5), rx).await {
            Ok(Ok(res)) => res,
            Ok(Err(_)) => Err("mpv IPC 响应通道断开".to_string()),
            Err(_) => {
                self.pending.remove(&req_id);
                Err("mpv IPC 命令超时".to_string())
            }
        }
    }

    pub async fn observe_properties(&self) -> Result<(), String> {
        let props = [
            (1, "time-pos"),
            (2, "duration"),
            (3, "pause"),
            (4, "track-list"),
            (5, "volume"),
            (6, "eof-reached"),
            (7, "media-title"),
        ];
        for (obs_id, prop) in props {
            self.command(json!(["observe_property", obs_id, prop]))
                .await?;
        }
        Ok(())
    }

    pub async fn load_file(&self, url: &str, start_sec: Option<f64>) -> Result<(), String> {
        if let Some(sec) = start_sec.filter(|&s| s > 1.0) {
            let opts = json!({ "start": format!("{sec:.1}") });
            self.command(json!(["loadfile", url, "replace", 0, opts]))
                .await?;
        } else {
            // Clear any process-level `--start=<resume_sec>` inherited from initial launch so episode switches start at 00:00.
            let _ = self.command(json!(["set_property", "start", "none"])).await;
            let opts = json!({ "start": "0" });
            self.command(json!(["loadfile", url, "replace", 0, opts]))
                .await?;
        }
        Ok(())
    }

    pub async fn seek(&self, sec: f64) -> Result<(), String> {
        self.command(json!(["seek", sec.max(0.0), "absolute"]))
            .await?;
        Ok(())
    }

    pub async fn set_pause(&self, paused: bool) -> Result<(), String> {
        self.command(json!(["set_property", "pause", paused]))
            .await?;
        Ok(())
    }

    pub async fn set_audio_track(&self, id: i64) -> Result<(), String> {
        self.command(json!(["set_property", "aid", id])).await?;
        Ok(())
    }

    pub async fn set_subtitle_track(&self, id: i64) -> Result<(), String> {
        self.command(json!(["set_property", "sid", id])).await?;
        Ok(())
    }

    pub async fn add_external_subtitle(&self, url: &str) -> Result<(), String> {
        self.command(json!(["sub-add", url, "select"])).await?;
        Ok(())
    }

    pub async fn set_speed(&self, speed: f64) -> Result<(), String> {
        self.command(json!(["set_property", "speed", speed.clamp(0.25, 4.0)]))
            .await?;
        Ok(())
    }

    pub async fn set_volume(&self, vol: f64) -> Result<(), String> {
        self.command(json!(["set_property", "volume", vol.clamp(0.0, 130.0)]))
            .await?;
        Ok(())
    }

    pub async fn set_sub_delay(&self, sec: f64) -> Result<(), String> {
        self.command(json!(["set_property", "sub-delay", sec]))
            .await?;
        Ok(())
    }

    pub async fn set_sub_scale(&self, scale: f64) -> Result<(), String> {
        self.command(json!(["set_property", "sub-scale", scale.clamp(0.5, 2.5)]))
            .await?;
        Ok(())
    }

    pub async fn set_sub_pos(&self, pos: i64) -> Result<(), String> {
        self.command(json!(["set_property", "sub-pos", pos.clamp(60, 100)]))
            .await?;
        Ok(())
    }

    pub async fn quit(&self) -> Result<(), String> {
        self.command(json!(["quit"])).await?;
        Ok(())
    }

    pub async fn send_script_message(&self, msg: &str, payload: &str) -> Result<(), String> {
        self.command(json!(["script-message", msg, payload]))
            .await?;
        Ok(())
    }

    pub async fn show_osd_text(&self, text: &str, duration_ms: u64) -> Result<(), String> {
        self.command(json!(["show-text", text, duration_ms]))
            .await?;
        Ok(())
    }

    pub async fn set_string_property(&self, name: &str, value: &str) -> Result<(), String> {
        self.command(json!(["set_property", name, value]))
            .await?;
        Ok(())
    }
}

trait AsyncIpcStream: AsyncRead + AsyncWrite + Send + Unpin {}
impl<T: AsyncRead + AsyncWrite + Send + Unpin> AsyncIpcStream for T {}

async fn connect_platform_ipc(path: &str) -> Result<Box<dyn AsyncIpcStream>, std::io::Error> {
    #[cfg(windows)]
    {
        use tokio::net::windows::named_pipe::ClientOptions;
        let client = ClientOptions::new().open(path)?;
        Ok(Box::new(client))
    }
    #[cfg(unix)]
    {
        let stream = tokio::net::UnixStream::connect(path).await?;
        Ok(Box::new(stream))
    }
}
