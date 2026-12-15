import React, { useEffect, useMemo, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'framer-motion';
import {
  Bell,
  BellOff,
  Check,
  ChevronDown,
  Film,
  Folder,
  FolderCheck,
  Link2,
  Loader2,
  MapPin,
  Scissors,
  MoreHorizontal,
  Play,
  Search,
  Sparkles,
  Star,
  Subtitles,
  Trash2,
  Tv,
  Users,
  X,
} from 'lucide-react';
import { api, isShareInvalidError } from '../api';
import type { CloudSubtitle, MediaEpisode, MediaItem, TMDBSearchHit, WatchHistoryItem } from '../types';
import type { TheaterInput } from './PreviewTheater';
import { MacButton, MacSegmented } from './MacControls';
import { ReplaceSourceModal } from './ReplaceSourceModal';
import { naturalCompare } from './ShareFileBrowser';
import { useBackHandler } from '../utils/backHandler';

const EPISODE_PAGE_SIZE = 50;
const EP_NOISE_NUMBERS = new Set([2160, 1080, 720, 480, 264, 265]);

function extractSeasonEpisode(raw: string): { season: number | null; epNum: number } | null {
  const text = raw.trim();
  if (!text) return null;

  const cnSeason = text.match(/第\s*(\d{1,2})\s*季/);
  const tagSeason = text.match(/(?:^|[^a-z0-9])s(\d{1,2})(?=[^a-z0-9]|$)/i);
  const season = cnSeason
    ? parseInt(cnSeason[1], 10)
    : tagSeason
      ? parseInt(tagSeason[1], 10)
      : null;

  const sxeMatch = text.match(/(?:^|[^a-z0-9])s(\d{1,2})[\s._-]*e(\d{1,4})(?=[^0-9]|$)/i);
  if (sxeMatch) {
    const s = parseInt(sxeMatch[1], 10);
    const e = parseInt(sxeMatch[2], 10);
    if (e > 0) return { season: s, epNum: e };
  }

  const cnEpMatch = text.match(/第\s*(\d{1,4})\s*[集话期]/);
  if (cnEpMatch) {
    const e = parseInt(cnEpMatch[1], 10);
    if (e > 0) return { season, epNum: e };
  }

  const suffixEpMatch = text.match(/(\d{1,4})\s*[集话]/);
  if (suffixEpMatch) {
    const e = parseInt(suffixEpMatch[1], 10);
    if (e > 0) return { season, epNum: e };
  }

  const epTagMatch = text.match(/(?:^|[^a-z0-9])ep?\s*(\d{1,4})(?=[^0-9]|$)/i);
  if (epTagMatch) {
    const e = parseInt(epTagMatch[1], 10);
    if (e > 0 && !EP_NOISE_NUMBERS.has(e)) return { season, epNum: e };
  }

  const cleaned = text
    .replace(/\.(?:mkv|mp4|avi|ts|m2ts|mov|wmv|flv|webm|m4v|rmvb)$/i, '')
    .replace(/第\s*\d{1,2}\s*季/g, ' ')
    .replace(/(?:^|[^a-z0-9])s\d{1,2}(?=[^a-z0-9]|$)/gi, ' ')
    .replace(/(?:^|[^a-z0-9])[48]\s*k(?![a-z])/gi, ' ')
    .replace(/(?:^|[^a-z0-9])(?:2160|1080|720|480|360)\s*p?(?=[^a-z0-9]|$)/gi, ' ')
    .replace(/(?:^|[^a-z0-9])[hx]\.?26[45](?=[^a-z0-9]|$)/gi, ' ')
    .replace(/(?:^|[^a-z0-9])(?:8|10|12)\s*bit(?=[^a-z0-9]|$)/gi, ' ')
    .replace(/(?:^|[^a-z0-9])(?:24|25|30|50|60|120)\s*fps(?=[^a-z0-9]|$)/gi, ' ')
    .replace(/(?:^|[^a-z0-9])(?:5\.1|7\.1|2\.0)(?=[^a-z0-9]|$)/g, ' ');

  const matches = cleaned.matchAll(/(?:^|[^a-z0-9])(\d{1,4})(?=[^a-z0-9]|$)/gi);
  for (const m of matches) {
    const rawNum = m[1];
    const n = parseInt(rawNum, 10);
    if (n <= 0 || EP_NOISE_NUMBERS.has(n)) continue;
    if (rawNum.length === 4 && n >= 1900 && n <= 2099) continue;
    return { season, epNum: n };
  }

  return null;
}

function findHistoryEpisodeIndex(
  episodes: MediaEpisode[],
  history: WatchHistoryItem | null
): number {
  if (!history || episodes.length === 0) return -1;

  const fid = (history.quark_fid || '').trim();
  if (fid) {
    const byFid = episodes.findIndex((ep) => ep.quark_fid === fid);
    if (byFid >= 0) return byFid;
  }

  const histName = (history.episode_name || '').trim();
  if (!histName) return -1;

  const byName = episodes.findIndex(
    (ep) => (ep.file_name || '').trim() === histName || (ep.title || '').trim() === histName
  );
  if (byName >= 0) return byName;

  const parsed = extractSeasonEpisode(histName);
  if (!parsed) return -1;

  if (parsed.season !== null) {
    return episodes.findIndex(
      (ep) =>
        (ep.season_num > 0 ? ep.season_num : 1) === parsed.season &&
        ep.episode_num === parsed.epNum
    );
  }

  const s1Match = episodes.findIndex(
    (ep) => (ep.season_num > 0 ? ep.season_num : 1) === 1 && ep.episode_num === parsed.epNum
  );
  if (s1Match >= 0) return s1Match;

  return episodes.findIndex((ep) => ep.episode_num === parsed.epNum);
}

interface LibraryViewProps {
  refreshTrigger: number;
  onPlayLibrary: (input: TheaterInput) => void;
  onOpenRoom: (roomId: string) => void;
  onOpenSubscriptions?: () => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export const LibraryView: React.FC<LibraryViewProps> = ({
  refreshTrigger,
  onPlayLibrary,
  onOpenRoom,
  onOpenSubscriptions,
  onNotify,
}) => {
  const [items, setItems] = useState<MediaItem[]>([]);
  const [filterType, setFilterType] = useState<'all' | 'movie' | 'tv'>('all');
  const [searchQ, setSearchQ] = useState('');
  const [loading, setLoading] = useState(true);
  const [brokenImages, setBrokenImages] = useState<Record<string, boolean>>({});
  const markImageBroken = (src?: string) => {
    if (!src) return;
    setBrokenImages((prev) => (prev[src] ? prev : { ...prev, [src]: true }));
  };

  const [detail, setDetail] = useState<MediaItem | null>(null);
  const [detailSubs, setDetailSubs] = useState<CloudSubtitle[]>([]);
  const [detailHistory, setDetailHistory] = useState<WatchHistoryItem | null>(null);
  const detailEpScrollRef = useRef<HTMLDivElement | null>(null);
  const [overviewExpanded, setOverviewExpanded] = useState(false);
  const [overviewCanExpand, setOverviewCanExpand] = useState(false);
  const overviewRef = useRef<HTMLParagraphElement | null>(null);
  const [playingId, setPlayingId] = useState<number | null>(null);
  const [playingEpId, setPlayingEpId] = useState<number | null>(null);
  const [creatingRoomEpId, setCreatingRoomEpId] = useState<number | null>(null);
  const [togglingTrack, setTogglingTrack] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [replaceSourceItem, setReplaceSourceItem] = useState<MediaItem | null>(null);

  // LitePan-style Manual Metadata Match modal
  const [matchModalItem, setMatchModalItem] = useState<MediaItem | null>(null);
  const [matchType, setMatchType] = useState<'all' | 'movie' | 'tv'>('all');
  const [matchQuery, setMatchQuery] = useState('');
  const [matchHits, setMatchHits] = useState<TMDBSearchHit[]>([]);
  const [searchingMatch, setSearchingMatch] = useState(false);
  const [selectedHit, setSelectedHit] = useState<TMDBSearchHit | null>(null);
  const [applyingMatch, setApplyingMatch] = useState(false);
  const [selectedSeason, setSelectedSeason] = useState<'all' | number>('all');
  const [selectedFolder, setSelectedFolder] = useState<'all' | string>('all');
  const [folderMenuOpen, setFolderMenuOpen] = useState(false);
  const folderMenuRef = useRef<HTMLDivElement | null>(null);
  const [mobileFooterMenuOpen, setMobileFooterMenuOpen] = useState(false);
  const mobileFooterMenuRef = useRef<HTMLDivElement | null>(null);
  const [visibleEpCount, setVisibleEpCount] = useState<number>(EPISODE_PAGE_SIZE);
  const pendingLocateScrollRef = useRef(false);
  const [splitModal, setSplitModal] = useState<{
    item: MediaItem;
    seasonNum: number;
    title: string;
  } | null>(null);
  const [splittingSeason, setSplittingSeason] = useState(false);
  const [mergedNotice, setMergedNotice] = useState<string | null>(null);

  useBackHandler(Boolean(detail), () => setDetail(null));
  useBackHandler(Boolean(matchModalItem), () => setMatchModalItem(null));
  useBackHandler(Boolean(replaceSourceItem), () => setReplaceSourceItem(null));
  useBackHandler(Boolean(splitModal), () => {
    if (!splittingSeason) setSplitModal(null);
  });

  const load = async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const list = await api.listLibrary(filterType, searchQ);
      setBrokenImages({});
      setItems(list || []);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载影库失败', 'error');
    } finally {
      if (!silent) setLoading(false);
    }
  };

  useEffect(() => {
    load(refreshTrigger > 0 && items.length > 0);
  }, [filterType, refreshTrigger]);

  useEffect(() => {
    setOverviewExpanded(false);
    setOverviewCanExpand(false);
    setSelectedSeason('all');
    setSelectedFolder('all');
    setFolderMenuOpen(false);
    setMobileFooterMenuOpen(false);
    pendingLocateScrollRef.current = false;
    if (!detail) {
      setMergedNotice(null);
    }
  }, [detail?.id]);

  useEffect(() => {
    if (!folderMenuOpen && !mobileFooterMenuOpen) return;
    const handlePointerDown = (e: MouseEvent | TouchEvent) => {
      const target = e.target as Node | null;
      if (folderMenuOpen && folderMenuRef.current && target && !folderMenuRef.current.contains(target)) {
        setFolderMenuOpen(false);
      }
      if (
        mobileFooterMenuOpen &&
        mobileFooterMenuRef.current &&
        target &&
        !mobileFooterMenuRef.current.contains(target)
      ) {
        setMobileFooterMenuOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setFolderMenuOpen(false);
        setMobileFooterMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('touchstart', handlePointerDown);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('touchstart', handlePointerDown);
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [folderMenuOpen, mobileFooterMenuOpen]);

  const { folderTabs, showFolderTabs } = useMemo(() => {
    const eps = detail?.episodes || [];
    const counts = new Map<string, number>();
    let rootCount = 0;
    for (const ep of eps) {
      const folder = (ep.folder_name || '').trim();
      if (!folder) {
        rootCount += 1;
      } else {
        counts.set(folder, (counts.get(folder) || 0) + 1);
      }
    }
    const namedTabs = Array.from(counts.entries())
      .sort(([a], [b]) => naturalCompare(a, b))
      .map(([name, count]) => ({ key: name, label: name, count }));

    const shouldShow =
      namedTabs.length >= 1 && (namedTabs.length >= 2 || rootCount > 0);
    const tabs = [...namedTabs];
    if (shouldShow && rootCount > 0) {
      tabs.push({ key: '__root__', label: '根目录', count: rootCount });
    }
    return { folderTabs: tabs, showFolderTabs: shouldShow };
  }, [detail?.episodes]);

  useEffect(() => {
    if (
      selectedFolder !== 'all' &&
      (!showFolderTabs || !folderTabs.some((t) => t.key === selectedFolder))
    ) {
      setSelectedFolder('all');
    }
  }, [folderTabs, showFolderTabs, selectedFolder]);

  const seasons = useMemo(() => {
    const eps = detail?.episodes || [];
    const set = new Set<number>();
    for (const ep of eps) {
      set.add(ep.season_num > 0 ? ep.season_num : 1);
    }
    return Array.from(set).sort((a, b) => a - b);
  }, [detail?.episodes]);

  useEffect(() => {
    if (selectedSeason !== 'all' && !seasons.includes(selectedSeason)) {
      setSelectedSeason('all');
    }
  }, [seasons, selectedSeason]);

  const displayedEpisodes = useMemo(() => {
    let eps = detail?.episodes || [];
    if (showFolderTabs && selectedFolder !== 'all') {
      eps = eps.filter((ep) => {
        const folder = (ep.folder_name || '').trim();
        return selectedFolder === '__root__' ? !folder : folder === selectedFolder;
      });
    }
    if (selectedSeason !== 'all' && seasons.length > 1) {
      eps = eps.filter((ep) => (ep.season_num > 0 ? ep.season_num : 1) === selectedSeason);
    }
    return eps;
  }, [detail?.episodes, showFolderTabs, selectedFolder, selectedSeason, seasons.length]);

  const activeDisplayedIdx = useMemo(
    () => findHistoryEpisodeIndex(displayedEpisodes, detailHistory),
    [displayedEpisodes, detailHistory]
  );

  const globalHistoryIdx = useMemo(
    () => findHistoryEpisodeIndex(detail?.episodes || [], detailHistory),
    [detail?.episodes, detailHistory]
  );

  useEffect(() => {
    if (activeDisplayedIdx >= 0) {
      setVisibleEpCount(
        Math.max(
          EPISODE_PAGE_SIZE,
          Math.ceil((activeDisplayedIdx + 1) / EPISODE_PAGE_SIZE) * EPISODE_PAGE_SIZE
        )
      );
    } else {
      setVisibleEpCount(EPISODE_PAGE_SIZE);
    }
  }, [detail?.id, selectedSeason, selectedFolder, activeDisplayedIdx]);

  const pagedEpisodes = useMemo(
    () => displayedEpisodes.slice(0, visibleEpCount),
    [displayedEpisodes, visibleEpCount]
  );

  const isActiveInPage = activeDisplayedIdx >= 0 && pagedEpisodes.length > activeDisplayedIdx;

  const scrollToActiveEpisode = (behavior: ScrollBehavior = 'auto') => {
    const container = detailEpScrollRef.current;
    if (!container) return;
    const activeEl = container.querySelector<HTMLElement>('[data-active-ep="true"]');
    if (!activeEl) return;
    const containerRect = container.getBoundingClientRect();
    const activeRect = activeEl.getBoundingClientRect();
    const targetTop =
      container.scrollTop +
      (activeRect.top - containerRect.top) -
      container.clientHeight / 2 +
      activeRect.height / 2;
    const clampedTop = Math.max(0, targetTop);
    if (behavior === 'auto') {
      container.scrollTop = clampedTop;
    } else {
      container.scrollTo({ top: clampedTop, behavior });
    }
  };

  useEffect(() => {
    const el = overviewRef.current;
    if (!el || !detail?.overview || overviewExpanded) return;
    const measure = () => {
      setOverviewCanExpand(el.scrollHeight > el.clientHeight + 1);
    };
    const raf = window.requestAnimationFrame(measure);
    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(measure);
      ro.observe(el);
    }
    return () => {
      window.cancelAnimationFrame(raf);
      ro?.disconnect();
    };
  }, [detail?.id, detail?.overview, overviewExpanded]);

  const openDetail = async (id: number, notice?: string | null) => {
    try {
      const [full, subs, hist] = await Promise.all([
        api.getLibraryItem(id),
        api.getLibrarySubtitles(id).catch(() => [] as CloudSubtitle[]),
        api.getHistory(`lib:${id}`).catch(() => null),
      ]);
      setMergedNotice(notice ?? null);
      setDetail(full);
      setDetailSubs(subs || []);
      setDetailHistory(hist);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取详情失败', 'error');
    }
  };

  useEffect(() => {
    if (!detail || !isActiveInPage) return;
    if (pendingLocateScrollRef.current) {
      pendingLocateScrollRef.current = false;
      const raf = window.requestAnimationFrame(() => {
        scrollToActiveEpisode('smooth');
      });
      return () => window.cancelAnimationFrame(raf);
    }
    let raf1 = 0;
    let raf2 = 0;
    raf1 = window.requestAnimationFrame(() => {
      raf2 = window.requestAnimationFrame(() => {
        scrollToActiveEpisode('auto');
      });
    });
    const timer = window.setTimeout(() => {
      scrollToActiveEpisode('auto');
    }, 150);
    return () => {
      window.cancelAnimationFrame(raf1);
      window.cancelAnimationFrame(raf2);
      window.clearTimeout(timer);
    };
  }, [
    detail?.id,
    detailHistory?.id,
    detailHistory?.quark_fid,
    detailHistory?.episode_name,
    detail?.episodes?.length,
    activeDisplayedIdx,
    isActiveInPage,
  ]);

  const handleLocateLastWatched = () => {
    if (!detail || globalHistoryIdx < 0) return;
    const globalEp = (detail.episodes || [])[globalHistoryIdx];
    const currentEp = activeDisplayedIdx >= 0 ? displayedEpisodes[activeDisplayedIdx] : null;
    if (
      ((showFolderTabs && selectedFolder !== 'all') ||
        (seasons.length > 1 && selectedSeason !== 'all')) &&
      (!currentEp || currentEp.id !== globalEp?.id)
    ) {
      pendingLocateScrollRef.current = true;
      setSelectedFolder('all');
      setSelectedSeason('all');
      return;
    }
    if (activeDisplayedIdx >= 0 && pagedEpisodes.length <= activeDisplayedIdx) {
      pendingLocateScrollRef.current = true;
      setVisibleEpCount(
        Math.max(
          EPISODE_PAGE_SIZE,
          Math.ceil((activeDisplayedIdx + 1) / EPISODE_PAGE_SIZE) * EPISODE_PAGE_SIZE
        )
      );
      return;
    }
    scrollToActiveEpisode('smooth');
  };

  // Click poster / "立即播放" -> directly jump to last watched episode & second (or ep 1)
  const handleDirectPlay = async (item: MediaItem) => {
    setPlayingId(item.id);
    try {
      const [full, hist, subs] = await Promise.all([
        api.getLibraryItem(item.id),
        api.getHistory(`lib:${item.id}`).catch(() => null),
        api.getLibrarySubtitles(item.id).catch(() => []),
      ]);
      const eps = full.episodes || [];
      if (eps.length === 0) {
        setDetail(full);
        onNotify('该收藏暂无可播放视频文件', 'error');
        return;
      }
      let targetEp = eps[0];
      let resumeSec = 0;
      const histIdx = findHistoryEpisodeIndex(eps, hist);
      if (histIdx >= 0) {
        targetEp = eps[histIdx];
        resumeSec = hist?.position_sec || 0;
      }
      const play = await api.resolvePlay(targetEp.quark_fid);
      onPlayLibrary({
        mode: 'library',
        libraryItemId: full.id,
        title: full.title,
        mediaKey: `lib:${full.id}`,
        posterPath: full.poster_path,
        resumeSec,
        play,
        episodes: eps,
        cloudSubtitles: subs || [],
      });
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '播放解析失败', 'error');
    } finally {
      setPlayingId(null);
    }
  };

  const playEpisode = async (ep: MediaEpisode) => {
    if (!detail) return;
    setPlayingEpId(ep.id);
    try {
      const [play, subs] = await Promise.all([
        api.resolvePlay(ep.quark_fid),
        api.getLibrarySubtitles(detail.id).catch(() => []),
      ]);
      onPlayLibrary({
        mode: 'library',
        libraryItemId: detail.id,
        title: detail.title,
        mediaKey: `lib:${detail.id}`,
        posterPath: detail.poster_path,
        play,
        episodes: detail.episodes || [],
        cloudSubtitles: subs || [],
      });
      setDetail(null);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '播放解析失败', 'error');
    } finally {
      setPlayingEpId(null);
    }
  };

  const handleCreateRoom = async (item: MediaItem, ep?: MediaEpisode) => {
    setCreatingRoomEpId(ep?.id ?? -1);
    try {
      const snap = await api.createRoom(item.id, ep?.id);
      setDetail(null);
      onNotify(`已创建一起看房间（${snap.room_id}），可点击右上角复制分享链接`);
      onOpenRoom(snap.room_id);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '创建房间失败', 'error');
    } finally {
      setCreatingRoomEpId(null);
    }
  };

  const handleToggleTrack = async () => {
    if (!detail) return;
    setTogglingTrack(true);
    try {
      const next = !detail.tracking_enabled;
      const res = await api.toggleLibraryTrack(detail.id, next);
      setDetail({ ...detail, tracking_enabled: res.tracking_enabled });
      onNotify(res.tracking_enabled ? '已开启文件夹自动追更' : '已关闭追更');
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '切换追更失败', 'error');
    } finally {
      setTogglingTrack(false);
    }
  };

  const handleCheckUpdate = async () => {
    if (!detail) return;
    setCheckingUpdate(true);
    try {
      const res = await api.checkLibraryUpdate(detail.id);
      if (res.item) setDetail(res.item);
      onNotify(res.added_count > 0 ? `已增量同步最新 ${res.added_count} 集` : '已是最新集数，暂无更新');
      load();
    } catch (err: unknown) {
      if (isShareInvalidError(err)) {
        onNotify('当前绑定分享源已失效，请选择新源补集', 'error');
        setReplaceSourceItem(detail);
      } else {
        onNotify(err instanceof Error ? err.message : '检查更新失败', 'error');
      }
    } finally {
      setCheckingUpdate(false);
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await api.deleteLibraryItem(id, true);
      onNotify('已删除收藏并异步清理网盘文件夹');
      setDetail(null);
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '删除失败', 'error');
    }
  };

  const openMatchModal = (item: MediaItem) => {
    setMatchModalItem(item);
    setMatchType(item.media_type === 'movie' ? 'movie' : item.media_type === 'tv' ? 'tv' : 'all');
    setMatchQuery(item.title);
    setMatchHits([]);
    setSelectedHit(null);
  };

  const runMatchSearch = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const q = matchQuery.trim();
    if (!q) return;
    setSearchingMatch(true);
    setSelectedHit(null);
    try {
      const hits = await api.searchTMDB(q, matchType === 'all' ? 'auto' : matchType);
      setMatchHits(hits || []);
      if (!hits || hits.length === 0) {
        onNotify('未搜索到匹配条目，可尝试精简片名或输入 TMDB ID', 'error');
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '搜索元数据失败', 'error');
    } finally {
      setSearchingMatch(false);
    }
  };

  const handleApplyMatch = async () => {
    if (!matchModalItem || !selectedHit) return;
    setApplyingMatch(true);
    try {
      const updated = await api.rescrapeLibraryItem(matchModalItem.id, {
        title: selectedHit.title,
        tmdb_id: selectedHit.tmdb_id || undefined,
        douban_id: selectedHit.douban_id || undefined,
        poster_url: selectedHit.poster_url || undefined,
        year: selectedHit.year || undefined,
        media_type: (selectedHit.media_type === 'movie' || selectedHit.media_type === 'tv'
          ? selectedHit.media_type
          : matchModalItem.media_type) as 'movie' | 'tv',
      });
      if (updated.merged) {
        const msg = `已自动合并至现有剧集《${updated.title}》`;
        onNotify(msg);
        setMatchModalItem(null);
        if (detail) {
          await openDetail(updated.id, msg);
        }
      } else {
        onNotify(`已匹配《${updated.title}》海报与元数据`);
        if (detail && detail.id === updated.id) {
          setDetail(updated);
          setMergedNotice(null);
        }
        setMatchModalItem(null);
      }
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '应用匹配失败', 'error');
    } finally {
      setApplyingMatch(false);
    }
  };

  const handleSplitSeason = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!splitModal || splittingSeason) return;
    const trimmedTitle = splitModal.title.trim();
    if (!trimmedTitle) {
      onNotify('请输入拆分后的独立剧集名称', 'error');
      return;
    }
    setSplittingSeason(true);
    try {
      const created = await api.splitLibrarySeason(splitModal.item.id, {
        season_num: splitModal.seasonNum,
        title: trimmedTitle,
      });
      setSplitModal(null);
      setSelectedSeason('all');
      onNotify(`已拆分出独立剧集《${created.title}》`);
      load(true);
      if (created?.id) {
        await openDetail(created.id);
      } else {
        await openDetail(splitModal.item.id);
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '拆分剧集失败', 'error');
    } finally {
      setSplittingSeason(false);
    }
  };

  return (
    <div className="max-w-7xl mx-auto pb-10 space-y-5">
      {/* Header Toolbar */}
      <div className="bento-card rounded-3xl p-4 sm:p-5 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2 flex-wrap">
          <MacSegmented
            layoutId="lib-filter"
            value={filterType}
            onChange={setFilterType}
            options={[
              { id: 'all', label: '全部收藏' },
              { id: 'movie', label: '电影' },
              { id: 'tv', label: '剧集' },
            ]}
          />
          {onOpenSubscriptions && (
            <button
              type="button"
              onClick={onOpenSubscriptions}
              className="md:hidden inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-[12.5px] font-medium subtle-chip subtle-chip-hover text-[var(--text-secondary)] cursor-pointer"
            >
              <Tv className="w-3.5 h-3.5 text-[#2563EB]" />
              追更
            </button>
          )}
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            load();
          }}
          className="flex items-center gap-2 subtle-chip rounded-full px-3.5 py-1.5"
        >
          <Search className="w-3.5 h-3.5 text-[var(--text-tertiary)]" />
          <input
            value={searchQ}
            onChange={(e) => setSearchQ(e.target.value)}
            placeholder="筛选私人影库..."
            className="bg-transparent text-[13px] outline-none w-36 sm:w-52 placeholder:text-[var(--text-tertiary)]"
          />
        </form>
      </div>

      {/* Poster Wall Grid */}
      {loading ? (
        <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-4">
          {Array.from({ length: 12 }).map((_, i) => (
            <div key={i} className="aspect-[2/3] rounded-2xl bento-card animate-pulse" />
          ))}
        </div>
      ) : items.length === 0 ? (
        <div className="bento-card rounded-3xl py-20 text-center space-y-2">
          <Film className="w-10 h-10 text-[var(--text-tertiary)] mx-auto" />
          <p className="text-[14px] text-[var(--text-secondary)]">个人影库暂无收藏内容</p>
          <p className="text-[12px] text-[var(--text-tertiary)]">
            去「搜片」展开文件夹点「收藏此文件夹」，或预览时点击「收藏入库」
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-4">
          {items.map((item, idx) => (
            <motion.div
              key={item.id}
              initial={{ opacity: 0, y: 12 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ type: 'spring', stiffness: 400, damping: 30, delay: Math.min(idx * 0.02, 0.3) }}
              whileHover={{ y: -4 }}
              whileTap={{ scale: 0.98 }}
              onClick={() => handleDirectPlay(item)}
              className="group cursor-pointer text-left"
            >
              <div className="relative aspect-[2/3] rounded-2xl overflow-hidden bento-card">
                {item.poster_path && !brokenImages[item.poster_path] ? (
                  <img
                    src={item.poster_path}
                    alt={item.title}
                    loading="lazy"
                    onError={() => markImageBroken(item.poster_path)}
                    className="w-full h-full object-cover group-hover:scale-105 transition-transform duration-500"
                  />
                ) : (
                  <div className="w-full h-full flex flex-col items-center justify-center p-4 text-center bg-gradient-to-br from-[#2563EB]/10 to-transparent">
                    <Tv className="w-8 h-8 text-[var(--text-tertiary)] mb-2" />
                    <span className="text-[12px] text-[var(--text-secondary)] font-medium line-clamp-2">
                      {item.title}
                    </span>
                  </div>
                )}

                <div className="absolute inset-0 bg-gradient-to-t from-black/75 via-transparent to-black/25 opacity-0 group-hover:opacity-100 transition-opacity" />

                <div className="absolute top-2 left-2 flex items-center gap-1">
                  <span className="px-2 py-0.5 rounded-full bg-black/55 backdrop-blur-md text-[10px] text-white font-medium">
                    {item.media_type === 'tv' ? `${item.episode_count || 1} 集` : '电影'}
                  </span>
                  {item.tracking_enabled && (
                    <span className="px-1.5 py-0.5 rounded-full bg-[#2563EB]/90 text-[9px] text-white font-semibold">
                      追更
                    </span>
                  )}
                </div>

                {/* Top-right Details / Manage button (⋯) */}
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    openDetail(item.id);
                  }}
                  title="详情、选集与管理"
                  className="absolute top-2 right-2 w-7 h-7 rounded-full bg-black/60 hover:bg-black/80 backdrop-blur-md text-white flex items-center justify-center opacity-100 sm:opacity-0 sm:group-hover:opacity-100 transition-opacity cursor-pointer z-10"
                >
                  <MoreHorizontal className="w-4 h-4" />
                </button>

                {item.rating > 0 && (
                  <span className="absolute bottom-2 right-2 px-1.5 py-0.5 rounded-full bg-black/60 backdrop-blur-md text-[10px] text-amber-300 font-semibold flex items-center gap-0.5 group-hover:opacity-0 transition-opacity">
                    <Star className="w-2.5 h-2.5 fill-current" />
                    {item.rating.toFixed(1)}
                  </span>
                )}

                <div className="absolute bottom-2.5 left-2.5 right-2.5 flex items-center justify-between gap-2 opacity-0 group-hover:opacity-100 transition-opacity">
                  <span className="px-2.5 py-1 rounded-full bg-white/92 text-slate-900 text-[11px] font-semibold inline-flex items-center gap-1 shadow-md">
                    {playingId === item.id ? (
                      <Loader2 className="w-3 h-3 animate-spin" />
                    ) : (
                      <Play className="w-3 h-3 fill-current" />
                    )}
                    立即续播
                  </span>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      openDetail(item.id);
                    }}
                    className="px-2 py-1 rounded-full bg-black/65 text-white text-[11px] font-medium backdrop-blur-md hover:bg-black/85 cursor-pointer"
                  >
                    详情/选集
                  </button>
                </div>
              </div>

              <div className="mt-2 px-0.5">
                <div className="text-[13px] font-semibold truncate">{item.title}</div>
                <div className="text-[11px] text-[var(--text-tertiary)] truncate">
                  {item.year || (item.media_type === 'tv' ? '剧集' : '电影')}
                </div>
              </div>
            </motion.div>
          ))}
        </div>
      )}

      {/* 3-Section Library Detail & Episodes Modal (Single Scrollbar + Sticky Footer) */}
      <AnimatePresence>
        {detail && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xl flex items-center justify-center p-2 sm:p-4"
            onClick={() => setDetail(null)}
          >
            <motion.div
              initial={{ opacity: 0, scale: 0.96, y: 14 }}
              animate={{ opacity: 1, scale: 1, y: 0 }}
              exit={{ opacity: 0, scale: 0.96, y: 14 }}
              transition={{ type: 'spring', stiffness: 360, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-3xl max-h-[92dvh] sm:max-h-[88dvh] rounded-3xl glass-sheet overflow-hidden flex flex-col"
            >
              {/* 1. Fixed Banner Header */}
              <div className="relative h-32 sm:h-52 [@media(max-height:500px)]:h-24 bg-slate-900 shrink-0">
                {(detail.backdrop_path || detail.poster_path) &&
                  !brokenImages[detail.backdrop_path || detail.poster_path] && (
                    <img
                      src={detail.backdrop_path || detail.poster_path}
                      alt={detail.title}
                      onError={() => markImageBroken(detail.backdrop_path || detail.poster_path)}
                      className="w-full h-full object-cover opacity-55"
                    />
                  )}
                <div className="absolute inset-0 bg-gradient-to-t from-black/90 via-black/35 to-transparent" />
                <button
                  type="button"
                  onClick={() => setDetail(null)}
                  className="absolute top-3.5 right-3.5 w-8 h-8 rounded-full bg-black/55 text-white flex items-center justify-center hover:bg-black/75 cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
                <div className="absolute bottom-3 left-3.5 right-3.5 sm:bottom-4 sm:left-6 sm:right-6 flex items-end gap-3 sm:gap-4">
                  {detail.poster_path && !brokenImages[detail.poster_path] ? (
                    <img
                      src={detail.poster_path}
                      alt={detail.title}
                      onError={() => markImageBroken(detail.poster_path)}
                      className="w-14 sm:w-22 aspect-[2/3] rounded-xl object-cover shadow-2xl border border-white/20 shrink-0"
                    />
                  ) : (
                    <div className="w-14 sm:w-22 aspect-[2/3] rounded-xl bg-white/10 border border-white/20 shrink-0 flex flex-col items-center justify-center p-1.5 text-center text-white/70">
                      <Film className="w-5 h-5 mb-1 opacity-80" />
                      <span className="text-[10px] leading-tight line-clamp-2">{detail.title}</span>
                    </div>
                  )}
                  <div className="min-w-0 text-white">
                    <h2 className="text-lg sm:text-2xl font-bold truncate">{detail.title}</h2>
                    <div className="text-[12px] text-white/75 mt-1 flex flex-wrap items-center gap-2">
                      {detail.year && <span>{detail.year}</span>}
                      {detail.genres && <span>· {detail.genres}</span>}
                      {detail.rating > 0 && <span>· ★ {detail.rating.toFixed(1)}</span>}
                    </div>
                  </div>
                </div>
              </div>

              {/* 2. Single Adaptive Scroll Area (No nested double scrollbar!) */}
              <div className="flex-1 min-h-0 overflow-y-auto p-3.5 sm:p-6 pb-[calc(1rem+env(safe-area-inset-bottom))] sm:pb-6 space-y-3 sm:space-y-4">
                {mergedNotice && (
                  <div className="rounded-2xl bg-emerald-500/12 border border-emerald-500/25 px-3.5 py-2.5 flex items-center justify-between gap-2 text-[12px] text-emerald-700 dark:text-emerald-300">
                    <span className="font-medium">{mergedNotice}</span>
                    <button
                      type="button"
                      onClick={() => setMergedNotice(null)}
                      className="p-1 rounded-full hover:bg-emerald-500/15 cursor-pointer shrink-0"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                )}

                {detail.overview && (
                  <div>
                    <p
                      ref={overviewRef}
                      className={`text-[13px] text-[var(--text-secondary)] leading-relaxed ${
                        overviewExpanded ? '' : 'line-clamp-2 sm:line-clamp-none'
                      }`}
                    >
                      {detail.overview}
                    </p>
                    {(overviewCanExpand || overviewExpanded) && (
                      <button
                        type="button"
                        onClick={() => setOverviewExpanded((v) => !v)}
                        className="sm:hidden mt-1 inline-flex items-center gap-0.5 text-[12px] font-medium text-[#2563EB] hover:opacity-80 cursor-pointer"
                      >
                        {overviewExpanded ? '收起' : '展开'}
                      </button>
                    )}
                  </div>
                )}

                {detail.share_sub_path && (
                  <div
                    title={`绑定夸克子目录：${detail.share_sub_path}`}
                    className="text-[11px] text-[var(--text-tertiary)] truncate"
                  >
                    绑定夸克子目录：<span className="text-[var(--text-primary)] font-medium">{detail.share_sub_path}</span>
                  </div>
                )}

                {detailSubs.length > 0 && (
                  <div className="space-y-2">
                    <div className="flex items-center gap-2">
                      <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border border-emerald-500/20 text-[11px] font-medium">
                        <Subtitles className="w-3.5 h-3.5 shrink-0" />
                        已关联外挂字幕（{detailSubs.length}）
                      </span>
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {detailSubs.map((sub) => (
                        <span
                          key={sub.fid}
                          title={sub.file_name}
                          className="max-w-full px-2.5 py-1 rounded-xl subtle-chip text-[11px] sm:text-[12px] text-[var(--text-secondary)] inline-flex items-center gap-1.5"
                        >
                          <Subtitles className="w-3 h-3 text-emerald-500 shrink-0" />
                          <span className="break-all sm:truncate">{sub.file_name}</span>
                        </span>
                      ))}
                    </div>
                  </div>
                )}

                <div className="space-y-2.5">
                  <div className="relative flex flex-wrap items-center justify-between gap-2">
                    {showFolderTabs ? (
                      <div ref={folderMenuRef} className="relative min-w-0">
                        {(() => {
                          const activeTab =
                            selectedFolder === 'all'
                              ? null
                              : folderTabs.find((t) => t.key === selectedFolder) || null;
                          return (
                            <>
                              <button
                                type="button"
                                onClick={() => setFolderMenuOpen((v) => !v)}
                                aria-expanded={folderMenuOpen}
                                title={activeTab ? activeTab.label : '全部目录'}
                                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[12px] font-medium subtle-chip subtle-chip-hover text-[var(--text-primary)] border border-[var(--border-hairline)] cursor-pointer max-w-full"
                              >
                                <Folder className="w-3.5 h-3.5 text-[#2563EB] shrink-0" />
                                {activeTab ? (
                                  <>
                                    <span className="max-w-[150px] sm:max-w-[240px] truncate">
                                      {activeTab.label}
                                    </span>
                                    <span className="shrink-0 opacity-75">{`(${activeTab.count})`}</span>
                                  </>
                                ) : (
                                  <span className="whitespace-nowrap">{`全部目录 (${detail.episodes?.length || 0})`}</span>
                                )}
                                <ChevronDown
                                  className={`w-3.5 h-3.5 shrink-0 opacity-75 transition-transform ${
                                    folderMenuOpen ? 'rotate-180' : ''
                                  }`}
                                />
                              </button>

                              {folderMenuOpen && (
                                <div className="absolute left-0 top-full mt-1.5 z-30 w-[min(300px,82vw)] max-h-64 overflow-y-auto rounded-2xl glass-sheet border border-[var(--border-hairline)] shadow-xl p-1.5 space-y-0.5">
                                  <button
                                    type="button"
                                    onClick={() => {
                                      setSelectedFolder('all');
                                      setFolderMenuOpen(false);
                                    }}
                                    className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-xl text-[12px] transition-colors cursor-pointer ${
                                      selectedFolder === 'all'
                                        ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-semibold'
                                        : 'text-[var(--text-secondary)] hover:bg-black/5 dark:hover:bg-white/10 hover:text-[var(--text-primary)]'
                                    }`}
                                  >
                                    <span className="flex items-center gap-2 min-w-0">
                                      <Folder className="w-3.5 h-3.5 shrink-0 opacity-75" />
                                      <span className="truncate">{`全部目录 (${detail.episodes?.length || 0})`}</span>
                                    </span>
                                    {selectedFolder === 'all' && <Check className="w-3.5 h-3.5 shrink-0" />}
                                  </button>
                                  {folderTabs.map((tab) => {
                                    const active = selectedFolder === tab.key;
                                    return (
                                      <button
                                        key={tab.key}
                                        type="button"
                                        title={tab.label}
                                        onClick={() => {
                                          setSelectedFolder(tab.key);
                                          setSelectedSeason('all');
                                          setFolderMenuOpen(false);
                                        }}
                                        className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-xl text-[12px] transition-colors cursor-pointer ${
                                          active
                                            ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-semibold'
                                            : 'text-[var(--text-secondary)] hover:bg-black/5 dark:hover:bg-white/10 hover:text-[var(--text-primary)]'
                                        }`}
                                      >
                                        <span className="flex items-center gap-2 min-w-0 flex-1">
                                          <Folder className="w-3.5 h-3.5 shrink-0 opacity-75" />
                                          <span className="truncate text-left">{tab.label}</span>
                                          <span className="text-[11px] opacity-75 shrink-0">{`(${tab.count})`}</span>
                                        </span>
                                        {active && <Check className="w-3.5 h-3.5 shrink-0" />}
                                      </button>
                                    );
                                  })}
                                </div>
                              )}
                            </>
                          );
                        })()}
                      </div>
                    ) : (
                      <div className="text-[12px] font-medium text-[var(--text-tertiary)] whitespace-nowrap">
                        {`云端片源 (${
                          seasons.length > 1 && selectedSeason !== 'all'
                            ? `${displayedEpisodes.length} / ${detail.episodes?.length || 0}`
                            : detail.episodes?.length || 0
                        })`}
                      </div>
                    )}

                    <div className="flex flex-wrap items-center gap-1.5">
                      {globalHistoryIdx >= 0 && (() => {
                        const epNum = detail.episodes?.[globalHistoryIdx]?.episode_num || 0;
                        return (
                          <button
                            type="button"
                            onClick={handleLocateLastWatched}
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[11px] font-medium subtle-chip subtle-chip-hover text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/25 cursor-pointer whitespace-nowrap shrink-0"
                          >
                            <MapPin className="w-3 h-3 shrink-0" />
                            {epNum > 0 ? (
                              <>
                                <span className="sm:hidden">{`上次: 第${epNum}集`}</span>
                                <span className="hidden sm:inline">{`定位上次：第${epNum}集`}</span>
                              </>
                            ) : (
                              <>
                                <span className="sm:hidden">上次看到</span>
                                <span className="hidden sm:inline">定位上次看到</span>
                              </>
                            )}
                          </button>
                        );
                      })()}
                      {seasons.length >= 2 && selectedSeason !== 'all' && (
                        <button
                          type="button"
                          onClick={() =>
                            setSplitModal({
                              item: detail,
                              seasonNum: selectedSeason,
                              title: `${detail.title} 第${selectedSeason}季`,
                            })
                          }
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[11px] font-medium subtle-chip subtle-chip-hover text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/25 cursor-pointer whitespace-nowrap shrink-0"
                        >
                          <Scissors className="w-3 h-3 shrink-0" />
                          {`拆分第${selectedSeason}季为独立剧集`}
                        </button>
                      )}
                    </div>
                  </div>

                  {seasons.length > 1 && (
                    <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap no-scrollbar pb-0.5">
                      <button
                        type="button"
                        onClick={() => setSelectedSeason('all')}
                        className={`px-3 py-1 rounded-full text-[11.5px] font-medium shrink-0 whitespace-nowrap transition-colors cursor-pointer ${
                          selectedSeason === 'all'
                            ? 'bg-[#2563EB] text-white shadow-sm'
                            : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        }`}
                      >
                        {`全部 (${seasons.length}季)`}
                      </button>
                      {seasons.map((sn) => {
                        const active = selectedSeason === sn;
                        return (
                          <button
                            key={sn}
                            type="button"
                            onClick={() => {
                              setSelectedSeason(sn);
                              setSelectedFolder('all');
                            }}
                            className={`px-3 py-1 rounded-full text-[11.5px] font-medium shrink-0 whitespace-nowrap transition-colors cursor-pointer ${
                              active
                                ? 'bg-[#2563EB] text-white shadow-sm'
                                : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                            }`}
                          >
                            {`第${sn}季`}
                          </button>
                        );
                      })}
                    </div>
                  )}

                  <div
                    ref={detailEpScrollRef}
                    onScroll={(e) => {
                      const el = e.currentTarget;
                      if (
                        visibleEpCount < displayedEpisodes.length &&
                        el.scrollHeight - el.scrollTop - el.clientHeight <= 120
                      ) {
                        setVisibleEpCount((prev) =>
                          Math.min(displayedEpisodes.length, prev + EPISODE_PAGE_SIZE)
                        );
                      }
                    }}
                    className={`space-y-1.5 relative ${
                      pagedEpisodes.length > 6 ? 'max-h-[380px] overflow-y-auto pr-1' : ''
                    }`}
                  >
                    {pagedEpisodes.map((ep, idx) => {
                      const isLastWatched = idx === activeDisplayedIdx;
                      return (
                        <div
                          key={ep.id}
                          data-active-ep={isLastWatched ? 'true' : undefined}
                          className={`flex items-center justify-between gap-2 sm:gap-3 px-3 py-2 sm:px-3.5 sm:py-2.5 rounded-2xl transition-colors ${
                            isLastWatched
                              ? 'bg-[#2563EB]/12 border border-[#2563EB]/40'
                              : 'subtle-chip'
                          }`}
                        >
                          <div className="min-w-0">
                            <div className="text-[13px] font-medium truncate flex items-center gap-1.5">
                              <span className="truncate">{ep.title || ep.file_name}</span>
                              {isLastWatched && (
                                <span className="px-1.5 py-0.5 rounded-md bg-[#2563EB] text-white text-[10px] font-semibold shrink-0">
                                  上次看到
                                </span>
                              )}
                            </div>
                          <div className="text-[11px] text-[var(--text-tertiary)] truncate">
                            {ep.file_name}
                            {ep.file_size > 0
                              ? ` · ${(ep.file_size / (1024 * 1024 * 1024)).toFixed(2)} GB`
                              : ''}
                          </div>
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <MacButton
                            size="sm"
                            title="一起看"
                            onClick={() => detail && handleCreateRoom(detail, ep)}
                            disabled={creatingRoomEpId === ep.id}
                          >
                            {creatingRoomEpId === ep.id ? (
                              <Loader2 className="w-3.5 h-3.5 animate-spin" />
                            ) : (
                              <Users className="w-3.5 h-3.5 text-[#2563EB]" />
                            )}
                            <span className="hidden sm:inline">一起看</span>
                          </MacButton>
                          <MacButton
                            variant="primary"
                            size="sm"
                            onClick={() => playEpisode(ep)}
                            disabled={playingEpId === ep.id}
                          >
                            {playingEpId === ep.id ? (
                              <Loader2 className="w-3.5 h-3.5 animate-spin" />
                            ) : (
                              <Play className="w-3.5 h-3.5 fill-current" />
                            )}
                            <span className="sm:hidden">播放</span>
                            <span className="hidden sm:inline">302 播放</span>
                          </MacButton>
                        </div>
                      </div>
                      );
                    })}
                  </div>

                  {visibleEpCount < displayedEpisodes.length && (
                    <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 rounded-2xl subtle-chip text-[11.5px] text-[var(--text-secondary)]">
                      <span className="whitespace-nowrap">
                        {`已显示 ${pagedEpisodes.length} / ${displayedEpisodes.length} 集`}
                      </span>
                      <div className="flex items-center gap-1.5 shrink-0">
                        <button
                          type="button"
                          onClick={() =>
                            setVisibleEpCount((prev) =>
                              Math.min(displayedEpisodes.length, prev + EPISODE_PAGE_SIZE)
                            )
                          }
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[11px] font-medium subtle-chip subtle-chip-hover text-[var(--text-primary)] cursor-pointer whitespace-nowrap"
                        >
                          <ChevronDown className="w-3 h-3 shrink-0" />
                          加载下 50 集
                        </button>
                        <button
                          type="button"
                          onClick={() => setVisibleEpCount(displayedEpisodes.length)}
                          className="px-2.5 py-1 rounded-full text-[11px] font-medium subtle-chip subtle-chip-hover text-[#2563EB] dark:text-[#60A5FA] cursor-pointer whitespace-nowrap"
                        >
                          显示全部
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </div>

              {/* 3. Sticky Fixed Bottom Footer */}
              <div className="shrink-0 px-3.5 sm:px-6 pt-2.5 pb-[calc(0.625rem+env(safe-area-inset-bottom))] sm:py-3 border-t border-[var(--border-hairline)] bg-[var(--surface-glass)] backdrop-blur-xl">
                {/* Desktop full row */}
                <div className="hidden sm:flex flex-wrap items-center justify-between gap-2 w-full">
                  <div className="flex flex-wrap items-center gap-2">
                    <MacButton
                      size="sm"
                      variant="primary"
                      onClick={() => handleCreateRoom(detail)}
                      disabled={creatingRoomEpId !== null || !(detail.episodes && detail.episodes.length > 0)}
                    >
                      <Users className="w-3.5 h-3.5" />
                      创建一起看房间
                    </MacButton>
                    <MacButton size="sm" onClick={() => openMatchModal(detail)}>
                      <Sparkles className="w-3.5 h-3.5 text-[#2563EB]" />
                      手动匹配元数据
                    </MacButton>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    {detail.share_url && (
                      <>
                        <MacButton
                          size="sm"
                          variant={detail.tracking_enabled ? 'primary' : 'secondary'}
                          onClick={handleToggleTrack}
                          disabled={togglingTrack}
                        >
                          {detail.tracking_enabled ? <Bell className="w-3.5 h-3.5" /> : <BellOff className="w-3.5 h-3.5" />}
                          {detail.tracking_enabled ? '追更中' : '开启追更'}
                        </MacButton>
                        <MacButton size="sm" onClick={handleCheckUpdate} disabled={checkingUpdate}>
                          <FolderCheck className={`w-3.5 h-3.5 ${checkingUpdate ? 'animate-pulse' : ''}`} />
                          {checkingUpdate ? '同步中...' : '检查更新'}
                        </MacButton>
                      </>
                    )}
                    {(detail.share_url || detail.media_type === 'tv') && (
                      <MacButton size="sm" onClick={() => setReplaceSourceItem(detail)}>
                        <Link2 className="w-3.5 h-3.5 text-[#2563EB]" />
                        换源补集
                      </MacButton>
                    )}
                    <MacButton variant="danger" size="sm" onClick={() => handleDelete(detail.id)}>
                      <Trash2 className="w-3.5 h-3.5" /> 删除收藏
                    </MacButton>
                  </div>
                </div>

                {/* Mobile single-row footer + upward popover menu */}
                <div
                  ref={mobileFooterMenuRef}
                  className="flex sm:hidden items-center justify-between gap-2 w-full relative"
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    {detail.share_url ? (
                      <>
                        <MacButton
                          size="sm"
                          variant={detail.tracking_enabled ? 'primary' : 'secondary'}
                          onClick={handleToggleTrack}
                          disabled={togglingTrack}
                        >
                          {detail.tracking_enabled ? <Bell className="w-3.5 h-3.5" /> : <BellOff className="w-3.5 h-3.5" />}
                          {detail.tracking_enabled ? '追更中' : '开启追更'}
                        </MacButton>
                        <MacButton size="sm" onClick={() => setReplaceSourceItem(detail)}>
                          <Link2 className="w-3.5 h-3.5 text-[#2563EB]" />
                          换源补集
                        </MacButton>
                      </>
                    ) : (
                      <>
                        <MacButton
                          size="sm"
                          variant="primary"
                          onClick={() => handleCreateRoom(detail)}
                          disabled={creatingRoomEpId !== null || !(detail.episodes && detail.episodes.length > 0)}
                        >
                          <Users className="w-3.5 h-3.5" />
                          创建一起看房间
                        </MacButton>
                        {detail.media_type === 'tv' && (
                          <MacButton size="sm" onClick={() => setReplaceSourceItem(detail)}>
                            <Link2 className="w-3.5 h-3.5 text-[#2563EB]" />
                            换源补集
                          </MacButton>
                        )}
                      </>
                    )}
                  </div>

                  <MacButton
                    size="sm"
                    onClick={() => setMobileFooterMenuOpen((v) => !v)}
                    aria-expanded={mobileFooterMenuOpen}
                  >
                    <MoreHorizontal className="w-3.5 h-3.5" />
                    更多
                  </MacButton>

                  {mobileFooterMenuOpen && (
                    <div className="absolute bottom-full right-0 mb-2 w-44 rounded-2xl glass-sheet border border-[var(--border-hairline)] shadow-2xl p-1.5 space-y-1 z-30">
                      <button
                        type="button"
                        disabled={creatingRoomEpId !== null || !(detail.episodes && detail.episodes.length > 0)}
                        onClick={() => {
                          setMobileFooterMenuOpen(false);
                          handleCreateRoom(detail);
                        }}
                        className="w-full flex items-center gap-2 px-2.5 py-2 rounded-xl text-[12px] font-medium text-[var(--text-primary)] hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 cursor-pointer text-left"
                      >
                        <Users className="w-3.5 h-3.5 text-[#2563EB] shrink-0" />
                        <span>创建一起看房间</span>
                      </button>

                      {detail.share_url && (
                        <button
                          type="button"
                          disabled={checkingUpdate}
                          onClick={() => {
                            setMobileFooterMenuOpen(false);
                            handleCheckUpdate();
                          }}
                          className="w-full flex items-center gap-2 px-2.5 py-2 rounded-xl text-[12px] font-medium text-[var(--text-primary)] hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 cursor-pointer text-left"
                        >
                          <FolderCheck className={`w-3.5 h-3.5 text-[#2563EB] shrink-0 ${checkingUpdate ? 'animate-pulse' : ''}`} />
                          <span>{checkingUpdate ? '同步中...' : '检查更新'}</span>
                        </button>
                      )}

                      <button
                        type="button"
                        onClick={() => {
                          setMobileFooterMenuOpen(false);
                          openMatchModal(detail);
                        }}
                        className="w-full flex items-center gap-2 px-2.5 py-2 rounded-xl text-[12px] font-medium text-[var(--text-primary)] hover:bg-black/5 dark:hover:bg-white/10 cursor-pointer text-left"
                      >
                        <Sparkles className="w-3.5 h-3.5 text-[#2563EB] shrink-0" />
                        <span>手动匹配元数据</span>
                      </button>

                      <button
                        type="button"
                        onClick={() => {
                          setMobileFooterMenuOpen(false);
                          handleDelete(detail.id);
                        }}
                        className="w-full flex items-center gap-2 px-2.5 py-2 rounded-xl text-[12px] font-medium text-rose-600 dark:text-rose-400 hover:bg-rose-500/12 cursor-pointer text-left"
                      >
                        <Trash2 className="w-3.5 h-3.5 shrink-0" />
                        <span>删除收藏</span>
                      </button>
                    </div>
                  )}
                </div>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>

      {/* LitePan-style Manual Metadata Match Modal */}
      <AnimatePresence>
        {matchModalItem && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => setMatchModalItem(null)}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-2xl max-h-[90dvh] flex flex-col overflow-hidden rounded-3xl glass-sheet border border-[var(--border-hairline)] p-4 sm:p-6 gap-4 shadow-2xl"
            >
              <div className="flex items-center justify-between gap-3 shrink-0">
                <h3 className="text-[16px] font-bold">重新匹配元数据</h3>
                <button
                  type="button"
                  onClick={() => setMatchModalItem(null)}
                  className="w-7 h-7 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              <div className="rounded-2xl subtle-chip px-3.5 py-2.5 text-[12px] shrink-0">
                <div className="text-[var(--text-tertiary)] text-[11px]">当前作品</div>
                <div className="font-semibold truncate mt-0.5">{matchModalItem.title}</div>
              </div>

              <form onSubmit={runMatchSearch} className="flex flex-wrap sm:flex-nowrap items-center gap-2 shrink-0">
                <select
                  value={matchType}
                  onChange={(e) => setMatchType(e.target.value as 'all' | 'movie' | 'tv')}
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)]"
                >
                  <option value="all">全部</option>
                  <option value="movie">电影</option>
                  <option value="tv">剧集</option>
                </select>
                <input
                  value={matchQuery}
                  onChange={(e) => setMatchQuery(e.target.value)}
                  placeholder="输入片名或 TMDB ID..."
                  className="flex-1 min-w-0 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)]"
                />
                <MacButton type="submit" variant="primary" size="sm" disabled={searchingMatch}>
                  {searchingMatch ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
                  搜索
                </MacButton>
              </form>

              <div className="flex-1 min-h-0 max-h-72 overflow-y-auto space-y-2 pr-1">
                {searchingMatch ? (
                  <div className="py-10 text-center text-[12px] text-[var(--text-tertiary)] flex items-center justify-center gap-2">
                    <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
                    正在检索 TMDB / 豆瓣元数据...
                  </div>
                ) : matchHits.length === 0 ? (
                  <div className="py-10 text-center text-[12px] text-[var(--text-tertiary)]">
                    填写片名或 TMDB ID 后点击「搜索」，可凭海报和类型选择匹配条目
                  </div>
                ) : (
                  matchHits.map((h, i) => {
                    const isSel =
                      selectedHit &&
                      ((selectedHit.tmdb_id > 0 && selectedHit.tmdb_id === h.tmdb_id) ||
                        (!!selectedHit.douban_id && selectedHit.douban_id === h.douban_id));
                    return (
                      <button
                        key={`${h.source || 'src'}-${h.tmdb_id || h.douban_id || i}`}
                        type="button"
                        onClick={() => setSelectedHit(h)}
                        className={`w-full text-left rounded-2xl p-2.5 flex items-center gap-3 border transition-all cursor-pointer ${
                          isSel
                            ? 'bg-[#2563EB]/12 border-[#2563EB]/50 ring-1 ring-[#2563EB]/40'
                            : 'subtle-chip border-[var(--border-hairline)] hover:border-[#2563EB]/30'
                        }`}
                      >
                        <div className="w-12 h-16 rounded-lg overflow-hidden bg-black/10 shrink-0">
                          {h.poster_url && !brokenImages[h.poster_url] ? (
                            <img
                              src={h.poster_url}
                              alt={h.title}
                              onError={() => markImageBroken(h.poster_url)}
                              className="w-full h-full object-cover"
                            />
                          ) : (
                            <div className="w-full h-full flex items-center justify-center text-[var(--text-tertiary)]">
                              <Film className="w-4 h-4" />
                            </div>
                          )}
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2">
                            <span className="text-[13px] font-semibold truncate">{h.title}</span>
                            <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-black/10 dark:bg-white/10 shrink-0">
                              {h.source === 'douban' ? '豆瓣' : 'TMDB'} · {h.media_type === 'movie' ? '电影' : '剧集'}
                            </span>
                            {h.year && <span className="text-[11px] text-[var(--text-tertiary)]">{h.year}</span>}
                            {h.rating > 0 && <span className="text-[11px] text-amber-500 font-semibold">★ {h.rating.toFixed(1)}</span>}
                          </div>
                          {h.overview && (
                            <p className="text-[11px] text-[var(--text-secondary)] line-clamp-2 mt-0.5">
                              {h.overview}
                            </p>
                          )}
                        </div>
                        {isSel && <Check className="w-4 h-4 text-[#2563EB] shrink-0" />}
                      </button>
                    );
                  })
                )}
              </div>

              <div className="flex justify-end gap-2 pt-2 border-t border-[var(--border-hairline)] shrink-0">
                <MacButton size="sm" onClick={() => setMatchModalItem(null)}>
                  取消
                </MacButton>
                <MacButton
                  variant="primary"
                  size="sm"
                  disabled={!selectedHit || applyingMatch}
                  onClick={handleApplyMatch}
                >
                  {applyingMatch ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : null}
                  应用匹配
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>
      <AnimatePresence>
        {splitModal && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-[60] bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => {
              if (!splittingSeason) setSplitModal(null);
            }}
          >
            <motion.form
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              onSubmit={handleSplitSeason}
              className="w-full max-w-md max-h-[90dvh] overflow-y-auto rounded-3xl glass-sheet border border-[var(--border-hairline)] p-5 sm:p-6 space-y-4 shadow-2xl"
            >
              <div className="flex items-center justify-between gap-3">
                <div className="flex items-center gap-2 min-w-0">
                  <div className="w-8 h-8 rounded-xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                    <Scissors className="w-4 h-4" />
                  </div>
                  <h3 className="text-[15px] font-bold truncate">
                    {`拆分第${splitModal.seasonNum}季为独立剧集`}
                  </h3>
                </div>
                <button
                  type="button"
                  disabled={splittingSeason}
                  onClick={() => setSplitModal(null)}
                  className="w-7 h-7 rounded-full subtle-chip flex items-center justify-center cursor-pointer shrink-0 disabled:opacity-45"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              <p className="text-[12px] text-[var(--text-secondary)] leading-relaxed">
                将第 {splitModal.seasonNum} 季的全部片源拆分为独立剧集条目，方便单独刮削封面或管理追更。
              </p>

              <div className="space-y-1.5">
                <label className="text-[11px] text-[var(--text-tertiary)] block">独立剧集名称</label>
                <input
                  type="text"
                  autoFocus
                  value={splitModal.title}
                  onChange={(e) =>
                    setSplitModal((prev) => (prev ? { ...prev, title: e.target.value } : prev))
                  }
                  placeholder="输入新剧集名称..."
                  className="w-full min-w-0 subtle-chip rounded-xl px-3.5 py-2.5 text-[13px] outline-none border border-[var(--border-hairline)] focus:border-[#2563EB]/50"
                />
              </div>

              <div className="flex items-center justify-end gap-2 pt-1">
                <MacButton
                  type="button"
                  size="sm"
                  disabled={splittingSeason}
                  onClick={() => setSplitModal(null)}
                >
                  取消
                </MacButton>
                <MacButton
                  type="submit"
                  variant="primary"
                  size="sm"
                  disabled={splittingSeason || !splitModal.title.trim()}
                >
                  {splittingSeason && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                  {splittingSeason ? '拆分中...' : '确认拆分'}
                </MacButton>
              </div>
            </motion.form>
          </motion.div>
        )}
      </AnimatePresence>

      <ReplaceSourceModal
        open={Boolean(replaceSourceItem)}
        targetType="library"
        targetId={replaceSourceItem?.id || 0}
        title={replaceSourceItem?.title || ''}
        existingCount={replaceSourceItem?.episodes?.length ?? replaceSourceItem?.episode_count}
        onClose={() => setReplaceSourceItem(null)}
        onReplaced={() => {
          load();
          if (replaceSourceItem && detail && detail.id === replaceSourceItem.id) {
            openDetail(replaceSourceItem.id);
          }
        }}
        onNotify={onNotify}
      />
    </div>
  );
};
