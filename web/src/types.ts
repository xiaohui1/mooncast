export type NavTab = 'home' | 'explore' | 'library' | 'subscriptions' | 'history' | 'settings' | 'mine';
export type UserRole = 'guest' | 'user' | 'admin';

export interface UserMe {
  authenticated: boolean;
  id?: number;
  username?: string;
  display_name?: string;
  role: UserRole;
  allow_register: boolean;
  require_login?: boolean;
  guest_search_enabled?: boolean;
  session_expired?: boolean;
  tmp_quark_path?: string;
  library_quark_path?: string;
  guest_hourly_limit?: string;
  guest_daily_limit?: string;
  guest_max_concurrent?: string;
  preview_cache_hours?: string;
  preview_cache_max_gb?: string;
}

export interface AdminUser {
  id: number;
  username: string;
  display_name: string;
  role: 'admin' | 'user';
  disabled: boolean;
  created_at: number;
  updated_at: number;
}

export type CacheClearScope = 'search' | 'douban' | 'posters' | 'subtitles';

export type AdminStorageScope = 'active' | 'history_cached' | 'normal_cached' | 'library';

export interface AdminPreviewSessionDetail {
  id: string;
  user_id: number;
  username: string;
  file_name: string;
  media_type: string;
  status: string;
  category: 'active' | 'history_cached' | 'normal_cached';
  total_bytes: number;
  file_count: number;
  last_heartbeat_at: number;
  last_watch_at: number;
  created_at: number;
  quark_tmp_dir_fid: string;
}

export interface AdminLibraryStorageItem {
  id: number;
  user_id: number;
  username: string;
  title: string;
  media_type: 'movie' | 'tv' | string;
  year: string;
  episode_count: number;
  total_bytes: number;
  quark_dir_fid: string;
  updated_at: number;
}

export interface PreviewPoolStats {
  total_bytes: number;
  max_bytes: number;
  cache_hours: number;
  active_count: number;
  normal_cached_count: number;
  normal_cached_bytes: number;
  history_cached_count: number;
  history_cached_bytes: number;
}

export interface LibraryPoolStats {
  total_bytes: number;
  item_count: number;
  movie_count: number;
  tv_count: number;
  unique_files: number;
}

export interface AdminCacheStats {
  search: {
    disk_bytes: number;
    disk_files: number;
    pool_count: number;
    checker_count: number;
  };
  douban: {
    disk_bytes: number;
    disk_files: number;
    mem_count: number;
    updated_at: number;
  };
  posters: {
    disk_bytes: number;
    disk_files: number;
    protected_files?: number;
    clearable_files?: number;
  };
  subtitles: {
    disk_bytes: number;
    disk_files: number;
    record_count: number;
  };
  preview_pool?: PreviewPoolStats;
  library_pool?: LibraryPoolStats;
}

export type CacheStats = AdminCacheStats;

export interface OnlineSubtitleCandidate {
  url: string;
  name: string;
  ext: string;
  language: string;
  release_tag: string;
  provider: string;
  score: number;
  version_match: boolean;
}

export interface CachedSubtitleRec {
  id: number;
  subtitle_name: string;
  ext: string;
  language: string;
  release_tag: string;
  provider: string;
  offset_sec: number;
  use_count: number;
  version_match: boolean;
  updated_at: number;
}

export interface AdoptedSubtitle {
  id: number;
  subtitle_name: string;
  ext: string;
  language: string;
  release_tag: string;
  provider: string;
  offset_sec: number;
  content: string;
}

export interface SearchItem {
  url: string;
  password: string;
  title: string;
  source: string;
  datetime: string;
  tags: string[];
  score: number;
  episode_count?: number;
  season_span?: number;
  share_size?: number;
  unit_size_bytes?: number;
  verified?: boolean;
  check_status?: string;
}

export interface SearchStats {
  total: number;
  plugin_count: number;
  channel_count: number;
  tg_reachable: boolean;
  tg_reason: string;
  verified_count?: number;
  filtered_invalid?: number;
  filtered_noise?: number;
}

export interface SearchOutput {
  items: SearchItem[];
  stats: SearchStats;
  next_cursor?: number;
  has_more?: boolean;
}

export interface ShareFileItem {
  fid: string;
  file_name: string;
  size: number;
  is_dir: boolean;
  share_fid_token: string;
  rel_path: string;
  is_video: boolean;
  is_subtitle?: boolean;
}

export interface CloudSubtitle {
  fid: string;
  file_name: string;
  url: string;
}

export interface SubtitleBinding {
  media_key: string;
  video_fid: string;
  subtitle_fid: string;
  subtitle_name: string;
  source?: string;
  updated_at?: number;
}

export interface InspectResult {
  title: string;
  pwd_id: string;
  files: ShareFileItem[];
}

export interface SavedPreviewFile {
  fid: string;
  file_name: string;
  size: number;
  is_video: boolean;
  is_subtitle?: boolean;
}

export interface PreviewSession {
  id: string;
  share_url: string;
  share_pwd: string;
  share_sub_path?: string;
  quark_tmp_dir_fid: string;
  primary_fid: string;
  file_name: string;
  files: SavedPreviewFile[];
  media_type: 'movie' | 'tv';
  status: string;
  last_heartbeat_at: number;
  created_at: number;
}

export interface TranscodeStream {
  resolution: string;
  label: string;
  format: string;
  width: number;
  height: number;
  size: number;
  bitrate: number;
  url: string;
  stream_302_url: string;
  m3u8_url?: string;
}

export interface OriginalStream {
  url: string;
  headers?: Record<string, string>;
  web_playable: boolean;
  stream_302_url: string;
}

export interface PlayResponse {
  file_id: string;
  file_name: string;
  file_size: number;
  container: string;
  recommended_mode: 'transcode' | 'original';
  recommended_resolution?: string;
  original?: OriginalStream;
  transcodes: TranscodeStream[];
}

export interface PrepareResponse {
  session: PreviewSession;
  play: PlayResponse;
  subtitles?: CloudSubtitle[];
}

export interface MediaEpisode {
  id: number;
  media_item_id: number;
  season_num: number;
  episode_num: number;
  title: string;
  overview: string;
  still_path: string;
  quark_fid: string;
  file_name: string;
  folder_name?: string;
  file_size: number;
  created_at: number;
}

export interface MediaItem {
  id: number;
  user_id?: number;
  tmdb_id: number;
  media_type: 'movie' | 'tv';
  title: string;
  original_title: string;
  year: string;
  overview: string;
  poster_path: string;
  backdrop_path: string;
  rating: number;
  genres: string;
  quark_dir_fid: string;
  share_url: string;
  share_sub_path?: string;
  tracking_enabled?: boolean;
  created_at: number;
  updated_at: number;
  episode_count?: number;
  episodes?: MediaEpisode[];
}

export interface TMDBSearchHit {
  tmdb_id: number;
  douban_id?: string;
  source?: string;
  media_type: 'movie' | 'tv';
  title: string;
  original_title: string;
  year: string;
  overview: string;
  poster_url: string;
  rating: number;
}

export interface ScraperSources {
  host_kind: string;
  local_status: string;
  detail_status: string;
  order: string[];
  sources: { id: string; available: boolean; reason: string; keyword_types: string[] }[];
}

export interface FnosOAuthInfo {
  authorize_url: string;
  desktop_url: string;
  client_id: string;
  redirect_uri: string;
  same_host_hint: boolean;
}

export interface ScraperCandidate extends TMDBSearchHit {
  source: string;
  source_id: string;
  poster_path?: string;
  season_count?: number;
}

export interface ScraperDetail {
  title: string;
  year: string;
  overview: string;
  poster_path?: string;
  genres?: string;
  rating?: number;
  season_count?: number;
  director?: string;
  cast?: string;
}

export interface TVSubscription {
  id: number;
  user_id?: number;
  media_item_id: number;
  task_name: string;
  share_url: string;
  share_pwd: string;
  share_sub_path?: string;
  target_dir_fid: string;
  target_path: string;
  include_regex: string;
  replace_pattern: string;
  run_weeks: string;
  end_date: string;
  last_check_at: number;
  last_episode_count: number;
  last_status: string;
  enabled: boolean;
  created_at: number;
}

export interface WatchHistoryItem {
  id: number;
  user_id: number;
  media_key: string;
  title: string;
  poster_path: string;
  quark_fid: string;
  share_url?: string;
  share_pwd?: string;
  share_fid?: string;
  tmdb_id?: number;
  episode_name: string;
  position_sec: number;
  duration_sec: number;
  updated_at: number;
}

export interface SkipMark {
  user_id?: number;
  media_key: string;
  intro_sec: number;
  outro_sec: number;
  updated_at?: number;
}

export interface QuarkCircuitStatus {
  state: 'closed' | 'open' | 'half_open';
  reason: string;
  raw_error: string;
  opened_at: number;
  next_probe_at: number;
  backoff_step: number;
  blocked_count: number;
  last_probe_at: number;
  last_recovered_at: number;
}

export interface QuarkTVStatus {
  bound: boolean;
  device_id: string;
  tv_uid: string;
  tv_nickname: string;
  preferred_resolution: string;
  allow_dolby: boolean;
  original_stream_mode?: 'tv_nocookie' | 'pc_direct';
  token_expires_at: number;
}

export interface QuarkProfile {
  user_id: string;
  nickname: string;
  membership: string;
  used_bytes: number;
  total_bytes: number;
}

export interface SettingsResponse {
  scraper_source_order?: string[];
  admin_username: string;
  allow_register: boolean;
  require_login?: boolean;
  guest_search_enabled?: boolean;
  tmp_quark_path?: string;
  library_quark_path?: string;
  guest_hourly_limit?: string;
  guest_daily_limit?: string;
  guest_max_concurrent?: string;
  guest_max_resolution?: string;
  preview_cache_hours?: string;
  preview_cache_max_gb?: string;
  has_quark_cookie: boolean;
  quark_cookie_preview: string;
  quark_cookie_status?: string;
  quark_cookie_reason?: string;
  quark_circuit?: QuarkCircuitStatus;
  original_stream_mode?: 'tv_nocookie' | 'pc_direct';
  quarktv: QuarkTVStatus;
  fnos_media_url?: string;
  has_fnos_cookie?: boolean;
  fnos_cookie_preview?: string;
  tmdb_api_key_preview: string;
  has_tmdb_key: boolean;
  tmdb_api_host: string;
  tmdb_image_host: string;
  tmdb_language: string;
  tmdb_proxy_url: string;
  log_retention_days?: string;
  pansou_proxy: string;
  pansou_stats: SearchStats;
  pansou_enabled_plugins: string[];
  pansou_all_plugins: string[];
  pansou_channels_count: number;
}


export interface DoubanTab {
  id: string;
  name: string;
}

export interface DoubanItem {
  id: string;
  title: string;
  poster_url: string;
  rating: number;
  remarks: string;
  year: string;
  subtitle: string;
  media_type: 'movie' | 'tv';
}

export interface DoubanCategoryResponse {
  tab_id: string;
  page: number;
  total: number;
  has_more: boolean;
  items: DoubanItem[];
}

export interface DoubanHomeResponse {
  tabs: DoubanTab[];
  active_tab: string;
  category: DoubanCategoryResponse;
}

export interface LogDaySummary {
  date: string;
  server_bytes: number;
  player_bytes: number;
  total_bytes: number;
}

export interface PlayerLogPayload {
  level?: string;
  stage: string;
  file_id?: string;
  file_name?: string;
  resolution?: string;
  format?: string;
  stream_url?: string;
  error_code?: number;
  error_name?: string;
  error_message: string;
  network_state?: number;
  ready_state?: number;
  page_origin?: string;
  detail?: string;
}


export type LogLevel = 'all' | 'action' | 'warn' | 'error';

export interface LogRecord {
  ts: string;
  level: 'action' | 'warn' | 'error';
  raw_level: string;
  category: 'player' | 'server';
  module: string;
  user?: string;
  title: string;
  detail?: string;
}

export interface LogLevelCounts {
  all: number;
  action: number;
  warn: number;
  error: number;
}

export interface LogFacetItem {
  name: string;
  count: number;
  is_system?: boolean;
}

export interface LogFacets {
  modules: LogFacetItem[];
  users: LogFacetItem[];
}

export interface LogQueryParams {
  start_date?: string;
  end_date?: string;
  date?: string;
  category?: 'all' | 'player' | 'server';
  level?: LogLevel;
  module?: string;
  user?: string;
  q?: string;
  offset?: number;
  limit?: number;
}

export interface LogQueryResponse {
  date?: string;
  start_date: string;
  end_date: string;
  matched_days: number;
  category: string;
  level: string;
  total: number;
  offset: number;
  limit: number;
  has_more: boolean;
  truncated: boolean;
  counts: LogLevelCounts;
  facets: LogFacets;
  records: LogRecord[];
}

export interface TrackSchedule {
  mode: 'daily' | 'weekly';
  days: number[];
  time: string;
}

export interface RoomMember {
  user_id: number;
  username: string;
  display_name: string;
  role: 'host' | 'member';
}

export interface RoomState {
  room_id: string;
  host_user_id: number;
  allow_member_control: boolean;
  max_members: number;
  media_item_id: number;
  episode_id: number;
  fid: string;
  episode_name: string;
  playing: boolean;
  position_sec: number;
  playback_rate: number;
  preferred_resolution: string;
  subtitle_key: string;
  updated_at_ms: number;
  updated_by_user_id: number;
  version: number;
}

export interface RoomSnapshot {
  room_id: string;
  share_path: string;
  role: 'host' | 'member';
  state: RoomState;
  media: MediaItem;
  episodes: MediaEpisode[];
  members: RoomMember[];
  member_count: number;
  max_members: number;
  is_full: boolean;
}

export interface RoomWSMessage {
  type: 'welcome' | 'state_sync' | 'permission_update' | 'members_update' | 'room_dissolved' | 'error' | 'sync_pong';
  client_ts_ms?: number;
  server_time_ms?: number;
  role?: 'host' | 'member';
  state?: RoomState;
  members?: RoomMember[];
  count?: number;
  max_members?: number;
  operator?: string;
  action?: string;
  allow_member_control?: boolean;
  reason?: string;
  code?: string;
  message?: string;
}
