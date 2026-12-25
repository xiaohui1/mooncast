import type {
  AdminCacheStats,
  AdminLibraryStorageItem,
  AdminPreviewSessionDetail,
  AdminStorageScope,
  AdminUser,
  AdoptedSubtitle,
  CacheClearScope,
  CachedSubtitleRec,
  CloudSubtitle,
  DoubanCategoryResponse,
  DoubanHomeResponse,
  InspectResult,
  LogDaySummary,
  LogQueryParams,
  LogQueryResponse,
  MediaItem,
  OnlineSubtitleCandidate,
  PlayerLogPayload,
  PlayResponse,
  PrepareResponse,
  QuarkProfile,
  QuarkTVStatus,
  RoomSnapshot,
  SearchOutput,
  SettingsResponse,
  SkipMark,
  SubtitleBinding,
  TMDBSearchHit,
  ScraperSources,
  ScraperCandidate,
  ScraperDetail,
  TVSubscription,
  TrackSchedule,
  UserMe,
  WatchHistoryItem,
} from './types';

export class ApiError extends Error {
  status: number;
  errCode?: string;
  payload?: Record<string, unknown>;
  constructor(status: number, message: string, errCode?: string, payload?: Record<string, unknown>) {
    super(message);
    this.status = status;
    this.errCode = errCode;
    this.payload = payload;
  }
}

let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'include',
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers || {}),
    },
  });
  const json = await res.json().catch(() => null);
  if (!res.ok) {
    if (res.status === 401 && onUnauthorized && !path.includes('/auth/login') && !path.includes('/auth/register')) {
      onUnauthorized();
    }
    const errCode =
      json?.err_code || json?.errCode || (res.status === 410 ? 'share_invalid' : undefined);
    const fallbackMsg =
      res.status === 410 ? '该夸克分享链接已失效或被取消' : `请求失败 (${res.status})`;
    throw new ApiError(res.status, json?.message || fallbackMsg, errCode, json ?? undefined);
  }
  return (json?.data ?? json) as T;
}

export function isShareInvalidError(err: unknown): boolean {
  if (err instanceof ApiError) {
    if (err.status === 410 || err.errCode === 'share_invalid') return true;
  }
  const msg = err instanceof Error ? err.message : String(err || '');
  return (
    msg.includes('已失效') ||
    msg.includes('41012') ||
    msg.includes('取消了分享') ||
    msg.includes('已过期')
  );
}

export const api = {
  me: () => request<UserMe>('/api/v1/auth/me'),
  publicStats: () =>
    request<{
      plugin_count: number;
      channel_count: number;
      tg_reachable: boolean;
      allow_register: boolean;
      require_login?: boolean;
      guest_search_enabled?: boolean;
    }>('/api/v1/public/stats'),
  login: (username: string, password: string) =>
    request<UserMe & { token: string }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  getAuthCaptcha: () =>
    request<{ captcha_id: string; image_data: string }>('/api/v1/auth/captcha'),
  register: (
    username: string,
    display_name: string,
    password: string,
    captcha_id: string,
    captcha_code: string
  ) =>
    request<UserMe & { token: string }>('/api/v1/auth/register', {
      method: 'POST',
      body: JSON.stringify({ username, display_name, password, captcha_id, captcha_code }),
    }),
  logout: () => request<{ ok: boolean }>('/api/v1/auth/logout', { method: 'POST' }),
  updateProfile: (display_name: string) =>
    request<AdminUser>('/api/v1/auth/profile', { method: 'PUT', body: JSON.stringify({ display_name }) }),
  changePassword: (current_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),

  doubanHome: () => request<DoubanHomeResponse>('/api/v1/douban/home'),
  doubanCategory: (id: string, page = 1) =>
    request<DoubanCategoryResponse>(`/api/v1/douban/category?id=${encodeURIComponent(id)}&page=${page}`),
  reportPlayerLog: (payload: PlayerLogPayload) =>
    fetch('/api/v1/logs/player', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }).catch(() => {}),

  search: (
    kw: string,
    refresh = false,
    opts?: { cursor?: number; limit?: number; signal?: AbortSignal }
  ) => {
    const cursor = opts?.cursor ?? 0;
    const limit = opts?.limit ?? 20;
    return request<SearchOutput>(
      `/api/v1/search?kw=${encodeURIComponent(kw)}&refresh=${refresh ? '1' : '0'}&cursor=${cursor}&limit=${limit}`,
      opts?.signal ? { signal: opts.signal } : undefined
    );
  },

  inspectShare: (share_url: string, share_pwd = '') =>
    request<InspectResult>('/api/v1/share/inspect', {
      method: 'POST',
      body: JSON.stringify({ share_url, share_pwd }),
    }),

  preparePreview: (payload: {
    share_url: string;
    share_pwd?: string;
    file_ids?: string[];
    title_hint?: string;
    media_type?: 'movie' | 'tv';
  }) =>
    request<PrepareResponse>('/api/v1/preview/prepare', {
      method: 'POST',
      body: JSON.stringify({ ...payload, client_type: 'web' }),
    }),

  heartbeatPreview: (id: string) =>
    request<{ ok: boolean }>(`/api/v1/preview/${encodeURIComponent(id)}/heartbeat`, { method: 'POST' }),

  destroyPreview: (id: string, keepalive = false, force = false) =>
    fetch(`/api/v1/preview/${encodeURIComponent(id)}${force ? '?force=1' : ''}`, {
      method: 'DELETE',
      credentials: 'include',
      keepalive,
    }),

  switchShareFile: (id: string, payload: { share_fid: string; file_name: string }) =>
    request<PrepareResponse>(`/api/v1/preview/${encodeURIComponent(id)}/switch-share-file`, {
      method: 'POST',
      body: JSON.stringify({ ...payload, client_type: 'web' }),
    }),

  fetchShareSubtitle: (id: string, share_fid: string) =>
    request<CloudSubtitle>(`/api/v1/preview/${encodeURIComponent(id)}/subtitle`, {
      method: 'POST',
      body: JSON.stringify({ share_fid }),
    }),

  collectShareDirect: (payload: {
    share_url: string;
    share_pwd?: string;
    file_ids: string[];
    source?: string;
    source_id?: string;
    year?: string;
    title: string;
    media_type?: 'movie' | 'tv';
    enable_tracking?: boolean;
    share_sub_path?: string;
  }) =>
    request<{ media_item: MediaItem; subscription?: TVSubscription }>('/api/v1/share/collect', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  getLibrarySubtitles: (id: number) =>
    request<CloudSubtitle[]>(`/api/v1/library/${id}/subtitles`),

  getSubtitleBinding: (mediaKey: string, videoFid: string) =>
    request<SubtitleBinding | null>(
      `/api/v1/subtitle-binding?media_key=${encodeURIComponent(mediaKey)}&video_fid=${encodeURIComponent(videoFid)}`
    ),
  saveSubtitleBinding: (payload: {
    media_key: string;
    video_fid: string;
    subtitle_fid: string;
    subtitle_name: string;
    source?: string;
  }) =>
    request<SubtitleBinding>('/api/v1/subtitle-binding', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  collectPreview: (
    id: string,
    payload: {
      media_type: 'movie' | 'tv';
      title: string;
      tmdb_id?: number;
      source?: string;
      source_id?: string;
      year?: string;
      enable_tracking?: boolean;
      extra_file_ids?: string[];
      share_sub_path?: string;
    }
  ) =>
    request<{ media_item: MediaItem; subscription?: TVSubscription }>(
      `/api/v1/preview/${encodeURIComponent(id)}/collect`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  resolvePlay: (fid: string) =>
    request<PlayResponse>(`/api/v1/play/${encodeURIComponent(fid)}?client=web`),

  listLibrary: (type = 'all', q = '') =>
    request<MediaItem[]>(`/api/v1/library?type=${encodeURIComponent(type)}&q=${encodeURIComponent(q)}`),

  getLibraryItem: (id: number) => request<MediaItem>(`/api/v1/library/${id}`),

  rescrapeLibraryItem: (id: number, payload: { source?: string; source_id?: string; title?: string; tmdb_id?: number; douban_id?: string; poster_url?: string; year?: string; media_type?: 'movie' | 'tv' }) =>
    request<MediaItem & { merged?: boolean }>(`/api/v1/library/${id}/scrape`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  splitLibrarySeason: (id: number, payload: { season_num: number; title: string }) =>
    request<MediaItem>(`/api/v1/library/${id}/split-season`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),


  toggleLibraryTrack: (id: number, enabled: boolean) =>
    request<{ tracking_enabled: boolean; subscription: TVSubscription }>(`/api/v1/library/${id}/track`, {
      method: 'POST',
      body: JSON.stringify({ enabled }),
    }),
  checkLibraryUpdate: (id: number) =>
    request<{ added_count: number; added_files: string[]; item: MediaItem }>(`/api/v1/library/${id}/check-update`, {
      method: 'POST',
    }),
  replaceLibrarySource: (
    id: number,
    body: {
      share_url: string;
      share_pwd?: string;
      share_sub_path?: string;
      enable_tracking?: boolean;
      run_now?: boolean;
    }
  ) =>
    request<{ item?: MediaItem; subscription?: TVSubscription; added_count: number; added_files?: string[] }>(
      `/api/v1/library/${id}/replace-source`,
      {
        method: 'POST',
        body: JSON.stringify(body),
      }
    ),
  runAllSubscriptions: () =>
    request<{ checked: number; added_count: number }>('/api/v1/subscriptions/run-all', { method: 'POST' }),
  getTrackSchedule: () =>
    request<{ schedules: TrackSchedule[]; enabled?: boolean; auto_find?: boolean }>(
      '/api/v1/subscriptions/schedule'
    ),
  updateTrackSchedule: (
    payload: TrackSchedule[] | { schedules: TrackSchedule[]; enabled?: boolean; auto_find?: boolean }
  ) => {
    const body = Array.isArray(payload) ? { schedules: payload } : payload;
    return request<{ schedules: TrackSchedule[]; enabled?: boolean; auto_find?: boolean }>(
      '/api/v1/subscriptions/schedule',
      {
        method: 'PUT',
        body: JSON.stringify(body),
      }
    );
  },

  deleteLibraryItem: (id: number, deleteCloud = false) =>
    request<{ deleted: boolean }>(`/api/v1/library/${id}?delete_cloud=${deleteCloud ? '1' : '0'}`, {
      method: 'DELETE',
    }),

  checkScraperSources: () =>
    request<ScraperSources>('/api/v1/settings/scraper/test', { method: 'POST' }),

  getFnosOAuthURL: () =>
    request<import('./types').FnosOAuthInfo>('/api/v1/settings/fnos/oauth-url'),

  syncFnosCookie: (cookie?: string) =>
    request<{ ok: boolean; fnos_cookie_preview: string; sources: ScraperSources }>(
      '/api/v1/settings/fnos/sync-cookie',
      { method: 'POST', body: JSON.stringify(cookie ? { cookie } : {}) }
    ),

  scraperSources: (signal?: AbortSignal) =>
    request<ScraperSources>('/api/v1/scraper/sources', { signal }),

  searchCandidates: (params: Record<string, string>, signal: AbortSignal) =>
    request<ScraperCandidate[]>(`/api/v1/scraper/search?${new URLSearchParams(params)}`, { signal }),

  scraperDetail: ({ source, source_id, media_type }: ScraperCandidate, signal: AbortSignal) =>
    request<ScraperDetail>(
      `/api/v1/scraper/detail?${new URLSearchParams({ source, source_id, media_type })}`,
      { signal }
    ),

  searchTMDB: (q: string, type = 'auto') =>
    request<TMDBSearchHit[]>(`/api/v1/tmdb/search?q=${encodeURIComponent(q)}&type=${encodeURIComponent(type)}`),

  listSubscriptions: () => request<TVSubscription[]>('/api/v1/subscriptions'),
  upsertSubscription: (sub: Partial<TVSubscription>) =>
    request<TVSubscription>('/api/v1/subscriptions', { method: 'POST', body: JSON.stringify(sub) }),
  patchSubscription: (
    id: number,
    patch: Partial<TVSubscription> & { share_pwd?: string; share_sub_path?: string }
  ) =>
    request<TVSubscription>(`/api/v1/subscriptions/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteSubscription: (id: number) =>
    request<{ deleted: boolean }>(`/api/v1/subscriptions/${id}`, { method: 'DELETE' }),
  runSubscription: (id: number) =>
    request<{ subscription: TVSubscription; added_count: number; added_files: string[] }>(
      `/api/v1/subscriptions/${id}/run`,
      { method: 'POST' }
    ),
  replaceSubscriptionSource: (
    id: number,
    body: {
      share_url: string;
      share_pwd?: string;
      share_sub_path?: string;
      enable_tracking?: boolean;
      run_now?: boolean;
    }
  ) =>
    request<{ subscription?: TVSubscription; added_count: number; added_files?: string[] }>(
      `/api/v1/subscriptions/${id}/replace-source`,
      {
        method: 'POST',
        body: JSON.stringify(body),
      }
    ),

  listHistory: () => request<WatchHistoryItem[]>('/api/v1/history'),
  getHistory: (media_key: string) =>
    request<WatchHistoryItem | null>(`/api/v1/history?media_key=${encodeURIComponent(media_key)}`),

  resumeHistory: (payload: { history_id?: number; media_key?: string }) =>
    request<{
      mode: 'direct' | 'rebuilt';
      history: WatchHistoryItem;
      library_item_id?: number;
      session?: PrepareResponse['session'];
      play: PlayResponse;
      subtitles?: CloudSubtitle[];
    }>('/api/v1/history/resume', { method: 'POST', body: JSON.stringify(payload) }),
  recommendSources: (title: string, episode_name?: string) =>
    request<{ query: string; target_episode: number; items: SearchOutput['items'] }>('/api/v1/source/recommend', {
      method: 'POST',
      body: JSON.stringify({ title, episode_name: episode_name || '' }),
    }),
  switchSourceAndPlay: (payload: {
    share_url: string;
    share_pwd?: string;
    title: string;
    episode_name?: string;
    position_sec?: number;
  }) =>
    request<{
      session: PrepareResponse['session'];
      play: PlayResponse;
      subtitles?: CloudSubtitle[];
      matched_fid: string;
      matched_name: string;
      matched_episode: number;
      resume_sec: number;
      share_files: InspectResult['files'];
    }>('/api/v1/source/switch', { method: 'POST', body: JSON.stringify(payload) }),

  upsertHistory: (payload: Partial<WatchHistoryItem>) =>
    request<WatchHistoryItem>('/api/v1/history', { method: 'PUT', body: JSON.stringify(payload) }),
  deleteHistory: (id: number) =>
    request<{ deleted: boolean }>(`/api/v1/history/${id}`, { method: 'DELETE' }),
  listSearchHistory: () => request<{ items: string[] }>('/api/v1/search/history'),
  addSearchHistory: (keyword: string) =>
    request<{ items: string[] }>('/api/v1/search/history', {
      method: 'POST',
      body: JSON.stringify({ keyword }),
    }),
  deleteSearchHistory: (keyword?: string) => {
    const qs = keyword?.trim() ? `?keyword=${encodeURIComponent(keyword.trim())}` : '';
    return request<{ items: string[] }>(`/api/v1/search/history${qs}`, { method: 'DELETE' });
  },
  backfillHistoryPosters: () =>
    request<{ updated: number; items: WatchHistoryItem[] }>('/api/v1/history/backfill-posters', {
      method: 'POST',
    }),

  searchOnlineSubtitles: (params: {
    kw?: string;
    filename?: string;
    title?: string;
    year?: string;
    season_ep?: string;
  }) => {
    const qs = new URLSearchParams();
    if (params.kw) qs.set('kw', params.kw);
    if (params.filename) qs.set('filename', params.filename);
    if (params.title) qs.set('title', params.title);
    if (params.year) qs.set('year', params.year);
    if (params.season_ep) qs.set('season_ep', params.season_ep);
    return request<{ query: string; items: OnlineSubtitleCandidate[] }>(
      `/api/v1/subtitles/online/search?${qs.toString()}`
    );
  },
  adoptOnlineSubtitle: (payload: {
    url: string;
    subtitle_name: string;
    ext: string;
    language?: string;
    provider?: string;
    title: string;
    filename: string;
    offset_sec?: number;
  }) =>
    request<AdoptedSubtitle>('/api/v1/subtitles/online/adopt', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listCachedSubtitles: (params: { title: string; filename: string }) => {
    const qs = new URLSearchParams();
    if (params.title) qs.set('title', params.title);
    if (params.filename) qs.set('filename', params.filename);
    return request<{ items: CachedSubtitleRec[] }>(`/api/v1/subtitles/cached?${qs.toString()}`);
  },
  getCachedSubtitleContent: (id: number) =>
    request<AdoptedSubtitle>(`/api/v1/subtitles/cached/${id}/content`),
  updateCachedSubtitleOffset: (id: number, offsetSec: number) =>
    request<{ id: number; offset_sec: number }>(`/api/v1/subtitles/cached/${id}/offset`, {
      method: 'PATCH',
      body: JSON.stringify({ offset_sec: offsetSec }),
    }),

  getSkipMarks: (media_key: string) =>
    request<SkipMark>(`/api/v1/skipmarks?media_key=${encodeURIComponent(media_key)}`),
  upsertSkipMarks: (payload: SkipMark) =>
    request<SkipMark>('/api/v1/skipmarks', { method: 'PUT', body: JSON.stringify(payload) }),

  getSettings: () => request<SettingsResponse>('/api/v1/settings'),
  updateSettings: (payload: Record<string, unknown>) =>
    request<{ ok: boolean; relogin_required?: boolean }>('/api/v1/settings', { method: 'PUT', body: JSON.stringify(payload) }),
  updateCookie: (cookie: string) =>
    request<QuarkProfile>('/api/v1/settings/cookie', { method: 'PUT', body: JSON.stringify({ cookie }) }),
  clearQuarkCredentials: () =>
    request<{ ok: boolean }>('/api/v1/settings/cookie', { method: 'DELETE' }),
  startCookieQR: () =>
    request<{ token: string; qr_image: string; qr_url?: string; expires_in?: number }>(
      '/api/v1/settings/cookie/qr/start',
      { method: 'POST' }
    ),
  pollCookieQR: (token: string) =>
    request<{ status: string; message?: string; profile?: QuarkProfile }>(
      `/api/v1/settings/cookie/qr/poll?token=${encodeURIComponent(token)}`
    ),
  getQuarkProfile: () => request<QuarkProfile>('/api/v1/settings/quark/profile'),
  probeQuarkCircuit: () =>
    request<{ ok: boolean; message: string; circuit: import('./types').QuarkCircuitStatus }>(
      '/api/v1/settings/quark/circuit/probe',
      { method: 'POST' }
    ),
  updateQuarkTV: (
    preferred_resolution: string,
    allow_dolby: boolean,
    original_stream_mode?: 'tv_nocookie' | 'pc_direct'
  ) =>
    request<QuarkTVStatus>('/api/v1/settings/quarktv', {
      method: 'PUT',
      body: JSON.stringify({
        preferred_resolution,
        allow_dolby,
        ...(original_stream_mode ? { original_stream_mode } : {}),
      }),
    }),
  startQuarkTVQR: () => request<{ token: string; qr_image: string }>('/api/v1/settings/quarktv/qr/start', { method: 'POST' }),
  pollQuarkTVQR: (token: string) =>
    request<{ status: string; message?: string }>(`/api/v1/settings/quarktv/qr/poll?token=${encodeURIComponent(token)}`),

  health: () => request<{ status: string; app: string; version?: string; commit?: string }>('/api/v1/health'),
  probeUpdateNodes: () =>
    request<{ nodes: Array<{ id: string; name: string; latency_ms: number; ok: boolean }> }>(
      '/api/v1/settings/update/probe',
      { method: 'POST' }
    ),
  updateJob: () => request<UpdateJob>('/api/v1/settings/update/jobs/current'),
  startUpdate: (node: string, target_version: string, expected_sha256: string) =>
    request<UpdateJob>('/api/v1/settings/update/jobs', { method: 'POST', body: JSON.stringify({ node, target_version, expected_sha256 }) }),
  checkSystemUpdate: (node?: string) =>
    request<{
      current_notes?: string;
      verification_status: string;
      can_apply: boolean;
      reason_code: string;
      expected_sha256?: string;
      current_version: string;
      commit: string;
      latest_version: string;
      has_update: boolean;
      published_at: string;
      notes: string;
      release_url: string;
      asset_name: string;
      asset_size: number;
      download_url: string;
      deploy_mode: string;
      selected_node: string;
    }>(`/api/v1/settings/update/check${node ? `?node=${encodeURIComponent(node)}` : ''}`),
  applySystemUpdate: (node?: string) =>
    request<{ ok: boolean; error?: string; logs: string[]; target_version: string }>(
      '/api/v1/settings/update/apply',
      { method: 'POST', body: JSON.stringify({ node: node || 'auto' }) }
    ),
  testTMDB: () => request<{ ok: boolean; elapsed_ms: number; message?: string }>('/api/v1/settings/tmdb/test', { method: 'POST' }),
  testProxy: (proxy_url: string) => request<{ ok: boolean; elapsed_ms: number; message?: string }>('/api/v1/settings/proxy/test', { method: 'POST', body: JSON.stringify({ proxy_url }) }),
  cleanupTmp: () => request<{ cleaned: number }>('/api/v1/settings/tmp/cleanup', { method: 'POST' }),

  createRoom: (media_item_id: number, episode_id?: number) =>
    request<RoomSnapshot>('/api/v1/rooms', {
      method: 'POST',
      body: JSON.stringify({ media_item_id, episode_id: episode_id || 0 }),
    }),
  getMyRoom: () => request<{ room: RoomSnapshot | null }>('/api/v1/rooms/mine'),
  getRoom: (id: string) => request<RoomSnapshot>(`/api/v1/rooms/${encodeURIComponent(id)}`),
  resolveRoomPlay: (id: string, episode_id?: number) =>
    request<PlayResponse>(
      `/api/v1/rooms/${encodeURIComponent(id)}/play${episode_id ? `?episode_id=${episode_id}` : ''}`
    ),
  getRoomSubtitles: (id: string) =>
    request<CloudSubtitle[]>(`/api/v1/rooms/${encodeURIComponent(id)}/subtitles`),
  dissolveRoom: (id: string) =>
    request<{ dissolved: boolean }>(`/api/v1/rooms/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  adminListUsers: () => request<AdminUser[]>('/api/v1/admin/users'),
  adminCreateUser: (payload: { username: string; display_name?: string; password: string; role: 'admin' | 'user' }) =>
    request<AdminUser>('/api/v1/admin/users', { method: 'POST', body: JSON.stringify(payload) }),
  adminPatchUser: (
    id: number,
    payload: { username?: string; display_name?: string; role?: 'admin' | 'user'; disabled?: boolean; new_password?: string }
  ) =>
    request<AdminUser>(`/api/v1/admin/users/${id}`, { method: 'PATCH', body: JSON.stringify(payload) }),
  adminDeleteUser: (id: number) =>
    request<{ deleted: boolean }>(`/api/v1/admin/users/${id}`, { method: 'DELETE' }),

  adminLogDays: () => request<LogDaySummary[]>('/api/v1/admin/logs/days'),
  adminReadLog: (params: LogQueryParams = {}) => {
    const qs = new URLSearchParams();
    if (params.start_date) qs.set('start_date', params.start_date);
    if (params.end_date) qs.set('end_date', params.end_date);
    if (params.date) qs.set('date', params.date);
    if (params.category) qs.set('category', params.category);
    if (params.level) qs.set('level', params.level);
    if (params.module) qs.set('module', params.module);
    if (params.user) qs.set('user', params.user);
    if (params.q) qs.set('q', params.q);
    if (typeof params.offset === 'number') qs.set('offset', String(params.offset));
    if (typeof params.limit === 'number') qs.set('limit', String(params.limit));
    return request<LogQueryResponse>(`/api/v1/admin/logs?${qs.toString()}`);
  },
  adminCleanupLogs: () =>
    request<{ removed: number; retention_days: number }>('/api/v1/admin/logs/cleanup', { method: 'POST' }),

  getAdminCacheStats: () => request<AdminCacheStats>('/api/v1/admin/cache-stats'),
  getAdminStorageDetails: <T = AdminPreviewSessionDetail | AdminLibraryStorageItem>(scope: AdminStorageScope) =>
    request<{ scope: AdminStorageScope; items: T[] }>(
      `/api/v1/admin/storage-details?scope=${encodeURIComponent(scope)}`
    ),
  forceDestroyPreview: (id: string) =>
    request<{ destroyed: boolean }>(`/api/v1/preview/${encodeURIComponent(id)}?force=1`, {
      method: 'DELETE',
    }),
  clearAdminCache: (scope: CacheClearScope) =>
    request<{ scope: string; stats: AdminCacheStats }>('/api/v1/admin/cache-clear', {
      method: 'POST',
      body: JSON.stringify({ scope }),
    }),

  confirmTvQrLogin: (code: string) =>
    request<{ confirmed: boolean }>('/api/v1/auth/tv-qr/confirm', {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),
};

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(idx >= 2 ? 2 : 0)} ${units[idx]}`;
}

export interface UpdateJob {
  job_id:string; target_version:string; stage:string; node:string; attempt:number;
  downloaded_bytes:number; total_bytes:number; speed_bps:number; eta_seconds:number|null;
  idle_seconds:number; reason_code:string; logs:string[];
}
