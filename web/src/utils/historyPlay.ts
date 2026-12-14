import { api } from '../api';
import type { TheaterInput } from '../components/PreviewTheater';
import type { CloudSubtitle, MediaEpisode, ShareFileItem, WatchHistoryItem } from '../types';

export function isHistoryFinished(h: WatchHistoryItem): boolean {
  return (
    h.duration_sec > 0 &&
    (h.position_sec / h.duration_sec >= 0.95 ||
      (h.duration_sec - h.position_sec <= 120 && h.position_sec > 60))
  );
}

function parentDirOf(rel?: string): string {
  const clean = (rel || '').replace(/^\/+/, '');
  const idx = clean.lastIndexOf('/');
  return idx < 0 ? '' : clean.slice(0, idx);
}

/**
 * 统一从历史续播结果组装 TheaterInput，确保影库集数与分享同级目录选集完整传入 Web 与原生客户端。
 */
export async function resolveHistoryTheaterInput(
  h: WatchHistoryItem,
  res: Awaited<ReturnType<typeof api.resumeHistory>>
): Promise<TheaterInput> {
  let libItemId: number | undefined;
  let libEpisodes: MediaEpisode[] | undefined;
  let cloudSubs: CloudSubtitle[] | undefined = res.subtitles;
  let shareEpisodes: ShareFileItem[] | undefined;
  let shareSubtitles: ShareFileItem[] | undefined;

  const shareUrl = (
    res.session?.share_url ||
    res.history?.share_url ||
    h.share_url ||
    (h.media_key.startsWith('share:') ? h.media_key.slice(6) : '')
  ).trim();
  const sharePwd = (res.session?.share_pwd || res.history?.share_pwd || h.share_pwd || '').trim();

  const libMatch = h.media_key.match(/^(?:lib|library):(\d+)$/);
  const parsedId = res.library_item_id || (libMatch ? Number(libMatch[1]) : 0);
  if (parsedId > 0) {
    const [full, fallbackSubs] = await Promise.all([
      api.getLibraryItem(parsedId).catch(() => null),
      !cloudSubs?.length ? api.getLibrarySubtitles(parsedId).catch(() => []) : Promise.resolve(cloudSubs),
    ]);
    if (full) {
      libItemId = full.id;
      libEpisodes = full.episodes || [];
    }
    if (!cloudSubs?.length && fallbackSubs?.length) {
      cloudSubs = fallbackSubs;
    }
  }

  const isLibrary = Boolean(libEpisodes?.length || libItemId);
  const hasNativeShell = typeof window !== 'undefined' && Boolean(window.MoonCastNative?.openPlayer);
  // 原生桌面/移动客户端支持起播后后台异步补全同目录选集；
  // 已有 res.play 时不再阻塞起播前同步等待 inspectShare，大幅提升首页历史首播拉起速度。
  if (!isLibrary && shareUrl && !(hasNativeShell && res.play?.file_id)) {
    const inspected = await api.inspectShare(shareUrl, sharePwd).catch(() => null);
    const allFiles = inspected?.files || [];
    const videos = allFiles.filter((f) => f.is_video);
    const subs = allFiles.filter(
      (f) => f.is_subtitle || /\.(srt|ass|ssa|vtt)$/i.test(f.file_name || '')
    );
    if (videos.length > 0) {
      const curName = res.play?.file_name || h.episode_name || '';
      const matched = videos.find((v) => v.file_name === curName);
      const dir = matched ? parentDirOf(matched.rel_path) : parentDirOf(videos[0].rel_path);
      const sameDirVideos = videos.filter((v) => parentDirOf(v.rel_path) === dir);
      const sameDirSubs = subs.filter((s) => parentDirOf(s.rel_path) === dir);
      shareEpisodes = sameDirVideos.length > 0 ? sameDirVideos : videos;
      shareSubtitles = sameDirSubs.length > 0 ? sameDirSubs : subs;
    }
  }

  const mode: 'preview' | 'library' = isLibrary
    ? 'library'
    : res.session || shareEpisodes?.length || shareUrl
      ? 'preview'
      : 'library';

  return {
    mode,
    libraryItemId: libItemId,
    title: h.title,
    mediaKey: h.media_key,
    posterPath: h.poster_path,
    resumeSec: h.position_sec,
    session: res.session,
    play: res.play,
    episodes: libEpisodes,
    cloudSubtitles: cloudSubs,
    shareEpisodes,
    shareSubtitles,
    shareUrl: shareUrl || undefined,
    sharePwd: sharePwd || undefined,
  };
}
