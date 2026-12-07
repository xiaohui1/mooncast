use std::collections::HashMap;
use std::sync::Arc;
use std::time::Duration;

use reqwest::redirect::Policy;
use reqwest::Client;
use url::Url;

use crate::debug::DiagnosticLog;

pub const BROWSER_USER_AGENT: &str = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
const MAX_HOPS: usize = 6;

#[derive(Debug, Clone)]
pub struct ResolvedStream {
    pub final_url: String,
    pub source_url: String,
    pub content_length: u64,
    pub accept_ranges: String,
    pub content_type: String,
    pub http_code: u16,
    pub hops: Vec<String>,
}

pub struct StreamRedirectResolver {
    client: Client,
    diag: Arc<DiagnosticLog>,
}

impl StreamRedirectResolver {
    pub fn new(diag: Arc<DiagnosticLog>) -> Self {
        let client = Client::builder()
            .redirect(Policy::none())
            .connect_timeout(Duration::from_secs(8))
            .timeout(Duration::from_secs(10))
            .build()
            .unwrap_or_else(|_| Client::new());
        Self { client, diag }
    }

    /// Returns true if URL is a tokenized `/api/v1/stream/302/` endpoint where
    /// `Authorization` and `Cookie` MUST NOT be attached.
    pub fn is_naked_302_url(url: &str) -> bool {
        let lower = url.to_ascii_lowercase();
        lower.contains("/api/v1/stream/302/") && lower.contains("token=")
    }

    /// Filters headers according to the 302 naked-request rule.
    pub fn sanitize_headers(url: &str, headers: &HashMap<String, String>) -> HashMap<String, String> {
        let strip_auth = Self::is_naked_302_url(url);
        let mut out = HashMap::new();
        for (k, v) in headers {
            if v.trim().is_empty() {
                continue;
            }
            if strip_auth
                && (k.eq_ignore_ascii_case("authorization") || k.eq_ignore_ascii_case("cookie"))
            {
                continue;
            }
            out.insert(k.clone(), v.clone());
        }
        if !out.keys().any(|k| k.eq_ignore_ascii_case("user-agent")) {
            out.insert("User-Agent".to_string(), BROWSER_USER_AGENT.to_string());
        }
        out
    }

    pub async fn resolve(
        &self,
        url: &str,
        extra_headers: &HashMap<String, String>,
    ) -> Result<ResolvedStream, String> {
        let trimmed = url.trim();
        if trimmed.is_empty() {
            return Err("播放地址为空".to_string());
        }

        let mut current = trimmed.to_string();
        let mut hops = Vec::with_capacity(MAX_HOPS);
        let mut last_code = 0u16;
        let mut content_type = String::new();
        let mut content_length = 0u64;
        let mut accept_ranges = String::new();

        for hop_idx in 0..MAX_HOPS {
            let headers = Self::sanitize_headers(&current, extra_headers);
            let mut req = self.client.get(&current).header("Range", "bytes=0-1");
            for (k, v) in &headers {
                req = req.header(k, v);
            }

            let resp = match req.send().await {
                Ok(r) => r,
                Err(err) => {
                    self.diag.warn(
                        "stream",
                        &format!("302 resolve hop {hop_idx} failed: {err}"),
                    );
                    return Err(format!("直链解析网络失败: {err}"));
                }
            };

            last_code = resp.status().as_u16();
            content_type = resp
                .headers()
                .get(reqwest::header::CONTENT_TYPE)
                .and_then(|v| v.to_str().ok())
                .unwrap_or_default()
                .to_string();
            accept_ranges = resp
                .headers()
                .get(reqwest::header::ACCEPT_RANGES)
                .and_then(|v| v.to_str().ok())
                .unwrap_or_default()
                .to_string();

            if let Some(len) = parse_total_length_from_headers(resp.headers()) {
                content_length = len;
            }

            let host = host_of(&current);
            hops.push(format!("{last_code} {host}"));

            if resp.status().is_redirection() {
                if let Some(loc) = resp
                    .headers()
                    .get(reqwest::header::LOCATION)
                    .and_then(|v| v.to_str().ok())
                    .map(|s| s.trim())
                    .filter(|s| !s.is_empty())
                {
                    let next = Url::parse(&current)
                        .and_then(|base| base.join(loc))
                        .map(|u| u.to_string())
                        .unwrap_or_else(|_| loc.to_string());
                    current = next;
                    continue;
                }
            }

            if last_code >= 400 {
                return Err(format!("直链解析返回 HTTP {last_code}"));
            }

            self.diag.info(
                "stream",
                &format!(
                    "resolved stream host={} len={} hops={}",
                    host_of(&current),
                    content_length,
                    hops.join(" -> ")
                ),
            );
            return Ok(ResolvedStream {
                final_url: current,
                source_url: trimmed.to_string(),
                content_length,
                accept_ranges,
                content_type,
                http_code: last_code,
                hops,
            });
        }

        Ok(ResolvedStream {
            final_url: current,
            source_url: trimmed.to_string(),
            content_length,
            accept_ranges,
            content_type,
            http_code: last_code,
            hops,
        })
    }

    pub async fn invalidate_and_resolve(
        &self,
        original_302_url: &str,
        extra_headers: &HashMap<String, String>,
    ) -> Result<ResolvedStream, String> {
        self.diag.info("stream", "refreshing expired CDN direct URL via 302");
        self.resolve(original_302_url, extra_headers).await
    }
}

pub fn parse_total_length_from_headers(headers: &reqwest::header::HeaderMap) -> Option<u64> {
    if let Some(cr) = headers
        .get(reqwest::header::CONTENT_RANGE)
        .and_then(|v| v.to_str().ok())
    {
        if let Some(total_str) = cr.rsplit('/').next() {
            if let Ok(total) = total_str.trim().parse::<u64>() {
                if total > 0 {
                    return Some(total);
                }
            }
        }
    }
    if let Some(cl) = headers
        .get(reqwest::header::CONTENT_LENGTH)
        .and_then(|v| v.to_str().ok())
    {
        if let Ok(len) = cl.trim().parse::<u64>() {
            if len > 2 {
                return Some(len);
            }
        }
    }
    None
}

fn host_of(raw: &str) -> String {
    Url::parse(raw)
        .ok()
        .and_then(|u| u.host_str().map(|s| s.to_string()))
        .unwrap_or_else(|| "unknown".to_string())
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    #[test]
    fn naked_302_strips_authorization_and_cookie() {
        let url = "http://127.0.0.1:5220/api/v1/stream/302/fid123?mode=original&token=abc";
        assert!(StreamRedirectResolver::is_naked_302_url(url));

        let mut headers = HashMap::new();
        headers.insert("Authorization".to_string(), "Bearer secret_jwt".to_string());
        headers.insert("Cookie".to_string(), "sid=secret_cookie".to_string());
        headers.insert("Referer".to_string(), "https://pan.quark.cn/".to_string());

        let sanitized = StreamRedirectResolver::sanitize_headers(url, &headers);
        assert!(!sanitized.contains_key("Authorization"));
        assert!(!sanitized.contains_key("Cookie"));
        assert_eq!(
            sanitized.get("Referer").map(String::as_str),
            Some("https://pan.quark.cn/")
        );
    }

    #[tokio::test]
    async fn resolves_302_chain_without_sending_auth_headers_to_naked_endpoint() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();

        let server = tokio::spawn(async move {
            for _ in 0..2 {
                if let Ok((mut sock, _)) = listener.accept().await {
                    let mut buf = [0u8; 2048];
                    let n = sock.read(&mut buf).await.unwrap_or(0);
                    let req = String::from_utf8_lossy(&buf[..n]).to_string();
                    if req.contains("/api/v1/stream/302/") {
                        assert!(!req.to_ascii_lowercase().contains("authorization:"));
                        assert!(!req.to_ascii_lowercase().contains("cookie:"));
                        let resp = format!(
                            "HTTP/1.1 302 Found\r\nLocation: http://{addr}/cdn/movie.mkv\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
                        );
                        let _ = sock.write_all(resp.as_bytes()).await;
                    } else {
                        let resp = "HTTP/1.1 206 Partial Content\r\nContent-Type: video/x-matroska\r\nAccept-Ranges: bytes\r\nContent-Range: bytes 0-1/4096\r\nContent-Length: 2\r\nConnection: close\r\n\r\nOK";
                        let _ = sock.write_all(resp.as_bytes()).await;
                    }
                }
            }
        });

        let diag = Arc::new(DiagnosticLog::new());
        let resolver = StreamRedirectResolver::new(diag);
        let mut hdrs = HashMap::new();
        hdrs.insert("Authorization".to_string(), "Bearer should_not_send".to_string());
        hdrs.insert("Cookie".to_string(), "sid=should_not_send".to_string());

        let res = resolver
            .resolve(
                &format!("http://{addr}/api/v1/stream/302/fid1?mode=original&token=t123"),
                &hdrs,
            )
            .await
            .unwrap();
        assert_eq!(res.final_url, format!("http://{addr}/cdn/movie.mkv"));
        assert_eq!(res.content_length, 4096);
        assert_eq!(res.hops.len(), 2);

        server.abort();
    }
}
