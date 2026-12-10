use std::collections::HashMap;
use std::sync::Arc;
use std::time::Duration;

use reqwest::Client;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::config::models::VERSION_NAME;
use crate::config::{normalize_base_url, PrefsStore};
use crate::debug::DiagnosticLog;

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct OriginalStream {
    pub url: String,
    pub stream_302_url: String,
    pub web_playable: bool,
    pub direct_url: String,
    pub direct_headers: HashMap<String, String>,
    pub direct_no_cookie: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct TranscodeStream {
    pub resolution: String,
    pub label: String,
    pub format: String,
    pub width: i32,
    pub height: i32,
    pub size: i64,
    pub bitrate: f64,
    pub url: String,
    pub stream_302_url: String,
    pub m3u8_url: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct PlayInfoResponse {
    pub file_id: String,
    pub file_name: String,
    pub file_size: i64,
    pub recommended_mode: String,
    pub recommended_resolution: String,
    pub original: Option<OriginalStream>,
    pub transcodes: Vec<TranscodeStream>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct ShareFileItem {
    pub fid: String,
    pub file_name: String,
    pub rel_path: String,
    pub size: i64,
    pub is_video: bool,
    pub is_subtitle: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HistoryReportRequest {
    pub media_key: String,
    pub title: String,
    pub quark_fid: String,
    pub episode_name: String,
    pub position_sec: f64,
    pub duration_sec: f64,
    pub poster_path: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub share_url: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub share_pwd: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub share_fid: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct OnlineSubtitleItem {
    pub url: String,
    pub name: String,
    pub ext: String,
    pub language: String,
    pub release_tag: String,
    pub provider: String,
    pub score: f64,
    pub version_match: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct CachedSubtitleRec {
    pub id: i64,
    pub subtitle_name: String,
    pub ext: String,
    pub language: String,
    pub release_tag: String,
    pub provider: String,
    pub offset_sec: f64,
    pub use_count: i64,
    pub version_match: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AdoptedSubtitle {
    pub id: i64,
    pub subtitle_name: String,
    pub ext: String,
    pub language: String,
    pub release_tag: String,
    pub provider: String,
    pub offset_sec: f64,
    pub content: String,
}

pub fn save_subtitle_to_temp(name: &str, ext: &str, content: &str) -> Result<std::path::PathBuf, String> {
    let dir = std::env::temp_dir().join("mooncast-subs");
    std::fs::create_dir_all(&dir).map_err(|e| format!("创建字幕缓存目录失败: {e}"))?;
    let safe_name: String = name
        .chars()
        .map(|c| {
            if c.is_alphanumeric() || matches!(c, '-' | '_' | '.') {
                c
            } else {
                '_'
            }
        })
        .take(64)
        .collect();
    let safe_ext = ext.trim().trim_start_matches('.');
    let final_ext = if safe_ext.is_empty() { "srt" } else { safe_ext };
    let stem = if safe_name.is_empty() { "subtitle" } else { safe_name.as_str() };
    let ts = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0);
    let path = dir.join(format!("{stem}_{ts}.{final_ext}"));
    std::fs::write(&path, content.as_bytes()).map_err(|e| format!("写入临时字幕失败: {e}"))?;
    Ok(path)
}

pub struct MoonCastApiClient {
    prefs: Arc<PrefsStore>,
    diag: Arc<DiagnosticLog>,
    client: Client,
}

impl MoonCastApiClient {
    pub fn new(prefs: Arc<PrefsStore>, diag: Arc<DiagnosticLog>) -> Self {
        let client = Client::builder()
            .connect_timeout(Duration::from_secs(8))
            .timeout(Duration::from_secs(20))
            .http1_only()
            .no_proxy()
            .pool_idle_timeout(Duration::from_secs(30))
            .tcp_keepalive(Duration::from_secs(30))
            .user_agent(format!("MoonCastDesktop/{VERSION_NAME}"))
            .build()
            .unwrap_or_else(|_| Client::new());
        Self {
            prefs,
            diag,
            client,
        }
    }

    pub fn effective_base_url(&self, override_origin: Option<&str>) -> String {
        if let Some(origin) = override_origin {
            let clean = normalize_base_url(origin);
            if !clean.is_empty() {
                return clean;
            }
        }
        let snap = self.prefs.snapshot();
        if !snap.active_base_url.is_empty() {
            snap.active_base_url
        } else {
            snap.manual_base_url
        }
    }

    pub fn resolve_absolute_url(&self, base_url: &str, path_or_url: &str) -> String {
        let trimmed = path_or_url.trim();
        if trimmed.is_empty() {
            return String::new();
        }
        if trimmed.starts_with("http://") || trimmed.starts_with("https://") {
            return trimmed.to_string();
        }
        let base = normalize_base_url(base_url);
        if base.is_empty() {
            return trimmed.to_string();
        }
        if trimmed.starts_with('/') {
            format!("{base}{trimmed}")
        } else {
            format!("{base}/{trimmed}")
        }
    }

    pub fn auth_headers(&self, override_token: Option<&str>) -> HashMap<String, String> {
        let snap = self.prefs.snapshot();
        let mut map = HashMap::new();
        let token = override_token
            .map(|t| t.trim().to_string())
            .filter(|t| !t.is_empty())
            .unwrap_or(snap.auth_token);
        if !token.is_empty() {
            map.insert("Authorization".to_string(), format!("Bearer {token}"));
        }
        if !snap.cookie_header.is_empty() {
            map.insert("Cookie".to_string(), snap.cookie_header);
        }
        map
    }

    pub async fn get_play_info(
        &self,
        fid: &str,
        room_id: Option<&str>,
        episode_id: Option<i64>,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<PlayInfoResponse, String> {
        let base = self.effective_base_url(override_origin);
        if base.is_empty() {
            return Err("未配置月映服务器地址".to_string());
        }
        let path = match room_id.filter(|r| !r.trim().is_empty()) {
            Some(rid) => {
                let mut q = format!("/api/v1/rooms/{}/play?client=desktop", encode_uri_component(rid));
                if let Some(ep_id) = episode_id.filter(|&id| id > 0) {
                    q.push_str(&format!("&episode_id={ep_id}"));
                }
                q
            }
            None => format!("/api/v1/play/{}?client=desktop", encode_uri_component(fid)),
        };
        let data = self
            .request_json("GET", &base, &path, None, override_token)
            .await?;
        let info = parse_play_info(&base, &data);
        self.diag.info(
            "api",
            &format!(
                "get_play_info fid={} size={} orig302={} direct={} transcodes={}",
                fid,
                info.file_size,
                info.original
                    .as_ref()
                    .map(|o| !o.stream_302_url.is_empty())
                    .unwrap_or(false),
                info.original
                    .as_ref()
                    .map(|o| !o.direct_url.is_empty())
                    .unwrap_or(false),
                info.transcodes.len()
            ),
        );
        Ok(info)
    }

    pub async fn switch_share_file(
        &self,
        session_id: &str,
        share_fid: &str,
        file_name: &str,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<(PlayInfoResponse, Option<String>), String> {
        let base = self.effective_base_url(override_origin);
        if base.is_empty() {
            return Err("未配置月映服务器地址".to_string());
        }
        let path = format!(
            "/api/v1/preview/{}/switch-share-file",
            encode_uri_component(session_id)
        );
        let body = json!({
            "share_fid": share_fid,
            "file_name": file_name,
            "client_type": "desktop",
        });
        let data = self
            .request_json("POST", &base, &path, Some(body), override_token)
            .await?;
        let next_session_id = data
            .get("session")
            .and_then(|s| s.get("id"))
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string);
        let play_val = data.get("play").cloned().unwrap_or(Value::Null);
        let info = parse_play_info(&base, &play_val);
        Ok((info, next_session_id))
    }

    pub async fn prepare_preview(
        &self,
        share_url: &str,
        share_pwd: &str,
        file_ids: &[String],
        title_hint: &str,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<(PlayInfoResponse, Option<String>), String> {
        let base = self.effective_base_url(override_origin);
        if base.is_empty() {
            return Err("未配置月映服务器地址".to_string());
        }
        let body = json!({
            "share_url": share_url,
            "share_pwd": share_pwd,
            "file_ids": file_ids,
            "title_hint": title_hint,
            "client_type": "desktop",
        });
        let data = self
            .request_json("POST", &base, "/api/v1/preview/prepare", Some(body), override_token)
            .await?;
        let next_session_id = data
            .get("session")
            .and_then(|s| s.get("id"))
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string);
        let play_val = data.get("play").cloned().unwrap_or(Value::Null);
        let info = parse_play_info(&base, &play_val);
        Ok((info, next_session_id))
    }

    pub async fn inspect_share(
        &self,
        share_url: &str,
        share_pwd: &str,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<Vec<ShareFileItem>, String> {
        let base = self.effective_base_url(override_origin);
        if base.is_empty() {
            return Err("未配置月映服务器地址".to_string());
        }
        let body = json!({
            "share_url": share_url,
            "share_pwd": share_pwd,
        });
        let data = self
            .request_json("POST", &base, "/api/v1/share/inspect", Some(body), override_token)
            .await?;
        let arr = data
            .get("files")
            .and_then(|v| v.as_array())
            .cloned()
            .unwrap_or_default();
        Ok(arr
            .into_iter()
            .map(|f| ShareFileItem {
                fid: json_str(&f, "fid"),
                file_name: json_str(&f, "file_name"),
                rel_path: json_str(&f, "rel_path"),
                size: f.get("size").and_then(|v| v.as_i64()).unwrap_or(0),
                is_video: f.get("is_video").and_then(|v| v.as_bool()).unwrap_or(false),
                is_subtitle: f
                    .get("is_subtitle")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false),
            })
            .collect())
    }

    pub async fn report_history(
        &self,
        req: &HistoryReportRequest,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<(), String> {
        if req.media_key.trim().is_empty() {
            return Ok(());
        }
        let base = self.effective_base_url(override_origin);
        if base.is_empty() {
            return Err("未配置月映服务器地址".to_string());
        }
        let mut body = json!({
            "media_key": req.media_key,
            "title": req.title,
            "quark_fid": req.quark_fid,
            "episode_name": req.episode_name,
            "position_sec": req.position_sec,
            "duration_sec": req.duration_sec,
        });
        if !req.poster_path.trim().is_empty() {
            body["poster_path"] = Value::String(req.poster_path.clone());
        }
        self.request_json("PUT", &base, "/api/v1/history", Some(body), override_token)
            .await?;
        Ok(())
    }

    pub async fn preview_heartbeat(
        &self,
        session_id: &str,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<(), String> {
        if session_id.trim().is_empty() {
            return Ok(());
        }
        let base = self.effective_base_url(override_origin);
        let path = format!("/api/v1/preview/{}/heartbeat", encode_uri_component(session_id));
        self.request_json("POST", &base, &path, Some(json!({})), override_token)
            .await?;
        Ok(())
    }

    pub async fn destroy_preview(
        &self,
        session_id: &str,
        override_origin: Option<&str>,
        override_token: Option<&str>,
    ) -> Result<(), String> {
        if session_id.trim().is_empty() {
            return Ok(());
        }
        let base = self.effective_base_url(override_origin);
        let path = format!("/api/v1/preview/{}", encode_uri_component(session_id));
        self.request_json("DELETE", &base, &path, None, override_token)
            .await?;
        Ok(())
    }

    pub async fn search_online_subtitles(
        &self,
        kw: &str,
        filename: &str,
        title: &str,
    ) -> Result<Vec<OnlineSubtitleItem>, String> {
        let base = self.effective_base_url(None);
        let mut params = Vec::new();
        if !kw.trim().is_empty() {
            params.push(format!("kw={}", encode_uri_component(kw.trim())));
        }
        if !filename.trim().is_empty() {
            params.push(format!("filename={}", encode_uri_component(filename.trim())));
        }
        if !title.trim().is_empty() {
            params.push(format!("title={}", encode_uri_component(title.trim())));
        }
        let path = format!("/api/v1/subtitles/online/search?{}", params.join("&"));
        let data = self.request_json("GET", &base, &path, None, None).await?;
        let arr = data
            .get("items")
            .or_else(|| data.get("candidates"))
            .and_then(|v| v.as_array())
            .cloned()
            .unwrap_or_default();
        Ok(arr
            .into_iter()
            .map(|o| OnlineSubtitleItem {
                url: json_str(&o, "url"),
                name: json_str(&o, "name"),
                ext: json_str(&o, "ext"),
                language: json_str(&o, "language"),
                release_tag: json_str(&o, "release_tag"),
                provider: json_str(&o, "provider"),
                score: o.get("score").and_then(|v| v.as_f64()).unwrap_or(0.0),
                version_match: o
                    .get("version_match")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false),
            })
            .collect())
    }

    pub async fn list_cached_subtitles(
        &self,
        title: &str,
        filename: &str,
    ) -> Result<Vec<CachedSubtitleRec>, String> {
        let base = self.effective_base_url(None);
        let mut params = Vec::new();
        if !title.trim().is_empty() {
            params.push(format!("title={}", encode_uri_component(title.trim())));
        }
        if !filename.trim().is_empty() {
            params.push(format!("filename={}", encode_uri_component(filename.trim())));
        }
        let path = format!("/api/v1/subtitles/cached?{}", params.join("&"));
        let data = self.request_json("GET", &base, &path, None, None).await?;
        let arr = data
            .get("items")
            .and_then(|v| v.as_array())
            .cloned()
            .unwrap_or_default();
        Ok(arr
            .into_iter()
            .map(|o| CachedSubtitleRec {
                id: o.get("id").and_then(|v| v.as_i64()).unwrap_or(0),
                subtitle_name: json_str(&o, "subtitle_name"),
                ext: json_str(&o, "ext"),
                language: json_str(&o, "language"),
                release_tag: json_str(&o, "release_tag"),
                provider: json_str(&o, "provider"),
                offset_sec: o.get("offset_sec").and_then(|v| v.as_f64()).unwrap_or(0.0),
                use_count: o.get("use_count").and_then(|v| v.as_i64()).unwrap_or(0),
                version_match: o
                    .get("version_match")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false),
            })
            .collect())
    }

    pub async fn get_cached_subtitle_content(&self, id: i64) -> Result<AdoptedSubtitle, String> {
        let base = self.effective_base_url(None);
        let path = format!("/api/v1/subtitles/cached/{id}/content");
        let o = self.request_json("GET", &base, &path, None, None).await?;
        Ok(AdoptedSubtitle {
            id: o.get("id").and_then(|v| v.as_i64()).unwrap_or(id),
            subtitle_name: json_str(&o, "subtitle_name"),
            ext: json_str(&o, "ext"),
            language: json_str(&o, "language"),
            release_tag: json_str(&o, "release_tag"),
            provider: json_str(&o, "provider"),
            offset_sec: o.get("offset_sec").and_then(|v| v.as_f64()).unwrap_or(0.0),
            content: json_str(&o, "content"),
        })
    }

    pub async fn adopt_online_subtitle(
        &self,
        item: &OnlineSubtitleItem,
        title: &str,
        filename: &str,
        offset_sec: f64,
    ) -> Result<AdoptedSubtitle, String> {
        let base = self.effective_base_url(None);
        let body = json!({
            "url": item.url,
            "subtitle_name": item.name,
            "ext": item.ext,
            "language": item.language,
            "provider": item.provider,
            "title": title,
            "filename": filename,
            "offset_sec": offset_sec,
        });
        let o = self
            .request_json("POST", &base, "/api/v1/subtitles/online/adopt", Some(body), None)
            .await?;
        Ok(AdoptedSubtitle {
            id: o.get("id").and_then(|v| v.as_i64()).unwrap_or(0),
            subtitle_name: json_str(&o, "subtitle_name"),
            ext: json_str(&o, "ext"),
            language: json_str(&o, "language"),
            release_tag: json_str(&o, "release_tag"),
            provider: json_str(&o, "provider"),
            offset_sec: o.get("offset_sec").and_then(|v| v.as_f64()).unwrap_or(0.0),
            content: json_str(&o, "content"),
        })
    }

    fn is_transient_transport_error(err: &reqwest::Error) -> bool {
        err.is_connect() || err.is_request() || err.is_timeout() || err.is_body()
    }

    fn format_reqwest_error(err: &reqwest::Error) -> String {
        let mut msg = err.to_string();
        let mut cur: Option<&(dyn std::error::Error + 'static)> = std::error::Error::source(err);
        while let Some(src) = cur {
            msg.push_str(&format!(" | caused by: {src}"));
            cur = src.source();
        }
        msg
    }

    async fn raw_send(
        &self,
        method: &str,
        url: &str,
        headers: &HashMap<String, String>,
        body: Option<&Value>,
    ) -> Result<reqwest::Response, reqwest::Error> {
        let mut req = match method {
            "POST" => self.client.post(url),
            "PUT" => self.client.put(url),
            "DELETE" => self.client.delete(url),
            _ => self.client.get(url),
        };
        for (k, v) in headers {
            req = req.header(k, v);
        }
        if let Some(json_body) = body {
            req = req.json(json_body);
        }
        req.send().await
    }

    async fn send_with_retry(
        &self,
        method: &str,
        url: &str,
        headers: &HashMap<String, String>,
        body: Option<&Value>,
    ) -> Result<reqwest::Response, String> {
        match self.raw_send(method, url, headers, body).await {
            Ok(resp) => Ok(resp),
            Err(e) if Self::is_transient_transport_error(&e) => {
                tokio::time::sleep(Duration::from_millis(250)).await;
                self.raw_send(method, url, headers, body)
                    .await
                    .map_err(|e| Self::format_reqwest_error(&e))
            }
            Err(e) => Err(Self::format_reqwest_error(&e)),
        }
    }

    async fn request_json(
        &self,
        method: &str,
        base_url: &str,
        path: &str,
        body: Option<Value>,
        override_token: Option<&str>,
    ) -> Result<Value, String> {
        let url = self.resolve_absolute_url(base_url, path);
        let headers = self.auth_headers(override_token);
        let resp = if matches!(method, "GET" | "POST") {
            self.send_with_retry(method, &url, &headers, body.as_ref())
                .await?
        } else {
            self.raw_send(method, &url, &headers, body.as_ref())
                .await
                .map_err(|e| Self::format_reqwest_error(&e))?
        };
        let status = resp.status();
        let text = resp
            .text()
            .await
            .map_err(|e| Self::format_reqwest_error(&e))?;
        if !status.is_success() {
            return Err(format!("HTTP {}: {}", status.as_u16(), text));
        }
        let val: Value = serde_json::from_str(&text).map_err(|e| e.to_string())?;
        if let Some(code) = val.get("code").and_then(|v| v.as_i64()) {
            if code != 0 {
                let msg = val
                    .get("message")
                    .or_else(|| val.get("msg"))
                    .and_then(|v| v.as_str())
                    .unwrap_or("API error");
                return Err(format!("API code {code}: {msg}"));
            }
            return Ok(val.get("data").cloned().unwrap_or(Value::Null));
        }
        Ok(val)
    }
}

fn parse_play_info(base_url: &str, val: &Value) -> PlayInfoResponse {
    let resolve = |raw: String| -> String {
        let trimmed = raw.trim();
        if trimmed.is_empty() {
            return String::new();
        }
        if trimmed.starts_with("http://") || trimmed.starts_with("https://") {
            return trimmed.to_string();
        }
        let b = normalize_base_url(base_url);
        if b.is_empty() {
            trimmed.to_string()
        } else if trimmed.starts_with('/') {
            format!("{b}{trimmed}")
        } else {
            format!("{b}/{trimmed}")
        }
    };

    let original = val.get("original").and_then(|o| {
        if o.is_null() {
            return None;
        }
        let mut direct_headers = HashMap::new();
        if let Some(obj) = o.get("direct_headers").and_then(|h| h.as_object()) {
            for (k, v) in obj {
                if let Some(vs) = v.as_str() {
                    if !vs.trim().is_empty() {
                        direct_headers.insert(k.clone(), vs.to_string());
                    }
                }
            }
        }
        Some(OriginalStream {
            url: resolve(json_str(o, "url")),
            stream_302_url: resolve(json_str(o, "stream_302_url")),
            web_playable: o
                .get("web_playable")
                .and_then(|v| v.as_bool())
                .unwrap_or(false),
            direct_url: json_str(o, "direct_url"),
            direct_headers,
            direct_no_cookie: o
                .get("direct_no_cookie")
                .and_then(|v| v.as_bool())
                .unwrap_or(true),
        })
    });

    let transcodes = val
        .get("transcodes")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .map(|t| TranscodeStream {
                    resolution: json_str(t, "resolution"),
                    label: json_str(t, "label"),
                    format: json_str(t, "format"),
                    width: t.get("width").and_then(|v| v.as_i64()).unwrap_or(0) as i32,
                    height: t.get("height").and_then(|v| v.as_i64()).unwrap_or(0) as i32,
                    size: t.get("size").and_then(|v| v.as_i64()).unwrap_or(0),
                    bitrate: t.get("bitrate").and_then(|v| v.as_f64()).unwrap_or(0.0),
                    url: resolve(json_str(t, "url")),
                    stream_302_url: resolve(json_str(t, "stream_302_url")),
                    m3u8_url: resolve(json_str(t, "m3u8_url")),
                })
                .collect()
        })
        .unwrap_or_default();

    PlayInfoResponse {
        file_id: json_str(val, "file_id"),
        file_name: json_str(val, "file_name"),
        file_size: val.get("file_size").and_then(|v| v.as_i64()).unwrap_or(0),
        recommended_mode: json_str(val, "recommended_mode"),
        recommended_resolution: json_str(val, "recommended_resolution"),
        original,
        transcodes,
    }
}

fn json_str(val: &Value, key: &str) -> String {
    val.get(key)
        .and_then(|v| v.as_str())
        .unwrap_or_default()
        .to_string()
}

pub fn encode_uri_component(raw: &str) -> String {
    url::form_urlencoded::byte_serialize(raw.as_bytes()).collect()
}
