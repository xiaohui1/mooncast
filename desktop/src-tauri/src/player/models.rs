use serde::{Deserialize, Deserializer, Serialize};

fn deserialize_null_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    T: Default + Deserialize<'de>,
    D: Deserializer<'de>,
{
    let opt = Option::deserialize(deserializer)?;
    Ok(opt.unwrap_or_default())
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerEpisodeArg {
    pub fid: String,
    #[serde(default)]
    pub share_fid: Option<String>,
    pub name: String,
    #[serde(default)]
    pub file_name: Option<String>,
    #[serde(default)]
    pub size: Option<i64>,
    #[serde(default)]
    pub episode_id: Option<i64>,
    #[serde(default)]
    pub id: Option<i64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CloudSubtitle {
    #[serde(default)]
    pub fid: String,
    #[serde(default)]
    pub file_name: String,
    pub url: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerLaunchArgs {
    pub mode: String, // "library" | "preview" | "room"
    pub title: String,
    pub fid: String,
    pub media_key: String,
    #[serde(default)]
    pub media_id: Option<i64>,
    #[serde(default)]
    pub session_id: Option<String>,
    #[serde(default)]
    pub room_id: Option<String>,
    #[serde(default)]
    pub episode_id: Option<i64>,
    #[serde(default)]
    pub is_host: Option<bool>,
    #[serde(default)]
    pub allow_member_control: Option<bool>,
    #[serde(default)]
    pub current_user_id: Option<i64>,
    #[serde(default)]
    pub poster_path: Option<String>,
    #[serde(default)]
    pub resume_sec: Option<f64>,
    #[serde(default)]
    pub current_index: usize,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub episodes: Vec<PlayerEpisodeArg>,
    #[serde(default, deserialize_with = "deserialize_null_default")]
    pub subtitles: Vec<CloudSubtitle>,
    #[serde(default)]
    pub share_url: Option<String>,
    #[serde(default)]
    pub share_pwd: Option<String>,
    #[serde(default)]
    pub server_origin: String,
    #[serde(default)]
    pub auth_token: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct TrackInfo {
    pub id: i64,
    pub kind: String, // "audio" | "sub" | "video"
    pub title: String,
    pub lang: String,
    pub codec: String,
    pub selected: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct QualityOption {
    pub id: String,
    pub label: String,
    pub url: String,
    pub is_original: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlaybackState {
    pub active: bool,
    pub title: String,
    pub current_fid: String,
    #[serde(default)]
    pub episode_id: i64,
    pub episode_name: String,
    pub file_name: String,
    pub current_index: usize,
    pub position_sec: f64,
    pub duration_sec: f64,
    pub paused: bool,
    pub volume: f64,
    pub speed: f64,
    pub decoder_mode: String,
    pub active_quality: String,
    pub episodes: Vec<PlayerEpisodeArg>,
    pub qualities: Vec<QualityOption>,
    pub audio_tracks: Vec<TrackInfo>,
    pub subtitle_tracks: Vec<TrackInfo>,
    pub proxy_speed_bps: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerClosedPayload {
    pub media_key: String,
    pub position_sec: f64,
    pub duration_sec: f64,
    pub episode_name: String,
}
