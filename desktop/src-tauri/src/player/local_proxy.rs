use std::collections::{BTreeMap, HashMap};
use std::net::SocketAddr;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use dashmap::DashMap;
use reqwest::Client;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::Semaphore;
use uuid::Uuid;

use crate::debug::DiagnosticLog;
use crate::player::redirect_resolver::{parse_total_length_from_headers, BROWSER_USER_AGENT};

const FIRST_CHUNK_BYTES: u64 = 256 * 1024;
const STEADY_CHUNK_BYTES: u64 = 2 * 1024 * 1024;
const SLICE_RETRIES: usize = 3;

pub type RefreshTargetFn = Arc<
    dyn Fn() -> std::pin::Pin<
            Box<
                dyn std::future::Future<Output = Result<(String, HashMap<String, String>), String>>
                    + Send,
            >,
        > + Send
        + Sync,
>;

#[derive(Clone)]
pub struct ProxyTarget {
    pub target_url: String,
    pub content_length: u64,
    pub headers: HashMap<String, String>,
    pub threads: usize,
    pub refresh_cb: Option<RefreshTargetFn>,
}

impl std::fmt::Debug for ProxyTarget {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ProxyTarget")
            .field("target_url", &self.target_url)
            .field("content_length", &self.content_length)
            .field("threads", &self.threads)
            .field("has_refresh_cb", &self.refresh_cb.is_some())
            .finish()
    }
}

struct StreamEntry {
    target: std::sync::RwLock<ProxyTarget>,
    refresh_lock: tokio::sync::Mutex<()>,
}

pub struct LocalMultiThreadProxy {
    listener_addr: SocketAddr,
    sessions: Arc<DashMap<String, Arc<StreamEntry>>>,
    http_client: Client,
    speed_bps: Arc<AtomicU64>,
    diag: Arc<DiagnosticLog>,
    shutdown: Arc<AtomicBool>,
}

impl LocalMultiThreadProxy {
    pub async fn start(diag: Arc<DiagnosticLog>) -> Result<Arc<Self>, String> {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .map_err(|e| format!("无法启动本地并发代理: {e}"))?;
        let listener_addr = listener
            .local_addr()
            .map_err(|e| format!("获取本地代理端口失败: {e}"))?;

        let http_client = Client::builder()
            .connect_timeout(Duration::from_secs(10))
            .timeout(Duration::from_secs(20))
            .pool_max_idle_per_host(16)
            .build()
            .unwrap_or_else(|_| Client::new());

        let proxy = Arc::new(Self {
            listener_addr,
            sessions: Arc::new(DashMap::new()),
            http_client,
            speed_bps: Arc::new(AtomicU64::new(0)),
            diag: diag.clone(),
            shutdown: Arc::new(AtomicBool::new(false)),
        });

        let proxy_ref = proxy.clone();
        tokio::spawn(async move {
            loop {
                if proxy_ref.shutdown.load(Ordering::Relaxed) {
                    break;
                }
                match listener.accept().await {
                    Ok((stream, _)) => {
                        let p = proxy_ref.clone();
                        tokio::spawn(async move {
                            let _ = p.handle_client(stream).await;
                        });
                    }
                    Err(err) => {
                        proxy_ref
                            .diag
                            .warn("proxy", &format!("accept error: {err}"));
                        tokio::time::sleep(Duration::from_millis(20)).await;
                    }
                }
            }
        });

        diag.info(
            "proxy",
            &format!("LocalMultiThreadProxy listening on http://{listener_addr}"),
        );
        Ok(proxy)
    }

    pub fn port(&self) -> u16 {
        self.listener_addr.port()
    }

    pub fn current_speed_bps(&self) -> u64 {
        self.speed_bps.load(Ordering::Relaxed)
    }

    pub fn reset_speed(&self) {
        self.speed_bps.store(0, Ordering::Relaxed);
    }

    pub fn register_stream(&self, target: ProxyTarget) -> (String, String) {
        let id = Uuid::new_v4().simple().to_string();
        let url = format!("http://{}/stream/{id}", self.listener_addr);
        self.sessions.insert(
            id.clone(),
            Arc::new(StreamEntry {
                target: std::sync::RwLock::new(target),
                refresh_lock: tokio::sync::Mutex::new(()),
            }),
        );
        (id, url)
    }

    pub fn update_stream(&self, stream_id: &str, target: ProxyTarget) {
        if let Some(entry) = self.sessions.get(stream_id) {
            if let Ok(mut guard) = entry.target.write() {
                *guard = target;
            }
        } else {
            self.sessions.insert(
                stream_id.to_string(),
                Arc::new(StreamEntry {
                    target: std::sync::RwLock::new(target),
                    refresh_lock: tokio::sync::Mutex::new(()),
                }),
            );
        }
    }

    pub fn unregister_stream(&self, stream_id: &str) {
        self.sessions.remove(stream_id);
    }

    pub fn clear_all(&self) {
        self.sessions.clear();
    }

    async fn handle_client(&self, stream: TcpStream) -> Result<(), String> {
        let _ = stream.set_nodelay(true);
        let (reader, mut writer) = stream.into_split();
        let mut buf_reader = BufReader::new(reader);

        let mut request_line = String::new();
        if buf_reader
            .read_line(&mut request_line)
            .await
            .map_err(|e| e.to_string())?
            == 0
        {
            return Ok(());
        }
        let parts: Vec<&str> = request_line.split_whitespace().collect();
        if parts.len() < 2 {
            return Ok(());
        }
        let method = parts[0];
        let raw_path = parts[1];

        let mut range_header: Option<String> = None;
        loop {
            let mut line = String::new();
            let n = buf_reader
                .read_line(&mut line)
                .await
                .map_err(|e| e.to_string())?;
            if n == 0 || line == "\r\n" || line == "\n" {
                break;
            }
            if let Some((k, v)) = line.split_once(':') {
                if k.trim().eq_ignore_ascii_case("range") {
                    range_header = Some(v.trim().to_string());
                }
            }
        }

        let stream_id = raw_path
            .strip_prefix("/stream/")
            .unwrap_or("")
            .split(['/', '?'])
            .next()
            .unwrap_or("");

        let Some(entry) = self.sessions.get(stream_id).map(|e| e.clone()) else {
            let _ = writer
                .write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                .await;
            return Ok(());
        };

        let mut target = entry
            .target
            .read()
            .map(|g| g.clone())
            .unwrap_or_else(|p| p.into_inner().clone());

        if target.content_length == 0 {
            if let Some(probed) = self.probe_total_size(&target).await {
                target.content_length = probed;
                if let Ok(mut guard) = entry.target.write() {
                    guard.content_length = probed;
                }
            }
        }

        if target.content_length == 0 {
            let _ = writer
                .write_all(b"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                .await;
            return Ok(());
        }

        let total = target.content_length;
        let (from, to_incl) = parse_range_header(range_header.as_deref(), total);
        let content_len = to_incl.saturating_sub(from) + 1;

        let resp_headers = format!(
            "HTTP/1.1 206 Partial Content\r\nContent-Type: video/x-matroska\r\nAccept-Ranges: bytes\r\nContent-Range: bytes {from}-{to_incl}/{total}\r\nContent-Length: {content_len}\r\nConnection: close\r\n\r\n"
        );
        writer
            .write_all(resp_headers.as_bytes())
            .await
            .map_err(|e| e.to_string())?;
        writer.flush().await.map_err(|e| e.to_string())?;

        if method.eq_ignore_ascii_case("HEAD") {
            return Ok(());
        }

        self.stream_range_concurrent(&entry, target.threads, from, to_incl, &mut writer)
            .await
    }

    async fn probe_total_size(&self, target: &ProxyTarget) -> Option<u64> {
        let mut req = self
            .http_client
            .get(&target.target_url)
            .header("Range", "bytes=0-0");
        for (k, v) in &target.headers {
            if !v.trim().is_empty() {
                req = req.header(k, v);
            }
        }
        if !target
            .headers
            .keys()
            .any(|k| k.eq_ignore_ascii_case("user-agent"))
        {
            req = req.header("User-Agent", BROWSER_USER_AGENT);
        }
        let resp = req.send().await.ok()?;
        parse_total_length_from_headers(resp.headers())
    }

    async fn stream_range_concurrent(
        &self,
        entry: &Arc<StreamEntry>,
        threads: usize,
        from: u64,
        to_incl: u64,
        writer: &mut tokio::net::tcp::OwnedWriteHalf,
    ) -> Result<(), String> {
        let slices = plan_slices(from, to_incl);
        let concurrency = threads.clamp(4, 16);
        let max_prefetch_window = (concurrency + 4).clamp(8, 24);
        let semaphore = Arc::new(Semaphore::new(concurrency));
        let (tx, mut rx) = tokio::sync::mpsc::channel::<(usize, Result<Bytes, String>)>(max_prefetch_window);

        let mut in_flight: HashMap<usize, tokio::task::JoinHandle<()>> = HashMap::new();
        let mut submit_idx = 0usize;
        let mut write_idx = 0usize;
        let mut ready_buf: BTreeMap<usize, Bytes> = BTreeMap::new();
        let mut tick_written = 0u64;
        let mut tick_start = std::time::Instant::now();

        let spawn_next = |idx: usize,
                          slice: (u64, u64),
                          sem: Arc<Semaphore>,
                          client: Client,
                          entry: Arc<StreamEntry>,
                          tx: tokio::sync::mpsc::Sender<(usize, Result<Bytes, String>)>| {
            tokio::spawn(async move {
                let _permit = match sem.acquire_owned().await {
                    Ok(p) => p,
                    Err(e) => {
                        let _ = tx.send((idx, Err(e.to_string()))).await;
                        return;
                    }
                };
                let res = fetch_slice_with_retry(&client, &entry, slice.0, slice.1).await;
                let _ = tx.send((idx, res)).await;
            })
        };

        while submit_idx < slices.len() && submit_idx < write_idx + max_prefetch_window {
            let handle = spawn_next(
                submit_idx,
                slices[submit_idx],
                semaphore.clone(),
                self.http_client.clone(),
                entry.clone(),
                tx.clone(),
            );
            in_flight.insert(submit_idx, handle);
            submit_idx += 1;
        }

        while write_idx < slices.len() {
            while let Some(chunk) = ready_buf.remove(&write_idx) {
                if let Err(err) = writer.write_all(&chunk).await {
                    for h in in_flight.into_values() {
                        h.abort();
                    }
                    return Err(format!("client disconnected: {err}"));
                }
                tick_written += chunk.len() as u64;
                let elapsed_ms = tick_start.elapsed().as_millis() as u64;
                if elapsed_ms >= 500 {
                    self.speed_bps
                        .store(tick_written.saturating_mul(1000) / elapsed_ms.max(1), Ordering::Relaxed);
                    tick_written = 0;
                    tick_start = std::time::Instant::now();
                }
                write_idx += 1;

                while submit_idx < slices.len() && submit_idx < write_idx + max_prefetch_window {
                    let handle = spawn_next(
                        submit_idx,
                        slices[submit_idx],
                        semaphore.clone(),
                        self.http_client.clone(),
                        entry.clone(),
                        tx.clone(),
                    );
                    in_flight.insert(submit_idx, handle);
                    submit_idx += 1;
                }
            }

            if write_idx >= slices.len() {
                break;
            }

            match rx.recv().await {
                Some((idx, Ok(bytes))) => {
                    in_flight.remove(&idx);
                    ready_buf.insert(idx, bytes);
                }
                Some((idx, Err(err))) => {
                    in_flight.remove(&idx);
                    for h in in_flight.into_values() {
                        h.abort();
                    }
                    return Err(err);
                }
                None => break,
            }
        }

        let _ = writer.flush().await;
        Ok(())
    }
}

async fn fetch_slice_with_retry(
    client: &Client,
    entry: &Arc<StreamEntry>,
    start: u64,
    end_incl: u64,
) -> Result<Bytes, String> {
    let mut backoff_ms = 120u64;
    let mut last_err = String::from("slice fetch failed");
    for _attempt in 0..SLICE_RETRIES {
        let target = entry
            .target
            .read()
            .map(|g| g.clone())
            .unwrap_or_else(|p| p.into_inner().clone());
        let mut req = client
            .get(&target.target_url)
            .header("Range", format!("bytes={start}-{end_incl}"));
        for (k, v) in &target.headers {
            if !v.trim().is_empty() {
                req = req.header(k, v);
            }
        }
        if !target
            .headers
            .keys()
            .any(|k| k.eq_ignore_ascii_case("user-agent"))
        {
            req = req.header("User-Agent", BROWSER_USER_AGENT);
        }

        match req.send().await {
            Ok(resp) if resp.status().is_success() => match resp.bytes().await {
                Ok(bytes) if !bytes.is_empty() => return Ok(bytes),
                Ok(_) => last_err = "empty slice body".to_string(),
                Err(e) => last_err = e.to_string(),
            },
            Ok(resp) => {
                let code = resp.status().as_u16();
                last_err = format!("upstream HTTP {code}");
                if (code == 401 || code == 403) && target.refresh_cb.is_some() {
                    if let Some(cb) = target.refresh_cb.as_ref() {
                        let _guard = entry.refresh_lock.lock().await;
                        let current_url = entry
                            .target
                            .read()
                            .map(|g| g.target_url.clone())
                            .unwrap_or_default();
                        if current_url == target.target_url {
                            if let Ok((new_url, new_headers)) = cb().await {
                                if let Ok(mut guard) = entry.target.write() {
                                    guard.target_url = new_url;
                                    guard.headers = new_headers;
                                }
                            }
                        }
                        continue;
                    }
                }
            }
            Err(e) => {
                last_err = e.to_string();
            }
        }
        tokio::time::sleep(Duration::from_millis(backoff_ms)).await;
        backoff_ms *= 2;
    }
    Err(last_err)
}

pub fn plan_slices(from: u64, to_incl: u64) -> Vec<(u64, u64)> {
    let mut out = Vec::new();
    let mut cursor = from;
    let mut n = 0usize;
    while cursor <= to_incl {
        let chunk = if n < 2 {
            FIRST_CHUNK_BYTES
        } else {
            STEADY_CHUNK_BYTES
        };
        let end = cursor.saturating_add(chunk - 1).min(to_incl);
        out.push((cursor, end));
        if end == u64::MAX {
            break;
        }
        cursor = end + 1;
        n += 1;
    }
    out
}

pub fn parse_range_header(header: Option<&str>, total: u64) -> (u64, u64) {
    let max_end = total.saturating_sub(1);
    let Some(raw) = header else {
        return (0, max_end);
    };
    let Some(spec) = raw
        .trim()
        .strip_prefix("bytes=")
        .or_else(|| raw.trim().strip_prefix("BYTES="))
    else {
        return (0, max_end);
    };
    let first = spec.split(',').next().unwrap_or("").trim();
    let Some((s_str, e_str)) = first.split_once('-') else {
        return (0, max_end);
    };
    if s_str.is_empty() {
        // suffix range: bytes=-500
        if let Ok(suffix) = e_str.trim().parse::<u64>() {
            let from = total.saturating_sub(suffix);
            return (from, max_end);
        }
        return (0, max_end);
    }
    let from = s_str.trim().parse::<u64>().unwrap_or(0).min(max_end);
    let to_incl = if e_str.trim().is_empty() {
        max_end
    } else {
        e_str.trim().parse::<u64>().unwrap_or(max_end).min(max_end)
    };
    (from, to_incl.max(from))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_http_range_headers() {
        assert_eq!(parse_range_header(None, 1000), (0, 999));
        assert_eq!(parse_range_header(Some("bytes=100-"), 1000), (100, 999));
        assert_eq!(parse_range_header(Some("bytes=100-299"), 1000), (100, 299));
        assert_eq!(parse_range_header(Some("bytes=-200"), 1000), (800, 999));
    }

    #[tokio::test]
    async fn streams_full_and_ranged_bytes_from_mock_origin() {
        let payload: Vec<u8> = (0..(700 * 1024))
            .map(|i| ((i * 31 + 7) % 251) as u8)
            .collect();
        let payload_arc = Arc::new(payload.clone());

        let origin = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let origin_addr = origin.local_addr().unwrap();

        let origin_task = tokio::spawn(async move {
            loop {
                let Ok((mut sock, _)) = origin.accept().await else {
                    break;
                };
                let data = payload_arc.clone();
                tokio::spawn(async move {
                    let mut buf = [0u8; 2048];
                    let n = tokio::io::AsyncReadExt::read(&mut sock, &mut buf)
                        .await
                        .unwrap_or(0);
                    let req = String::from_utf8_lossy(&buf[..n]);
                    let range_line = req
                        .lines()
                        .find(|l| l.to_ascii_lowercase().starts_with("range:"))
                        .map(|l| l.split_once(':').map(|x| x.1.trim().to_string()))
                        .flatten();
                    let total = data.len() as u64;
                    let (from, to_incl) = parse_range_header(range_line.as_deref(), total);
                    let slice = &data[from as usize..=to_incl as usize];
                    let hdr = format!(
                        "HTTP/1.1 206 Partial Content\r\nAccept-Ranges: bytes\r\nContent-Range: bytes {from}-{to_incl}/{total}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                        slice.len()
                    );
                    let _ = sock.write_all(hdr.as_bytes()).await;
                    let _ = sock.write_all(slice).await;
                });
            }
        });

        let diag = Arc::new(DiagnosticLog::new());
        let proxy = LocalMultiThreadProxy::start(diag).await.unwrap();
        let (_id, proxy_url) = proxy.register_stream(ProxyTarget {
            target_url: format!("http://{origin_addr}/video.mkv"),
            content_length: payload.len() as u64,
            headers: HashMap::new(),
            threads: 12,
            refresh_cb: None,
        });

        let client = Client::new();
        let resp = client
            .get(&proxy_url)
            .header("Range", "bytes=1024-699999")
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status().as_u16(), 206);
        let received = resp.bytes().await.unwrap();
        assert_eq!(received.as_ref(), &payload[1024..=699999]);

        origin_task.abort();
    }
}
