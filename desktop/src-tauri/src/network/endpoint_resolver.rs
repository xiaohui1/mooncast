use std::collections::HashSet;
use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;
use std::time::{Duration, Instant};

use base64::engine::general_purpose::STANDARD as BASE64_STANDARD;
use base64::Engine;
use reqwest::dns::{Addrs, Name, Resolve, Resolving};
use reqwest::Client;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use url::Url;

use crate::config::models::{default_sub_url, VERSION_NAME};
use crate::config::{normalize_base_url, origin_of, EndpointItem, PrefsStore};
use crate::debug::DiagnosticLog;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EndpointEntry {
    pub kind: String,
    pub url: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProbeReport {
    pub url: String,
    pub kind: String,
    pub reachable: bool,
    pub latency_ms: u64,
    pub status_code: Option<u16>,
    pub version: String,
    pub error: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "camelCase")]
pub enum ResolveResult {
    Success {
        base_url: String,
        origin: String,
        source: String,
        probes: Vec<ProbeReport>,
    },
    AllFailed {
        reason: String,
        probes: Vec<ProbeReport>,
    },
}

struct Ipv4FirstResolver;

impl Resolve for Ipv4FirstResolver {
    fn resolve(&self, name: Name) -> Resolving {
        Box::pin(async move {
            let mut addrs: Vec<SocketAddr> = tokio::net::lookup_host((name.as_str(), 0))
                .await?
                .collect();
            addrs.sort_by_key(|a| if a.is_ipv4() { 0u8 } else { 1u8 });
            let iter: Addrs = Box::new(addrs.into_iter());
            Ok(iter)
        })
    }
}

pub struct EndpointResolver {
    prefs: Arc<PrefsStore>,
    diag: Arc<DiagnosticLog>,
    sub_client_direct: Client,
    sub_client_proxy: Client,
    probe_client_lan: Client,
    probe_client_wan_direct: Client,
    probe_client_wan_proxy: Client,
    probe_client_manual_direct: Client,
    probe_client_manual_proxy: Client,
}

impl EndpointResolver {
    pub fn new(prefs: Arc<PrefsStore>, diag: Arc<DiagnosticLog>) -> Self {
        let ua = format!("MoonCastDesktop/{VERSION_NAME}");
        let dns = Arc::new(Ipv4FirstResolver);
        let sub_client_direct = Client::builder()
            .no_proxy()
            .dns_resolver(dns.clone())
            .timeout(Duration::from_millis(4500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let sub_client_proxy = Client::builder()
            .dns_resolver(dns.clone())
            .timeout(Duration::from_millis(4500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let probe_client_lan = Client::builder()
            .no_proxy()
            .timeout(Duration::from_millis(1800))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let probe_client_wan_direct = Client::builder()
            .no_proxy()
            .dns_resolver(dns.clone())
            .timeout(Duration::from_millis(3500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let probe_client_wan_proxy = Client::builder()
            .dns_resolver(dns.clone())
            .timeout(Duration::from_millis(3500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let probe_client_manual_direct = Client::builder()
            .no_proxy()
            .dns_resolver(dns.clone())
            .timeout(Duration::from_millis(3500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());
        let probe_client_manual_proxy = Client::builder()
            .dns_resolver(dns)
            .timeout(Duration::from_millis(3500))
            .user_agent(&ua)
            .build()
            .unwrap_or_else(|_| Client::new());

        Self {
            prefs,
            diag,
            sub_client_direct,
            sub_client_proxy,
            probe_client_lan,
            probe_client_wan_direct,
            probe_client_wan_proxy,
            probe_client_manual_direct,
            probe_client_manual_proxy,
        }
    }

    pub async fn resolve_best_endpoint(&self) -> ResolveResult {
        let snapshot = self.prefs.snapshot();
        self.diag.info(
            "boot",
            &format!(
                "resolve start: has_manual={}, has_sub={}, cached={}",
                !snapshot.manual_base_url.is_empty(),
                !snapshot.subscription_url.is_empty(),
                snapshot.cached_endpoints.len()
            ),
        );

        let mut all_probes = Vec::new();
        let mut probed_urls: HashSet<String> = HashSet::new();

        // 1. Manual URL (direct-first, proxy fallback)
        let manual_clean = normalize_base_url(&snapshot.manual_base_url);
        if !manual_clean.is_empty() && probed_urls.insert(manual_clean.clone()) {
            let report = self
                .probe_with_fallback(
                    &self.probe_client_manual_direct,
                    Some(&self.probe_client_manual_proxy),
                    &manual_clean,
                    "manual",
                )
                .await;
            let ok = report.reachable;
            let base_url = report.url.clone();
            all_probes.push(report);
            if ok {
                let origin = origin_of(&base_url).unwrap_or_else(|| base_url.clone());
                let _ = self.prefs.update(|p| {
                    p.active_base_url = base_url.clone();
                });
                return ResolveResult::Success {
                    base_url,
                    origin,
                    source: "manual".to_string(),
                    probes: all_probes,
                };
            }
            self.diag
                .warn("boot", "manual_base_url unreachable, falling back to cache/subscription");
        }

        // 2. Fast Path (Cache-First / SWR): probe deduplicated active_base_url + cached_endpoints immediately
        let mut fast_entries: Vec<EndpointEntry> = Vec::new();
        let active_clean = normalize_base_url(&snapshot.active_base_url);
        if !active_clean.is_empty() && probed_urls.insert(active_clean.clone()) {
            fast_entries.push(EndpointEntry {
                kind: "last_active".to_string(),
                url: active_clean,
            });
        }
        for c in &snapshot.cached_endpoints {
            let clean = normalize_base_url(&c.url);
            if !clean.is_empty() && probed_urls.insert(clean.clone()) {
                fast_entries.push(EndpointEntry {
                    kind: c.key.clone(),
                    url: clean,
                });
            }
        }
        if !fast_entries.is_empty() {
            let fast_probes = self.probe_all_in_order(&fast_entries).await;
            if let Some(winner) = fast_probes.iter().find(|p| p.reachable).cloned() {
                let origin = origin_of(&winner.url).unwrap_or_else(|| winner.url.clone());
                let _ = self.prefs.update(|p| {
                    p.active_base_url = winner.url.clone();
                });
                all_probes.extend(fast_probes);
                self.spawn_background_subscription_refresh(snapshot.subscription_url.clone());
                return ResolveResult::Success {
                    base_url: winner.url,
                    origin,
                    source: format!("cache:{}", winner.kind),
                    probes: all_probes,
                };
            }
            all_probes.extend(fast_probes);
        }

        // 3. Cold / Fallback Path: fetch subscription (concurrent raw + gitee_api race) & probe unseen URLs
        match self.fetch_subscription_entries(&snapshot.subscription_url).await {
            Ok((entries, sub_source)) => {
                let _ = self.prefs.update(|p| {
                    p.cached_endpoints = entries
                        .iter()
                        .map(|e| EndpointItem {
                            key: e.kind.clone(),
                            url: e.url.clone(),
                        })
                        .collect();
                });
                let unseen: Vec<EndpointEntry> = entries
                    .into_iter()
                    .filter(|e| {
                        let clean = normalize_base_url(&e.url);
                        !clean.is_empty() && probed_urls.insert(clean)
                    })
                    .collect();
                if !unseen.is_empty() {
                    let probes = self.probe_all_in_order(&unseen).await;
                    if let Some(winner) = probes.iter().find(|p| p.reachable).cloned() {
                        let origin = origin_of(&winner.url).unwrap_or_else(|| winner.url.clone());
                        let _ = self.prefs.update(|p| {
                            p.active_base_url = winner.url.clone();
                        });
                        all_probes.extend(probes);
                        return ResolveResult::Success {
                            base_url: winner.url,
                            origin,
                            source: format!("{sub_source}:{}", winner.kind),
                            probes: all_probes,
                        };
                    }
                    all_probes.extend(probes);
                }
            }
            Err(err) => {
                self.diag.warn("boot", &format!("subscription fetch failed: {err}"));
            }
        }

        ResolveResult::AllFailed {
            reason: if all_probes.is_empty() {
                "拉取订阅失败且无可用本地缓存，请手动填写月映服务器地址".to_string()
            } else {
                format!("全部 {} 路月映地址均无法连通，请检查网络或手动填写地址", all_probes.len())
            },
            probes: all_probes,
        }
    }

    fn spawn_background_subscription_refresh(&self, sub_url: String) {
        let prefs = self.prefs.clone();
        let diag = self.diag.clone();
        let direct = self.sub_client_direct.clone();
        let proxy = self.sub_client_proxy.clone();
        tokio::spawn(async move {
            let mut candidates = Vec::new();
            let trimmed = sub_url.trim();
            if !trimmed.is_empty() {
                candidates.push(trimmed.to_string());
            }
            let fallback_sub = default_sub_url();
            if fallback_sub != trimmed && !fallback_sub.is_empty() {
                candidates.push(fallback_sub.to_string());
            }
            for url in candidates {
                if let Ok((entries, _)) = fetch_entries_race(&direct, &proxy, &url).await {
                    let _ = prefs.update(|p| {
                        p.cached_endpoints = entries
                            .iter()
                            .map(|e| EndpointItem {
                                key: e.kind.clone(),
                                url: e.url.clone(),
                            })
                            .collect();
                    });
                    diag.info("boot", &format!("background refreshed {} endpoints", entries.len()));
                    break;
                }
            }
        });
    }

    pub async fn probe_single_url(&self, base_url: &str) -> ProbeReport {
        self.probe_single_url_with_kind(base_url, "manual").await
    }

    pub async fn probe_single_url_with_kind(&self, raw_url: &str, kind: &str) -> ProbeReport {
        let base = normalize_base_url(raw_url);
        if is_lan_host(&base) {
            self.probe_with_fallback(&self.probe_client_lan, None, &base, kind)
                .await
        } else {
            self.probe_with_fallback(
                &self.probe_client_wan_direct,
                Some(&self.probe_client_wan_proxy),
                &base,
                kind,
            )
            .await
        }
    }

    async fn probe_with_fallback(
        &self,
        direct: &Client,
        proxy: Option<&Client>,
        raw_url: &str,
        kind: &str,
    ) -> ProbeReport {
        let base = normalize_base_url(raw_url);
        let first = probe_standalone(direct, &base, kind).await;
        if first.reachable {
            return first;
        }
        if let Some(proxy_client) = proxy {
            let second = probe_standalone(proxy_client, &base, kind).await;
            if second.reachable {
                return second;
            }
        }
        first
    }

    async fn probe_all_in_order(&self, entries: &[EndpointEntry]) -> Vec<ProbeReport> {
        let mut set = tokio::task::JoinSet::new();
        for (idx, entry) in entries.iter().enumerate() {
            let url = normalize_base_url(&entry.url);
            let lan = is_lan_host(&url);
            let direct = if lan {
                self.probe_client_lan.clone()
            } else {
                self.probe_client_wan_direct.clone()
            };
            let proxy = if lan {
                None
            } else {
                Some(self.probe_client_wan_proxy.clone())
            };
            let kind = entry.kind.clone();
            set.spawn(async move {
                let first = probe_standalone(&direct, &url, &kind).await;
                let report = if first.reachable {
                    first
                } else if let Some(p) = proxy {
                    let second = probe_standalone(&p, &url, &kind).await;
                    if second.reachable { second } else { first }
                } else {
                    first
                };
                (idx, report)
            });
        }
        let mut results: Vec<(usize, ProbeReport)> = Vec::with_capacity(entries.len());
        while let Some(joined) = set.join_next().await {
            if let Ok(item) = joined {
                results.push(item);
            }
        }
        results.sort_by_key(|(idx, _)| *idx);
        results.into_iter().map(|(_, r)| r).collect()
    }

    async fn fetch_subscription_entries(
        &self,
        primary_url: &str,
    ) -> Result<(Vec<EndpointEntry>, String), String> {
        let mut candidates = Vec::new();
        let trimmed = primary_url.trim();
        if !trimmed.is_empty() {
            candidates.push(trimmed.to_string());
        }
        let fallback_sub = default_sub_url();
        if fallback_sub != trimmed && !fallback_sub.is_empty() {
            candidates.push(fallback_sub.to_string());
        }

        let mut last_err = String::from("订阅列表为空");
        for url in candidates {
            match fetch_entries_race(&self.sub_client_direct, &self.sub_client_proxy, &url).await {
                Ok(res) => return Ok(res),
                Err(e) => last_err = e,
            }
        }
        Err(last_err)
    }
}

async fn fetch_entries_race(
    direct: &Client,
    proxy: &Client,
    url: &str,
) -> Result<(Vec<EndpointEntry>, String), String> {
    let mut set: tokio::task::JoinSet<Result<(Vec<EndpointEntry>, String), String>> =
        tokio::task::JoinSet::new();

    let d1 = direct.clone();
    let p1 = proxy.clone();
    let u1 = url.to_string();
    set.spawn(async move {
        let text = match fetch_raw_text(&d1, &u1).await {
            Ok(t) => t,
            Err(_) => fetch_raw_text(&p1, &u1).await?,
        };
        let entries = parse_endpoints_json(&text);
        if entries.is_empty() {
            Err("empty raw endpoints".to_string())
        } else {
            Ok((entries, "subscription".to_string()))
        }
    });

    if let Some(api_url) = gitee_contents_api_url(url) {
        let d2 = direct.clone();
        let p2 = proxy.clone();
        set.spawn(async move {
            let decoded = match fetch_gitee_api_text(&d2, &api_url).await {
                Ok(t) => t,
                Err(_) => fetch_gitee_api_text(&p2, &api_url).await?,
            };
            let entries = parse_endpoints_json(&decoded);
            if entries.is_empty() {
                Err("empty gitee api endpoints".to_string())
            } else {
                Ok((entries, "gitee_api".to_string()))
            }
        });
    }

    let mut last_err = format!("无法拉取订阅: {url}");
    while let Some(joined) = set.join_next().await {
        match joined {
            Ok(Ok(win)) => {
                set.abort_all();
                return Ok(win);
            }
            Ok(Err(e)) => last_err = e,
            Err(e) => last_err = e.to_string(),
        }
    }
    Err(last_err)
}

async fn fetch_raw_text(client: &Client, url: &str) -> Result<String, String> {
    let resp = client
        .get(url)
        .send()
        .await
        .map_err(|e| e.to_string())?;
    if !resp.status().is_success() {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    resp.text().await.map_err(|e| e.to_string())
}

async fn fetch_gitee_api_text(client: &Client, api_url: &str) -> Result<String, String> {
    let resp = client
        .get(api_url)
        .send()
        .await
        .map_err(|e| e.to_string())?;
    if !resp.status().is_success() {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    let body = resp.text().await.map_err(|e| e.to_string())?;
    decode_gitee_api_content(&body)
}

async fn probe_standalone(client: &Client, base: &str, kind: &str) -> ProbeReport {
    if base.is_empty() {
        return ProbeReport {
            url: String::new(),
            kind: kind.to_string(),
            reachable: false,
            latency_ms: 0,
            status_code: None,
            version: String::new(),
            error: "地址为空".to_string(),
        };
    }
    let health_url = format!("{base}/api/v1/health");
    let start = Instant::now();
    match client.get(&health_url).send().await {
        Ok(resp) => {
            let latency_ms = start.elapsed().as_millis() as u64;
            let code = resp.status().as_u16();
            if !resp.status().is_success() {
                return ProbeReport {
                    url: base.to_string(),
                    kind: kind.to_string(),
                    reachable: false,
                    latency_ms,
                    status_code: Some(code),
                    version: String::new(),
                    error: format!("HTTP {code}"),
                };
            }
            let body = resp.text().await.unwrap_or_default();
            let (ok, version) = validate_health_payload(&body);
            ProbeReport {
                url: base.to_string(),
                kind: kind.to_string(),
                reachable: ok,
                latency_ms,
                status_code: Some(code),
                version,
                error: if ok {
                    String::new()
                } else {
                    "非月映服务响应".to_string()
                },
            }
        }
        Err(err) => ProbeReport {
            url: base.to_string(),
            kind: kind.to_string(),
            reachable: false,
            latency_ms: start.elapsed().as_millis() as u64,
            status_code: None,
            version: String::new(),
            error: if err.is_timeout() {
                "连接超时".to_string()
            } else {
                err.to_string()
            },
        },
    }
}

fn validate_health_payload(body: &str) -> (bool, String) {
    let Ok(val) = serde_json::from_str::<Value>(body) else {
        return (false, String::new());
    };
    let data = val.get("data").unwrap_or(&val);
    let status = data
        .get("status")
        .and_then(|v| v.as_str())
        .unwrap_or_default();
    let app = data
        .get("app")
        .and_then(|v| v.as_str())
        .unwrap_or_default();
    let version = data
        .get("version")
        .and_then(|v| v.as_str())
        .unwrap_or_default()
        .to_string();
    let ok = status.eq_ignore_ascii_case("ok") || app.eq_ignore_ascii_case("MoonCast");
    (ok, version)
}

pub fn gitee_contents_api_url(raw_url: &str) -> Option<String> {
    let parsed = Url::parse(raw_url.trim()).ok()?;
    let host = parsed.host_str()?;
    if !host.eq_ignore_ascii_case("gitee.com") {
        return None;
    }
    let parts: Vec<&str> = parsed
        .path()
        .trim_matches('/')
        .split('/')
        .filter(|s| !s.is_empty())
        .collect();
    if parts.len() < 5 || !parts[2].eq_ignore_ascii_case("raw") {
        return None;
    }
    let owner = parts[0];
    let repo = parts[1];
    let branch = parts[3];
    let file_path = parts[4..].join("/");
    Some(format!(
        "https://gitee.com/api/v5/repos/{owner}/{repo}/contents/{file_path}?ref={branch}"
    ))
}

pub fn decode_gitee_api_content(body: &str) -> Result<String, String> {
    let val: Value = serde_json::from_str(body).map_err(|e| e.to_string())?;
    let content = val
        .get("content")
        .and_then(|v| v.as_str())
        .ok_or_else(|| "missing gitee content field".to_string())?;
    let clean: String = content.chars().filter(|c| !c.is_whitespace()).collect();
    if clean.is_empty() {
        return Err("empty gitee content".to_string());
    }
    let bytes = BASE64_STANDARD
        .decode(clean.as_bytes())
        .map_err(|e| e.to_string())?;
    String::from_utf8(bytes).map_err(|e| e.to_string())
}

pub fn parse_endpoints_json(raw: &str) -> Vec<EndpointEntry> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Vec::new();
    }
    let Ok(val) = serde_json::from_str::<Value>(trimmed) else {
        return Vec::new();
    };
    if let Some(arr) = val.as_array() {
        return arr
            .iter()
            .enumerate()
            .filter_map(|(i, v)| {
                let url = normalize_base_url(v.as_str()?);
                if url.is_empty() {
                    None
                } else {
                    Some(EndpointEntry {
                        kind: format!("url{i}"),
                        url,
                    })
                }
            })
            .collect();
    }

    if let Some(urls) = val.get("urls").and_then(|v| v.as_array()) {
        let items: Vec<EndpointEntry> = urls
            .iter()
            .enumerate()
            .filter_map(|(i, v)| {
                let url = normalize_base_url(v.as_str()?);
                if url.is_empty() {
                    None
                } else {
                    Some(EndpointEntry {
                        kind: format!("url{i}"),
                        url,
                    })
                }
            })
            .collect();
        if !items.is_empty() {
            return items;
        }
    }

    if let Some(priority) = val.get("priority").and_then(|v| v.as_array()) {
        let items: Vec<EndpointEntry> = priority
            .iter()
            .enumerate()
            .filter_map(|(i, obj)| {
                let url = normalize_base_url(obj.get("url")?.as_str()?);
                if url.is_empty() {
                    return None;
                }
                let kind = obj
                    .get("key")
                    .and_then(|v| v.as_str())
                    .unwrap_or_default()
                    .to_string();
                Some(EndpointEntry {
                    kind: if kind.is_empty() { format!("p{i}") } else { kind },
                    url,
                })
            })
            .collect();
        if !items.is_empty() {
            return items;
        }
    }

    if let Some(endpoints) = val.get("endpoints").and_then(|v| v.as_array()) {
        return endpoints
            .iter()
            .enumerate()
            .filter_map(|(i, obj)| {
                let url = normalize_base_url(obj.get("url")?.as_str()?);
                if url.is_empty() {
                    return None;
                }
                let kind = obj
                    .get("key")
                    .or_else(|| obj.get("type"))
                    .and_then(|v| v.as_str())
                    .unwrap_or_default()
                    .to_string();
                Some(EndpointEntry {
                    kind: if kind.is_empty() { format!("e{i}") } else { kind },
                    url,
                })
            })
            .collect();
    }

    Vec::new()
}

fn is_lan_host(base_url: &str) -> bool {
    let Ok(parsed) = Url::parse(base_url) else {
        return false;
    };
    let Some(host) = parsed.host_str() else {
        return false;
    };
    if host.eq_ignore_ascii_case("localhost") {
        return true;
    }
    if let Ok(IpAddr::V4(v4)) = host.parse::<IpAddr>() {
        return v4.is_private() || v4.is_loopback();
    }
    false
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    #[test]
    fn converts_gitee_raw_url_to_api_v5() {
        let api = gitee_contents_api_url(
            "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/endpoints.json",
        );
        assert_eq!(
            api.as_deref(),
            Some("https://gitee.com/api/v5/repos/yueguang145/mooncast-endpoints/contents/endpoints.json?ref=master")
        );
        assert_eq!(gitee_contents_api_url("https://example.com/a/b"), None);
    }

    #[test]
    fn decodes_gitee_base64_content() {
        let raw_json = r#"{"priority":[{"key":"lan","url":"http://127.0.0.1:5220"}]}"#;
        let encoded = BASE64_STANDARD.encode(raw_json.as_bytes());
        let api_body = serde_json::json!({ "content": encoded }).to_string();
        let decoded = decode_gitee_api_content(&api_body).unwrap();
        assert_eq!(decoded, raw_json);
    }

    #[test]
    fn parses_all_four_endpoints_formats() {
        let priority = r#"{"priority":[{"key":"lan","url":"http://127.0.0.1:5220/"}]}"#;
        assert_eq!(
            parse_endpoints_json(priority),
            vec![EndpointEntry {
                kind: "lan".to_string(),
                url: "http://127.0.0.1:5220".to_string()
            }]
        );

        let endpoints = r#"{"endpoints":[{"type":"ipv4","url":"https://example.com"}]}"#;
        assert_eq!(
            parse_endpoints_json(endpoints),
            vec![EndpointEntry {
                kind: "ipv4".to_string(),
                url: "https://example.com".to_string()
            }]
        );

        let urls = r#"{"urls":["http://127.0.0.1:8080"]}"#;
        assert_eq!(parse_endpoints_json(urls).len(), 1);

        let arr = r#"["http://127.0.0.1:9090"]"#;
        assert_eq!(parse_endpoints_json(arr).len(), 1);
    }

    #[tokio::test]
    async fn probes_mock_health_and_resolves_best_endpoint() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();

        let server_task = tokio::spawn(async move {
            for _ in 0..4 {
                if let Ok((mut stream, _)) = listener.accept().await {
                    let mut buf = [0u8; 1024];
                    let _ = stream.read(&mut buf).await;
                    let req = String::from_utf8_lossy(&buf);
                    let (status, body) = if req.contains("/sub.json") {
                        (
                            "200 OK",
                            format!(
                                r#"{{"priority":[{{"key":"dead","url":"http://127.0.0.1:1"}},{{"key":"lan","url":"http://{addr}"}}]}}"#
                            ),
                        )
                    } else {
                        (
                            "200 OK",
                            r#"{"code":0,"data":{"status":"ok","app":"MoonCast","version":"1.4.6"}}"#.to_string(),
                        )
                    };
                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes()).await;
                }
            }
        });

        let dir = tempdir().unwrap();
        let prefs = Arc::new(PrefsStore::load(dir.path()));
        prefs
            .update(|p| {
                p.subscription_url = format!("http://{addr}/sub.json");
            })
            .unwrap();
        let diag = Arc::new(DiagnosticLog::new());
        let resolver = EndpointResolver::new(prefs.clone(), diag);

        let res = resolver.resolve_best_endpoint().await;
        match res {
            ResolveResult::Success {
                base_url, origin, ..
            } => {
                assert_eq!(base_url, format!("http://{addr}"));
                assert_eq!(origin, format!("http://{addr}"));
            }
            ResolveResult::AllFailed { reason, .. } => panic!("expected success, got: {reason}"),
        }

        server_task.abort();
    }
}
