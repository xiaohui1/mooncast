import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import Hls from 'hls.js';
import {
  X,
  Star,
  Loader2,
  Copy,
  ExternalLink,
  Check,
  Search,
  Tv,
  Film,
  Sparkles,
  AlertCircle,
  Play,
  Pause,
  SkipBack,
  SkipForward,
  Volume2,
  VolumeX,
  Maximize,
  Monitor,
  Minimize,
  PictureInPicture2,
  PanelRightClose,
  PanelRightOpen,
  FlipHorizontal2,
  Subtitles,
  Clock,
  Keyboard,
  Activity,
  FastForward,
  ListVideo,
  Gauge,
  Upload,
  ArrowLeft,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import { useViewport } from '../hooks/useViewport';
import { copyToClipboard } from '../utils/clipboard';
import type {
  CachedSubtitleRec,
  CloudSubtitle,
  MediaEpisode,
  OnlineSubtitleCandidate,
  PlayResponse,
  PrepareResponse,
  PreviewSession,
  ShareFileItem,
  SkipMark,
  TMDBSearchHit,
  TranscodeStream,
  UserMe,
} from '../types';
import {
  bufferedAheadSec,
  fmtBandwidth,
  fmtClock,
  parseClock,
  resolutionBadge,
} from '../utils/playerMetrics';
import {
  appendReloadCacheBust,
  attachManagedHls,
  attachNativeStallWatchdog,
  resetVideoElement,
} from '../utils/hlsPlayer';
import {
  buildDefaultSubtitleSearchQuery,
  convertSubtitleToVttText,
  decodeSubtitleBytes,
  extractSubtitleSearchHints,
  isImageSubtitleFilename,
  pickBestSubtitle,
} from '../utils/subtitle';
import {
  CachedSubtitleRecsList,
  formatOffsetLabel,
  loadSubtitleStylePrefs,
  OnlineSubtitleSearchPane,
  saveSubtitleStylePrefs,
  SubtitleOverlay,
  SubtitleStyleAdjustPane,
  type SubtitleStylePrefs,
} from './SubtitleToolsPanel';
import { MacSegmented } from './MacControls';

export interface TheaterInput {
  mode: 'preview' | 'library';
  libraryItemId?: number;
  title: string;
  mediaKey: string;
  posterPath?: string;
  resumeSec?: number;
  session?: PreviewSession;
  play: PlayResponse;
  episodes?: MediaEpisode[];
  cloudSubtitles?: CloudSubtitle[];
  folderPath?: string;
  shareEpisodes?: ShareFileItem[];
  shareSubtitles?: ShareFileItem[];
  shareUrl?: string;
  sharePwd?: string;
  preferredSubtitleName?: string;
  preferredSubtitleFid?: string;
}

interface PreviewTheaterProps {
  input: TheaterInput;
  user: UserMe;
  onRequireAuth: (afterAuth?: () => void) => void;
  onClose: (destroyed: boolean) => void;
  onCollected: (title: string) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

interface UnifiedEpisode {
  key: string;
  label: string;
  fileName: string;
  savedFid?: string;
  shareFid?: string;
  size?: number;
}

interface SubtitleOption {
  id: string;
  label: string;
  source: 'quark' | 'embedded_hls' | 'embedded_native' | 'local' | 'online';
  fid?: string;
  url?: string;
  shareFid?: string;
  blobUrl?: string;
  rawVtt?: string;
  cachedId?: number;
  defaultOffsetSec?: number;
  hlsTrackId?: number;
  nativeTrackIdx?: number;
}

type FitMode = 'contain' | 'cover' | 'fill';
type ActivePopover = null | 'quality' | 'rate' | 'episodes' | 'subtitle';

const RATE_OPTIONS = [0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3];

function parentDirOf(rel?: string): string {
  const clean = (rel || '').replace(/^\/+/, '');
  const idx = clean.lastIndexOf('/');
  return idx < 0 ? '' : clean.slice(0, idx);
}

function extractEpisodeShortNum(label: string): string | null {
  const cleaned = label.trim().replace(/^P\d+\s*·\s*/i, '');
  const patterns: RegExp[] = [
    /第\s*(\d{1,4})\s*[集话期]/,
    /\b(?:S\d{1,2})?E(\d{1,4})\b/i,
    /\bEP\s*(\d{1,4})\b/i,
    /^0*(\d{1,4})(?:\s*[.\-_]|$|\.(?:mp4|mkv|avi|ts|mov|webm))/i,
  ];
  for (let i = 0; i < patterns.length; i++) {
    const m = cleaned.match(patterns[i]);
    if (!m?.[1]) continue;
    const raw = m[1];
    if (i === 3 && /^(?:19|20)\d{2}$/.test(raw)) continue;
    const num = Number(raw);
    if (Number.isFinite(num) && num > 0) return String(num);
  }
  return null;
}

export const PreviewTheater: React.FC<PreviewTheaterProps> = ({
  input,
  user,
  onRequireAuth,
  onClose,
  onCollected,
  onNotify,
}) => {
  const [sessionState, setSessionState] = useState<PreviewSession | undefined>(input.session);
  const [playData, setPlayData] = useState<PlayResponse>(input.play);
  const [currentFid, setCurrentFid] = useState<string>(input.play.file_id);
  const [selectedRes, setSelectedRes] = useState<string>(
    input.play.recommended_resolution || input.play.transcodes?.[0]?.resolution || ''
  );
  const [switchingEp, setSwitchingEp] = useState(false);
  const [switchingEpLabel, setSwitchingEpLabel] = useState('');
  const [playErr, setPlayErr] = useState<string>('');
  const [copied, setCopied] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);
  const autoFallbackRef = useRef<Set<string>>(new Set());

  // Sibling share folder items (auto-fetched from cached inspect if missing)
  const [shareEpisodes, setShareEpisodes] = useState<ShareFileItem[]>(input.shareEpisodes || []);
  const [shareSubtitles, setShareSubtitles] = useState<ShareFileItem[]>(input.shareSubtitles || []);
  const [cloudSubtitles, setCloudSubtitles] = useState<CloudSubtitle[]>(input.cloudSubtitles || []);

  // Multi-subtitle management (Quark cloud + embedded HLS/native + multi local upload + online/cached)
  const [localSubtitles, setLocalSubtitles] = useState<SubtitleOption[]>([]);
  const [onlineSubtitles, setOnlineSubtitles] = useState<SubtitleOption[]>([]);
  const [embeddedHlsSubs, setEmbeddedHlsSubs] = useState<SubtitleOption[]>([]);
  const [embeddedNativeSubs, setEmbeddedNativeSubs] = useState<SubtitleOption[]>([]);
  const [activeSubId, setActiveSubId] = useState<string>('off');
  const [activeRawVtt, setActiveRawVtt] = useState<string>('');
  const [subOffsetSec, setSubOffsetSec] = useState<number>(0);
  const [activeCachedSubId, setActiveCachedSubId] = useState<number | null>(null);
  const [loadingSubId, setLoadingSubId] = useState<string | null>(null);
  const rawVttCacheRef = useRef<Map<string, string>>(new Map());
  const subOffsetTimerRef = useRef<number | null>(null);
  const autoSubLoadedForRef = useRef<string>('');

  // Online subtitle search & cached recommendation states
  const [cachedSubRecs, setCachedSubRecs] = useState<CachedSubtitleRec[]>([]);
  const [cachedRecsPage, setCachedRecsPage] = useState(0);
  const [loadingCachedId, setLoadingCachedId] = useState<number | null>(null);
  const [subPopoverTab, setSubPopoverTab] = useState<'tracks' | 'online' | 'adjust'>('tracks');
  const [subStyle, setSubStyle] = useState<SubtitleStylePrefs>(() => loadSubtitleStylePrefs());
  const updateSubStyle = useCallback((next: SubtitleStylePrefs) => {
    setSubStyle(next);
    saveSubtitleStylePrefs(next);
  }, []);
  const [onlineQuery, setOnlineQuery] = useState('');
  const [onlineSearching, setOnlineSearching] = useState(false);
  const [onlineResults, setOnlineResults] = useState<OnlineSubtitleCandidate[]>([]);
  const [onlineSearchedOnce, setOnlineSearchedOnce] = useState(false);
  const [onlineSearchErr, setOnlineSearchErr] = useState('');
  const [adoptingUrl, setAdoptingUrl] = useState<string | null>(null);
  const [onlinePage, setOnlinePage] = useState(0);
  const onlineAutoSearchedForRef = useRef<string>('');
  const [subBindingState, setSubBindingState] = useState<{
    fid: string;
    loaded: boolean;
    off: boolean;
    fromSavedMemory: boolean;
    preferredFid?: string;
    preferredName?: string;
  }>({ fid: '', loaded: false, off: false, fromSavedMemory: false });

  // Layout, Popovers & HUD states
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [sidebarTab, setSidebarTab] = useState<'episodes' | 'tools'>(
    (input.shareEpisodes?.length || 0) > 1 ||
      (input.session?.files?.filter((f) => f.is_video).length || 0) > 1 ||
      (input.episodes?.length || 0) > 1
      ? 'episodes'
      : 'tools'
  );
  const [openPopover, setOpenPopover] = useState<ActivePopover>(null);
  const [controlsVisible, setControlsVisible] = useState(true);
  const [telemetryOpen, setTelemetryOpen] = useState(false);
  const [webFullscreen, setWebFullscreen] = useState(false);
  const [isNativeFullscreen, setIsNativeFullscreen] = useState(false);
  const vp = useViewport();
  const isDesktop = vp.isDesktop;
  const isCompactLandscape = vp.isCompactLandscape;
  const isMobilePortrait = vp.isTabletOrMobile && !isCompactLandscape && !webFullscreen && !isNativeFullscreen;
  const isImmersiveLandscape = isCompactLandscape || webFullscreen || isNativeFullscreen;
  const isDrawerPopover = isCompactLandscape || (vp.isTabletOrMobile && isImmersiveLandscape);
  const [scrubPct, setScrubPct] = useState<number | null>(null);
  const isSubtitlePanelOpen = openPopover === 'subtitle';
  const isRightDrawer = isDrawerPopover || (isSubtitlePanelOpen && !isMobilePortrait);
  const showBottomControls = !isSubtitlePanelOpen && (controlsVisible || openPopover !== null || scrubPct !== null);
  const scrubPctRef = useRef<number | null>(null);
  const [showHotkeys, setShowHotkeys] = useState(false);

  // Playback state
  const [paused, setPaused] = useState(true);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [bufferedEnd, setBufferedEnd] = useState(0);
  const [bufferedAhead, setBufferedAhead] = useState(0);
  const [volume, setVolume] = useState(() => {
    const v = Number(localStorage.getItem('mooncast.vol'));
    return Number.isFinite(v) && v >= 0 && v <= 1 ? v : 1;
  });
  const [muted, setMuted] = useState(false);
  const [rate, setRate] = useState(1);
  const [fitMode, setFitMode] = useState<FitMode>('contain');
  const [mirrored, setMirrored] = useState(false);
  const [brightness, setBrightness] = useState(100);
  const [hoverTime, setHoverTime] = useState<{ pct: number; sec: number } | null>(null);

  // Metrics for top-right resolution + bitrate HUD
  const [videoDim, setVideoDim] = useState<{ w: number; h: number }>({ w: 0, h: 0 });
  const [liveKbps, setLiveKbps] = useState<number>(0);
  const [droppedFrames, setDroppedFrames] = useState<{ dropped: number; total: number }>({
    dropped: 0,
    total: 0,
  });

  // Skip marks, next countdown, OSD, jump, sleep timer
  const [skipMarks, setSkipMarks] = useState<SkipMark>({ media_key: input.mediaKey, intro_sec: 0, outro_sec: 0 });
  const [skipDismissed, setSkipDismissed] = useState<'intro' | 'outro' | null>(null);
  const [nextCountdown, setNextCountdown] = useState<number | null>(null);
  const [osdText, setOsdText] = useState('');
  const [longPress2x, setLongPress2x] = useState(false);
  const [jumpInput, setJumpInput] = useState('');
  const [sleepEndAt, setSleepEndAt] = useState<number>(0);
  const [sleepAfterEp, setSleepAfterEp] = useState(false);
  const [sleepLeftMin, setSleepLeftMin] = useState(0);

  // Collect drawer state
  const [showCollect, setShowCollect] = useState(false);
  const [collectTitle, setCollectTitle] = useState(input.title);
  const [collectType, setCollectType] = useState<'movie' | 'tv'>(
    (input.shareEpisodes?.length || 0) > 1 || input.session?.media_type === 'tv' ? 'tv' : 'movie'
  );
  const [collectWholeFolder, setCollectWholeFolder] = useState(true);
  const [enableTracking, setEnableTracking] = useState(
    (input.shareEpisodes?.length || 0) > 1 || input.session?.media_type === 'tv'
  );
  const [tmdbHits, setTmdbHits] = useState<TMDBSearchHit[]>([]);
  const [selectedTmdbId, setSelectedTmdbId] = useState<number | undefined>(undefined);
  const [searchingTmdb, setSearchingTmdb] = useState(false);
  const [collecting, setCollecting] = useState(false);
  const [libTracking, setLibTracking] = useState(false);
  const [libChecking, setLibChecking] = useState(false);

  // Refs
  const stageRef = useRef<HTMLDivElement>(null);
  const videoWrapRef = useRef<HTMLDivElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const progressRef = useRef<HTMLDivElement>(null);
  const subInputRef = useRef<HTMLInputElement>(null);
  const sidebarEpScrollRef = useRef<HTMLDivElement>(null);
  const popoverEpScrollRef = useRef<HTMLDivElement>(null);
  const hlsRef = useRef<Hls | null>(null);
  const collectedRef = useRef(false);
  const destroyedRef = useRef(false);
  const hideTimerRef = useRef<number | null>(null);
  const osdTimerRef = useRef<number | null>(null);
  const pendingResumeRef = useRef<number>(input.resumeSec || 0);
  const rateBeforeHoldRef = useRef<number>(1);
  const longPress2xRef = useRef(false);
  const rightKeyTimerRef = useRef<number | null>(null);
  const rightKeyLongRef = useRef(false);
  const touchStateRef = useRef<{
    startX: number;
    startY: number;
    startTime: number;
    startVol: number;
    startBright: number;
    mode: 'none' | 'seek' | 'vol' | 'bright' | 'hold2x';
    holdTimer: number | null;
  }>({ startX: 0, startY: 0, startTime: 0, startVol: 1, startBright: 100, mode: 'none', holdTimer: null });
  const suppressClickRef = useRef(false);

  const mediaKey = input.mediaKey;
  const effectiveShareUrl = sessionState?.share_url || input.shareUrl || '';
  const effectiveSharePwd = sessionState?.share_pwd || input.sharePwd || '';

  const flashOSD = useCallback((text: string) => {
    setOsdText(text);
    if (osdTimerRef.current) window.clearTimeout(osdTimerRef.current);
    osdTimerRef.current = window.setTimeout(() => setOsdText(''), 1400);
  }, []);

  const bumpControls = useCallback(() => {
    setControlsVisible(true);
    if (hideTimerRef.current) window.clearTimeout(hideTimerRef.current);
    if (!paused && !openPopover) {
      hideTimerRef.current = window.setTimeout(() => setControlsVisible(false), 3200);
    }
  }, [paused, openPopover]);

  const [cursorIdle, setCursorIdle] = useState(false);
  const cursorTimerRef = useRef<number | null>(null);
  const shouldHideCursor = cursorIdle && !showBottomControls && !openPopover && !paused;

  const wakeCursorOnly = useCallback(() => {
    setCursorIdle(false);
    if (cursorTimerRef.current !== null) window.clearTimeout(cursorTimerRef.current);
    cursorTimerRef.current = window.setTimeout(() => setCursorIdle(true), 2200);
  }, []);

  useEffect(() => {
    if (showBottomControls || openPopover !== null || paused) {
      setCursorIdle(false);
      if (cursorTimerRef.current !== null) {
        window.clearTimeout(cursorTimerRef.current);
        cursorTimerRef.current = null;
      }
      return;
    }
    if (cursorTimerRef.current !== null) window.clearTimeout(cursorTimerRef.current);
    cursorTimerRef.current = window.setTimeout(() => setCursorIdle(true), 2200);
    return () => {
      if (cursorTimerRef.current !== null) {
        window.clearTimeout(cursorTimerRef.current);
        cursorTimerRef.current = null;
      }
    };
  }, [showBottomControls, openPopover, paused]);

  // If preview opened directly (without clicking 选集 first), populate sibling share folder episodes & subtitles from 5-min backend cache!
  useEffect(() => {
    if (input.mode === 'preview' && effectiveShareUrl && shareEpisodes.length === 0) {
      api
        .inspectShare(effectiveShareUrl, effectiveSharePwd)
        .then((res) => {
          const allFiles = res.files || [];
          const videos = allFiles.filter((f) => f.is_video);
          const subs = allFiles.filter(
            (f) => f.is_subtitle || /\.(srt|ass|ssa|vtt)$/i.test(f.file_name || '')
          );
          if (videos.length === 0) return;
          const curName = playData.file_name;
          const matched = videos.find((v) => v.file_name === curName);
          const dir = matched ? parentDirOf(matched.rel_path) : parentDirOf(videos[0].rel_path);
          const sameDirVideos = videos.filter((v) => parentDirOf(v.rel_path) === dir);
          const sameDirSubs = subs.filter((s) => parentDirOf(s.rel_path) === dir);
          const chosenVids = sameDirVideos.length > 0 ? sameDirVideos : videos;
          setShareEpisodes(chosenVids);
          setShareSubtitles(sameDirSubs.length > 0 ? sameDirSubs : subs);
          if (chosenVids.length > 1) {
            setSidebarTab('episodes');
            setCollectType('tv');
            setEnableTracking(true);
          }
        })
        .catch(() => {});
    }
  }, [input.mode, effectiveShareUrl, effectiveSharePwd]);

  // If library playback, fetch Quark cloud subtitles in that library folder automatically
  useEffect(() => {
    if (input.mode === 'library' && input.libraryItemId) {
      api
        .getLibrarySubtitles(input.libraryItemId)
        .then((subs) => {
          if (subs?.length) setCloudSubtitles(subs);
        })
        .catch(() => {});
    }
  }, [input.mode, input.libraryItemId]);

  // Map saved filenames -> Quark FIDs inside active preview session
  const savedNameToFid = useMemo(() => {
    const m = new Map<string, string>();
    for (const f of sessionState?.files || []) {
      if (f.is_video) m.set(f.file_name, f.fid);
    }
    if (playData.file_name && currentFid) {
      m.set(playData.file_name, currentFid);
    }
    return m;
  }, [sessionState?.files, playData.file_name, currentFid]);

  // Unified episode list: library episodes OR full sibling share folder episodes OR saved preview files
  const episodeList = useMemo<UnifiedEpisode[]>(() => {
    if (input.mode === 'library' && input.episodes?.length) {
      return input.episodes.map((ep) => ({
        key: ep.quark_fid,
        label: ep.title || ep.file_name,
        fileName: ep.file_name,
        savedFid: ep.quark_fid,
        size: ep.file_size,
      }));
    }
    if (shareEpisodes.length > 0) {
      return shareEpisodes.map((sf, i) => {
        const savedFid = savedNameToFid.get(sf.file_name);
        return {
          key: savedFid || `share:${sf.fid}`,
          label: `P${i + 1} · ${sf.file_name}`,
          fileName: sf.file_name,
          savedFid,
          shareFid: sf.fid,
          size: sf.size,
        };
      });
    }
    if (sessionState?.files?.length) {
      return sessionState.files
        .filter((f) => f.is_video)
        .map((f, i) => ({
          key: f.fid,
          label: `P${i + 1} · ${f.file_name}`,
          fileName: f.file_name,
          savedFid: f.fid,
          size: f.size,
        }));
    }
    return [];
  }, [input.mode, input.episodes, shareEpisodes, savedNameToFid, sessionState?.files]);

  const currentEpIdx = useMemo(() => {
    const byFid = episodeList.findIndex((e) => e.savedFid && e.savedFid === currentFid);
    if (byFid >= 0) return byFid;
    return episodeList.findIndex((e) => e.fileName === playData.file_name);
  }, [episodeList, currentFid, playData.file_name]);

  const hasPrev = currentEpIdx > 0;
  const hasNext = currentEpIdx >= 0 && currentEpIdx < episodeList.length - 1;

  const [drawerEpPage, setDrawerEpPage] = useState(0);
  const drawerEpIsNumbered = useMemo(
    () =>
      episodeList.length > 0 &&
      episodeList.filter((ep) => extractEpisodeShortNum(ep.label) !== null).length >=
        Math.ceil(episodeList.length * 0.6),
    [episodeList]
  );
  const drawerEpPageSize = drawerEpIsNumbered ? 20 : 6;
  const drawerEpTotalPages = Math.max(1, Math.ceil(episodeList.length / drawerEpPageSize));
  const safeDrawerEpPage = Math.min(drawerEpPage, drawerEpTotalPages - 1);

  useEffect(() => {
    if (openPopover === 'episodes') {
      setDrawerEpPage(Math.floor(Math.max(0, currentEpIdx) / drawerEpPageSize));
    }
  }, [openPopover, currentEpIdx, drawerEpPageSize]);

  const scrollActiveEpIntoCenter = useCallback((container: HTMLDivElement | null) => {
    if (!container) return;
    window.requestAnimationFrame(() => {
      const activeEl = container.querySelector<HTMLElement>('[data-active-ep="true"]');
      if (!activeEl) return;
      const targetTop = activeEl.offsetTop - container.clientHeight / 2 + activeEl.clientHeight / 2;
      container.scrollTop = Math.max(0, targetTop);
    });
  }, []);

  useEffect(() => {
    if (sidebarTab === 'episodes' && episodeList.length > 0 && currentEpIdx >= 0) {
      scrollActiveEpIntoCenter(sidebarEpScrollRef.current);
    }
  }, [sidebarTab, episodeList.length, currentEpIdx, scrollActiveEpIntoCenter]);

  useEffect(() => {
    if (openPopover === 'episodes' && episodeList.length > 0 && currentEpIdx >= 0) {
      scrollActiveEpIntoCenter(popoverEpScrollRef.current);
    }
  }, [openPopover, episodeList.length, currentEpIdx, scrollActiveEpIntoCenter]);

  // Unified Subtitle Options (Quark cloud + Embedded HLS/Native + Online/Cached + Local uploaded)
  const allSubtitleOptions = useMemo<SubtitleOption[]>(() => {
    const list: SubtitleOption[] = [];
    const seenNames = new Set<string>();

    for (const cs of cloudSubtitles) {
      seenNames.add(cs.file_name);
      list.push({
        id: `cloud:${cs.fid}`,
        fid: cs.fid,
        label: cs.file_name,
        source: 'quark',
        url: cs.url,
      });
    }
    for (const ss of shareSubtitles) {
      if (seenNames.has(ss.file_name)) continue;
      seenNames.add(ss.file_name);
      list.push({
        id: `share-sub:${ss.fid}`,
        fid: ss.fid,
        label: ss.file_name,
        source: 'quark',
        shareFid: ss.fid,
      });
    }
    list.push(...embeddedHlsSubs);
    list.push(...embeddedNativeSubs);
    list.push(...onlineSubtitles);
    list.push(...localSubtitles);
    return list;
  }, [cloudSubtitles, shareSubtitles, embeddedHlsSubs, embeddedNativeSubs, onlineSubtitles, localSubtitles]);

  const hasQuarkSubtitles = useMemo(
    () => allSubtitleOptions.some((o) => o.source === 'quark'),
    [allSubtitleOptions]
  );

  const showSubBlueDot = !hasQuarkSubtitles && cachedSubRecs.length > 0 && activeSubId === 'off';

  const activeSubOption = useMemo(
    () => allSubtitleOptions.find((o) => o.id === activeSubId) || null,
    [allSubtitleOptions, activeSubId]
  );

  const persistSubtitleChoice = useCallback(
    (opt: SubtitleOption | null, fid: string) => {
      if (!mediaKey || !fid) return;
      const lsKey = `mooncast.sub.${mediaKey}.${fid}`;
      const subFid = opt ? opt.fid || opt.shareFid || opt.id : 'off';
      const subName = opt ? opt.label : 'off';
      const source = opt ? opt.source : 'off';
      try {
        if (!opt) {
          localStorage.setItem(lsKey, 'off');
        } else {
          localStorage.setItem(
            lsKey,
            JSON.stringify({ subtitle_fid: subFid, subtitle_name: subName, source })
          );
        }
      } catch {
        // ignore
      }
      if (user.authenticated && opt?.source !== 'local' && opt?.source !== 'online') {
        api
          .saveSubtitleBinding({
            media_key: mediaKey,
            video_fid: fid,
            subtitle_fid: subFid,
            subtitle_name: subName,
            source,
          })
          .catch(() => {});
      }
    },
    [mediaKey, user.authenticated]
  );

  const applySubtitleOption = useCallback(
    async (opt: SubtitleOption | null, opts?: { persist?: boolean; targetFid?: string }) => {
      const video = videoRef.current;
      const hls = hlsRef.current;
      const targetFid = opts?.targetFid || currentFid;

      if (subOffsetTimerRef.current !== null) {
        window.clearTimeout(subOffsetTimerRef.current);
        subOffsetTimerRef.current = null;
      }

      // Turn off embedded tracks first
      if (hls && hls.subtitleTracks?.length) {
        hls.subtitleTrack = -1;
      }
      if (video) {
        for (let i = 0; i < video.textTracks.length; i++) {
          video.textTracks[i].mode = 'disabled';
        }
      }

      if (!opt) {
        setActiveSubId('off');
        setActiveRawVtt('');
        setSubOffsetSec(0);
        setActiveCachedSubId(null);
        if (opts?.persist) persistSubtitleChoice(null, targetFid);
        return;
      }

      if (opt.source === 'embedded_hls' && hls && typeof opt.hlsTrackId === 'number') {
        setActiveRawVtt('');
        setSubOffsetSec(0);
        setActiveCachedSubId(null);
        hls.subtitleTrack = opt.hlsTrackId;
        hls.subtitleDisplay = true;
        setActiveSubId(opt.id);
        flashOSD(`字幕：${opt.label}`);
        if (opts?.persist) persistSubtitleChoice(opt, targetFid);
        return;
      }

      if (opt.source === 'embedded_native' && video && typeof opt.nativeTrackIdx === 'number') {
        setActiveRawVtt('');
        setSubOffsetSec(0);
        setActiveCachedSubId(null);
        const t = video.textTracks[opt.nativeTrackIdx];
        if (t) t.mode = 'showing';
        setActiveSubId(opt.id);
        flashOSD(`字幕：${opt.label}`);
        if (opts?.persist) persistSubtitleChoice(opt, targetFid);
        return;
      }

      if ((opt.source === 'local' || opt.source === 'online') && opt.rawVtt) {
        setActiveRawVtt(opt.rawVtt);
        setActiveSubId(opt.id);
        setSubOffsetSec(opt.defaultOffsetSec ?? 0);
        setActiveCachedSubId(opt.cachedId ?? null);
        flashOSD(`字幕：${opt.label}`);
        if (opts?.persist) persistSubtitleChoice(opt, targetFid);
        return;
      }

      // Quark cloud subtitle (either already saved with url or lazy-saved from share)
      setLoadingSubId(opt.id);
      try {
        let cachedRaw = rawVttCacheRef.current.get(opt.id);
        if (!cachedRaw) {
          let fetchUrl = opt.url;
          if (!fetchUrl && opt.shareFid && sessionState?.id) {
            const fetched = await api.fetchShareSubtitle(sessionState.id, opt.shareFid);
            fetchUrl = fetched.url;
            setCloudSubtitles((prev) =>
              prev.some((x) => x.fid === fetched.fid) ? prev : [...prev, fetched]
            );
          }
          if (!fetchUrl) throw new Error('字幕地址不可用');
          const r = await fetch(fetchUrl, { credentials: 'include' });
          if (!r.ok) throw new Error(`拉取字幕失败 (${r.status})`);
          const buf = await r.arrayBuffer();
          const text = decodeSubtitleBytes(buf);
          const vttText = convertSubtitleToVttText(opt.label, text);
          if (!vttText) throw new Error('无法解析该字幕格式');
          rawVttCacheRef.current.set(opt.id, vttText);
          cachedRaw = vttText;
        }
        setActiveRawVtt(cachedRaw);
        setActiveSubId(opt.id);
        setSubOffsetSec(0);
        setActiveCachedSubId(null);
        flashOSD(`已加载夸克字幕：${opt.label}`);
        if (opts?.persist) persistSubtitleChoice(opt, targetFid);
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '加载云端字幕失败', 'error');
      } finally {
        setLoadingSubId(null);
      }
    },
    [currentFid, flashOSD, onNotify, persistSubtitleChoice, sessionState?.id]
  );

  // 卸载时清理偏移防抖定时器
  useEffect(() => {
    return () => {
      if (subOffsetTimerRef.current !== null) {
        window.clearTimeout(subOffsetTimerRef.current);
      }
    };
  }, []);

  const adjustSubOffset = useCallback(
    (deltaOrReset: number | 'reset') => {
      const nextOffset =
        deltaOrReset === 'reset'
          ? 0
          : Math.max(-60, Math.min(60, Math.round((subOffsetSec + deltaOrReset) * 10) / 10));
      setSubOffsetSec(nextOffset);
      flashOSD(
        Math.abs(nextOffset) < 0.05
          ? '字幕偏移已归零'
          : `字幕偏移 ${nextOffset > 0 ? '+' : ''}${nextOffset.toFixed(1)}s`
      );
      if (activeCachedSubId !== null) {
        const targetId = activeCachedSubId;
        if (subOffsetTimerRef.current !== null) {
          window.clearTimeout(subOffsetTimerRef.current);
        }
        subOffsetTimerRef.current = window.setTimeout(() => {
          subOffsetTimerRef.current = null;
          api.updateCachedSubtitleOffset(targetId, nextOffset).catch(() => {});
        }, 500);
      }
    },
    [activeCachedSubId, flashOSD, subOffsetSec]
  );

  // 仅当无夸克外挂字幕时，静默查询本地缓存匹配推荐；若已有夸克外挂字幕，绝不请求、绝不亮蓝点
  useEffect(() => {
    if (hasQuarkSubtitles) {
      setCachedSubRecs([]);
      return;
    }
    const title = (input.title || '').trim();
    const filename = (playData.file_name || '').trim();
    if (!title && !filename) {
      setCachedSubRecs([]);
      return;
    }
    let cancelled = false;
    api
      .listCachedSubtitles({ title, filename })
      .then((res) => {
        if (!cancelled) {
          setCachedSubRecs(res.items || []);
          setCachedRecsPage(0);
        }
      })
      .catch(() => {
        if (!cancelled) setCachedSubRecs([]);
      });
    return () => {
      cancelled = true;
    };
  }, [hasQuarkSubtitles, input.title, playData.file_name, currentFid]);

  const runOnlineSubtitleSearch = useCallback(
    async (kwInput: string) => {
      const trimmed = kwInput.trim();
      if (!trimmed) return;
      setOnlineSearching(true);
      setOnlineSearchErr('');
      setOnlineSearchedOnce(true);
      setOnlinePage(0);
      try {
        const hints = extractSubtitleSearchHints(input.title, playData.file_name || '');
        const res = await api.searchOnlineSubtitles({
          kw: trimmed,
          filename: playData.file_name || '',
          title: input.title,
          year: hints.year,
          season_ep: hints.season_ep,
        });
        setOnlineResults(res.items || []);
      } catch (err: unknown) {
        setOnlineSearchErr(err instanceof Error ? err.message : '搜索在线字幕失败');
      } finally {
        setOnlineSearching(false);
      }
    },
    [input.title, playData.file_name]
  );

  const switchToOnlineSubTab = useCallback(() => {
    setSubPopoverTab('online');
    const epKey = `${currentFid}:${playData.file_name}`;
    if (onlineAutoSearchedForRef.current !== epKey || !onlineQuery.trim()) {
      onlineAutoSearchedForRef.current = epKey;
      const defaultQ = buildDefaultSubtitleSearchQuery(input.title, playData.file_name || '');
      setOnlineQuery(defaultQ);
      if (defaultQ) {
        void runOnlineSubtitleSearch(defaultQ);
      }
    }
  }, [currentFid, input.title, onlineQuery, playData.file_name, runOnlineSubtitleSearch]);

  const handleSelectCachedSub = useCallback(
    async (rec: CachedSubtitleRec) => {
      if (loadingCachedId !== null) return;
      setLoadingCachedId(rec.id);
      try {
        const res = await api.getCachedSubtitleContent(rec.id);
        const vttText = convertSubtitleToVttText(res.subtitle_name || rec.subtitle_name, res.content);
        if (!vttText) throw new Error('无法解析缓存字幕格式');
        const opt: SubtitleOption = {
          id: `cached:${res.id}`,
          label: res.subtitle_name || rec.subtitle_name,
          source: 'online',
          rawVtt: vttText,
          cachedId: res.id,
          defaultOffsetSec: res.offset_sec || 0,
        };
        setOnlineSubtitles((prev) => [opt, ...prev.filter((x) => x.id !== opt.id)]);
        autoSubLoadedForRef.current = `${currentFid}:${playData.file_name}`;
        await applySubtitleOption(opt, { persist: false, targetFid: currentFid });
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '加载本地推荐字幕失败', 'error');
      } finally {
        setLoadingCachedId(null);
      }
    },
    [applySubtitleOption, currentFid, loadingCachedId, onNotify, playData.file_name]
  );

  const handleAdoptOnlineSub = useCallback(
    async (cand: OnlineSubtitleCandidate) => {
      if (adoptingUrl !== null) return;
      setAdoptingUrl(cand.url);
      try {
        const res = await api.adoptOnlineSubtitle({
          url: cand.url,
          subtitle_name: cand.name,
          ext: cand.ext,
          language: cand.language,
          provider: cand.provider,
          title: input.title,
          filename: playData.file_name || '',
          offset_sec: 0,
        });
        const vttText = convertSubtitleToVttText(res.subtitle_name || cand.name, res.content);
        if (!vttText) throw new Error('无法解析该在线字幕格式');
        const opt: SubtitleOption = {
          id: `cached:${res.id}`,
          label: res.subtitle_name || cand.name,
          source: 'online',
          rawVtt: vttText,
          cachedId: res.id,
          defaultOffsetSec: res.offset_sec || 0,
        };
        setOnlineSubtitles((prev) => [opt, ...prev.filter((x) => x.id !== opt.id)]);
        autoSubLoadedForRef.current = `${currentFid}:${playData.file_name}`;
        await applySubtitleOption(opt, { persist: false, targetFid: currentFid });
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '下载并挂载在线字幕失败', 'error');
      } finally {
        setAdoptingUrl(null);
      }
    },
    [adoptingUrl, applySubtitleOption, currentFid, input.title, onNotify, playData.file_name]
  );

  // 打开/切换视频时查询关联记忆（入口指定字幕 > 云端记忆 > localStorage）
  useEffect(() => {
    let cancelled = false;
    if (subOffsetTimerRef.current !== null) {
      window.clearTimeout(subOffsetTimerRef.current);
      subOffsetTimerRef.current = null;
    }
    setActiveSubId('off');
    setActiveRawVtt('');
    setSubOffsetSec(0);
    setActiveCachedSubId(null);
    setOnlineResults([]);
    setOnlineSearchedOnce(false);
    setOnlineSearchErr('');
    setOnlinePage(0);
    setSubBindingState({ fid: currentFid, loaded: false, off: false, fromSavedMemory: false });

    const isInitialVideo = currentFid === input.play.file_id;
    const initialPrefFid = isInitialVideo ? input.preferredSubtitleFid : undefined;
    const initialPrefName = isInitialVideo ? input.preferredSubtitleName : undefined;

    if (initialPrefFid || initialPrefName) {
      setSubBindingState({
        fid: currentFid,
        loaded: true,
        off: false,
        fromSavedMemory: false,
        preferredFid: initialPrefFid,
        preferredName: initialPrefName,
      });
      return () => {
        cancelled = true;
      };
    }

    let lsOff = false;
    let lsFid: string | undefined;
    let lsName: string | undefined;
    try {
      const raw = localStorage.getItem(`mooncast.sub.${mediaKey}.${currentFid}`);
      if (raw === 'off') {
        lsOff = true;
      } else if (raw) {
        const parsed = JSON.parse(raw) as { subtitle_fid?: string; subtitle_name?: string };
        if (parsed.subtitle_fid === 'off' || parsed.subtitle_name === 'off') {
          lsOff = true;
        } else {
          lsFid = parsed.subtitle_fid || undefined;
          lsName = parsed.subtitle_name || undefined;
        }
      }
    } catch {
      // ignore
    }

    if (!user.authenticated) {
      setSubBindingState({
        fid: currentFid,
        loaded: true,
        off: lsOff,
        fromSavedMemory: lsOff || Boolean(lsFid || lsName),
        preferredFid: lsFid,
        preferredName: lsName,
      });
      return () => {
        cancelled = true;
      };
    }

    api
      .getSubtitleBinding(mediaKey, currentFid)
      .then((binding) => {
        if (cancelled) return;
        if (binding) {
          if (binding.subtitle_fid === 'off' || binding.subtitle_name === 'off') {
            setSubBindingState({ fid: currentFid, loaded: true, off: true, fromSavedMemory: true });
            return;
          }
          if (binding.subtitle_fid || binding.subtitle_name) {
            setSubBindingState({
              fid: currentFid,
              loaded: true,
              off: false,
              fromSavedMemory: true,
              preferredFid: binding.subtitle_fid || undefined,
              preferredName: binding.subtitle_name || undefined,
            });
            return;
          }
        }
        setSubBindingState({
          fid: currentFid,
          loaded: true,
          off: lsOff,
          fromSavedMemory: lsOff || Boolean(lsFid || lsName),
          preferredFid: lsFid,
          preferredName: lsName,
        });
      })
      .catch(() => {
        if (cancelled) return;
        setSubBindingState({
          fid: currentFid,
          loaded: true,
          off: lsOff,
          fromSavedMemory: lsOff || Boolean(lsFid || lsName),
          preferredFid: lsFid,
          preferredName: lsName,
        });
      });

    return () => {
      cancelled = true;
    };
  }, [
    mediaKey,
    currentFid,
    user.authenticated,
    input.play.file_id,
    input.preferredSubtitleFid,
    input.preferredSubtitleName,
  ]);

  // Auto-select best matching Quark cloud subtitle for the current episode once
  useEffect(() => {
    const key = `${currentFid}:${playData.file_name}`;
    if (autoSubLoadedForRef.current === key) return;
    if (!subBindingState.loaded || subBindingState.fid !== currentFid) return;
    if (subBindingState.off) {
      autoSubLoadedForRef.current = key;
      return;
    }
    const quarkSubs = allSubtitleOptions.filter((o) => o.source === 'quark');
    if (quarkSubs.length === 0) return;

    const best = pickBestSubtitle(quarkSubs, playData.file_name || '', {
      preferredFid: subBindingState.preferredFid,
      preferredName: subBindingState.preferredName,
      isSingleMovie: episodeList.length <= 1,
    });
    if (best) {
      autoSubLoadedForRef.current = key;
      void applySubtitleOption(best, {
        persist: !subBindingState.fromSavedMemory,
        targetFid: currentFid,
      });
    }
  }, [
    allSubtitleOptions,
    currentFid,
    playData.file_name,
    episodeList.length,
    subBindingState,
    applySubtitleOption,
  ]);

  const activeStream: TranscodeStream | undefined = useMemo(() => {
    if (!playData.transcodes?.length) return undefined;
    return playData.transcodes.find((t) => t.resolution === selectedRes) || playData.transcodes[0];
  }, [playData, selectedRes]);


  useEffect(() => {
    if (input.mode === 'library' && input.libraryItemId) {
      api.getLibraryItem(input.libraryItemId).then((it) => {
        if (it) setLibTracking(Boolean(it.tracking_enabled));
      }).catch(() => {});
    }
  }, [input.mode, input.libraryItemId]);

  // Load skip marks & resume position
  useEffect(() => {
    let active = true;
    const loadMarksAndResume = async () => {
      if (user.authenticated) {
        api
          .getSkipMarks(mediaKey)
          .then((sm) => {
            if (active && sm) setSkipMarks(sm);
          })
          .catch(() => {});
        if (!input.resumeSec) {
          api
            .getHistory(mediaKey)
            .then((h) => {
              if (!active || !h || h.position_sec < 3) return;
              const epItem = currentEpIdx >= 0 ? episodeList[currentEpIdx] : undefined;
              const epName = epItem?.label || playData.file_name;
              const sameTarget =
                h.quark_fid === currentFid ||
                (!!epItem?.shareFid && h.share_fid === epItem.shareFid) ||
                (!!epName && h.episode_name === epName);
              if (sameTarget) {
                pendingResumeRef.current = h.position_sec;
                if (videoRef.current && videoRef.current.readyState >= 1) {
                  videoRef.current.currentTime = h.position_sec;
                  pendingResumeRef.current = 0;
                  flashOSD(`已续播至 ${fmtClock(h.position_sec)}`);
                }
              }
            })
            .catch(() => {});
        }
      } else {
        try {
          const raw = localStorage.getItem(`mooncast.skip.${mediaKey}`);
          if (raw) setSkipMarks(JSON.parse(raw));
        } catch {
          // ignore
        }
      }
    };
    loadMarksAndResume();
    return () => {
      active = false;
    };
  }, [mediaKey, user.authenticated, input.resumeSec, currentFid, flashOSD]);

  useEffect(() => {
    destroyedRef.current = false;
  }, [sessionState?.id]);

  // Preview heartbeat + beforeunload cleanup
  useEffect(() => {
    if (input.mode !== 'preview' || !sessionState) return;
    const sessId = sessionState.id;
    const timer = window.setInterval(() => {
      if (!collectedRef.current && !destroyedRef.current) {
        api.heartbeatPreview(sessId).catch(() => {});
      }
    }, 60000);
    const onUnload = () => {
      if (!collectedRef.current && !destroyedRef.current) {
        destroyedRef.current = true;
        void api.destroyPreview(sessId, true).catch(() => {});
      }
    };
    window.addEventListener('beforeunload', onUnload);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener('beforeunload', onUnload);
      if (!collectedRef.current && !destroyedRef.current) {
        destroyedRef.current = true;
        void api.destroyPreview(sessId, true).catch(() => {});
      }
    };
  }, [input.mode, sessionState?.id]);

  const flushProgress = useCallback(() => {
    const v = videoRef.current;
    if (!v || !Number.isFinite(v.currentTime) || v.currentTime < 3) return;
    const epItem = currentEpIdx >= 0 ? episodeList[currentEpIdx] : undefined;
    const epName = epItem?.label || playData.file_name;
    if (user.authenticated) {
      api
        .upsertHistory({
          media_key: mediaKey,
          title: input.title,
          poster_path: input.posterPath || '',
          quark_fid: currentFid,
          share_url: effectiveShareUrl,
          share_pwd: effectiveSharePwd,
          share_fid: epItem?.shareFid || '',
          episode_name: epName,
          position_sec: v.currentTime,
          duration_sec: Number.isFinite(v.duration) ? v.duration : 0,
        })
        .catch(() => {});
    } else {
      try {
        const key = epItem?.shareFid ? `mooncast.pos.${epItem.shareFid}` : `mooncast.pos.${currentFid}`;
        localStorage.setItem(key, String(Math.floor(v.currentTime)));
        localStorage.setItem(`mooncast.pos.${currentFid}`, String(Math.floor(v.currentTime)));
      } catch {
        // ignore
      }
    }
  }, [currentEpIdx, episodeList, playData.file_name, user.authenticated, mediaKey, input.title, input.posterPath, currentFid, effectiveShareUrl, effectiveSharePwd]);

  // Save watch history every 5s
  useEffect(() => {
    const timer = window.setInterval(() => {
      const v = videoRef.current;
      if (!v || v.paused || !Number.isFinite(v.currentTime) || v.currentTime < 3) return;
      if (user.authenticated) {
        const epName = currentEpIdx >= 0 ? episodeList[currentEpIdx]?.label || '' : playData.file_name;
        const epItem = currentEpIdx >= 0 ? episodeList[currentEpIdx] : undefined;
        api
          .upsertHistory({
            media_key: mediaKey,
            title: input.title,
            poster_path: input.posterPath || '',
            quark_fid: currentFid,
            share_url: effectiveShareUrl,
            share_pwd: effectiveSharePwd,
            share_fid: epItem?.shareFid || '',
            episode_name: epName,
            position_sec: v.currentTime,
            duration_sec: Number.isFinite(v.duration) ? v.duration : 0,
          })
          .catch(() => {});
      } else {
        try {
          localStorage.setItem(`mooncast.pos.${currentFid}`, String(Math.floor(v.currentTime)));
        } catch {
          // ignore
        }
      }
    }, 5000);
    return () => window.clearInterval(timer);
  }, [user.authenticated, mediaKey, input.title, input.posterPath, currentFid, currentEpIdx, episodeList, playData.file_name, effectiveShareUrl, effectiveSharePwd]);

  // Attach video stream (302 MP4 direct or HLS via hls.js / native Safari)
  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    setPlayErr('');
    setNextCountdown(null);
    setSkipDismissed(null);
    setEmbeddedHlsSubs([]);
    setEmbeddedNativeSubs([]);

    if (hlsRef.current) {
      hlsRef.current.destroy();
      hlsRef.current = null;
    }

    if (!activeStream && !playData.original) {
      resetVideoElement(video);
      setPlayErr('未找到可用的云端播放流');
      return;
    }

    const isHLS =
      activeStream &&
      (activeStream.format === 'm3u8' ||
        activeStream.format === 'hls' ||
        activeStream.url.toLowerCase().includes('.m3u8'));

    const syncNativeTracks = () => {
      const found: SubtitleOption[] = [];
      for (let i = 0; i < video.textTracks.length; i++) {
        const tr = video.textTracks[i];
        if (tr.kind === 'subtitles' || tr.kind === 'captions') {
          found.push({
            id: `native:${i}`,
            label: tr.label || tr.language || `内嵌字幕 #${i + 1}`,
            source: 'embedded_native',
            nativeTrackIdx: i,
          });
        }
      }
      setEmbeddedNativeSubs(found);
    };

    video.textTracks.addEventListener('addtrack', syncNativeTracks);

    let destroyHls: (() => void) | null = null;
    let stopWatchdog: (() => void) | null = null;

    const handleHardReload = (resumeSec: number) => {
      pendingResumeRef.current = resumeSec;
      flashOSD('检测到缓冲中断，已自动恢复播放');
      setReloadNonce((n) => n + 1);
    };

    const syncHlsSubtitles = (hls: Hls) => {
      if (hls.subtitleTracks?.length) {
        setEmbeddedHlsSubs(
          hls.subtitleTracks.map((st, idx) => ({
            id: `hls-sub:${idx}`,
            label: st.name || st.lang || `HLS 内嵌字幕 #${idx + 1}`,
            source: 'embedded_hls',
            hlsTrackId: idx,
          }))
        );
      }
    };

    if (!activeStream && playData.original) {
      const directSrc = appendReloadCacheBust(playData.original.stream_302_url, reloadNonce);
      video.src = directSrc;
      video.play().catch(() => {});
      stopWatchdog = attachNativeStallWatchdog(video, {
        src: directSrc,
        isExternalSeeking: () => scrubPctRef.current !== null,
        onHardReload: handleHardReload,
      });
    } else if (activeStream && isHLS) {
      const hlsSrc = activeStream.m3u8_url || activeStream.stream_302_url;
      if (Hls.isSupported()) {
        const managedSrc = appendReloadCacheBust(hlsSrc, reloadNonce);
        const managed = attachManagedHls({
          video,
          src: managedSrc,
          isExternalSeeking: () => scrubPctRef.current !== null,
          onManifestParsed: (hls) => {
            video.play().catch(() => {});
            syncHlsSubtitles(hls);
          },
          onSubtitleTracksUpdated: syncHlsSubtitles,
          onHardReload: handleHardReload,
          onFatalError: (data) => {
            const res = activeStream.resolution;
            const msg = `云端 HLS 流加载失败 (${data.type}: ${data.details})`;
            api.reportPlayerLog({
              level: 'ERROR',
              stage: 'hls',
              file_id: currentFid,
              file_name: playData.file_name,
              resolution: res,
              format: activeStream.format,
              stream_url: hlsSrc,
              error_name: String(data.type || ''),
              error_message: msg,
              page_origin: window.location.origin,
              detail: String(data.details || ''),
            });
            const attemptKey = `${currentFid}:${res}`;
            if ((res === '4k' || res === '2k') && !autoFallbackRef.current.has(attemptKey)) {
              const curIdx = (playData.transcodes || []).findIndex((q) => q.resolution === res);
              const nextQ = curIdx >= 0 ? playData.transcodes?.[curIdx + 1] : undefined;
              if (nextQ) {
                autoFallbackRef.current.add(attemptKey);
                setSelectedRes(nextQ.resolution);
                onNotify(`${res.toUpperCase()} HLS 加载异常，已自动切换至 ${nextQ.label}`);
                return;
              }
            }
            setPlayErr(msg);
          },
        });
        hlsRef.current = managed.hls;
        destroyHls = managed.destroy;
      } else if (video.canPlayType('application/vnd.apple.mpegurl')) {
        const baseSafariSrc = activeStream.m3u8_url
          ? `${activeStream.m3u8_url}${activeStream.m3u8_url.includes('?') ? '&' : '?'}direct_ts=1`
          : activeStream.stream_302_url;
        const safariSrc = appendReloadCacheBust(baseSafariSrc, reloadNonce);
        video.src = safariSrc;
        video.play().catch(() => {});
        stopWatchdog = attachNativeStallWatchdog(video, {
          src: safariSrc,
          isExternalSeeking: () => scrubPctRef.current !== null,
          onHardReload: handleHardReload,
        });
      } else {
        setPlayErr('当前浏览器不支持 HLS 播放');
      }
    } else if (activeStream) {
      const directSrc = appendReloadCacheBust(activeStream.stream_302_url, reloadNonce);
      video.src = directSrc;
      video.play().catch(() => {});
      stopWatchdog = attachNativeStallWatchdog(video, {
        src: directSrc,
        isExternalSeeking: () => scrubPctRef.current !== null,
        onHardReload: handleHardReload,
      });
    }

    return () => {
      video.textTracks.removeEventListener('addtrack', syncNativeTracks);
      stopWatchdog?.();
      destroyHls?.();
      hlsRef.current = null;
      resetVideoElement(video);
    };
  }, [activeStream, playData.original, reloadNonce, currentFid, playData.file_name, playData.transcodes, onNotify, flashOSD]);

  // Apply volume, muted, rate
  useEffect(() => {
    const v = videoRef.current;
    if (!v) return;
    v.volume = volume;
    v.muted = muted;
    v.playbackRate = rate;
    try {
      localStorage.setItem('mooncast.vol', String(volume));
    } catch {
      // ignore
    }
  }, [volume, muted, rate]);

  // Live telemetry sampler (Resolution + Real-time Bitrate HUD when sidebar is visible)
  useEffect(() => {
    const timer = window.setInterval(() => {
      const v = videoRef.current;
      if (!v) return;
      const w = v.videoWidth || activeStream?.width || 0;
      const h = v.videoHeight || activeStream?.height || 0;
      if (w > 0 && h > 0) setVideoDim({ w, h });

      const ahead = bufferedAheadSec(v);
      setBufferedEnd(v.currentTime + ahead);
      setBufferedAhead(ahead);

      const hls = hlsRef.current;
      let kbps = 0;
      if (hls) {
        const bw = (hls as unknown as { bandwidthEstimate?: number }).bandwidthEstimate;
        if (typeof bw === 'number' && bw > 0) kbps = bw / 1000;
        else if (hls.currentLevel >= 0 && hls.levels?.[hls.currentLevel]?.bitrate) {
          kbps = hls.levels[hls.currentLevel].bitrate / 1000;
        }
      }
      if (!kbps && activeStream?.bitrate && activeStream.bitrate > 0) {
        kbps = activeStream.bitrate > 200000 ? activeStream.bitrate / 1000 : activeStream.bitrate;
      }
      if (!kbps && activeStream?.size && v.duration > 0) {
        kbps = (activeStream.size * 8) / v.duration / 1000;
      } else if (!kbps && playData.file_size && v.duration > 0) {
        kbps = (playData.file_size * 8) / v.duration / 1000;
      }
      if (kbps > 0) setLiveKbps(kbps);

      const q = (v as HTMLVideoElement & { getVideoPlaybackQuality?: () => VideoPlaybackQuality })
        .getVideoPlaybackQuality?.();
      if (q) setDroppedFrames({ dropped: q.droppedVideoFrames, total: q.totalVideoFrames });
    }, 1000);
    return () => window.clearInterval(timer);
  }, [activeStream, playData.file_size]);

  // Sleep timer
  useEffect(() => {
    if (!sleepEndAt) {
      setSleepLeftMin(0);
      return;
    }
    const tick = () => {
      const rem = sleepEndAt - Date.now();
      if (rem <= 0) {
        setSleepEndAt(0);
        setSleepLeftMin(0);
        videoRef.current?.pause();
        flashOSD('定时休眠已触发，播放暂停');
      } else {
        setSleepLeftMin(Math.ceil(rem / 60000));
      }
    };
    tick();
    const t = window.setInterval(tick, 10000);
    return () => window.clearInterval(t);
  }, [sleepEndAt, flashOSD]);

  const switchViaPreviewShare = useCallback(
    async (shareFid: string, fileName: string) => {
      let res: PrepareResponse;
      if (sessionState?.id) {
        try {
          res = await api.switchShareFile(sessionState.id, {
            share_fid: shareFid,
            file_name: fileName,
          });
        } catch (switchErr) {
          if (!effectiveShareUrl) throw switchErr;
          res = await api.preparePreview({
            share_url: effectiveShareUrl,
            share_pwd: effectiveSharePwd,
            file_ids: [shareFid],
            title_hint: input.title,
            media_type: 'tv',
          });
        }
      } else if (effectiveShareUrl) {
        res = await api.preparePreview({
          share_url: effectiveShareUrl,
          share_pwd: effectiveSharePwd,
          file_ids: [shareFid],
          title_hint: input.title,
          media_type: 'tv',
        });
      } else {
        throw new Error('预览会话已过期，请从列表重新打开');
      }
      setSessionState(res.session);
      setCurrentFid(res.play.file_id);
      setPlayData(res.play);
      if (res.subtitles?.length) setCloudSubtitles(res.subtitles);
      setSelectedRes(res.play.recommended_resolution || res.play.transcodes?.[0]?.resolution || '');
      pendingResumeRef.current = 0;
      flashOSD(`已秒切：${fileName}`);
    },
    [sessionState?.id, effectiveShareUrl, effectiveSharePwd, input.title, flashOSD]
  );

  // Episode switcher (supports both already-saved FIDs and lazy on-demand share folder episodes!)
  const switchEpisode = useCallback(
    async (ep: UnifiedEpisode) => {
      if (switchingEp) return;
      if (ep.savedFid && ep.savedFid === currentFid) return;
      setSwitchingEp(true);
      setSwitchingEpLabel(ep.fileName);
      setNextCountdown(null);
      setOpenPopover(null);
      try {
        if (ep.savedFid) {
          try {
            const nextPlay = await api.resolvePlay(ep.savedFid);
            setCurrentFid(ep.savedFid);
            setPlayData(nextPlay);
            setSelectedRes(nextPlay.recommended_resolution || nextPlay.transcodes?.[0]?.resolution || '');
            pendingResumeRef.current = 0;
            flashOSD(`已切换：${ep.fileName}`);
            return;
          } catch (resolveErr) {
            if (input.mode !== 'preview') throw resolveErr;
          }
          await switchViaPreviewShare(ep.shareFid || ep.savedFid, ep.fileName);
        } else if (ep.shareFid) {
          await switchViaPreviewShare(ep.shareFid, ep.fileName);
        }
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '切换剧集失败', 'error');
      } finally {
        setSwitchingEp(false);
        setSwitchingEpLabel('');
      }
    },
    [switchingEp, currentFid, input.mode, switchViaPreviewShare, flashOSD, onNotify]
  );

  // Auto-next 5s countdown
  useEffect(() => {
    if (nextCountdown === null) return;
    if (nextCountdown <= 0) {
      setNextCountdown(null);
      if (hasNext) {
        const nextEp = episodeList[currentEpIdx + 1];
        if (nextEp) void switchEpisode(nextEp);
      }
      return;
    }
    const t = window.setTimeout(() => setNextCountdown((c) => (c !== null ? c - 1 : null)), 1000);
    return () => window.clearTimeout(t);
  }, [nextCountdown, hasNext, episodeList, currentEpIdx, switchEpisode]);

  // Intro / Outro prompts
  const showIntroPrompt =
    skipMarks.intro_sec > 5 &&
    currentTime > 1 &&
    currentTime < skipMarks.intro_sec - 2 &&
    skipDismissed !== 'intro';
  const showOutroPrompt =
    skipMarks.outro_sec > 5 &&
    duration > 60 &&
    duration - currentTime <= skipMarks.outro_sec &&
    duration - currentTime > 2 &&
    hasNext &&
    skipDismissed !== 'outro';

  const saveSkipMarks = async (patch: Partial<SkipMark>) => {
    const next: SkipMark = {
      media_key: mediaKey,
      intro_sec: patch.intro_sec ?? skipMarks.intro_sec,
      outro_sec: patch.outro_sec ?? skipMarks.outro_sec,
    };
    setSkipMarks(next);
    if (user.authenticated) {
      await api.upsertSkipMarks(next).catch(() => {});
    } else {
      try {
        localStorage.setItem(`mooncast.skip.${mediaKey}`, JSON.stringify(next));
      } catch {
        // ignore
      }
    }
  };


  const togglePopover = useCallback((next: Exclude<ActivePopover, null>) => {
    setOpenPopover((prev) => {
      const target = prev === next ? null : next;
      if (target !== null) setTelemetryOpen(false);
      if (target === 'subtitle') {
        if (hideTimerRef.current) window.clearTimeout(hideTimerRef.current);
        setControlsVisible(false);
      }
      return target;
    });
  }, []);

  useEffect(() => {
    if (openPopover !== null) setTelemetryOpen(false);
    if (openPopover === 'subtitle') {
      if (hideTimerRef.current) window.clearTimeout(hideTimerRef.current);
      setControlsVisible(false);
    }
  }, [openPopover]);

  useEffect(() => {
    const onFsChange = () => setIsNativeFullscreen(Boolean(document.fullscreenElement));
    document.addEventListener('fullscreenchange', onFsChange);
    return () => document.removeEventListener('fullscreenchange', onFsChange);
  }, []);

  const toggleNativeFullscreen = useCallback(() => {
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
      return;
    }
    const target = videoWrapRef.current || stageRef.current;
    if (!document.fullscreenEnabled || !target?.requestFullscreen) {
      setWebFullscreen((w) => !w);
      return;
    }
    target
      .requestFullscreen()
      .then(() => {
        window.setTimeout(() => {
          if (!document.fullscreenElement) {
            setWebFullscreen((w) => !w);
          }
        }, 120);
      })
      .catch(() => {
        setWebFullscreen((w) => !w);
      });
  }, []);

  const handleClose = useCallback(() => {
    videoRef.current?.pause();
    flushProgress();
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
    }
    if (input.mode === 'preview' && sessionState && !collectedRef.current && !destroyedRef.current) {
      destroyedRef.current = true;
      void api.destroyPreview(sessionState.id, true).catch(() => {});
    }
    onClose(false);
  }, [input.mode, sessionState, flushProgress, onClose]);

  // Keyboard shortcuts
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement)?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA') return;
      const v = videoRef.current;
      if (!v) return;

      if (e.key === 'Escape') {
        if (openPopover) setOpenPopover(null);
        else if (showHotkeys) setShowHotkeys(false);
        else if (webFullscreen) setWebFullscreen(false);
        else handleClose();
      } else if (e.key === ' ') {
        e.preventDefault();
        if (v.paused) v.play().catch(() => {});
        else v.pause();
        flashOSD(v.paused ? '暂停' : '播放');
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault();
        v.currentTime = Math.max(0, v.currentTime - 5);
        flashOSD('后退 5 秒');
      } else if (e.key === 'ArrowRight') {
        e.preventDefault();
        if (e.repeat) return;
        rightKeyLongRef.current = false;
        rightKeyTimerRef.current = window.setTimeout(() => {
          rightKeyLongRef.current = true;
          rateBeforeHoldRef.current = v.playbackRate;
          v.playbackRate = 2;
          longPress2xRef.current = true;
          setLongPress2x(true);
        }, 280);
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        const nv = Math.min(1, +(volume + 0.1).toFixed(2));
        setVolume(nv);
        setMuted(false);
        flashOSD(`音量 ${Math.round(nv * 100)}%`);
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        const nv = Math.max(0, +(volume - 0.1).toFixed(2));
        setVolume(nv);
        flashOSD(`音量 ${Math.round(nv * 100)}%`);
      } else if (e.key.toLowerCase() === 'm') {
        setMuted((m) => {
          flashOSD(!m ? '已静音' : '取消静音');
          return !m;
        });
      } else if (e.key.toLowerCase() === 'f') {
        toggleNativeFullscreen();
      } else if (e.key.toLowerCase() === 's') {
        setSidebarOpen((o) => !o);
      } else if (e.key === '?' || e.key === '/') {
        setShowHotkeys((h) => !h);
      }
      bumpControls();
    };

    const onKeyUp = (e: KeyboardEvent) => {
      if (e.key === 'ArrowRight') {
        if (rightKeyTimerRef.current) {
          window.clearTimeout(rightKeyTimerRef.current);
          rightKeyTimerRef.current = null;
        }
        const v = videoRef.current;
        if (rightKeyLongRef.current && v) {
          v.playbackRate = rateBeforeHoldRef.current;
          longPress2xRef.current = false;
          setLongPress2x(false);
        } else if (v) {
          v.currentTime = Math.min(v.duration || v.currentTime + 5, v.currentTime + 5);
          flashOSD('快进 5 秒');
        }
        rightKeyLongRef.current = false;
      }
    };

    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('keyup', onKeyUp);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('keyup', onKeyUp);
    };
  }, [handleClose, openPopover, showHotkeys, webFullscreen, volume, flashOSD, bumpControls]);

  // Touch gestures + Via/WebView 2.0x lock prevention
  const cancelTouchGesture = useCallback(() => {
    const st = touchStateRef.current;
    if (st.holdTimer) {
      window.clearTimeout(st.holdTimer);
      st.holdTimer = null;
    }
    if (st.mode === 'hold2x' || longPress2xRef.current) {
      if (videoRef.current) {
        videoRef.current.playbackRate = rateBeforeHoldRef.current;
      }
      longPress2xRef.current = false;
      setLongPress2x(false);
      window.setTimeout(() => {
        suppressClickRef.current = false;
      }, 200);
    }
    st.mode = 'none';
  }, []);

  useEffect(() => {
    const onVis = () => {
      cancelTouchGesture();
    };
    window.addEventListener('touchend', cancelTouchGesture, { capture: true, passive: true });
    window.addEventListener('touchcancel', cancelTouchGesture, { capture: true, passive: true });
    window.addEventListener('blur', cancelTouchGesture);
    document.addEventListener('visibilitychange', onVis);
    return () => {
      window.removeEventListener('touchend', cancelTouchGesture, true);
      window.removeEventListener('touchcancel', cancelTouchGesture, true);
      window.removeEventListener('blur', cancelTouchGesture);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, [cancelTouchGesture]);

  const onTouchStart = (e: React.TouchEvent<HTMLDivElement>) => {
    if (
      openPopover !== null ||
      telemetryOpen ||
      scrubPct !== null ||
      (e.target as HTMLElement | null)?.closest('[data-player-ui="true"]')
    ) {
      cancelTouchGesture();
      return;
    }
    if (e.touches.length !== 1) {
      cancelTouchGesture();
      return;
    }
    const t = e.touches[0];
    const rect = e.currentTarget.getBoundingClientRect();
    const v = videoRef.current;
    const st = touchStateRef.current;
    st.startX = t.clientX;
    st.startY = t.clientY;
    st.startTime = v?.currentTime || 0;
    st.startVol = volume;
    st.startBright = brightness;
    st.mode = 'none';
    if (st.holdTimer) window.clearTimeout(st.holdTimer);
    if (t.clientX - rect.left > rect.width * 0.65 && v && !v.paused) {
      st.holdTimer = window.setTimeout(() => {
        st.mode = 'hold2x';
        suppressClickRef.current = true;
        rateBeforeHoldRef.current = v.playbackRate;
        v.playbackRate = 2;
        longPress2xRef.current = true;
        setLongPress2x(true);
      }, 500);
    }
  };

  const onTouchMove = (e: React.TouchEvent<HTMLDivElement>) => {
    if (
      openPopover !== null ||
      telemetryOpen ||
      scrubPct !== null ||
      (e.target as HTMLElement | null)?.closest('[data-player-ui="true"]')
    ) {
      return;
    }
    if (e.touches.length !== 1) return;
    const t = e.touches[0];
    const st = touchStateRef.current;
    const dx = t.clientX - st.startX;
    const dy = t.clientY - st.startY;
    if (st.mode === 'hold2x') return;
    if (Math.abs(dx) > 6 || Math.abs(dy) > 6) {
      if (st.holdTimer) {
        window.clearTimeout(st.holdTimer);
        st.holdTimer = null;
      }
    }
    const rect = e.currentTarget.getBoundingClientRect();
    if (st.mode === 'none' && (Math.abs(dx) > 14 || Math.abs(dy) > 14)) {
      if (Math.abs(dx) > Math.abs(dy)) st.mode = 'seek';
      else if (!isMobilePortrait) st.mode = st.startX - rect.left < rect.width / 2 ? 'bright' : 'vol';
    }
    if (st.mode === 'seek' && videoRef.current && duration > 0) {
      const target = Math.max(0, Math.min(duration, st.startTime + (dx / rect.width) * 180));
      videoRef.current.currentTime = target;
      flashOSD(`${fmtClock(target)} / ${fmtClock(duration)}`);
    } else if (st.mode === 'vol') {
      const nv = Math.max(0, Math.min(1, +(st.startVol - dy / 220).toFixed(2)));
      setVolume(nv);
      setMuted(nv === 0);
      flashOSD(`音量 ${Math.round(nv * 100)}%`);
    } else if (st.mode === 'bright') {
      const nb = Math.max(40, Math.min(160, Math.round(st.startBright - (dy / 220) * 100)));
      setBrightness(nb);
      flashOSD(`亮度 ${nb}%`);
    }
  };

  // Multi local subtitle upload
  const handleSubtitleFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files || []);
    if (!files.length) return;
    let lastAdded: SubtitleOption | null = null;
    const added: SubtitleOption[] = [];
    for (const file of files) {
      if (isImageSubtitleFilename(file.name)) {
        onNotify(
          '浏览器暂不支持图形字幕 (.sup/.sub)，请使用 IINA/Infuse/PotPlayer 外部播放或上传 .ass/.srt',
          'error'
        );
        continue;
      }
      const buf = await file.arrayBuffer();
      const text = decodeSubtitleBytes(buf);
      const vttText = convertSubtitleToVttText(file.name, text);
      if (!vttText) {
        onNotify(`无法解析字幕文件：${file.name}`, 'error');
        continue;
      }
      const opt: SubtitleOption = {
        id: `local:${Date.now()}-${file.name}`,
        label: file.name,
        source: 'local',
        rawVtt: vttText,
      };
      added.push(opt);
      lastAdded = opt;
    }
    if (added.length > 0) {
      setLocalSubtitles((prev) => [...prev, ...added]);
      if (lastAdded) {
        autoSubLoadedForRef.current = `${currentFid}:${playData.file_name}`;
        void applySubtitleOption(lastAdded, { persist: true, targetFid: currentFid });
      }
    }
    e.target.value = '';
  };

  // Smooth pointer-drag scrubber: move thumb dot immediately at 60fps, seek video only on release
  const calcPctAtClientX = (clientX: number) => {
    const bar = progressRef.current;
    if (!bar) return 0;
    const rect = bar.getBoundingClientRect();
    if (rect.width <= 0) return 0;
    return Math.max(0, Math.min(100, ((clientX - rect.left) / rect.width) * 100));
  };

  const handleProgressPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (duration <= 0) return;
    e.stopPropagation();
    const initPct = calcPctAtClientX(e.clientX);
    scrubPctRef.current = initPct;
    setScrubPct(initPct);
    setHoverTime({ pct: initPct, sec: (initPct / 100) * duration });
    bumpControls();

    const onMove = (ev: PointerEvent) => {
      const nextPct = calcPctAtClientX(ev.clientX);
      scrubPctRef.current = nextPct;
      setScrubPct(nextPct);
      setHoverTime({ pct: nextPct, sec: (nextPct / 100) * duration });
    };

    const onUp = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
      const finalPct = scrubPctRef.current;
      scrubPctRef.current = null;
      setScrubPct(null);
      setHoverTime(null);
      const v = videoRef.current;
      if (v && finalPct !== null && duration > 0) {
        const targetSec = (finalPct / 100) * duration;
        setCurrentTime(targetSec);
        v.currentTime = targetSec;
      }
    };

    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  };

  const handleSearchTMDB = async () => {
    if (!collectTitle.trim()) return;
    setSearchingTmdb(true);
    try {
      const hits = await api.searchTMDB(collectTitle.trim(), collectType);
      setTmdbHits(hits || []);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '搜索 TMDB 失败', 'error');
    } finally {
      setSearchingTmdb(false);
    }
  };

  const handleCollect = async () => {
    if (!sessionState || collecting) return;
    setCollecting(true);
    try {
      const extraSet = new Set<string>();
      if (collectWholeFolder && shareEpisodes.length > 1) {
        for (const e of shareEpisodes) extraSet.add(e.fid);
      }
      for (const s of shareSubtitles) {
        if (s.fid) extraSet.add(s.fid);
      }
      const extraIds = extraSet.size > 0 ? Array.from(extraSet) : undefined;
      const res = await api.collectPreview(sessionState.id, {
        media_type: collectType,
        title: collectTitle.trim() || input.title,
        tmdb_id: selectedTmdbId,
        enable_tracking: collectType === 'tv' && enableTracking,
        extra_file_ids: extraIds,
        share_sub_path: input.folderPath || '',
      });
      collectedRef.current = true;
      onCollected(res.media_item.title);
      onClose(false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '收藏入库失败', 'error');
    } finally {
      setCollecting(false);
    }
  };

  const openCollectSheet = () => {
    if (!user.authenticated) {
      onRequireAuth(() => setShowCollect(true));
      return;
    }
    setShowCollect((v) => !v);
  };

  const externalStreamURL = useMemo(() => {
    const rel = activeStream?.stream_302_url || playData.original?.stream_302_url || '';
    return rel ? `${window.location.origin}${rel}` : '';
  }, [activeStream, playData.original]);

  const copyLink = async () => {
    if (!externalStreamURL) return;
    const ok = await copyToClipboard(externalStreamURL);
    if (ok) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } else {
      onNotify('当前浏览器限制自动复制，请长按链接手动复制', 'error');
    }
  };

  const playerUiStopProps = {
    'data-player-ui': 'true',
    onTouchStart: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchMove: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchEnd: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchCancel: (e: React.TouchEvent) => e.stopPropagation(),
    onWheel: (e: React.WheelEvent) => e.stopPropagation(),
  } as const;

  const resBadge = resolutionBadge(videoDim.w, videoDim.h) || activeStream?.resolution?.toUpperCase() || '';
  const progressPct = duration > 0 ? Math.min(100, (currentTime / duration) * 100) : 0;
  const displayProgressPct = scrubPct !== null ? scrubPct : progressPct;
  const displayCurrentTime = scrubPct !== null && duration > 0 ? (scrubPct / 100) * duration : currentTime;
  const bufferedPct = duration > 0 ? Math.min(100, (bufferedEnd / duration) * 100) : 0;

  return (
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      exit={{ opacity: 0 }}
      transition={{ duration: 0.2 }}
      className={`fixed inset-0 z-50 bg-black/75 backdrop-blur-2xl flex items-center justify-center ${
        webFullscreen || isNativeFullscreen || isCompactLandscape ? 'p-0' : 'p-0 sm:p-4'
      }`}
      onClick={(e) => {
        if (e.target === e.currentTarget && !webFullscreen && !isCompactLandscape) handleClose();
      }}
    >
      <motion.div
        ref={stageRef}
        initial={{ opacity: 0, scale: 0.96, y: 12 }}
        animate={{ opacity: 1, scale: 1, y: 0 }}
        exit={{ opacity: 0, scale: 0.96, y: 12 }}
        transition={{ type: 'spring', stiffness: 360, damping: 32, mass: 0.9 }}
        className={`w-full overflow-hidden flex flex-col ${
          webFullscreen || isNativeFullscreen || isCompactLandscape
            ? 'fixed inset-0 w-screen h-screen max-w-none max-h-none rounded-none border-0 bg-black'
            : 'glass-sheet h-[100dvh] sm:h-[88vh] sm:min-h-[540px] sm:max-h-[960px] max-w-[1380px] rounded-none sm:rounded-3xl'
        }`}
      >
        {/* Minimal Outer Theater Chrome (hidden in Web/Native Fullscreen & Compact Landscape!) */}
        {!webFullscreen && !isNativeFullscreen && !isCompactLandscape && (
        <div className="px-3 py-2 sm:px-5 sm:py-2.5 border-b border-[var(--border-hairline)] flex items-center justify-between gap-2 sm:gap-3 shrink-0">
          <div className="min-w-0 flex-1 flex items-center gap-2 sm:gap-2.5">
            <h2 className="text-[14px] sm:text-[15px] font-bold sm:font-semibold truncate flex-1 min-w-0">{input.title}</h2>
            {input.mode === 'preview' && (
              <span className="hidden sm:inline-flex px-2 py-0.5 rounded-full text-[10px] font-medium bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/20 shrink-0">
                阅后即焚预览
              </span>
            )}
            <span className="hidden md:inline text-[11px] text-[var(--text-tertiary)] truncate">
              {playData.file_name} {playData.file_size ? `· ${formatBytes(playData.file_size)}` : ''}
            </span>
          </div>

          <div className="flex items-center gap-1.5 sm:gap-2 shrink-0">
            {input.mode === 'preview' && sessionState && (
              <button
                type="button"
                onClick={openCollectSheet}
                className="px-2.5 py-1 sm:px-3 sm:py-1.5 rounded-full bg-amber-500/15 hover:bg-amber-500/25 text-amber-700 dark:text-amber-300 border border-amber-500/30 text-[11px] sm:text-[12px] font-semibold inline-flex items-center gap-1 sm:gap-1.5 transition-all active:scale-95 cursor-pointer shrink-0"
              >
                <Star className="w-3 h-3 sm:w-3.5 sm:h-3.5 fill-current" />
                收藏入库
              </button>
            )}

            <button
              type="button"
              onClick={() => setSidebarOpen((o) => !o)}
              title={sidebarOpen ? '隐藏观影侧边栏 (S)' : '展开观影侧边栏 (S)'}
              className="hidden lg:flex w-8 h-8 rounded-full subtle-chip subtle-chip-hover items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
            >
              {sidebarOpen ? <PanelRightClose className="w-4 h-4" /> : <PanelRightOpen className="w-4 h-4" />}
            </button>

            <button
              type="button"
              onClick={handleClose}
              title="关闭 (Esc)"
              className="w-8 h-8 rounded-full subtle-chip subtle-chip-hover flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        </div>
        )}

        {/* Main Body: Video Viewport + Collapsible macOS Frosted Sidebar */}
        <div className="flex-1 min-h-0 flex flex-col lg:flex-row overflow-hidden">
          {/* Video Viewport */}
          <div
            ref={videoWrapRef}
            onMouseMove={wakeCursorOnly}
            onMouseLeave={() => {
              if (!paused && !openPopover) setControlsVisible(false);
            }}
            onTouchStart={onTouchStart}
            onTouchMove={onTouchMove}
            onTouchEnd={cancelTouchGesture}
            onTouchCancel={cancelTouchGesture}
            onWheel={(e) => {
              if (openPopover || Math.abs(e.deltaY) < 4) return;
              const nv = Math.max(0, Math.min(1, +(volume + (e.deltaY < 0 ? 0.05 : -0.05)).toFixed(2)));
              setVolume(nv);
              setMuted(nv === 0);
              flashOSD(`音量 ${Math.round(nv * 100)}%`);
            }}
            className={`relative w-full min-w-0 bg-black flex items-center justify-center overflow-hidden select-none ${
              shouldHideCursor ? 'cursor-none' : 'cursor-default'
            } ${
              isImmersiveLandscape
                ? 'flex-1 h-full'
                : 'aspect-video flex-none lg:aspect-auto lg:flex-1 lg:min-h-[340px]'
            }`}
          >
            <video
              ref={videoRef}
              playsInline
              disableRemotePlayback
              {...({
                referrerPolicy: 'no-referrer',
                'webkit-playsinline': 'true',
                'x5-playsinline': 'true',
                'x5-video-player-type': 'h5-page',
              } as Record<string, string>)}
              style={{
                objectFit: fitMode,
                transform: mirrored ? 'scaleX(-1) translateZ(0)' : isNativeFullscreen ? 'translateZ(0)' : undefined,
                filter: brightness !== 100 ? `brightness(${brightness}%)` : undefined,
              }}
              onClick={() => {
                if (openPopover) {
                  setOpenPopover(null);
                  return;
                }
                if (suppressClickRef.current) return;
                const v = videoRef.current;
                if (!v) return;
                // 第一次单击只唤醒控制菜单，不误触暂停；菜单已显示时再单击才暂停/播放
                if (!controlsVisible && !v.paused) {
                  bumpControls();
                  return;
                }
                if (v.paused) v.play().catch(() => {});
                else v.pause();
                bumpControls();
              }}
              onDoubleClick={toggleNativeFullscreen}
              onPlay={() => {
                setPaused(false);
                bumpControls();
              }}
              onPause={() => {
                setPaused(true);
                setControlsVisible(true);
                flushProgress();
              }}
              onSeeked={() => flushProgress()}
              onLoadedMetadata={() => {
                const v = videoRef.current;
                if (!v) return;
                if (Number.isFinite(v.duration)) setDuration(v.duration);
                if (v.videoWidth > 0) setVideoDim({ w: v.videoWidth, h: v.videoHeight });
                if (pendingResumeRef.current > 3 && pendingResumeRef.current < (v.duration || 1e9) - 5) {
                  v.currentTime = pendingResumeRef.current;
                  flashOSD(`已续播至 ${fmtClock(pendingResumeRef.current)}`);
                  pendingResumeRef.current = 0;
                }
              }}
              onTimeUpdate={() => {
                const v = videoRef.current;
                if (!v) return;
                setCurrentTime(v.currentTime || 0);
                setBufferedAhead(bufferedAheadSec(v));
                if (Number.isFinite(v.duration)) setDuration(v.duration);
              }}
              onEnded={() => {
                if (sleepAfterEp) {
                  setSleepAfterEp(false);
                  flashOSD('本集播完，已停止连播');
                  return;
                }
                if (hasNext) {
                  setNextCountdown(5);
                }
              }}
              onError={(e) => {
                const v = e.currentTarget;
                const mediaErr = v.error;
                const codeMap: Record<number, string> = {
                  1: 'MEDIA_ERR_ABORTED',
                  2: 'MEDIA_ERR_NETWORK',
                  3: 'MEDIA_ERR_DECODE',
                  4: 'MEDIA_ERR_SRC_NOT_SUPPORTED',
                };
                const errCode = mediaErr?.code || 0;
                const errName = codeMap[errCode] || 'UNKNOWN';
                const res = activeStream?.resolution || 'original';
                const errMsg = mediaErr?.message || `${errName}(${errCode})，当前直链或解码不被浏览器支持`;

                api.reportPlayerLog({
                  level: 'ERROR',
                  stage: 'html5_video',
                  file_id: currentFid,
                  file_name: playData.file_name,
                  resolution: res,
                  format: activeStream?.format || playData.container,
                  stream_url: activeStream?.stream_302_url || playData.original?.stream_302_url || '',
                  error_code: errCode,
                  error_name: errName,
                  error_message: errMsg,
                  network_state: v.networkState,
                  ready_state: v.readyState,
                  page_origin: window.location.origin,
                });

                const attemptKey = `${currentFid}:${res}`;
                if ((res === '4k' || res === '2k') && !autoFallbackRef.current.has(attemptKey)) {
                  const curIdx = (playData.transcodes || []).findIndex((q) => q.resolution === res);
                  const nextQ = curIdx >= 0 ? playData.transcodes?.[curIdx + 1] : undefined;
                  if (nextQ) {
                    autoFallbackRef.current.add(attemptKey);
                    setSelectedRes(nextQ.resolution);
                    onNotify(`${res.toUpperCase()} 档位加载异常 (${errName})，已自动切换至 ${nextQ.label}`);
                    return;
                  }
                }
                const friendlyErr =
                  errCode === 3 || errCode === 4
                    ? '当前浏览器不支持该画质视频编码（常见于 Firefox 播放 4K/HDR/HEVC），建议切换较低清晰度、换用 Edge/Chrome，或使用桌面/安卓客户端原画播放'
                    : errCode === 2
                    ? '视频流网络连接中断，请检查网络或点击重试'
                    : `播放失败 [${errName}/${errCode}]，可在下方切换清晰度或唤起外部播放器`;
                setPlayErr(friendlyErr);
              }}
              className="w-full h-full mooncast-video"
            />
            <SubtitleOverlay
              videoRef={videoRef}
              rawVtt={activeRawVtt}
              offsetSec={subOffsetSec}
              controlsVisible={showBottomControls}
              isMobilePortrait={isMobilePortrait}
              isCompactLandscape={isCompactLandscape}
              fontScale={subStyle.fontScale}
              bottomPct={subStyle.bottomPct}
            />

            {/* COMPACT LANDSCAPE TOP BAR (Exit + Title + Telemetry Pill) */}
            <AnimatePresence>
              {isCompactLandscape && !isSubtitlePanelOpen && (controlsVisible || telemetryOpen || scrubPct !== null) && (
                <motion.div
                  initial={{ opacity: 0, y: -8 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: -8 }}
                  transition={{ duration: 0.16 }}
                  {...playerUiStopProps}
                  onClick={(e) => e.stopPropagation()}
                  className="absolute top-0 inset-x-0 z-20 px-3 pt-2 pb-4 bg-gradient-to-b from-black/75 via-black/35 to-transparent flex items-center justify-between gap-2 text-white"
                >
                  <div className="min-w-0 flex items-center gap-2 flex-1">
                    <button
                      type="button"
                      onClick={() => {
                        if (document.fullscreenElement) {
                          document.exitFullscreen().catch(() => {});
                        } else if (webFullscreen) {
                          setWebFullscreen(false);
                        } else {
                          void handleClose();
                        }
                      }}
                      className="w-7 h-7 rounded-full bg-black/50 border border-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                      title="退出"
                    >
                      <ArrowLeft className="w-3.5 h-3.5" />
                    </button>
                    <span className="text-[12px] font-semibold truncate min-w-0">{input.title}</span>
                  </div>

                  <div className="relative flex flex-col items-end shrink-0">
                    <button
                      type="button"
                      onClick={() =>
                        setTelemetryOpen((o) => {
                          const next = !o;
                          if (next) setOpenPopover(null);
                          return next;
                        })
                      }
                      className={`px-2.5 py-1 rounded-full border border-white/15 text-[10px] font-mono text-white/90 inline-flex items-center gap-1.5 shadow-lg cursor-pointer ${
                        isNativeFullscreen ? 'bg-black/80 hover:bg-black/90' : 'bg-black/60 hover:bg-black/75 backdrop-blur-xl'
                      }`}
                    >
                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shadow-[0_0_8px_#34d399]" />
                      <span className="font-semibold">
                        {videoDim.w > 0 && videoDim.h > 0 ? `${videoDim.w}×${videoDim.h}` : activeStream?.label || '直链'}
                      </span>
                      {resBadge && (
                        <span className="px-1 rounded bg-[#0A84FF]/30 text-[#70B5FF] text-[9px] font-semibold">
                          {resBadge}
                        </span>
                      )}
                      <span className="text-white/40">|</span>
                      <span className="text-sky-300">{liveKbps > 0 ? fmtBandwidth(liveKbps) : '测速中'}</span>
                    </button>

                    <AnimatePresence>
                      {telemetryOpen && (
                        <motion.div
                          initial={{ opacity: 0, y: -4, scale: 0.96 }}
                          animate={{ opacity: 1, y: 0, scale: 1 }}
                          exit={{ opacity: 0, y: -4, scale: 0.96 }}
                          className={`absolute top-9 right-0 w-52 max-w-[60vw] max-h-[65vh] overflow-y-auto overscroll-contain rounded-2xl border border-white/15 p-2.5 text-[10px] font-mono text-white/80 space-y-1 shadow-2xl ${
                            isNativeFullscreen ? 'bg-black/90' : 'bg-black/82 backdrop-blur-2xl'
                          }`}
                        >
                          <div className="flex items-center justify-between text-white/50 pb-1 border-b border-white/10">
                            <span className="inline-flex items-center gap-1">
                              <Activity className="w-3 h-3 text-[#0A84FF]" /> 实时流遥测
                            </span>
                            <span>{activeStream?.format?.toUpperCase() || playData.container?.toUpperCase()}</span>
                          </div>
                          <div className="flex justify-between">
                            <span className="text-white/50">分辨率</span>
                            <span>{videoDim.w > 0 ? `${videoDim.w} × ${videoDim.h}` : '—'}</span>
                          </div>
                          <div className="flex justify-between">
                            <span className="text-white/50">实时码率</span>
                            <span className="text-sky-300">{liveKbps > 0 ? fmtBandwidth(liveKbps) : '—'}</span>
                          </div>
                          <div className="flex justify-between">
                            <span className="text-white/50">前向缓冲</span>
                            <span>{bufferedAhead.toFixed(1)} s</span>
                          </div>
                          <div className="flex justify-between">
                            <span className="text-white/50">倍速 / 字幕</span>
                            <span>{rate}x · {activeSubId === 'off' ? '关' : '开'}</span>
                          </div>
                          {droppedFrames.total > 0 && (
                            <div className="flex justify-between">
                              <span className="text-white/50">丢帧</span>
                              <span>
                                {droppedFrames.dropped} / {droppedFrames.total}
                              </span>
                            </div>
                          )}
                        </motion.div>
                      )}
                    </AnimatePresence>
                  </div>
                </motion.div>
              )}
            </AnimatePresence>

            {/* TOP-RIGHT HUD: Desktop & Mobile Portrait (auto-hides when idle!) */}
            <AnimatePresence>
              {!isCompactLandscape && !isSubtitlePanelOpen && sidebarOpen && (controlsVisible || telemetryOpen || scrubPct !== null) && (
                <motion.div
                  initial={{ opacity: 0, y: -6, scale: 0.96 }}
                  animate={{ opacity: 1, y: 0, scale: 1 }}
                  exit={{ opacity: 0, y: -6, scale: 0.96 }}
                  transition={{ type: 'spring', stiffness: 420, damping: 32 }}
                  {...playerUiStopProps}
                  className={`absolute z-20 flex flex-col items-end gap-1.5 ${
                    isMobilePortrait ? 'top-2 right-2' : 'top-3.5 right-3.5 gap-2'
                  }`}
                  onClick={(e) => e.stopPropagation()}
                >
                  <button
                    type="button"
                    onClick={() =>
                      setTelemetryOpen((o) => {
                        const next = !o;
                        if (next) setOpenPopover(null);
                        return next;
                      })
                    }
                    className={`rounded-full border border-white/15 font-mono text-white/90 inline-flex items-center shadow-lg cursor-pointer transition-colors ${
                      isNativeFullscreen ? 'bg-black/80 hover:bg-black/90' : 'bg-black/60 hover:bg-black/75 backdrop-blur-xl'
                    } ${
                      isMobilePortrait ? 'px-2 py-1 text-[10px] gap-1.5' : 'px-3 py-1.5 text-[11px] gap-2'
                    }`}
                  >
                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shadow-[0_0_8px_#34d399]" />
                    <span className="font-semibold">
                      {videoDim.w > 0 && videoDim.h > 0 ? `${videoDim.w}×${videoDim.h}` : activeStream?.label || '直链'}
                    </span>
                    {resBadge && (
                      <span className={`px-1.5 py-0.2 rounded bg-[#0A84FF]/30 text-[#70B5FF] font-semibold ${isMobilePortrait ? 'text-[9px]' : 'text-[10px]'}`}>
                        {resBadge}
                      </span>
                    )}
                    <span className="text-white/40">|</span>
                    <span className="text-sky-300">{liveKbps > 0 ? fmtBandwidth(liveKbps) : '测速中'}</span>
                    {activeStream?.format && (
                      <>
                        <span className="text-white/40 hidden sm:inline">|</span>
                        <span className="text-white/60 uppercase hidden sm:inline">{activeStream.format}</span>
                      </>
                    )}
                  </button>

                  <AnimatePresence>
                    {telemetryOpen && (
                      <motion.div
                        initial={{ opacity: 0, y: -4, scale: 0.96 }}
                        animate={{ opacity: 1, y: 0, scale: 1 }}
                        exit={{ opacity: 0, y: -4, scale: 0.96 }}
                        className={`rounded-2xl border border-white/15 font-mono text-white/80 shadow-2xl overscroll-contain ${
                          isNativeFullscreen ? 'bg-black/88' : 'bg-black/75 backdrop-blur-2xl'
                        } ${
                          isMobilePortrait
                            ? 'max-w-[200px] w-48 p-2 text-[10px] space-y-1 max-h-[calc(100%-3rem)] overflow-y-auto'
                            : 'w-60 p-3 text-[11px] space-y-1.5'
                        }`}
                      >
                        <div className="flex items-center justify-between text-white/50 pb-1 border-b border-white/10">
                          <span className="inline-flex items-center gap-1">
                            <Activity className="w-3 h-3 text-[#0A84FF]" /> 实时流遥测
                          </span>
                          <span>{activeStream?.format?.toUpperCase() || playData.container?.toUpperCase()}</span>
                        </div>
                        <div className="flex justify-between">
                          <span className="text-white/50">分辨率</span>
                          <span>{videoDim.w > 0 ? `${videoDim.w} × ${videoDim.h}` : '—'}</span>
                        </div>
                        <div className="flex justify-between">
                          <span className="text-white/50">实时码率</span>
                          <span className="text-sky-300">{liveKbps > 0 ? fmtBandwidth(liveKbps) : '—'}</span>
                        </div>
                        <div className="flex justify-between">
                          <span className="text-white/50">前向缓冲</span>
                          <span>{bufferedAhead.toFixed(1)} s</span>
                        </div>
                        <div className="flex justify-between">
                          <span className="text-white/50">倍速 / 字幕</span>
                          <span>{rate}x · {activeSubId === 'off' ? '关' : '开'}</span>
                        </div>
                        {droppedFrames.total > 0 && (
                          <div className="flex justify-between">
                            <span className="text-white/50">丢帧</span>
                            <span>
                              {droppedFrames.dropped} / {droppedFrames.total}
                            </span>
                          </div>
                        )}
                      </motion.div>
                    )}
                  </AnimatePresence>
                </motion.div>
              )}
            </AnimatePresence>

            {/* Long-press 2x pill (clickable emergency reset) */}
            <AnimatePresence>
              {longPress2x && (
                <motion.button
                  type="button"
                  initial={{ opacity: 0, y: -8 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: -8 }}
                  {...playerUiStopProps}
                  onClick={(e) => {
                    e.stopPropagation();
                    cancelTouchGesture();
                  }}
                  className={`absolute top-4 left-1/2 -translate-x-1/2 z-30 px-3.5 py-1.5 rounded-full border border-white/20 text-[12px] text-white font-medium inline-flex items-center gap-1.5 cursor-pointer whitespace-nowrap shadow-lg ${
                    isNativeFullscreen ? 'bg-black/85' : 'bg-black/75 backdrop-blur-xl'
                  }`}
                >
                  <FastForward className="w-3.5 h-3.5 text-[#0A84FF]" /> 2.0× 倍速快进中 · 点此恢复
                </motion.button>
              )}
            </AnimatePresence>

            {/* Center OSD Toast */}
            <AnimatePresence>
              {osdText && !longPress2x && (
                <motion.div
                  initial={{ opacity: 0, scale: 0.92 }}
                  animate={{ opacity: 1, scale: 1 }}
                  exit={{ opacity: 0, scale: 0.94 }}
                  className={`absolute top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2 z-20 px-4 py-2 rounded-2xl border border-white/15 text-white text-[13px] font-medium pointer-events-none ${
                    isNativeFullscreen ? 'bg-black/85' : 'bg-black/72 backdrop-blur-xl'
                  }`}
                >
                  {osdText}
                </motion.div>
              )}
            </AnimatePresence>

            {/* Skip Intro / Outro Floating Pills */}
            <AnimatePresence>
              {showIntroPrompt && (
                <motion.div
                  initial={{ opacity: 0, x: 16 }}
                  animate={{ opacity: 1, x: 0 }}
                  exit={{ opacity: 0, x: 16 }}
                  {...playerUiStopProps}
                  onClick={(e) => e.stopPropagation()}
                  className={`absolute right-3 sm:right-4 z-20 flex items-center gap-2 px-3 sm:px-3.5 py-1.5 sm:py-2 rounded-full border border-white/15 text-white text-[11px] sm:text-[12px] ${
                    isNativeFullscreen ? 'bg-black/85' : 'bg-black/75 backdrop-blur-xl'
                  } ${
                    isMobilePortrait ? 'bottom-12' : 'bottom-20 sm:bottom-24'
                  }`}
                >
                  <button
                    type="button"
                    onClick={() => {
                      if (videoRef.current) videoRef.current.currentTime = skipMarks.intro_sec;
                      setSkipDismissed('intro');
                    }}
                    className="font-medium text-[#389BFF] hover:underline cursor-pointer"
                  >
                    跳过片头 ({fmtClock(skipMarks.intro_sec)})
                  </button>
                  <button type="button" onClick={() => setSkipDismissed('intro')} className="text-white/50 hover:text-white cursor-pointer">
                    <X className="w-3.5 h-3.5" />
                  </button>
                </motion.div>
              )}
              {showOutroPrompt && (
                <motion.div
                  initial={{ opacity: 0, x: 16 }}
                  animate={{ opacity: 1, x: 0 }}
                  exit={{ opacity: 0, x: 16 }}
                  {...playerUiStopProps}
                  onClick={(e) => e.stopPropagation()}
                  className={`absolute right-3 sm:right-4 z-20 flex items-center gap-2 px-3 sm:px-3.5 py-1.5 sm:py-2 rounded-full border border-white/15 text-white text-[11px] sm:text-[12px] ${
                    isNativeFullscreen ? 'bg-black/85' : 'bg-black/75 backdrop-blur-xl'
                  } ${
                    isMobilePortrait ? 'bottom-12' : 'bottom-20 sm:bottom-24'
                  }`}
                >
                  <button
                    type="button"
                    onClick={() => {
                      const nextEp = episodeList[currentEpIdx + 1];
                      if (nextEp) void switchEpisode(nextEp);
                    }}
                    className="font-medium text-[#389BFF] hover:underline cursor-pointer"
                  >
                    跳过片尾 · 下一集
                  </button>
                  <button type="button" onClick={() => setSkipDismissed('outro')} className="text-white/50 hover:text-white cursor-pointer">
                    <X className="w-3.5 h-3.5" />
                  </button>
                </motion.div>
              )}
            </AnimatePresence>

            {/* Auto-next 5s overlay */}
            <AnimatePresence>
              {nextCountdown !== null && hasNext && (
                <motion.div
                  initial={{ opacity: 0, y: 12 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: 12 }}
                  {...playerUiStopProps}
                  onClick={(e) => e.stopPropagation()}
                  className={`absolute left-1/2 -translate-x-1/2 z-30 px-4 py-2 rounded-2xl border border-white/15 text-white flex items-center gap-3 shadow-2xl whitespace-nowrap ${
                    isNativeFullscreen ? 'bg-black/88' : 'bg-black/80 backdrop-blur-2xl'
                  } ${
                    isMobilePortrait ? 'bottom-12' : 'bottom-20 sm:bottom-24'
                  }`}
                >
                  <span className="text-[12px]">{nextCountdown} 秒后连播下一集</span>
                  <button
                    type="button"
                    onClick={() => {
                      const nextEp = episodeList[currentEpIdx + 1];
                      if (nextEp) void switchEpisode(nextEp);
                    }}
                    className="px-3 py-1 rounded-full bg-[#0A84FF] text-[12px] font-medium cursor-pointer"
                  >
                    立即播放
                  </button>
                  <button
                    type="button"
                    onClick={() => setNextCountdown(null)}
                    className="text-[12px] text-white/60 hover:text-white cursor-pointer"
                  >
                    取消
                  </button>
                </motion.div>
              )}
            </AnimatePresence>

            {switchingEp && (
              <div
                className={`absolute inset-0 flex flex-col items-center justify-center gap-2 text-white text-[13px] z-30 ${
                  isNativeFullscreen ? 'bg-black/80' : 'bg-black/65 backdrop-blur-sm'
                }`}
              >
                <Loader2 className="w-6 h-6 animate-spin text-[#0A84FF]" />
                <span>正在极速切换 {switchingEpLabel || '剧集'}...</span>
              </div>
            )}

            {playErr && (
              <div
                {...playerUiStopProps}
                className={`absolute top-14 left-1/2 -translate-x-1/2 max-w-[90%] px-4 py-2 rounded-full border border-white/15 text-[12px] text-amber-300 flex items-center gap-2.5 z-20 ${
                  isNativeFullscreen ? 'bg-black/90' : 'bg-black/85 backdrop-blur-md'
                }`}
              >
                <AlertCircle className="w-4 h-4 shrink-0" />
                <span className="truncate">{playErr}</span>
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    setReloadNonce((n) => n + 1);
                  }}
                  className="px-2.5 py-0.5 rounded-full bg-white/15 hover:bg-white/25 text-white text-[11px] shrink-0 cursor-pointer"
                >
                  重试
                </button>
              </div>
            )}

            {/* IN-PLAYER Floating Popovers & Landscape / Subtitle Right Drawer (Quality / Rate / Episodes / Multi-Subtitles) */}
            <AnimatePresence>
              {openPopover && (
                <motion.div
                  initial={isRightDrawer ? { opacity: 0, x: 24 } : { opacity: 0, y: 10, scale: 0.96 }}
                  animate={isRightDrawer ? { opacity: 1, x: 0 } : { opacity: 1, y: 0, scale: 1 }}
                  exit={isRightDrawer ? { opacity: 0, x: 24 } : { opacity: 0, y: 8, scale: 0.96 }}
                  transition={{ type: 'spring', stiffness: 460, damping: 32 }}
                  {...playerUiStopProps}
                  onClick={(e) => e.stopPropagation()}
                  className={
                    isRightDrawer
                      ? isDrawerPopover
                        ? `absolute top-0 bottom-0 right-0 z-30 w-[260px] max-w-[75vw] border-l border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                            isNativeFullscreen ? 'bg-black/92' : 'bg-black/88 backdrop-blur-2xl'
                          }`
                        : `absolute top-0 bottom-0 right-0 z-30 w-[320px] max-w-[82vw] border-l border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                            isNativeFullscreen ? 'bg-black/92' : 'bg-black/88 backdrop-blur-2xl'
                          }`
                      : isMobilePortrait && isSubtitlePanelOpen
                      ? `fixed inset-x-2.5 bottom-2.5 z-50 max-h-[60dvh] rounded-2xl border border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                          isNativeFullscreen ? 'bg-black/94' : 'bg-black/92 backdrop-blur-2xl'
                        }`
                      : isMobilePortrait
                      ? `absolute bottom-12 right-2 z-30 max-h-[calc(100%-3.5rem)] max-w-[calc(100%-1rem)] rounded-2xl border border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                          isNativeFullscreen ? 'bg-black/90' : 'bg-black/85 backdrop-blur-2xl'
                        }`
                      : `absolute bottom-24 right-4 z-30 rounded-2xl border border-white/15 text-white shadow-2xl overflow-hidden ${
                          isNativeFullscreen ? 'bg-black/90' : 'bg-black/82 backdrop-blur-2xl'
                        }`
                  }
                >
                  {openPopover === 'quality' && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col p-2.5 space-y-1' : 'w-56 p-2 space-y-1 overflow-y-auto overscroll-contain'}>
                      <div className="px-2.5 py-1 text-[11px] text-white/50 font-medium flex items-center justify-between shrink-0">
                        <span>画质清晰度</span>
                        {isDrawerPopover && (
                          <button type="button" onClick={() => setOpenPopover(null)} className="text-white/60 hover:text-white cursor-pointer">
                            <X className="w-3.5 h-3.5" />
                          </button>
                        )}
                      </div>
                      <div className={isDrawerPopover ? 'flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1' : 'space-y-1'}>
                      {(playData.transcodes || []).map((q) => {
                        const active = activeStream?.resolution === q.resolution;
                        return (
                          <button
                            key={q.resolution}
                            type="button"
                            onClick={() => {
                              setSelectedRes(q.resolution);
                              setOpenPopover(null);
                              flashOSD(`已切换 ${q.label}`);
                            }}
                            className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 transition-colors cursor-pointer ${
                              active ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                            }`}
                          >
                            <span>{q.label}</span>
                            <span className="text-[10px] opacity-75 font-mono uppercase">
                              {q.width > 0 ? `${q.width}p` : q.format}
                            </span>
                          </button>
                        );
                      })}
                      </div>
                    </div>
                  )}

                  {openPopover === 'rate' && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col p-2.5 space-y-0.5' : 'w-36 p-2 space-y-0.5 overflow-y-auto overscroll-contain'}>
                      <div className="px-2.5 py-1 text-[11px] text-white/50 font-medium flex items-center justify-between shrink-0">
                        <span>播放倍速</span>
                        {isDrawerPopover && (
                          <button type="button" onClick={() => setOpenPopover(null)} className="text-white/60 hover:text-white cursor-pointer">
                            <X className="w-3.5 h-3.5" />
                          </button>
                        )}
                      </div>
                      <div className={isDrawerPopover ? 'flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-0.5' : 'space-y-0.5'}>
                      {RATE_OPTIONS.map((r) => (
                        <button
                          key={r}
                          type="button"
                          onClick={() => {
                            setRate(r);
                            setOpenPopover(null);
                            flashOSD(`倍速 ${r}x`);
                          }}
                          className={`w-full px-3 py-1.5 rounded-xl text-left text-[12px] flex items-center justify-between cursor-pointer ${
                            rate === r ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                          }`}
                        >
                          <span>{r}x</span>
                          {rate === r && <Check className="w-3.5 h-3.5" />}
                        </button>
                      ))}
                      </div>
                    </div>
                  )}

                  {openPopover === 'episodes' && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col' : 'w-72 sm:w-80 max-h-72 flex flex-col'}>
                      <div className="px-3.5 py-2 border-b border-white/10 flex items-center justify-between text-[11px] text-white/60 shrink-0">
                        <span>同目录选集（共 {episodeList.length} 集）</span>
                        {isDrawerPopover ? (
                          <button type="button" onClick={() => setOpenPopover(null)} className="text-white/60 hover:text-white cursor-pointer">
                            <X className="w-3.5 h-3.5" />
                          </button>
                        ) : (
                          <span className="text-white/40">点击即刻切换</span>
                        )}
                      </div>
                      {isDrawerPopover ? (
                        (() => {
                          const start = safeDrawerEpPage * drawerEpPageSize;
                          const end = Math.min(episodeList.length, start + drawerEpPageSize);
                          const pageEps = episodeList.slice(start, end);
                          const winSize = Math.min(4, drawerEpTotalPages);
                          const winStart = Math.max(0, Math.min(drawerEpTotalPages - winSize, safeDrawerEpPage - 1));
                          return (
                            <>
                              {drawerEpTotalPages > 1 && (
                                <div className="shrink-0 px-2.5 py-1.5 border-b border-white/10 space-y-1.5">
                                  <div className="flex items-center justify-between gap-1 text-[11px]">
                                    <button
                                      type="button"
                                      disabled={safeDrawerEpPage === 0}
                                      onClick={() => setDrawerEpPage((p) => Math.max(0, p - 1))}
                                      className="px-2 py-0.5 rounded-lg bg-white/10 text-white/85 disabled:opacity-35 cursor-pointer disabled:cursor-default"
                                    >
                                      ‹ 上页
                                    </button>
                                    <span className="text-[10.5px] text-white/65 font-mono truncate">
                                      第 {start + 1}-{end} 集 · {safeDrawerEpPage + 1}/{drawerEpTotalPages}
                                    </span>
                                    <button
                                      type="button"
                                      disabled={safeDrawerEpPage >= drawerEpTotalPages - 1}
                                      onClick={() => setDrawerEpPage((p) => Math.min(drawerEpTotalPages - 1, p + 1))}
                                      className="px-2 py-0.5 rounded-lg bg-white/10 text-white/85 disabled:opacity-35 cursor-pointer disabled:cursor-default"
                                    >
                                      下页 ›
                                    </button>
                                  </div>
                                  <div className="grid grid-cols-4 gap-1">
                                    {Array.from({ length: winSize }, (_, wi) => {
                                      const pageIdx = winStart + wi;
                                      const pStart = pageIdx * drawerEpPageSize + 1;
                                      const pEnd = Math.min(episodeList.length, (pageIdx + 1) * drawerEpPageSize);
                                      const active = pageIdx === safeDrawerEpPage;
                                      return (
                                        <button
                                          key={pageIdx}
                                          type="button"
                                          onClick={() => setDrawerEpPage(pageIdx)}
                                          className={`py-0.5 rounded-md text-[10px] font-mono truncate text-center transition-colors cursor-pointer ${
                                            active ? 'bg-[#0A84FF] text-white font-semibold' : 'bg-white/10 text-white/75 hover:bg-white/15'
                                          }`}
                                        >
                                          {pStart === pEnd ? pStart : `${pStart}-${pEnd}`}
                                        </button>
                                      );
                                    })}
                                  </div>
                                </div>
                              )}
                              <div className="p-2 flex-1 min-h-0 flex flex-col justify-start overflow-hidden">
                                {drawerEpIsNumbered ? (
                                  <div className="grid grid-cols-4 gap-1.5">
                                    {pageEps.map((ep, localIdx) => {
                                      const globalIdx = start + localIdx;
                                      const isCurrent = globalIdx === currentEpIdx;
                                      const shortNum = extractEpisodeShortNum(ep.label) || String(globalIdx + 1);
                                      return (
                                        <button
                                          key={ep.key}
                                          type="button"
                                          onClick={() => void switchEpisode(ep)}
                                          title={ep.label}
                                          className={`h-9 rounded-xl text-[12px] font-semibold relative flex items-center justify-center transition-colors cursor-pointer ${
                                            isCurrent
                                              ? 'bg-[#0A84FF] text-white shadow-sm'
                                              : 'bg-white/10 hover:bg-white/20 text-white/90'
                                          }`}
                                        >
                                          <span className="truncate px-1">{shortNum}</span>
                                          {ep.savedFid && !isCurrent && (
                                            <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full bg-emerald-400" />
                                          )}
                                        </button>
                                      );
                                    })}
                                  </div>
                                ) : (
                                  <div className="space-y-1.5">
                                    {pageEps.map((ep, localIdx) => {
                                      const globalIdx = start + localIdx;
                                      const isCurrent = globalIdx === currentEpIdx;
                                      return (
                                        <button
                                          key={ep.key}
                                          type="button"
                                          onClick={() => void switchEpisode(ep)}
                                          className={`w-full px-2.5 py-1.5 rounded-xl text-left text-[11.5px] flex items-center justify-between gap-1.5 transition-colors cursor-pointer ${
                                            isCurrent
                                              ? 'bg-[#0A84FF] text-white font-semibold'
                                              : 'bg-white/10 hover:bg-white/20 text-white/90'
                                          }`}
                                        >
                                          <span className="truncate">{ep.label}</span>
                                          {isCurrent ? (
                                            <span className="text-[10px] shrink-0">播放中</span>
                                          ) : ep.savedFid ? (
                                            <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shrink-0" />
                                          ) : null}
                                        </button>
                                      );
                                    })}
                                  </div>
                                )}
                              </div>
                            </>
                          );
                        })()
                      ) : (
                        <div
                          ref={popoverEpScrollRef}
                          className="p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1 relative"
                        >
                          {episodeList.map((ep, idx) => {
                            const isCurrent = idx === currentEpIdx;
                            return (
                              <button
                                key={ep.key}
                                type="button"
                                data-active-ep={isCurrent ? 'true' : undefined}
                                onClick={() => void switchEpisode(ep)}
                                className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 transition-colors cursor-pointer ${
                                  isCurrent
                                    ? 'bg-[#0A84FF] text-white font-semibold'
                                    : 'hover:bg-white/10 text-white/85'
                                }`}
                              >
                                <span className="truncate">{ep.label}</span>
                                {isCurrent ? (
                                  <span className="text-[10px] shrink-0">播放中</span>
                                ) : ep.savedFid ? (
                                  <span className="text-[10px] text-emerald-300 shrink-0">已就绪</span>
                                ) : (
                                  <span className="text-[10px] text-white/45 shrink-0">按需秒切</span>
                                )}
                              </button>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  )}

                  {openPopover === 'subtitle' && (
                    <div className="w-full flex-1 min-h-0 flex flex-col">
                      {/* Header + Mode Switch */}
                      <div className="px-3 py-2 border-b border-white/10 shrink-0 space-y-1.5">
                        <div className="flex items-center justify-between text-[11px] text-white/60 gap-2">
                          <span className="font-medium text-white/85 truncate">多轨道字幕</span>
                          <div className="flex items-center gap-2 shrink-0">
                            <button
                              type="button"
                              onClick={() => subInputRef.current?.click()}
                              className="inline-flex items-center gap-1 text-[#60A5FA] hover:underline cursor-pointer"
                            >
                              <Upload className="w-3 h-3" /> 上传本地
                            </button>
                            <button
                              type="button"
                              onClick={() => setOpenPopover(null)}
                              title="关闭字幕面板"
                              className="text-white/60 hover:text-white cursor-pointer"
                            >
                              <X className="w-3.5 h-3.5" />
                            </button>
                          </div>
                        </div>
                        <div className="flex items-center gap-1 bg-white/8 p-0.5 rounded-lg">
                          <button
                            type="button"
                            onClick={() => setSubPopoverTab('tracks')}
                            className={`flex-1 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer ${
                              subPopoverTab === 'tracks'
                                ? 'bg-[#0A84FF] text-white shadow-sm'
                                : 'text-white/70 hover:text-white'
                            }`}
                          >
                            轨道
                          </button>
                          <button
                            type="button"
                            onClick={switchToOnlineSubTab}
                            className={`flex-1 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer ${
                              subPopoverTab === 'online'
                                ? 'bg-[#0A84FF] text-white shadow-sm'
                                : 'text-white/70 hover:text-white'
                            }`}
                          >
                            在线搜
                          </button>
                          <button
                            type="button"
                            onClick={() => setSubPopoverTab('adjust')}
                            className={`flex-1 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer ${
                              subPopoverTab === 'adjust'
                                ? 'bg-[#0A84FF] text-white shadow-sm'
                                : 'text-white/70 hover:text-white'
                            }`}
                          >
                            调整
                          </button>
                        </div>
                      </div>

                      {activeSubOption && (
                        <div className="px-3 py-1.5 border-b border-white/10 bg-emerald-500/12 flex items-center gap-1.5 text-[11px] text-emerald-300 shrink-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shrink-0" />
                          <span className="truncate" title={activeSubOption.label}>
                            已关联：{activeSubOption.label}
                          </span>
                        </div>
                      )}

                      {subPopoverTab !== 'adjust' && activeSubId !== 'off' && activeRawVtt && Math.abs(subOffsetSec) >= 0.05 && (
                        <div className="px-3 py-1 border-b border-white/10 bg-white/[0.04] flex items-center justify-between gap-2 text-[10.5px] shrink-0">
                          <span className="text-white/65">
                            时间轴偏移 <span className="font-mono text-[#60A5FA]">{formatOffsetLabel(subOffsetSec)}</span>
                          </span>
                          <button
                            type="button"
                            onClick={() => setSubPopoverTab('adjust')}
                            className="text-[#60A5FA] hover:underline cursor-pointer shrink-0"
                          >
                            调整
                          </button>
                        </div>
                      )}

                      {subPopoverTab === 'adjust' ? (
                        <SubtitleStyleAdjustPane
                          offsetSec={subOffsetSec}
                          onAdjustOffset={adjustSubOffset}
                          stylePrefs={subStyle}
                          onStyleChange={updateSubStyle}
                        />
                      ) : subPopoverTab === 'online' ? (
                        <OnlineSubtitleSearchPane
                          query={onlineQuery}
                          onQueryChange={setOnlineQuery}
                          titleHint={input.title}
                          fileNameHint={playData.file_name || ''}
                          searching={onlineSearching}
                          searchedOnce={onlineSearchedOnce}
                          errorMsg={onlineSearchErr}
                          items={onlineResults}
                          adoptingUrl={adoptingUrl}
                          activeSubLabel={activeSubOption?.label}
                          isDrawer={isDrawerPopover}
                          page={onlinePage}
                          onPageChange={setOnlinePage}
                          onSearch={(kw) => void runOnlineSubtitleSearch(kw)}
                          onAdopt={(cand) => void handleAdoptOnlineSub(cand)}
                        />
                      ) : (
                        <div
                          className={
                            isDrawerPopover
                              ? 'p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1'
                              : 'p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1'
                          }
                        >
                          <button
                            type="button"
                            onClick={() => {
                              autoSubLoadedForRef.current = `${currentFid}:${playData.file_name}`;
                              void applySubtitleOption(null, { persist: true, targetFid: currentFid });
                              setOpenPopover(null);
                            }}
                            className={`w-full px-3 py-1.5 rounded-xl text-left text-[12px] flex items-center justify-between cursor-pointer ${
                              activeSubId === 'off'
                                ? 'bg-white/15 text-white font-semibold'
                                : 'hover:bg-white/10 text-white/75'
                            }`}
                          >
                            <span>关闭字幕</span>
                            {activeSubId === 'off' && <Check className="w-3.5 h-3.5" />}
                          </button>

                          {!hasQuarkSubtitles && cachedSubRecs.length > 0 && (
                            <CachedSubtitleRecsList
                              items={cachedSubRecs}
                              loadingId={loadingCachedId}
                              activeCachedId={activeCachedSubId}
                              isDrawer={isDrawerPopover}
                              page={cachedRecsPage}
                              onPageChange={setCachedRecsPage}
                              onSelect={(rec) => void handleSelectCachedSub(rec)}
                            />
                          )}

                          {allSubtitleOptions.length === 0 ? (
                            <div className="px-2.5 py-3 rounded-xl bg-white/[0.04] border border-white/10 space-y-2.5">
                              <p className="text-[11px] text-white/60 leading-relaxed">
                                当前视频暂无云盘外挂或内嵌字幕轨，可直接在线搜索匹配字幕，或上传本地 .srt / .ass / .vtt 文件。
                              </p>
                              <button
                                type="button"
                                onClick={switchToOnlineSubTab}
                                className="w-full py-2 px-3 rounded-xl bg-[#0A84FF] hover:bg-[#0071E3] text-white text-[12px] font-semibold inline-flex items-center justify-center gap-1.5 cursor-pointer transition-colors"
                              >
                                <Search className="w-3.5 h-3.5" />
                                在线搜索匹配字幕
                              </button>
                            </div>
                          ) : (
                            allSubtitleOptions.map((opt) => {
                              const active = activeSubId === opt.id;
                              const busy = loadingSubId === opt.id;
                              const tag =
                                opt.source === 'quark'
                                  ? '夸克'
                                  : opt.source === 'local'
                                  ? '本地'
                                  : opt.source === 'online'
                                  ? '在线'
                                  : '内嵌';
                              return (
                                <button
                                  key={opt.id}
                                  type="button"
                                  disabled={busy}
                                  onClick={() => {
                                    autoSubLoadedForRef.current = `${currentFid}:${playData.file_name}`;
                                    void applySubtitleOption(opt, { persist: true, targetFid: currentFid });
                                    setOpenPopover(null);
                                  }}
                                  className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 cursor-pointer ${
                                    active
                                      ? 'bg-[#0A84FF] text-white font-semibold'
                                      : 'hover:bg-white/10 text-white/85'
                                  }`}
                                >
                                  <span className="truncate flex-1">{opt.label}</span>
                                  <span className="px-1.5 py-0.5 rounded bg-white/15 text-[10px] shrink-0">
                                    {busy ? '加载中' : tag}
                                  </span>
                                </button>
                              );
                            })
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </motion.div>
              )}
            </AnimatePresence>

            {/* Hidden Multi-File Local Subtitle Input */}
            <input
              ref={subInputRef}
              type="file"
              multiple
              accept=".srt,.ass,.ssa,.vtt,.sup,.sub,.idx"
              onChange={handleSubtitleFile}
              className="hidden"
            />

            {/* Dual-Layout Bottom Control Bar: Mobile Portrait Slim Bar vs Landscape/Desktop Floating Dock */}
            <AnimatePresence>
              {showBottomControls && isMobilePortrait && (
                <motion.div
                  initial={{ opacity: 0, y: 8 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: 8 }}
                  transition={{ duration: 0.16 }}
                  {...playerUiStopProps}
                  onMouseMove={bumpControls}
                  onClick={(e) => e.stopPropagation()}
                  className="absolute inset-x-0 bottom-0 z-20 px-2.5 pt-2 pb-1.5 bg-gradient-to-t from-black/85 via-black/45 to-transparent text-white space-y-0.5"
                >
                  {/* Slim 60fps Draggable Progress Bar */}
                  <div
                    ref={progressRef}
                    onPointerDown={handleProgressPointerDown}
                    className="relative h-3.5 flex items-center cursor-pointer group touch-none select-none"
                  >
                    <div className="w-full h-1 rounded-full bg-white/25 overflow-hidden relative">
                      <div className="absolute inset-y-0 left-0 bg-white/35" style={{ width: `${bufferedPct}%` }} />
                      <div className="absolute inset-y-0 left-0 bg-[#0A84FF]" style={{ width: `${displayProgressPct}%` }} />
                    </div>
                    <div
                      className={`absolute top-1/2 -translate-y-1/2 -translate-x-1/2 w-3 h-3 rounded-full bg-white shadow-md pointer-events-none transition-transform ${
                        scrubPct !== null ? 'scale-125 ring-4 ring-[#0A84FF]/40' : ''
                      }`}
                      style={{ left: `${displayProgressPct}%` }}
                    />
                  </div>

                  {/* Ultra-slim single-row controls (Play + Time + Quality + Rate + Fullscreen) */}
                  <div className="flex items-center justify-between gap-1.5 flex-nowrap">
                    <div className="flex items-center gap-1.5 min-w-0">
                      <button
                        type="button"
                        onClick={() => {
                          const v = videoRef.current;
                          if (!v) return;
                          if (v.paused) v.play().catch(() => {});
                          else v.pause();
                        }}
                        className="w-7 h-7 rounded-full bg-white/15 hover:bg-white/25 flex items-center justify-center shrink-0 cursor-pointer"
                      >
                        {paused ? <Play className="w-3.5 h-3.5 fill-white ml-0.5" /> : <Pause className="w-3.5 h-3.5 fill-white" />}
                      </button>
                      <span className="text-[10px] font-mono text-white/85 whitespace-nowrap tabular-nums">
                        {fmtClock(displayCurrentTime)} <span className="text-white/40">/</span> {fmtClock(duration)}
                      </span>
                    </div>

                    <div className="flex items-center gap-1 shrink-0">
                      {playData.transcodes?.length > 0 && (
                        <button
                          type="button"
                          onClick={() => togglePopover('quality')}
                          className={`px-2 py-0.5 rounded-md text-[10px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                            openPopover === 'quality' ? 'bg-[#0A84FF] text-white' : 'bg-white/15 text-white'
                          }`}
                        >
                          {activeStream?.label || '画质'}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => togglePopover('rate')}
                        className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                          openPopover === 'rate' ? 'bg-[#0A84FF] text-white' : 'bg-white/15 text-white'
                        }`}
                      >
                        {rate}x
                      </button>
                      <button
                        type="button"
                        onClick={() => togglePopover('subtitle')}
                        className={`relative px-1.5 py-0.5 rounded-md text-[10px] font-medium inline-flex items-center gap-0.5 whitespace-nowrap cursor-pointer transition-colors ${
                          activeSubId !== 'off'
                            ? 'bg-[#0A84FF] text-white'
                            : 'bg-white/15 text-white'
                        }`}
                      >
                        <Subtitles className="w-3 h-3" />
                        字幕
                        {showSubBlueDot && (
                          <span className="absolute -top-0.5 -right-0.5 w-2 h-2 rounded-full bg-[#38BDF8] ring-2 ring-black/60 pointer-events-none" />
                        )}
                      </button>
                      <button
                        type="button"
                        onClick={toggleNativeFullscreen}
                        title="全屏"
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                      >
                        <Maximize className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  </div>
                </motion.div>
              )}

              {showBottomControls && !isMobilePortrait && (
                <motion.div
                  initial={{ opacity: 0, y: 12 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: 10 }}
                  transition={{ duration: 0.18 }}
                  {...playerUiStopProps}
                  onMouseMove={bumpControls}
                  onClick={(e) => e.stopPropagation()}
                  className={
                    isCompactLandscape
                      ? `absolute bottom-2 left-2.5 right-2.5 z-20 rounded-2xl border border-white/14 px-3 py-1.5 text-white shadow-2xl space-y-1 ${
                          isNativeFullscreen ? 'bg-black/85' : 'bg-black/72 backdrop-blur-2xl'
                        }`
                      : `absolute bottom-3 left-3 right-3 z-20 rounded-2xl border border-white/14 px-3.5 py-2.5 text-white shadow-2xl space-y-2 ${
                          isNativeFullscreen ? 'bg-black/82' : 'bg-black/68 backdrop-blur-2xl'
                        }`
                  }
                >
                  {/* Scrub Progress Bar (60fps pointer drag: move dot first, seek on release) */}
                  <div
                    ref={progressRef}
                    onPointerDown={handleProgressPointerDown}
                    onMouseMove={(e) => {
                      if (scrubPct !== null || duration <= 0) return;
                      const pct = calcPctAtClientX(e.clientX);
                      setHoverTime({ pct, sec: (pct / 100) * duration });
                    }}
                    onMouseLeave={() => {
                      if (scrubPct === null) setHoverTime(null);
                    }}
                    className={`relative flex items-center cursor-pointer group touch-none select-none ${
                      isCompactLandscape ? 'h-4' : 'h-5'
                    }`}
                  >
                    <div className="w-full h-1.5 group-hover:h-2 transition-all rounded-full bg-white/25 overflow-hidden relative">
                      <div className="absolute inset-y-0 left-0 bg-white/35" style={{ width: `${bufferedPct}%` }} />
                      <div className="absolute inset-y-0 left-0 bg-[#0A84FF]" style={{ width: `${displayProgressPct}%` }} />
                    </div>
                    {skipMarks.intro_sec > 0 && duration > 0 && (
                      <div
                        className="absolute top-1/2 -translate-y-1/2 w-1 h-2.5 rounded bg-amber-400 pointer-events-none"
                        style={{ left: `${Math.min(100, (skipMarks.intro_sec / duration) * 100)}%` }}
                      />
                    )}
                    {skipMarks.outro_sec > 0 && duration > 0 && (
                      <div
                        className="absolute top-1/2 -translate-y-1/2 w-1 h-2.5 rounded bg-emerald-400 pointer-events-none"
                        style={{ left: `${Math.max(0, ((duration - skipMarks.outro_sec) / duration) * 100)}%` }}
                      />
                    )}
                    <div
                      className={`absolute top-1/2 -translate-y-1/2 -translate-x-1/2 w-3.5 h-3.5 rounded-full bg-white shadow-md pointer-events-none transition-transform ${
                        scrubPct !== null ? 'scale-125 ring-4 ring-[#0A84FF]/40' : 'group-hover:scale-110'
                      }`}
                      style={{ left: `${displayProgressPct}%` }}
                    />
                    {hoverTime && duration > 0 && (
                      <div
                        className="absolute -top-7 -translate-x-1/2 px-2 py-0.5 rounded bg-black/85 text-[10px] font-mono text-white pointer-events-none"
                        style={{ left: `${hoverTime.pct}%` }}
                      >
                        {fmtClock(hoverTime.sec)}
                      </div>
                    )}
                  </div>

                  {/* Control Buttons Row */}
                  {isCompactLandscape ? (
                    <div className="flex items-center justify-between gap-1.5 flex-nowrap text-[11px]">
                      <div className="flex items-center gap-1.5 min-w-0 shrink-0">
                        <button
                          type="button"
                          onClick={() => {
                            const v = videoRef.current;
                            if (!v) return;
                            if (v.paused) v.play().catch(() => {});
                            else v.pause();
                          }}
                          className="w-7 h-7 rounded-full bg-white/12 hover:bg-white/22 flex items-center justify-center shrink-0 cursor-pointer"
                        >
                          {paused ? <Play className="w-3.5 h-3.5 fill-white ml-0.5" /> : <Pause className="w-3.5 h-3.5 fill-white" />}
                        </button>
                        {hasPrev && (
                          <button
                            type="button"
                            onClick={() => {
                              const prevEp = episodeList[currentEpIdx - 1];
                              if (prevEp) void switchEpisode(prevEp);
                            }}
                            title="上一集"
                            className="w-6 h-6 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                          >
                            <SkipBack className="w-3.5 h-3.5" />
                          </button>
                        )}
                        {hasNext && (
                          <button
                            type="button"
                            onClick={() => {
                              const nextEp = episodeList[currentEpIdx + 1];
                              if (nextEp) void switchEpisode(nextEp);
                            }}
                            title="下一集"
                            className="w-6 h-6 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                          >
                            <SkipForward className="w-3.5 h-3.5" />
                          </button>
                        )}
                        <span className="font-mono text-[10px] text-white/80 whitespace-nowrap tabular-nums">
                          {fmtClock(displayCurrentTime)} <span className="text-white/40">/</span> {fmtClock(duration)}
                        </span>
                      </div>

                      <div className="flex items-center gap-1 flex-nowrap shrink-0">
                        {playData.transcodes?.length > 0 && (
                          <button
                            type="button"
                            onClick={() => togglePopover('quality')}
                            className={`px-2 py-0.5 rounded-lg text-[11px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                              openPopover === 'quality' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                            }`}
                          >
                            {activeStream?.label || '画质'}
                          </button>
                        )}
                        {episodeList.length > 0 && (
                          <button
                            type="button"
                            onClick={() => togglePopover('episodes')}
                            className={`px-2 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap cursor-pointer transition-colors ${
                              openPopover === 'episodes' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                            }`}
                          >
                            <ListVideo className="w-3 h-3" />
                            选集{episodeList.length > 1 ? `(${episodeList.length})` : ''}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => togglePopover('rate')}
                          className={`px-1.5 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-0.5 whitespace-nowrap cursor-pointer transition-colors ${
                            openPopover === 'rate' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          {rate}x
                        </button>
                        <button
                          type="button"
                          onClick={() => togglePopover('subtitle')}
                          className={`relative px-2 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap cursor-pointer transition-colors ${
                            activeSubId !== 'off'
                              ? 'bg-[#0A84FF] text-white'
                              : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          <Subtitles className="w-3 h-3" />
                          字幕
                          {showSubBlueDot && (
                            <span className="absolute -top-0.5 -right-0.5 w-2 h-2 rounded-full bg-[#38BDF8] ring-2 ring-black/60 pointer-events-none" />
                          )}
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            if (document.fullscreenElement) {
                              document.exitFullscreen().catch(() => {});
                            } else if (webFullscreen) {
                              setWebFullscreen(false);
                            } else {
                              toggleNativeFullscreen();
                            }
                          }}
                          title={isNativeFullscreen || webFullscreen ? '退出全屏' : '全屏'}
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                        >
                          {isNativeFullscreen || webFullscreen ? <Minimize className="w-3.5 h-3.5" /> : <Maximize className="w-3.5 h-3.5" />}
                        </button>
                      </div>
                    </div>
                  ) : (
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={() => {
                          const v = videoRef.current;
                          if (!v) return;
                          if (v.paused) v.play().catch(() => {});
                          else v.pause();
                        }}
                        className="w-8 h-8 rounded-full bg-white/12 hover:bg-white/22 flex items-center justify-center cursor-pointer"
                      >
                        {paused ? <Play className="w-4 h-4 fill-white ml-0.5" /> : <Pause className="w-4 h-4 fill-white" />}
                      </button>

                      {hasPrev && (
                        <button
                          type="button"
                          onClick={() => {
                            const prevEp = episodeList[currentEpIdx - 1];
                            if (prevEp) void switchEpisode(prevEp);
                          }}
                          title="上一集"
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                        >
                          <SkipBack className="w-3.5 h-3.5" />
                        </button>
                      )}
                      {hasNext && (
                        <button
                          type="button"
                          onClick={() => {
                            const nextEp = episodeList[currentEpIdx + 1];
                            if (nextEp) void switchEpisode(nextEp);
                          }}
                          title="下一集"
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                        >
                          <SkipForward className="w-3.5 h-3.5" />
                        </button>
                      )}

                      <span className="font-mono text-[11px] text-white/80 ml-0.5">
                        {fmtClock(currentTime)} <span className="text-white/40">/</span> {fmtClock(duration)}
                      </span>
                    </div>

                    <div className="flex items-center gap-1.5 flex-wrap">
                      {/* Volume */}
                      <button
                        type="button"
                        onClick={() => setMuted((m) => !m)}
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                      >
                        {muted || volume === 0 ? <VolumeX className="w-4 h-4" /> : <Volume2 className="w-4 h-4" />}
                      </button>
                      <input
                        type="range"
                        min={0}
                        max={1}
                        step={0.05}
                        value={muted ? 0 : volume}
                        onChange={(e) => {
                          const nv = Number(e.target.value);
                          setVolume(nv);
                          setMuted(nv === 0);
                        }}
                        className="w-14 sm:w-16 accent-[#0A84FF] cursor-pointer hidden sm:block"
                      />

                      {/* In-player Quality Popover Button */}
                      {playData.transcodes?.length > 0 && (
                        <button
                          type="button"
                          onClick={() => togglePopover('quality')}
                          className={`px-2.5 py-1 rounded-lg text-[11px] font-medium cursor-pointer transition-colors ${
                            openPopover === 'quality'
                              ? 'bg-[#0A84FF] text-white'
                              : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          {activeStream?.label || '画质'}
                        </button>
                      )}

                      {/* In-player Episodes Popover Button */}
                      {episodeList.length > 0 && (
                        <button
                          type="button"
                          onClick={() => togglePopover('episodes')}
                          className={`px-2.5 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                            openPopover === 'episodes'
                              ? 'bg-[#0A84FF] text-white'
                              : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          <ListVideo className="w-3.5 h-3.5" />
                          选集{episodeList.length > 1 ? `(${episodeList.length})` : ''}
                        </button>
                      )}

                      {/* In-player Speed Menu Button */}
                      <button
                        type="button"
                        onClick={() => togglePopover('rate')}
                        className={`px-2 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                          openPopover === 'rate'
                            ? 'bg-[#0A84FF] text-white'
                            : 'bg-white/10 hover:bg-white/20 text-white'
                        }`}
                      >
                        <Gauge className="w-3 h-3" />
                        {rate}x
                      </button>

                      {/* In-player Multi-Subtitle Popover Button */}
                      <button
                        type="button"
                        onClick={() => togglePopover('subtitle')}
                        className={`relative px-2 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                          activeSubId !== 'off'
                            ? 'bg-[#0A84FF] text-white'
                            : 'bg-white/10 hover:bg-white/20 text-white'
                        }`}
                      >
                        <Subtitles className="w-3.5 h-3.5" />
                        字幕{allSubtitleOptions.length > 0 ? `(${allSubtitleOptions.length})` : ''}
                        {showSubBlueDot && (
                          <span className="absolute -top-0.5 -right-0.5 w-2 h-2 rounded-full bg-[#38BDF8] ring-2 ring-black/60 pointer-events-none" />
                        )}
                      </button>

                      {/* Aspect Fit */}
                      <button
                        type="button"
                        onClick={() => {
                          const modes: FitMode[] = ['contain', 'cover', 'fill'];
                          const next = modes[(modes.indexOf(fitMode) + 1) % modes.length];
                          setFitMode(next);
                          flashOSD(next === 'contain' ? '适应画面' : next === 'cover' ? '铺满裁切' : '拉伸填满');
                        }}
                        className="px-2 py-1 rounded-lg bg-white/10 hover:bg-white/20 text-[11px] cursor-pointer hidden sm:inline-flex"
                      >
                        {fitMode === 'contain' ? '适应' : fitMode === 'cover' ? '铺满' : '拉伸'}
                      </button>

                      {/* PiP */}
                      <button
                        type="button"
                        onClick={() => {
                          const v = videoRef.current;
                          if (!v) return;
                          if (document.pictureInPictureElement) document.exitPictureInPicture().catch(() => {});
                          else v.requestPictureInPicture?.().catch(() => {});
                        }}
                        title="画中画"
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                      >
                        <PictureInPicture2 className="w-3.5 h-3.5" />
                      </button>

                      {/* Web Fullscreen */}
                      <button
                        type="button"
                        onClick={() => setWebFullscreen((w) => !w)}
                        title={webFullscreen ? '退出网页全屏' : '网页全屏'}
                        className={`w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer ${
                          webFullscreen ? 'text-[#60A5FA]' : ''
                        }`}
                      >
                        <Monitor className="w-3.5 h-3.5" />
                      </button>

                      {/* Native OS Fullscreen */}
                      <button
                        type="button"
                        onClick={toggleNativeFullscreen}
                        title={isNativeFullscreen ? '退出电脑全屏 (F)' : '电脑全屏 (F)'}
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                      >
                        {isNativeFullscreen ? <Minimize className="w-4 h-4" /> : <Maximize className="w-4 h-4" />}
                      </button>
                    </div>
                  </div>
                  )}
                </motion.div>
              )}
            </AnimatePresence>
          </div>

          {/* Collapsible macOS Frosted Glass Sidebar */}
          <AnimatePresence initial={false}>
            {sidebarOpen && !isImmersiveLandscape && (
              <motion.aside
                initial={isDesktop ? { width: 0, opacity: 0 } : { opacity: 0, y: 12 }}
                animate={isDesktop ? { width: 320, opacity: 1 } : { width: '100%', opacity: 1, y: 0 }}
                exit={isDesktop ? { width: 0, opacity: 0 } : { opacity: 0, y: 12 }}
                transition={{ type: 'spring', stiffness: 360, damping: 34 }}
                className="w-full lg:w-[320px] flex-1 lg:flex-none min-h-0 shrink-0 box-border border-t lg:border-t-0 lg:border-l border-[var(--border-hairline)] bg-[var(--surface-glass)] backdrop-blur-2xl flex flex-col overflow-hidden"
              >
                <div className="p-3 border-b border-[var(--border-hairline)]">
                  <MacSegmented
                    layoutId="theater-sidebar-seg"
                    size="sm"
                    fullWidth
                    value={sidebarTab}
                    onChange={setSidebarTab}
                    options={[
                      ...(episodeList.length > 0
                        ? [{ id: 'episodes' as const, label: `选集 (${episodeList.length})` }]
                        : []),
                      { id: 'tools' as const, label: '观影控制' },
                    ]}
                  />
                </div>

                <div ref={sidebarEpScrollRef} className="flex-1 overflow-y-auto p-3.5 space-y-4 text-[12px] relative">
                  {sidebarTab === 'episodes' && episodeList.length > 0 ? (
                    <div className="space-y-1.5">
                      {episodeList.map((ep, idx) => {
                        const active = idx === currentEpIdx;
                        return (
                          <button
                            key={ep.key}
                            type="button"
                            data-active-ep={active ? 'true' : undefined}
                            onClick={() => void switchEpisode(ep)}
                            disabled={switchingEp}
                            className={`w-full text-left px-3 py-2 rounded-xl transition-all cursor-pointer flex items-center justify-between gap-2 ${
                              active
                                ? 'bg-[#2563EB]/16 border border-[#2563EB]/35 text-[#2563EB] dark:text-[#60A5FA] font-semibold'
                                : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)]'
                            }`}
                          >
                            <span className="truncate">{ep.label}</span>
                            {active ? (
                              <span className="w-1.5 h-1.5 rounded-full bg-[#2563EB] shrink-0" />
                            ) : ep.savedFid ? (
                              <span className="text-[10px] text-emerald-500 shrink-0">已缓存</span>
                            ) : (
                              <span className="text-[10px] text-[var(--text-tertiary)] shrink-0">秒切</span>
                            )}
                          </button>
                        );
                      })}
                    </div>
                  ) : (
                    <>
                      {/* Skip Intro / Outro */}
                      <div className="space-y-2">
                        <div className="text-[11px] text-[var(--text-tertiary)]">片头 / 片尾自动跳过</div>
                        <div className="grid grid-cols-2 gap-1.5">
                          <button
                            type="button"
                            onClick={() => {
                              saveSkipMarks({ intro_sec: Math.round(currentTime) });
                              flashOSD(`已设片头 ${fmtClock(currentTime)}`);
                            }}
                            className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] cursor-pointer"
                          >
                            设片头 {skipMarks.intro_sec > 0 ? `(${fmtClock(skipMarks.intro_sec)})` : ''}
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              const tail = Math.max(0, Math.round((duration || 0) - currentTime));
                              saveSkipMarks({ outro_sec: tail });
                              flashOSD(`已设片尾 剩${fmtClock(tail)}`);
                            }}
                            className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] cursor-pointer"
                          >
                            设片尾 {skipMarks.outro_sec > 0 ? `(-${fmtClock(skipMarks.outro_sec)})` : ''}
                          </button>
                        </div>
                        {(skipMarks.intro_sec > 0 || skipMarks.outro_sec > 0) && (
                          <button
                            type="button"
                            onClick={() => saveSkipMarks({ intro_sec: 0, outro_sec: 0 })}
                            className="text-[11px] text-[var(--text-tertiary)] hover:text-rose-400 cursor-pointer"
                          >
                            清除片头片尾标记
                          </button>
                        )}
                      </div>

                      {/* Subtitles & Mirror & Jump */}
                      <div className="space-y-2">
                        <div className="text-[11px] text-[var(--text-tertiary)]">字幕与画面工具</div>
                        {activeSubOption && (
                          <div className="px-2.5 py-1.5 rounded-xl bg-emerald-500/12 border border-emerald-500/25 text-emerald-700 dark:text-emerald-300 text-[11px] flex items-center gap-1.5 min-w-0">
                            <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                            <span className="truncate" title={activeSubOption.label}>
                              已关联：{activeSubOption.label}
                            </span>
                          </div>
                        )}
                        <div className="flex gap-1.5">
                          <button
                            type="button"
                            onClick={() => subInputRef.current?.click()}
                            className="flex-1 subtle-chip subtle-chip-hover py-1.5 px-2.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1 cursor-pointer"
                          >
                            <Subtitles className="w-3.5 h-3.5" />
                            上传本地字幕
                          </button>
                          <button
                            type="button"
                            onClick={() => togglePopover('subtitle')}
                            className="px-2.5 py-1.5 rounded-xl text-[11px] subtle-chip subtle-chip-hover cursor-pointer"
                          >
                            轨道 ({allSubtitleOptions.length})
                          </button>
                        </div>

                        <div className="flex gap-1.5">
                          <button
                            type="button"
                            onClick={() => setMirrored((m) => !m)}
                            className={`flex-1 py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1 cursor-pointer ${
                              mirrored ? 'bg-[#2563EB] text-white' : 'subtle-chip subtle-chip-hover'
                            }`}
                          >
                            <FlipHorizontal2 className="w-3.5 h-3.5" /> 镜像翻转
                          </button>
                          <button
                            type="button"
                            onClick={() => setShowHotkeys((v) => !v)}
                            className="flex-1 subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1 cursor-pointer"
                          >
                            <Keyboard className="w-3.5 h-3.5" /> 快捷键
                          </button>
                        </div>

                        <form
                          onSubmit={(e) => {
                            e.preventDefault();
                            const sec = parseClock(jumpInput);
                            if (sec !== null && videoRef.current) {
                              videoRef.current.currentTime = Math.min(duration || sec, sec);
                              setJumpInput('');
                              flashOSD(`已跳转至 ${fmtClock(sec)}`);
                            }
                          }}
                          className="flex gap-1.5 min-w-0"
                        >
                          <input
                            type="text"
                            value={jumpInput}
                            onChange={(e) => setJumpInput(e.target.value)}
                            placeholder="精准跳时 (如 12:30)"
                            className="flex-1 min-w-0 subtle-chip rounded-xl px-2.5 py-1.5 text-[11px] outline-none"
                          />
                          <button
                            type="submit"
                            className="subtle-chip subtle-chip-hover px-2.5 py-1.5 rounded-xl text-[11px] shrink-0 cursor-pointer"
                          >
                            跳转
                          </button>
                        </form>
                      </div>

                      {/* Sleep Timer */}
                      <div className="space-y-1.5">
                        <div className="text-[11px] text-[var(--text-tertiary)] flex items-center justify-between">
                          <span className="inline-flex items-center gap-1">
                            <Clock className="w-3 h-3" /> 定时休眠
                          </span>
                          {sleepLeftMin > 0 && <span className="text-[#2563EB]">剩余 {sleepLeftMin} 分</span>}
                        </div>
                        <div className="grid grid-cols-4 gap-1">
                          {[15, 30, 60].map((m) => (
                            <button
                              key={m}
                              type="button"
                              onClick={() => {
                                setSleepAfterEp(false);
                                setSleepEndAt(Date.now() + m * 60000);
                                flashOSD(`${m} 分钟后暂停`);
                              }}
                              className="subtle-chip subtle-chip-hover py-1 rounded-lg text-[11px] cursor-pointer"
                            >
                              {m}m
                            </button>
                          ))}
                          <button
                            type="button"
                            onClick={() => {
                              setSleepEndAt(0);
                              setSleepAfterEp((v) => !v);
                            }}
                            className={`py-1 rounded-lg text-[11px] cursor-pointer ${
                              sleepAfterEp ? 'bg-[#2563EB] text-white' : 'subtle-chip subtle-chip-hover'
                            }`}
                          >
                            播完本集
                          </button>
                        </div>
                      </div>


                      {/* Library Tracking Quick Controls */}
                      {input.mode === 'library' && input.libraryItemId && (
                        <div className="space-y-1.5 pt-2 border-t border-[var(--border-hairline)]">
                          <div className="text-[11px] text-[var(--text-tertiary)]">影库追更控制</div>
                          <div className="grid grid-cols-2 gap-1.5">
                            <button
                              type="button"
                              onClick={async () => {
                                if (!input.libraryItemId) return;
                                try {
                                  const res = await api.toggleLibraryTrack(input.libraryItemId, !libTracking);
                                  setLibTracking(res.tracking_enabled);
                                  onNotify(res.tracking_enabled ? '已开启文件夹追更' : '已关闭追更');
                                } catch (e: unknown) {
                                  onNotify(e instanceof Error ? e.message : '操作失败', 'error');
                                }
                              }}
                              className={`py-1.5 rounded-lg text-[11px] font-medium cursor-pointer ${
                                libTracking ? 'bg-[#2563EB] text-white' : 'subtle-chip subtle-chip-hover'
                              }`}
                            >
                              {libTracking ? '追更中' : '开启追更'}
                            </button>
                            <button
                              type="button"
                              disabled={libChecking}
                              onClick={async () => {
                                if (!input.libraryItemId) return;
                                setLibChecking(true);
                                try {
                                  const res = await api.checkLibraryUpdate(input.libraryItemId);
                                  onNotify(res.added_count > 0 ? `已同步新增 ${res.added_count} 集` : '已是最新集数');
                                } catch (e: unknown) {
                                  onNotify(e instanceof Error ? e.message : '检查更新失败', 'error');
                                } finally {
                                  setLibChecking(false);
                                }
                              }}
                              className="py-1.5 rounded-lg subtle-chip subtle-chip-hover text-[11px] font-medium cursor-pointer disabled:opacity-50"
                            >
                              {libChecking ? '同步中...' : '检查更新'}
                            </button>
                          </div>
                        </div>
                      )}

                      {/* External Players */}
                      {user.authenticated && externalStreamURL && (
                        <div className="space-y-1.5 pt-2 border-t border-[var(--border-hairline)]">
                          <div className="text-[11px] text-[var(--text-tertiary)]">外部专业播放器 (302 直链)</div>
                          <div className="grid grid-cols-2 gap-1.5">
                            <button
                              type="button"
                              onClick={copyLink}
                              className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1 cursor-pointer"
                            >
                              {copied ? <Check className="w-3 h-3 text-emerald-500" /> : <Copy className="w-3 h-3" />}
                              {copied ? '已复制' : '复制 302'}
                            </button>
                            <a
                              href={`iina://weblink?url=${encodeURIComponent(externalStreamURL)}`}
                              className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1"
                            >
                              <ExternalLink className="w-3 h-3" /> IINA
                            </a>
                            <a
                              href={`infuse://x-callback-url/play?url=${encodeURIComponent(externalStreamURL)}`}
                              className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1"
                            >
                              <ExternalLink className="w-3 h-3" /> Infuse
                            </a>
                            <a
                              href={`potplayer://${externalStreamURL}`}
                              className="subtle-chip subtle-chip-hover py-1.5 rounded-xl text-[11px] inline-flex items-center justify-center gap-1"
                            >
                              <ExternalLink className="w-3 h-3" /> PotPlayer
                            </a>
                          </div>
                        </div>
                      )}
                    </>
                  )}
                </div>
              </motion.aside>
            )}
          </AnimatePresence>
        </div>

        {/* Hotkeys Help Popover */}
        <AnimatePresence>
          {showHotkeys && (
            <motion.div
              initial={{ opacity: 0, y: 8 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{ opacity: 0, y: 8 }}
              className="border-t border-[var(--border-hairline)] bg-[var(--surface-elevated)] px-5 py-3 text-[11px] text-[var(--text-secondary)] flex flex-wrap gap-x-5 gap-y-1.5 shrink-0"
            >
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">Space</kbd>播放/暂停</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">←/→</kbd>快退/快进 5s</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">长按 →</kbd>2× 倍速</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">↑/↓</kbd>音量</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">M</kbd>静音</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">S</kbd>切换侧边栏</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">F</kbd>全屏</span>
              <span><kbd className="subtle-chip px-1.5 py-0.5 rounded mr-1">Esc</kbd>退出</span>
            </motion.div>
          )}
        </AnimatePresence>

        {/* Collect & TMDB Scrape Sheet */}
        <AnimatePresence>
          {showCollect && input.mode === 'preview' && sessionState && (
            <motion.div
              initial={{ opacity: 0, height: 0 }}
              animate={{ opacity: 1, height: 'auto' }}
              exit={{ opacity: 0, height: 0 }}
              className="border-t border-[var(--border-hairline)] bg-[var(--surface-elevated)] px-5 py-4 space-y-3 overflow-hidden shrink-0"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 text-[13px] font-medium">
                  <Sparkles className="w-4 h-4 text-amber-500" />
                  收藏至我的个人影库并自动刮削 TMDB 海报
                </div>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => setCollectType('movie')}
                    className={`px-3 py-1 rounded-full text-[12px] inline-flex items-center gap-1 cursor-pointer ${
                      collectType === 'movie' ? 'bg-[#2563EB] text-white' : 'subtle-chip'
                    }`}
                  >
                    <Film className="w-3.5 h-3.5" /> 电影
                  </button>
                  <button
                    type="button"
                    onClick={() => setCollectType('tv')}
                    className={`px-3 py-1 rounded-full text-[12px] inline-flex items-center gap-1 cursor-pointer ${
                      collectType === 'tv' ? 'bg-[#2563EB] text-white' : 'subtle-chip'
                    }`}
                  >
                    <Tv className="w-3.5 h-3.5" /> 剧集
                  </button>
                </div>
              </div>

              <div className="flex flex-col sm:flex-row gap-2">
                <input
                  type="text"
                  value={collectTitle}
                  onChange={(e) => setCollectTitle(e.target.value)}
                  placeholder="片名（用于 TMDB 精准匹配）"
                  className="flex-1 subtle-chip rounded-xl px-3.5 py-2 text-[13px] outline-none"
                />
                <button
                  type="button"
                  onClick={handleSearchTMDB}
                  disabled={searchingTmdb}
                  className="px-3.5 py-2 rounded-xl subtle-chip subtle-chip-hover text-[12px] inline-flex items-center gap-1.5 cursor-pointer"
                >
                  {searchingTmdb ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
                  手动匹配 TMDB
                </button>
                <button
                  type="button"
                  onClick={handleCollect}
                  disabled={collecting}
                  className="px-4 py-2 rounded-xl bg-amber-500 hover:bg-amber-600 text-white text-[13px] font-semibold inline-flex items-center justify-center gap-1.5 cursor-pointer disabled:opacity-50"
                >
                  {collecting ? <Loader2 className="w-4 h-4 animate-spin" /> : <Star className="w-4 h-4 fill-current" />}
                  确认入库
                </button>
              </div>

              <div className="flex flex-wrap items-center gap-4 text-[12px] text-[var(--text-secondary)]">
                {shareEpisodes.length > 1 && (
                  <label className="inline-flex items-center gap-2 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={collectWholeFolder}
                      onChange={(e) => setCollectWholeFolder(e.target.checked)}
                      className="rounded accent-[#2563EB]"
                    />
                    同时收藏当前子文件夹全部 {shareEpisodes.length} 集
                  </label>
                )}

                {collectType === 'tv' && (
                  <label className="inline-flex items-center gap-2 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={enableTracking}
                      onChange={(e) => setEnableTracking(e.target.checked)}
                      className="rounded accent-[#2563EB]"
                    />
                    同时开启自动追更（定时检测夸克分享新剧集并自动转存）
                  </label>
                )}
              </div>

              {tmdbHits.length > 0 && (
                <div className="flex gap-2 overflow-x-auto pb-1">
                  {tmdbHits.map((hit) => (
                    <button
                      key={`${hit.media_type}-${hit.tmdb_id}`}
                      type="button"
                      onClick={() => {
                        setSelectedTmdbId(hit.tmdb_id);
                        setCollectTitle(hit.title);
                      }}
                      className={`shrink-0 px-3 py-1.5 rounded-xl text-left text-[12px] border cursor-pointer ${
                        selectedTmdbId === hit.tmdb_id
                          ? 'bg-[#2563EB]/15 border-[#2563EB] text-[#2563EB]'
                          : 'subtle-chip border-transparent'
                      }`}
                    >
                      <div className="font-medium">{hit.title}</div>
                      <div className="text-[10px] text-[var(--text-tertiary)]">
                        {hit.year || '未知'} · ★ {hit.rating?.toFixed(1) || '—'}
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </motion.div>
          )}
        </AnimatePresence>
      </motion.div>
    </motion.div>
  );
};
