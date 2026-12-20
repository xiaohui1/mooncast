import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'framer-motion';
import Hls from 'hls.js';
import {
  Activity,
  ArrowLeft,
  Check,
  Copy,
  Gauge,
  ListVideo,
  Loader2,
  Lock,
  Maximize,
  Minimize,
  Monitor,
  PanelRightClose,
  PanelRightOpen,
  Pause,
  PictureInPicture2,
  Play,
  RefreshCw,
  Search,
  SkipBack,
  SkipForward,
  Subtitles,
  Trash2,
  Unlock,
  Users,
  Volume2,
  VolumeX,
  X,
} from 'lucide-react';
import { api } from '../api';
import { bufferedAheadSec, fmtBandwidth, resolutionBadge } from '../utils/playerMetrics';
import {
  appendReloadCacheBust,
  attachManagedHls,
  attachNativeStallWatchdog,
  resetVideoElement,
} from '../utils/hlsPlayer';
import { useRoomSync } from '../hooks/useRoomSync';
import { useViewport } from '../hooks/useViewport';
import { copyToClipboard } from '../utils/clipboard';
import {
  buildDefaultSubtitleSearchQuery,
  convertSubtitleToVttText,
  decodeSubtitleBytes,
  extractSubtitleSearchHints,
  pickBestSubtitle,
} from '../utils/subtitle';
import type {
  CachedSubtitleRec,
  CloudSubtitle,
  MediaEpisode,
  OnlineSubtitleCandidate,
  PlayResponse,
  RoomSnapshot,
  RoomState,
  UserMe,
} from '../types';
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
import { MacButton, MacSegmented } from './MacControls';
import { isNativePlayerAvailable, openNativePlayer, subscribeNativeCallbacks } from '../utils/nativeBridge';

interface RoomViewProps {
  roomId: string;
  user: UserMe;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  onExit: () => void;
}

const RATES = [0.5, 0.75, 1, 1.25, 1.5, 2];

function formatClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '00:00';
  const s = Math.floor(sec);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const r = s % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`;
  return `${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`;
}

export const RoomView: React.FC<RoomViewProps> = ({ roomId, user, onNotify, onExit }) => {
  const [snapshot, setSnapshot] = useState<RoomSnapshot | null>(null);
  const [loadingRoom, setLoadingRoom] = useState(true);
  const [fatalError, setFatalError] = useState('');
  const [roomState, setRoomState] = useState<RoomState | null>(null);
  const [playData, setPlayData] = useState<PlayResponse | null>(null);
  const [loadingStream, setLoadingStream] = useState(false);
  const [cloudSubs, setCloudSubs] = useState<CloudSubtitle[]>([]);
  const [activeSubKey, setActiveSubKey] = useState('');
  const [selectedRes, setSelectedRes] = useState('');
  const [localQualityOverride, setLocalQualityOverride] = useState(false);
  const [hlsReloadNonce, setHlsReloadNonce] = useState(0);

  // Player UI state (unified with PreviewTheater)
  const [isPlaying, setIsPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [bufferedEnd, setBufferedEnd] = useState(0);
  const [bufferedAhead, setBufferedAhead] = useState(0);
  const [playbackRate, setPlaybackRate] = useState(1);
  const [volume, setVolume] = useState(1);
  const [muted, setMuted] = useState(false);
  const [scrubPct, setScrubPct] = useState<number | null>(null);
  const [controlsVisible, setControlsVisible] = useState(true);
  const [isFullscreen, setIsFullscreen] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [sideTab, setSideTab] = useState<'episodes' | 'members' | 'controls'>('episodes');
  const [openMenu, setOpenMenu] = useState<null | 'quality' | 'rate' | 'episodes' | 'sub'>(null);
  const [webFullscreen, setWebFullscreen] = useState(false);
  const [fitMode, setFitMode] = useState<'contain' | 'cover' | 'fill'>('contain');
  const [telemetryOpen, setTelemetryOpen] = useState(false);
  const vp = useViewport();
  const isCompactLandscape = vp.isCompactLandscape;
  const isMobilePortrait = vp.isTabletOrMobile && !isCompactLandscape && !webFullscreen && !isFullscreen;
  const isImmersiveLandscape = isCompactLandscape || webFullscreen || isFullscreen;
  const isDrawerPopover = isCompactLandscape || (vp.isTabletOrMobile && isImmersiveLandscape);
  const isSubtitlePanelOpen = openMenu === 'sub';
  const isRightDrawer = isDrawerPopover || (isSubtitlePanelOpen && !isMobilePortrait);
  const showBottomControls = !isSubtitlePanelOpen && (controlsVisible || !isPlaying || scrubPct !== null || openMenu !== null);
  const [hoverTime, setHoverTime] = useState<{ pct: number; sec: number } | null>(null);
  const [videoDim, setVideoDim] = useState<{ w: number; h: number }>({ w: 0, h: 0 });
  const [liveKbps, setLiveKbps] = useState<number>(0);
  const [droppedFrames, setDroppedFrames] = useState<{ dropped: number; total: number }>({ dropped: 0, total: 0 });

  const [copiedLink, setCopiedLink] = useState(false);
  const [confirmDissolve, setConfirmDissolve] = useState(false);
  const [dissolving, setDissolving] = useState(false);
  const [hasNativePlayer, setHasNativePlayer] = useState(() => isNativePlayerAvailable());
  useEffect(() => {
    const syncNative = () => {
      if (isNativePlayerAvailable()) setHasNativePlayer(true);
    };
    syncNative();
    window.addEventListener('mooncast:native-ready', syncNative);
    window.addEventListener('load', syncNative);
    return () => {
      window.removeEventListener('mooncast:native-ready', syncNative);
      window.removeEventListener('load', syncNative);
    };
  }, []);
  const [autoplayBlocked, setAutoplayBlocked] = useState(false);
  const [nativePlayerActive, setNativePlayerActive] = useState(false);
  const [syncTip, setSyncTip] = useState('');

  useEffect(() => {
    return subscribeNativeCallbacks({
      onPlayerClosed: () => {
        setNativePlayerActive(false);
      },
    });
  }, []);
  const [driftText, setDriftText] = useState('已同步');

  const stageRef = useRef<HTMLDivElement | null>(null);
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const progressBarRef = useRef<HTMLDivElement | null>(null);
  const hlsRef = useRef<Hls | null>(null);
  const hideTimerRef = useRef<number | null>(null);
  const catchupTimerRef = useRef<number | null>(null);
  const loadedEpisodeIdRef = useRef<number>(0);
  const localQualityOverrideRef = useRef(false);
  const latestRoomStateRef = useRef<RoomState | null>(null);
  const snapshotRef = useRef<RoomSnapshot | null>(null);
  const scrubPctRef = useRef<number | null>(null);
  const openMenuRef = useRef<null | 'quality' | 'rate' | 'episodes' | 'sub'>(null);
  const prevOpenMenuRef = useRef<null | 'quality' | 'rate' | 'episodes' | 'sub'>(null);
  const telemetryOpenRef = useRef(false);

  localQualityOverrideRef.current = localQualityOverride;
  latestRoomStateRef.current = roomState;
  snapshotRef.current = snapshot;
  scrubPctRef.current = scrubPct;
  openMenuRef.current = openMenu;
  telemetryOpenRef.current = telemetryOpen;

  const pokeControls = useCallback(() => {
    setControlsVisible(true);
    if (hideTimerRef.current !== null) window.clearTimeout(hideTimerRef.current);
    hideTimerRef.current = window.setTimeout(() => {
      const v = videoRef.current;
      if (v && !v.paused && scrubPctRef.current === null && !openMenuRef.current && !telemetryOpenRef.current) {
        setControlsVisible(false);
      }
    }, 3200);
  }, []);

  const [cursorIdle, setCursorIdle] = useState(false);
  const cursorTimerRef = useRef<number | null>(null);
  const shouldHideCursor = cursorIdle && !showBottomControls && !openMenu && isPlaying;

  const wakeCursorOnly = useCallback(() => {
    setCursorIdle(false);
    if (cursorTimerRef.current !== null) window.clearTimeout(cursorTimerRef.current);
    cursorTimerRef.current = window.setTimeout(() => setCursorIdle(true), 2200);
  }, []);

  useEffect(() => {
    if (showBottomControls || openMenu !== null || !isPlaying) {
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
  }, [showBottomControls, openMenu, isPlaying]);

  const toggleMenu = useCallback((next: 'quality' | 'rate' | 'episodes' | 'sub') => {
    setOpenMenu((prev) => {
      const target = prev === next ? null : next;
      if (target !== null) setTelemetryOpen(false);
      if (target === 'sub') {
        if (hideTimerRef.current !== null) window.clearTimeout(hideTimerRef.current);
        setControlsVisible(false);
      }
      return target;
    });
  }, []);

  useEffect(() => {
    if (openMenu !== null) setTelemetryOpen(false);
  }, [openMenu]);

  // Auto-hide controls 3.2s after playback starts or menus close (keep hidden when subtitle drawer opens/closes)
  useEffect(() => {
    const prevMenu = prevOpenMenuRef.current;
    prevOpenMenuRef.current = openMenu;

    if (openMenu === 'sub') {
      if (hideTimerRef.current !== null) window.clearTimeout(hideTimerRef.current);
      setControlsVisible(false);
      return;
    }
    if (!isPlaying || openMenu !== null || telemetryOpen || scrubPct !== null) {
      if (hideTimerRef.current !== null) window.clearTimeout(hideTimerRef.current);
      setControlsVisible(true);
      return;
    }
    if (prevMenu === 'sub') {
      if (hideTimerRef.current !== null) window.clearTimeout(hideTimerRef.current);
      setControlsVisible(false);
      return;
    }
    pokeControls();
  }, [isPlaying, openMenu, telemetryOpen, scrubPct, pokeControls]);

  useEffect(() => {
    let cancelled = false;
    setLoadingRoom(true);
    setFatalError('');
    api
      .getRoom(roomId)
      .then((snap) => {
        if (cancelled) return;
        if (snap.is_full) {
          setFatalError(`房间人数已满（${snap.member_count}/${snap.max_members}），暂时无法加入`);
          return;
        }
        setSnapshot(snap);
        setRoomState(snap.state);
        setPlaybackRate(snap.state.playback_rate || 1);
        setCurrentTime(snap.state.position_sec || 0);
        api
          .getRoomSubtitles(roomId)
          .then((subs) => {
            if (!cancelled) setCloudSubs(subs || []);
          })
          .catch(() => {});
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setFatalError(err instanceof Error ? err.message : '房间不存在或已解散');
        }
      })
      .finally(() => {
        if (!cancelled) setLoadingRoom(false);
      });
    return () => {
      cancelled = true;
    };
  }, [roomId]);

  // Programmatic remote alignment — NEVER sends any WS control back (zero ping-pong!)
  const applyRemotePlayback = useCallback((st: RoomState, expectedPos: number, isHeartbeat: boolean) => {
    const v = videoRef.current;
    if (!v) return;

    const targetRate = st.playback_rate || 1;
    setPlaybackRate(targetRate);

    if (catchupTimerRef.current !== null) {
      window.clearTimeout(catchupTimerRef.current);
      catchupTimerRef.current = null;
    }

    if (v.readyState >= 1 && scrubPctRef.current === null) {
      const signedDrift = expectedPos - v.currentTime; // >0 means local is behind
      const absDrift = Math.abs(signedDrift);

      if (!isHeartbeat) {
        // Explicit play/pause/seek/welcome: snap accurately when >= 0.35s
        if (absDrift >= 0.35) {
          try {
            v.currentTime = Math.max(0, expectedPos);
            setCurrentTime(Math.max(0, expectedPos));
          } catch {
            // ignore
          }
        }
        v.playbackRate = targetRate;
        setDriftText('已同步');
      } else {
        // 缓冲保护：正在加载分片 (readyState < 3) 时跳过心跳校准，避免打断 HLS 缓冲队列
        if (v.readyState < 3 && st.playing) {
          setDriftText('缓冲中');
        } else if (absDrift >= 3.0) {
          // 仅严重落后 >= 3.0s 才硬跳 seek，避免反复重拉 4K 分片
          try {
            v.currentTime = Math.max(0, expectedPos);
            setCurrentTime(Math.max(0, expectedPos));
          } catch {
            // ignore
          }
          v.playbackRate = targetRate;
          setDriftText(`已校准 ${signedDrift > 0 ? '+' : ''}${signedDrift.toFixed(1)}s`);
        } else if (absDrift >= 0.8 && st.playing) {
          // 0.8s ~ 3.0s 采用温和 ±3% 倍速追赶（0 额外分片下载、不跳帧）
          const factor = signedDrift > 0 ? 1.03 : 0.97;
          v.playbackRate = Math.min(2.5, Math.max(0.5, targetRate * factor));
          setDriftText(`平滑追赶 ${signedDrift > 0 ? '+' : ''}${signedDrift.toFixed(1)}s`);
          catchupTimerRef.current = window.setTimeout(() => {
            if (videoRef.current) videoRef.current.playbackRate = targetRate;
            setDriftText('已同步');
          }, 3500);
        } else {
          v.playbackRate = targetRate;
          setDriftText('已同步');
        }
      }
    } else {
      v.playbackRate = targetRate;
    }

    if (st.playing) {
      v.play()
        .then(() => {
          setAutoplayBlocked(false);
          setIsPlaying(true);
        })
        .catch(() => setAutoplayBlocked(true));
    } else if (!v.paused) {
      v.pause();
      setIsPlaying(false);
    }
  }, []);

  const handleStateSync = useCallback(
    (st: RoomState, _serverTimeMs: number, operator?: string, action?: string) => {
      setRoomState(st);
      if (st.preferred_resolution && !localQualityOverrideRef.current) {
        setSelectedRes(st.preferred_resolution);
      }
      if (typeof st.subtitle_key === 'string') {
        setActiveSubKey(st.subtitle_key);
      }
      if (operator && action && action !== 'heartbeat' && action !== 'welcome') {
        const actLabel: Record<string, string> = {
          play: '开始播放',
          pause: '暂停播放',
          seek: `将进度调整至 ${formatClock(st.position_sec)}`,
          rate: `切换倍速 ${st.playback_rate}x`,
          episode: `切换至 ${st.episode_name || '新剧集'}`,
          quality: `切换默认画质 ${st.preferred_resolution || ''}`,
          subtitle: st.subtitle_key ? '切换了字幕' : '关闭了字幕',
        };
        setSyncTip(`${operator} ${actLabel[action] || '同步了状态'}`);
      }
      // 发起操作本人忽略自己刚刚发出的回显（避免被回拉 0.2s 导致卡顿）
      if (action !== 'welcome' && st.updated_by_user_id === user.id) {
        return;
      }
      if (loadedEpisodeIdRef.current !== st.episode_id) {
        return;
      }
      const expected = computeExpectedPosRef.current(st);
      applyRemotePlayback(st, expected, action === 'heartbeat');
    },
    [user.id, applyRemotePlayback]
  );

  const handleDissolved = useCallback(
    (reason: string) => {
      const msg =
        reason === 'host_dissolved'
          ? '房主已解散当前房间'
          : reason === 'empty_timeout'
          ? '房间无人已自动回收关闭'
          : '房间已关闭';
      onNotify(msg, 'error');
      setFatalError(msg);
    },
    [onNotify]
  );

  const {
    connected,
    rttMs,
    role,
    members,
    maxMembers,
    allowMemberControl,
    sendControl,
    setMemberControl,
    computeExpectedPos,
  } = useRoomSync({
    roomId,
    enabled: Boolean(snapshot && !fatalError && !nativePlayerActive),
    onStateSync: handleStateSync,
    onDissolved: handleDissolved,
    onErrorMsg: (m) => onNotify(m, 'error'),
  });

  const computeExpectedPosRef = useRef(computeExpectedPos);
  computeExpectedPosRef.current = computeExpectedPos;

  const canControl = role === 'host' || allowMemberControl;

  // Load 302 stream whenever episode changes
  useEffect(() => {
    if (!snapshot || !roomState || !roomState.episode_id) return;
    if (loadedEpisodeIdRef.current === roomState.episode_id && playData) return;
    let cancelled = false;
    setLoadingStream(true);
    api
      .resolveRoomPlay(roomId, roomState.episode_id)
      .then((res) => {
        if (cancelled) return;
        loadedEpisodeIdRef.current = roomState.episode_id;
        setPlayData(res);
        if (!localQualityOverrideRef.current) {
          const pref = roomState.preferred_resolution;
          if (pref && res.transcodes?.some((t) => t.resolution === pref)) {
            setSelectedRes(pref);
          } else if (res.transcodes && res.transcodes.length > 0) {
            setSelectedRes(res.transcodes[0].resolution);
          } else {
            setSelectedRes('original');
          }
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) onNotify(err instanceof Error ? err.message : '拉取房间播放流失败', 'error');
      })
      .finally(() => {
        if (!cancelled) setLoadingStream(false);
      });
    return () => {
      cancelled = true;
    };
  }, [roomId, snapshot, roomState?.episode_id]);

  const activeStream = useMemo(() => {
    if (!playData || selectedRes === 'original') return undefined;
    return (playData.transcodes || []).find((t) => t.resolution === selectedRes) || playData.transcodes?.[0];
  }, [playData, selectedRes]);

  const activeStreamUrl = useMemo(() => {
    if (!playData) return '';
    if (selectedRes === 'original' && playData.original) {
      return playData.original.stream_302_url;
    }
    const found = (playData.transcodes || []).find((t) => t.resolution === selectedRes) || playData.transcodes?.[0];
    if (found) {
      return found.m3u8_url || found.stream_302_url;
    }
    return playData.original?.stream_302_url || '';
  }, [playData, selectedRes]);

  const resBadge = useMemo(() => {
    if (videoDim.w > 0 && videoDim.h > 0) return resolutionBadge(videoDim.w, videoDim.h);
    if (activeStream?.width && activeStream?.height) return resolutionBadge(activeStream.width, activeStream.height);
    return '';
  }, [videoDim, activeStream]);

  // Live telemetry sampler (Resolution + Real-time Bitrate + Dropped Frames — identical to PreviewTheater)
  useEffect(() => {
    setVideoDim({ w: 0, h: 0 });
    setLiveKbps(0);
    setDroppedFrames({ dropped: 0, total: 0 });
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
      } else if (!kbps && playData?.file_size && v.duration > 0) {
        kbps = (playData.file_size * 8) / v.duration / 1000;
      }
      if (kbps > 0) setLiveKbps(kbps);

      const q = (v as HTMLVideoElement & { getVideoPlaybackQuality?: () => VideoPlaybackQuality })
        .getVideoPlaybackQuality?.();
      if (q) setDroppedFrames({ dropped: q.droppedVideoFrames, total: q.totalVideoFrames });
    }, 1000);
    return () => window.clearInterval(timer);
  }, [activeStream, playData?.file_size]);

  const activeQualityLabel = useMemo(() => {
    if (!playData) return '清晰度';
    if (selectedRes === 'original') return '原画直链';
    const found = (playData.transcodes || []).find((t) => t.resolution === selectedRes);
    return found?.label || selectedRes || '自动';
  }, [playData, selectedRes]);

  const latestPlayMetaRef = useRef<{
    fileId?: string;
    fileName?: string;
    resolution?: string;
    format?: string;
  }>({});
  latestPlayMetaRef.current = {
    fileId: playData?.file_id,
    fileName: playData?.file_name,
    resolution: activeStream?.resolution || selectedRes,
    format: activeStream?.format,
  };

  // Attach HLS / MP4 stream to <video> (web browser only; native shell uses hardware player directly)
  useEffect(() => {
    if (hasNativePlayer) return;
    const v = videoRef.current;
    if (!v || !activeStreamUrl) return;
    if (hlsRef.current) {
      hlsRef.current.destroy();
      hlsRef.current = null;
    }
    const isHls = activeStreamUrl.includes('/m3u8/') || activeStreamUrl.includes('.m3u8');
    const resolvedSrc = appendReloadCacheBust(activeStreamUrl, hlsReloadNonce);
    const alignAfterLoad = () => {
      const st = latestRoomStateRef.current;
      if (!st) return;
      applyRemotePlayback(st, computeExpectedPosRef.current(st), false);
    };

    let destroyHls: (() => void) | null = null;
    let stopWatchdog: (() => void) | null = null;

    const handleHardReload = () => {
      setSyncTip('检测到缓冲中断，已自动恢复');
      setHlsReloadNonce((n) => n + 1);
    };

    if (isHls && Hls.isSupported()) {
      const managed = attachManagedHls({
        video: v,
        src: resolvedSrc,
        isExternalSeeking: () => scrubPctRef.current !== null,
        onManifestParsed: () => alignAfterLoad(),
        onHardReload: () => handleHardReload(),
        onFatalError: (data) => {
          const meta = latestPlayMetaRef.current;
          const msg = `同步播放流加载失败 (${data.type}: ${data.details})`;
          api.reportPlayerLog({
            level: 'ERROR',
            stage: 'room_hls',
            file_id: meta.fileId,
            file_name: meta.fileName,
            resolution: meta.resolution,
            format: meta.format || 'm3u8',
            stream_url: activeStreamUrl,
            error_name: String(data.type || ''),
            error_message: msg,
            page_origin: window.location.origin,
            detail: String(data.details || ''),
          });
          onNotify(msg, 'error');
        },
      });
      hlsRef.current = managed.hls;
      destroyHls = managed.destroy;
    } else {
      v.src = resolvedSrc;
      v.addEventListener('loadedmetadata', alignAfterLoad, { once: true });
      stopWatchdog = attachNativeStallWatchdog(v, {
        src: resolvedSrc,
        isExternalSeeking: () => scrubPctRef.current !== null,
        onHardReload: () => handleHardReload(),
      });
    }
    return () => {
      v.removeEventListener('loadedmetadata', alignAfterLoad);
      stopWatchdog?.();
      destroyHls?.();
      hlsRef.current = null;
      resetVideoElement(v);
    };
  }, [activeStreamUrl, hlsReloadNonce, applyRemotePlayback, onNotify]);

  // Keep local volume completely independent
  useEffect(() => {
    const v = videoRef.current;
    if (!v) return;
    v.volume = volume;
    v.muted = muted;
  }, [volume, muted]);

  // Fullscreen listener
  useEffect(() => {
    const onFs = () => setIsFullscreen(Boolean(document.fullscreenElement));
    document.addEventListener('fullscreenchange', onFs);
    return () => document.removeEventListener('fullscreenchange', onFs);
  }, []);

  // Host 5s heartbeat while playing
  useEffect(() => {
    if (role !== 'host' || !connected) return;
    const t = window.setInterval(() => {
      const v = videoRef.current;
      if (!v || v.paused || loadingStream || scrubPctRef.current !== null) return;
      sendControl({
        action: 'heartbeat',
        playing: true,
        position_sec: v.currentTime,
        playback_rate: v.playbackRate || 1,
      });
    }, 8000);
    return () => window.clearInterval(t);
  }, [role, connected, loadingStream, sendControl]);

  // Report watch history individually (unified lib:<id> key!)
  const flushHistory = useCallback(() => {
    const snap = snapshotRef.current;
    const st = latestRoomStateRef.current;
    const v = videoRef.current;
    if (!snap || !st || !v || !Number.isFinite(v.currentTime) || v.currentTime < 1) return;
    api
      .upsertHistory({
        media_key: `lib:${snap.media.id}`,
        title: snap.media.title,
        episode_name: st.episode_name,
        poster_path: snap.media.poster_path,
        quark_fid: st.fid,
        share_url: snap.media.share_url,
        position_sec: Math.floor(v.currentTime),
        duration_sec: Number.isFinite(v.duration) ? Math.floor(v.duration) : 0,
      })
      .catch(() => {});
  }, []);

  useEffect(() => {
    const t = window.setInterval(flushHistory, 10000);
    return () => {
      window.clearInterval(t);
      flushHistory();
    };
  }, [flushHistory]);

  useEffect(() => {
    if (!syncTip) return;
    const t = window.setTimeout(() => setSyncTip(''), 3200);
    return () => window.clearTimeout(t);
  }, [syncTip]);

  // ---- Explicit User Controls (ONLY these emit WS control messages -> ZERO ping-pong!) ----
  const handleUserTogglePlay = useCallback(() => {
    const v = videoRef.current;
    if (!v) return;
    pokeControls();
    if (!canControl) {
      onNotify('房主已禁用成员控制权限', 'error');
      return;
    }
    if (v.paused) {
      v.play()
        .then(() => {
          setIsPlaying(true);
          setAutoplayBlocked(false);
          sendControl({ action: 'play', playing: true, position_sec: v.currentTime, playback_rate: v.playbackRate || 1 });
        })
        .catch(() => {});
    } else {
      v.pause();
      setIsPlaying(false);
      flushHistory();
      sendControl({ action: 'pause', playing: false, position_sec: v.currentTime, playback_rate: v.playbackRate || 1 });
    }
  }, [canControl, flushHistory, onNotify, pokeControls, sendControl]);

  const handleUserSeekTo = useCallback(
    (targetSec: number) => {
      const v = videoRef.current;
      if (!v) return;
      pokeControls();
      if (!canControl) {
        onNotify('房主已禁用成员控制权限', 'error');
        return;
      }
      const clamped = Math.max(0, Math.min(duration || 999999, targetSec));
      v.currentTime = clamped;
      setCurrentTime(clamped);
      sendControl({
        action: 'seek',
        playing: !v.paused,
        position_sec: clamped,
        playback_rate: v.playbackRate || 1,
      });
    },
    [canControl, duration, onNotify, pokeControls, sendControl]
  );

  const handleUserRate = useCallback(
    (rate: number) => {
      const v = videoRef.current;
      if (!v) return;
      if (!canControl) {
        onNotify('房主已禁用成员控制权限', 'error');
        return;
      }
      v.playbackRate = rate;
      setPlaybackRate(rate);
      setOpenMenu(null);
      sendControl({
        action: 'rate',
        playing: !v.paused,
        position_sec: v.currentTime,
        playback_rate: rate,
      });
    },
    [canControl, onNotify, sendControl]
  );

  const handleToggleFullscreen = useCallback(() => {
    const el = stageRef.current;
    if (!el) return;
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
      return;
    }
    if (!document.fullscreenEnabled || !el.requestFullscreen) {
      setWebFullscreen((w) => !w);
      return;
    }
    el.requestFullscreen().catch(() => {
      setWebFullscreen((w) => !w);
    });
  }, []);

  const handleTogglePiP = useCallback(() => {
    const v = videoRef.current;
    if (!v) return;
    if (document.pictureInPictureElement) {
      document.exitPictureInPicture().catch(() => {});
    } else if (document.pictureInPictureEnabled) {
      v.requestPictureInPicture().catch(() => {});
    }
  }, []);

  // Keyboard shortcuts unified with PreviewTheater
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLSelectElement) {
        return;
      }
      if (e.code === 'Space') {
        e.preventDefault();
        handleUserTogglePlay();
      } else if (e.code === 'ArrowRight') {
        e.preventDefault();
        const v = videoRef.current;
        if (v) handleUserSeekTo(v.currentTime + 10);
      } else if (e.code === 'ArrowLeft') {
        e.preventDefault();
        const v = videoRef.current;
        if (v) handleUserSeekTo(v.currentTime - 10);
      } else if (e.key === 'f' || e.key === 'F') {
        e.preventDefault();
        handleToggleFullscreen();
      } else if (e.key === 'm' || e.key === 'M') {
        e.preventDefault();
        setMuted((m) => !m);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [handleUserTogglePlay, handleUserSeekTo, handleToggleFullscreen]);

  // 60fps progress bar pointer scrub (commits ONLY on pointerup -> zero stutter!)
  const calcPct = (clientX: number) => {
    const bar = progressBarRef.current;
    if (!bar) return 0;
    const rect = bar.getBoundingClientRect();
    return Math.max(0, Math.min(1, (clientX - rect.left) / Math.max(1, rect.width)));
  };

  const onBarPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (!canControl) {
      onNotify('房主已禁用成员控制权限', 'error');
      return;
    }
    e.currentTarget.setPointerCapture(e.pointerId);
    const pct = calcPct(e.clientX);
    setScrubPct(pct);
    pokeControls();
  };

  const onBarPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (scrubPct === null) return;
    setScrubPct(calcPct(e.clientX));
  };

  const onBarPointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (scrubPct === null) return;
    const pct = calcPct(e.clientX);
    setScrubPct(null);
    if (duration > 0) {
      handleUserSeekTo(pct * duration);
    }
  };

  const isPseudoLocalOrigin =
    window.location.hostname === 'tauri.localhost' ||
    window.location.protocol === 'tauri:' ||
    window.location.protocol === 'file:';

  const handleCopyShare = async () => {
    const shareUrl = `${window.location.origin}/#/room/${roomId}`;
    const copyText = isPseudoLocalOrigin ? roomId : shareUrl;
    const ok = await copyToClipboard(copyText);
    if (ok) {
      setCopiedLink(true);
      onNotify(
        isPseudoLocalOrigin
          ? `已复制房间号 ${roomId}，好友在客户端点「加入一起看」输入即可`
          : `已复制房间链接（房间号 ${roomId}），好友登录后自动跳入`
      );
      window.setTimeout(() => setCopiedLink(false), 2000);
    } else {
      window.prompt('请手动复制房间号或链接：', copyText);
    }
  };

  const handleCopyRoomId = async () => {
    const ok = await copyToClipboard(roomId);
    if (ok) {
      onNotify(`已复制房间号：${roomId}`);
    } else {
      window.prompt('请手动复制房间号：', roomId);
    }
  };

  const handleDissolve = async () => {
    setDissolving(true);
    try {
      await api.dissolveRoom(roomId);
      onNotify('房间已解散');
      onExit();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '解散房间失败', 'error');
    } finally {
      setDissolving(false);
      setConfirmDissolve(false);
    }
  };

  const handleSwitchEpisode = (ep: MediaEpisode) => {
    if (!canControl) {
      onNotify('房主已禁用成员切集权限', 'error');
      return;
    }
    sendControl({ action: 'episode', episode_id: ep.id, position_sec: 0, playing: true });
  };

  const handleSelectQuality = (res: string, localOnly: boolean) => {
    setSelectedRes(res);
    setOpenMenu(null);
    if (localOnly) {
      setLocalQualityOverride(true);
      onNotify(`已切换本地画质（仅自己生效）`);
    } else {
      setLocalQualityOverride(false);
      if (canControl) {
        sendControl({ action: 'quality', preferred_resolution: res });
      }
    }
  };

  const [localOnlineSubs, setLocalOnlineSubs] = useState<
    Array<{ id: string; label: string; rawVtt: string; cachedId: number | null; defaultOffsetSec: number }>
  >([]);
  const [activeLocalOnlineSub, setActiveLocalOnlineSub] = useState<{
    id: string;
    label: string;
    rawVtt: string;
    cachedId: number | null;
  } | null>(null);
  const [activeCloudRawVtt, setActiveCloudRawVtt] = useState('');
  const [subOffsetSec, setSubOffsetSec] = useState(0);
  const [activeCachedSubId, setActiveCachedSubId] = useState<number | null>(null);
  const subOffsetTimerRef = useRef<number | null>(null);

  const [cachedSubRecs, setCachedSubRecs] = useState<CachedSubtitleRec[]>([]);
  const [cachedRecsPage, setCachedRecsPage] = useState(0);
  const [loadingCachedId, setLoadingCachedId] = useState<number | null>(null);
  const [subMenuTab, setSubMenuTab] = useState<'tracks' | 'online' | 'adjust'>('tracks');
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
  const onlineAutoSearchedForRef = useRef('');

  const handleSelectSubtitle = (subKey: string) => {
    if (subOffsetTimerRef.current !== null) {
      window.clearTimeout(subOffsetTimerRef.current);
      subOffsetTimerRef.current = null;
    }
    setActiveLocalOnlineSub(null);
    setSubOffsetSec(0);
    setActiveCachedSubId(null);
    setActiveSubKey(subKey);
    setOpenMenu(null);
    if (canControl) {
      sendControl({ action: 'subtitle', subtitle_key: subKey });
    }
  };

  const activeCloudSubtitle = useMemo(() => {
    if (!activeSubKey.startsWith('cloud:')) return null;
    const fid = activeSubKey.slice('cloud:'.length);
    return cloudSubs.find((s) => s.fid === fid) || null;
  }, [activeSubKey, cloudSubs]);

  const subRawVttCacheRef = useRef<Map<string, string>>(new Map());
  const autoRoomSubForEpRef = useRef<string>('');

  const roomTitleHint = snapshot?.media?.title || '';
  const currentRoomEpisode = useMemo(() => {
    const eps = snapshot?.episodes || [];
    const epId = roomState?.episode_id || snapshot?.state.episode_id;
    return eps.find((e) => e.id === epId);
  }, [snapshot?.episodes, snapshot?.state.episode_id, roomState?.episode_id]);
  const roomFileNameHint =
    currentRoomEpisode?.file_name || roomState?.episode_name || playData?.file_name || '';

  const hasCloudSubs = cloudSubs.length > 0;
  const hasRoomSubActive = Boolean(activeLocalOnlineSub || activeSubKey !== '');
  const showSubBlueDot =
    !hasCloudSubs && cachedSubRecs.length > 0 && !activeLocalOnlineSub && activeSubKey === '';

  // 切换房间剧集时重置本地在线字幕与时间轴偏移
  useEffect(() => {
    if (subOffsetTimerRef.current !== null) {
      window.clearTimeout(subOffsetTimerRef.current);
      subOffsetTimerRef.current = null;
    }
    setActiveLocalOnlineSub(null);
    setSubOffsetSec(0);
    setActiveCachedSubId(null);
    setOnlineResults([]);
    setOnlineSearchedOnce(false);
    setOnlineSearchErr('');
    setOnlinePage(0);
  }, [roomState?.episode_id]);

  // 自动将云端外挂字幕解码并转换为标准 WebVTT 原文（兼容 UTF-16 / GB18030 / ASS / SRT）
  useEffect(() => {
    let cancelled = false;
    if (!activeCloudSubtitle || !activeCloudSubtitle.url) {
      setActiveCloudRawVtt('');
      return () => {
        cancelled = true;
      };
    }
    const cached = subRawVttCacheRef.current.get(activeCloudSubtitle.fid);
    if (cached) {
      setActiveCloudRawVtt(cached);
      return () => {
        cancelled = true;
      };
    }
    fetch(activeCloudSubtitle.url, { credentials: 'include' })
      .then(async (r) => {
        if (!r.ok) throw new Error(`拉取字幕失败 (${r.status})`);
        const buf = await r.arrayBuffer();
        const text = decodeSubtitleBytes(buf);
        const vttText = convertSubtitleToVttText(activeCloudSubtitle.file_name, text);
        if (!vttText) throw new Error('无法解析字幕格式');
        subRawVttCacheRef.current.set(activeCloudSubtitle.fid, vttText);
        if (!cancelled) setActiveCloudRawVtt(vttText);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setActiveCloudRawVtt('');
          onNotify(err instanceof Error ? err.message : '加载房间外挂字幕失败', 'error');
        }
      });
    return () => {
      cancelled = true;
    };
  }, [activeCloudSubtitle, onNotify]);

  const activeSubRawVtt = activeLocalOnlineSub ? activeLocalOnlineSub.rawVtt : activeCloudRawVtt;
  const activeSubTrackLabel = activeLocalOnlineSub
    ? activeLocalOnlineSub.label
    : activeCloudSubtitle?.file_name || '';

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
      setSyncTip(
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
    [activeCachedSubId, subOffsetSec]
  );

  // 仅在无云盘外挂字幕时静默查询本地缓存推荐
  useEffect(() => {
    if (hasCloudSubs) {
      setCachedSubRecs([]);
      return;
    }
    if (!roomTitleHint && !roomFileNameHint) {
      setCachedSubRecs([]);
      return;
    }
    let cancelled = false;
    api
      .listCachedSubtitles({ title: roomTitleHint, filename: roomFileNameHint })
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
  }, [hasCloudSubs, roomTitleHint, roomFileNameHint]);

  const runOnlineSubtitleSearch = useCallback(
    async (kwInput: string) => {
      const trimmed = kwInput.trim();
      if (!trimmed) return;
      setOnlineSearching(true);
      setOnlineSearchErr('');
      setOnlineSearchedOnce(true);
      setOnlinePage(0);
      try {
        const hints = extractSubtitleSearchHints(roomTitleHint, roomFileNameHint);
        const res = await api.searchOnlineSubtitles({
          kw: trimmed,
          filename: roomFileNameHint,
          title: roomTitleHint,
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
    [roomFileNameHint, roomTitleHint]
  );

  const switchToOnlineSubTab = useCallback(() => {
    setSubMenuTab('online');
    const epKey = `${roomState?.episode_id || ''}:${roomFileNameHint}`;
    if (onlineAutoSearchedForRef.current !== epKey || !onlineQuery.trim()) {
      onlineAutoSearchedForRef.current = epKey;
      const defaultQ = buildDefaultSubtitleSearchQuery(roomTitleHint, roomFileNameHint);
      setOnlineQuery(defaultQ);
      if (defaultQ) {
        void runOnlineSubtitleSearch(defaultQ);
      }
    }
  }, [onlineQuery, roomFileNameHint, roomState?.episode_id, roomTitleHint, runOnlineSubtitleSearch]);

  const handleSelectCachedSub = useCallback(
    async (rec: CachedSubtitleRec) => {
      if (loadingCachedId !== null) return;
      setLoadingCachedId(rec.id);
      try {
        const res = await api.getCachedSubtitleContent(rec.id);
        const vttText = convertSubtitleToVttText(res.subtitle_name || rec.subtitle_name, res.content);
        if (!vttText) throw new Error('无法解析缓存字幕格式');
        const entry = {
          id: `cached:${res.id}`,
          label: res.subtitle_name || rec.subtitle_name,
          rawVtt: vttText,
          cachedId: res.id,
          defaultOffsetSec: res.offset_sec || 0,
        };
        setLocalOnlineSubs((prev) => [entry, ...prev.filter((x) => x.id !== entry.id)]);
        setActiveLocalOnlineSub(entry);
        setSubOffsetSec(res.offset_sec || 0);
        setActiveCachedSubId(res.id);
        setSyncTip(`已挂载本地字幕：${entry.label}`);
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '加载本地推荐字幕失败', 'error');
      } finally {
        setLoadingCachedId(null);
      }
    },
    [loadingCachedId, onNotify]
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
          title: roomTitleHint,
          filename: roomFileNameHint,
          offset_sec: 0,
        });
        const vttText = convertSubtitleToVttText(res.subtitle_name || cand.name, res.content);
        if (!vttText) throw new Error('无法解析该在线字幕格式');
        const entry = {
          id: `cached:${res.id}`,
          label: res.subtitle_name || cand.name,
          rawVtt: vttText,
          cachedId: res.id,
          defaultOffsetSec: res.offset_sec || 0,
        };
        setLocalOnlineSubs((prev) => [entry, ...prev.filter((x) => x.id !== entry.id)]);
        setActiveLocalOnlineSub(entry);
        setSubOffsetSec(res.offset_sec || 0);
        setActiveCachedSubId(res.id);
        setSyncTip(`已挂载在线字幕：${entry.label}`);
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '下载并挂载在线字幕失败', 'error');
      } finally {
        setAdoptingUrl(null);
      }
    },
    [adoptingUrl, onNotify, roomFileNameHint, roomTitleHint]
  );

  // 房主在房间未显式选择字幕时，按集智能匹配最优中文字幕并同步给房间
  useEffect(() => {
    if (role !== 'host' || !snapshot || !roomState || cloudSubs.length === 0) return;
    if (roomState.subtitle_key || activeSubKey) return;
    const epKey = String(roomState.episode_id || roomState.fid || '');
    if (!epKey || autoRoomSubForEpRef.current === epKey) return;

    const currentEp = snapshot.episodes.find((e) => e.id === roomState.episode_id);
    const videoFileName = currentEp?.file_name || roomState.episode_name || playData?.file_name || '';
    const best = pickBestSubtitle(
      cloudSubs.map((s) => ({ id: s.fid, label: s.file_name, fid: s.fid })),
      videoFileName,
      { isSingleMovie: snapshot.episodes.length <= 1 }
    );
    autoRoomSubForEpRef.current = epKey;
    if (best) {
      const nextKey = `cloud:${best.fid}`;
      setActiveSubKey(nextKey);
      sendControl({ action: 'subtitle', subtitle_key: nextKey });
    }
  }, [role, snapshot, roomState, cloudSubs, activeSubKey, playData?.file_name, sendControl]);

  const displayTime = scrubPct !== null && duration > 0 ? scrubPct * duration : currentTime;
  const progressPct = scrubPct !== null ? scrubPct * 100 : duration > 0 ? Math.min(100, (currentTime / duration) * 100) : 0;
  const bufferedPct = duration > 0 ? Math.min(100, (bufferedEnd / duration) * 100) : 0;

  const currentEpIdx = useMemo(() => {
    const eps = snapshot?.episodes || [];
    if (eps.length === 0) return -1;
    const epId = roomState?.episode_id || snapshot?.state.episode_id;
    return eps.findIndex((e) => e.id === epId);
  }, [snapshot?.episodes, snapshot?.state.episode_id, roomState?.episode_id]);

  const hasPrevEp = currentEpIdx > 0;
  const hasNextEp = currentEpIdx >= 0 && currentEpIdx < (snapshot?.episodes?.length || 0) - 1;

  const launchNativeRoomPlayer = useCallback(() => {
    if (!snapshot || !playData || !isNativePlayerAvailable()) return;
    const eps = snapshot.episodes || [];
    const idx = currentEpIdx >= 0 ? currentEpIdx : 0;
    const fid = playData.file_id || roomState?.fid || eps[idx]?.quark_fid || '';
    if (!fid) {
      onNotify('当前房间暂无可播放片源', 'error');
      return;
    }
    const episodes = eps.map((ep) => ({
      fid: ep.quark_fid,
      name: ep.title || ep.file_name,
      fileName: ep.file_name,
      size: ep.file_size,
      episodeId: ep.id,
      id: ep.id,
    }));
    const launched = openNativePlayer({
      mode: 'room',
      title: snapshot.media.title,
      fid,
      mediaKey: `lib:${snapshot.media.id}`,
      mediaId: snapshot.media.id,
      roomId,
      episodeId: roomState?.episode_id || eps[idx]?.id,
      isHost: role === 'host',
      allowMemberControl,
      currentUserId: user.id,
      posterPath: snapshot.media.poster_path,
      resumeSec: roomState?.position_sec || 0,
      currentIndex: idx,
      episodes,
      subtitles: cloudSubs.map((s) => ({ fid: s.fid, fileName: s.file_name, url: s.url })),
      serverOrigin: window.location.origin,
    });
    if (launched) {
      try {
        videoRef.current?.pause();
      } catch {}
      setIsPlaying(false);
      setAutoplayBlocked(false);
      setNativePlayerActive(true);
    }
  }, [snapshot, playData, roomState, currentEpIdx, cloudSubs, roomId, role, allowMemberControl, user.id, onNotify]);

  const [drawerEpPage, setDrawerEpPage] = useState(0);
  const roomEpisodes = useMemo(() => snapshot?.episodes || [], [snapshot?.episodes]);
  const drawerEpIsNumbered = useMemo(
    () =>
      roomEpisodes.length > 0 &&
      roomEpisodes.filter((ep) => ep.episode_num > 0).length >= Math.ceil(roomEpisodes.length * 0.6),
    [roomEpisodes]
  );
  const drawerEpPageSize = drawerEpIsNumbered ? 20 : 6;
  const drawerEpTotalPages = Math.max(1, Math.ceil(roomEpisodes.length / drawerEpPageSize));
  const safeDrawerEpPage = Math.min(drawerEpPage, drawerEpTotalPages - 1);

  useEffect(() => {
    if (openMenu === 'episodes') {
      setDrawerEpPage(Math.floor(Math.max(0, currentEpIdx) / drawerEpPageSize));
    }
  }, [openMenu, currentEpIdx, drawerEpPageSize]);

  const playerUiStopProps = {
    'data-player-ui': 'true',
    onTouchStart: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchMove: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchEnd: (e: React.TouchEvent) => e.stopPropagation(),
    onTouchCancel: (e: React.TouchEvent) => e.stopPropagation(),
    onWheel: (e: React.WheelEvent) => e.stopPropagation(),
  } as const;

  if (loadingRoom) {
    return (
      <div className="min-h-screen flex items-center justify-center p-6">
        <div className="glass-sheet rounded-3xl px-6 py-5 flex items-center gap-3">
          <Loader2 className="w-5 h-5 animate-spin text-[#2563EB]" />
          <span className="text-sm font-medium">正在连接一起看房间...</span>
        </div>
      </div>
    );
  }

  if (fatalError || !snapshot) {
    return (
      <div className="min-h-screen flex items-center justify-center p-6">
        <div className="glass-sheet rounded-[28px] p-8 max-w-md w-full flex flex-col items-center gap-4 text-center">
          <div className="w-14 h-14 rounded-2xl bg-rose-500/15 text-rose-500 flex items-center justify-center">
            <Users className="w-7 h-7" />
          </div>
          <h2 className="text-lg font-bold">{fatalError || '房间不存在或已解散'}</h2>
          <MacButton variant="primary" onClick={onExit}>
            <ArrowLeft className="w-4 h-4" /> 返回月映首页
          </MacButton>
        </div>
      </div>
    );
  }

  return (
    <div className={`fixed inset-0 z-[60] flex items-center justify-center bg-black/45 dark:bg-black/75 backdrop-blur-xl ${
      webFullscreen || isFullscreen || isCompactLandscape ? 'p-0' : 'p-0 sm:p-4'
    }`}>
      <div className={`w-full overflow-hidden flex flex-col shadow-2xl ${
        webFullscreen || isFullscreen || isCompactLandscape
          ? 'fixed inset-0 w-screen h-screen max-w-none max-h-none rounded-none border-0 bg-black'
          : 'glass-sheet h-[100dvh] sm:h-[90vh] sm:min-h-[560px] sm:max-h-[960px] max-w-[1400px] rounded-none sm:rounded-3xl border border-[var(--border-hairline)]'
      }`}>
        {/* Top Unified Theater Header (hidden in webFullscreen / fullscreen / compact landscape) */}
        {!webFullscreen && !isFullscreen && !isCompactLandscape && (
        <header className="relative z-40 shrink-0 px-3 py-2 sm:px-5 sm:py-3 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2 bg-[var(--surface-glass)]">
          <div className="flex items-center gap-2 sm:gap-2.5 min-w-0 flex-1">
            <span className="font-bold text-[14px] sm:text-[16px] truncate">{snapshot.media.title}</span>
            <span className="px-2 py-0.5 rounded-full bg-[#2563EB]/12 text-[#2563EB] text-[10px] sm:text-[11px] font-semibold shrink-0">
              {roomState?.episode_name || '播放中'}
            </span>
            <span className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full subtle-chip text-[11px] text-[var(--text-secondary)]">
              <span className={`w-1.5 h-1.5 rounded-full ${connected ? 'bg-emerald-500' : 'bg-amber-400 animate-pulse'}`} />
              {driftText}
              {rttMs !== null ? ` · 网络 ${rttMs}ms` : ''}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 sm:gap-2 shrink-0">
            <MacButton size="sm" onClick={() => { setSidebarOpen(true); setSideTab('members'); }}>
              <Users className="w-3.5 h-3.5 text-emerald-500" />
              {members.length || snapshot.member_count} / {maxMembers}
            </MacButton>

            <MacButton size="sm" onClick={handleCopyRoomId} title="点击复制房间号">
              房号 {roomId}
            </MacButton>

            <MacButton size="sm" variant="primary" onClick={handleCopyShare}>
              {copiedLink ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
              {copiedLink ? '已复制' : isPseudoLocalOrigin ? '复制房号' : '分享链接'}
            </MacButton>

            {isNativePlayerAvailable() && playData && (
              <MacButton size="sm" variant="secondary" onClick={launchNativeRoomPlayer}>
                <Monitor className="w-3.5 h-3.5" />
                原生硬解播放
              </MacButton>
            )}

            {role === 'host' && (
              <MacButton
                size="sm"
                variant={allowMemberControl ? 'secondary' : 'primary'}
                onClick={() => setMemberControl(!allowMemberControl)}
              >
                {allowMemberControl ? <Unlock className="w-3.5 h-3.5" /> : <Lock className="w-3.5 h-3.5" />}
                {allowMemberControl ? '禁用成员控制' : '已禁用成员控制'}
              </MacButton>
            )}

            {role === 'host' && (
              <MacButton size="sm" variant="danger" onClick={() => setConfirmDissolve(true)}>
                <Trash2 className="w-3.5 h-3.5" />
                解散房间
              </MacButton>
            )}

            <button
              type="button"
              onClick={() => setSidebarOpen((v) => !v)}
              className="hidden lg:flex w-8 h-8 rounded-xl subtle-chip subtle-chip-hover items-center justify-center cursor-pointer"
              title={sidebarOpen ? '收起侧栏' : '展开侧栏'}
            >
              {sidebarOpen ? <PanelRightClose className="w-4 h-4" /> : <PanelRightOpen className="w-4 h-4" />}
            </button>

            <button
              type="button"
              onClick={() => {
                flushHistory();
                onExit();
              }}
              className="w-8 h-8 rounded-xl subtle-chip subtle-chip-hover flex items-center justify-center cursor-pointer"
              title="退出房间"
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        </header>
        )}

        {/* Body: Left Video Stage (or Native Room Console) + Right Unified Sidebar */}
        <div className="flex-1 min-h-0 flex flex-col lg:flex-row overflow-hidden">
          {hasNativePlayer ? (
            <div className="relative w-full min-w-0 flex-none lg:flex-1 px-4 py-6 sm:p-8 flex items-center justify-center bg-gradient-to-br from-slate-950 via-slate-900 to-slate-950 text-white overflow-hidden">
              {snapshot.media.poster_path && (
                <img
                  src={snapshot.media.poster_path}
                  alt=""
                  className="absolute inset-0 w-full h-full object-cover opacity-20 blur-2xl scale-110 pointer-events-none"
                />
              )}
              <div className="relative z-10 w-full max-w-md rounded-3xl border border-white/15 bg-white/10 backdrop-blur-2xl shadow-2xl p-5 sm:p-7 flex flex-col items-center text-center gap-4">
                {snapshot.media.poster_path ? (
                  <img
                    src={snapshot.media.poster_path}
                    alt={snapshot.media.title}
                    className="w-24 h-36 sm:w-28 sm:h-40 rounded-2xl object-cover shadow-xl border border-white/15"
                  />
                ) : (
                  <div className="w-20 h-20 rounded-2xl bg-[#2563EB]/25 text-[#60A5FA] flex items-center justify-center">
                    <Monitor className="w-9 h-9" />
                  </div>
                )}

                <div className="space-y-1.5 min-w-0 w-full">
                  <div className="text-lg sm:text-xl font-bold tracking-tight truncate">
                    {snapshot.media.title}
                  </div>
                  <div className="flex flex-wrap items-center justify-center gap-2 text-xs text-white/75">
                    <span className="px-2.5 py-0.5 rounded-full bg-white/15 font-medium">
                      {roomState?.episode_name || '准备就绪'}
                    </span>
                    <span className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-white/10">
                      <span
                        className={`w-1.5 h-1.5 rounded-full ${
                          nativePlayerActive
                            ? 'bg-blue-400'
                            : connected
                            ? 'bg-emerald-400'
                            : 'bg-amber-400 animate-pulse'
                        }`}
                      />
                      {nativePlayerActive
                        ? '硬解播放器同步中'
                        : connected
                        ? `已同步${rttMs !== null ? ` · ${rttMs}ms` : ''}`
                        : '正在连接同步...'}
                    </span>
                  </div>
                </div>

                {!canControl && (
                  <div className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-amber-500/20 border border-amber-400/35 text-[11px] text-amber-200">
                    <Lock className="w-3 h-3" /> 房主已锁定进度控制
                  </div>
                )}

                {nativePlayerActive ? (
                  <div className="w-full space-y-2.5 pt-1">
                    <div className="text-xs text-white/70 leading-relaxed">
                      已自动让出当前网页连接，防止同账号互踢；关闭原生播放器窗口后将自动恢复同步。
                    </div>
                    <button
                      type="button"
                      onClick={() => setNativePlayerActive(false)}
                      className="w-full py-2.5 rounded-2xl bg-white/15 hover:bg-white/25 text-white text-xs font-semibold cursor-pointer transition-colors"
                    >
                      恢复房间连接
                    </button>
                  </div>
                ) : (
                  <div className="w-full space-y-2.5 pt-1">
                    <button
                      type="button"
                      disabled={loadingStream || !playData}
                      onClick={launchNativeRoomPlayer}
                      className="w-full py-3 px-5 rounded-2xl bg-gradient-to-b from-[#3B82F6] to-[#2563EB] hover:brightness-110 disabled:opacity-60 text-white text-sm font-semibold shadow-lg shadow-blue-500/30 flex items-center justify-center gap-2 cursor-pointer transition-all"
                    >
                      {loadingStream ? (
                        <>
                          <Loader2 className="w-4 h-4 animate-spin" /> 正在准备 4K 播放流...
                        </>
                      ) : (
                        <>
                          <Monitor className="w-4 h-4" /> 进入原生硬解同步播放
                        </>
                      )}
                    </button>
                    <div className="text-[11px] text-white/55">
                      客户端使用原生硬解内核直连播放，并实时同步进度、暂停与切集
                    </div>
                  </div>
                )}
              </div>
            </div>
          ) : (
          /* Left Stage (Web Browser Video Player) */
          <div
            ref={stageRef}
            onMouseMove={wakeCursorOnly}
            onMouseLeave={() => {
              if (isPlaying && scrubPct === null && !openMenu && !telemetryOpen) {
                setControlsVisible(false);
              }
            }}
            onDoubleClick={(e) => {
              e.stopPropagation();
              handleToggleFullscreen();
            }}
            onClick={() => {
              if (openMenu || telemetryOpen) {
                setOpenMenu(null);
                setTelemetryOpen(false);
                return;
              }
              if (!controlsVisible && isPlaying) {
                pokeControls();
                return;
              }
              handleUserTogglePlay();
            }}
            className={`relative w-full min-w-0 bg-black flex items-center justify-center select-none overflow-hidden ${
              shouldHideCursor ? 'cursor-none' : 'cursor-default'
            } ${
              isImmersiveLandscape
                ? 'flex-1 h-full'
                : 'aspect-video flex-none lg:aspect-auto lg:flex-1 lg:min-h-[260px]'
            }`}
          >
            {/* Sync Action Toast */}
            <AnimatePresence>
              {syncTip && (
                <motion.div
                  initial={{ opacity: 0, y: -10 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: -10 }}
                  className={`absolute top-3.5 left-1/2 -translate-x-1/2 z-30 px-3.5 py-1.5 rounded-full border border-white/15 text-xs text-white shadow-lg pointer-events-none ${
                    isFullscreen ? 'bg-black/85' : 'bg-black/75 backdrop-blur-xl'
                  }`}
                >
                  {syncTip}
                </motion.div>
              )}
            </AnimatePresence>

            {!canControl && (
              <div
                className={`absolute top-3.5 left-3.5 z-20 px-2.5 py-1 rounded-full border border-amber-400/35 text-[11px] text-amber-200 flex items-center gap-1 pointer-events-none ${
                  isFullscreen ? 'bg-black/80' : 'bg-amber-500/20 backdrop-blur-md'
                }`}
              >
                <Lock className="w-3 h-3" /> 房主已锁定进度控制
              </div>
            )}

            {loadingStream && (
              <div className="absolute inset-0 z-20 flex items-center justify-center bg-black/60 gap-2 text-white pointer-events-none">
                <Loader2 className="w-5 h-5 animate-spin text-blue-400" />
                <span className="text-xs">正在加载 302 蓝光直链...</span>
              </div>
            )}

            {nativePlayerActive && (
              <div
                {...playerUiStopProps}
                className="absolute inset-0 z-30 flex flex-col items-center justify-center gap-3 bg-black/80 px-4 text-center"
                onClick={(e) => e.stopPropagation()}
              >
                <Monitor className="w-9 h-9 text-[#3B82F6]" />
                <div className="text-sm font-semibold text-white">正在原生硬解播放器中同步观看</div>
                <div className="text-xs text-white/65 max-w-sm">
                  已自动让出当前网页房间连接，防止同账号互踢；关闭原生播放器后将自动恢复同步。
                </div>
                <button
                  type="button"
                  onClick={() => setNativePlayerActive(false)}
                  className="mt-1 px-4 py-2 rounded-xl bg-white/15 hover:bg-white/25 text-white text-xs font-medium cursor-pointer"
                >
                  恢复网页同步
                </button>
              </div>
            )}

            {autoplayBlocked && !nativePlayerActive && (
              <div
                {...playerUiStopProps}
                className="absolute inset-x-0 top-0 bottom-20 z-30 flex flex-col items-center justify-center gap-3 bg-black/55 px-4"
                onClick={(e) => e.stopPropagation()}
              >
                <button
                  type="button"
                  onClick={() => {
                    const v = videoRef.current;
                    if (!v) return;
                    const st = latestRoomStateRef.current;
                    if (st) {
                      const expected = computeExpectedPosRef.current(st);
                      try {
                        if (v.readyState >= 1 && Math.abs(expected - v.currentTime) >= 0.35) {
                          v.currentTime = Math.max(0, expected);
                        }
                      } catch {}
                    }
                    v.play()
                      .then(() => {
                        setAutoplayBlocked(false);
                        setIsPlaying(true);
                      })
                      .catch((err: unknown) => {
                        const name = err instanceof Error ? err.name : '';
                        if (name === 'NotAllowedError') {
                          v.muted = true;
                          setMuted(true);
                          v.play()
                            .then(() => {
                              setAutoplayBlocked(false);
                              setIsPlaying(true);
                              onNotify('浏览器限制带声音自动播放，已静音同步，可点击左下角开启声音');
                            })
                            .catch(() => {
                              setAutoplayBlocked(false);
                              onNotify('无法直接播放当前视频流，请尝试左下角切换 1080P/720P 画质', 'error');
                            });
                          return;
                        }
                        setAutoplayBlocked(false);
                        onNotify('当前浏览器无法解码该视频流，请尝试左下角切换 1080P/720P 画质', 'error');
                      });
                  }}
                  className="px-5 py-3 rounded-2xl bg-[#2563EB] hover:bg-[#1D4ED8] text-white text-sm font-semibold flex items-center gap-2 shadow-2xl cursor-pointer"
                >
                  <Play className="w-4 h-4 fill-current" /> 点击同步播放
                </button>
                {(() => {
                  const safeTc = (playData?.transcodes || []).find(
                    (t) => !t.resolution.toLowerCase().includes('4k') && (t.height || 0) <= 1080
                  );
                  if (!safeTc || selectedRes === safeTc.resolution) return null;
                  return (
                    <button
                      type="button"
                      onClick={() => {
                        handleSelectQuality(safeTc.resolution, true);
                        setAutoplayBlocked(false);
                      }}
                      className="px-4 py-2 rounded-xl bg-white/15 hover:bg-white/25 text-white text-xs font-medium cursor-pointer"
                    >
                      切换为 {safeTc.label || safeTc.resolution} 流畅播放
                    </button>
                  );
                })()}
              </div>
            )}

            {/* Pure <video> WITHOUT native controls & WITHOUT echo-causing onSeeked/onPlay listeners */}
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
              style={isFullscreen ? { transform: 'translateZ(0)' } : undefined}
              onLoadedMetadata={(e) => {
                const v = e.currentTarget;
                if (Number.isFinite(v.duration)) setDuration(v.duration);
                if (v.videoWidth > 0 && v.videoHeight > 0) setVideoDim({ w: v.videoWidth, h: v.videoHeight });
              }}
              onTimeUpdate={(e) => {
                const v = e.currentTarget;
                if (scrubPctRef.current === null) setCurrentTime(v.currentTime);
                if (Number.isFinite(v.duration)) setDuration(v.duration);
                if (v.buffered.length > 0) setBufferedEnd(v.buffered.end(v.buffered.length - 1));
                setBufferedAhead(bufferedAheadSec(v));
              }}
              onPlay={() => {
                setIsPlaying(true);
                pokeControls();
              }}
              onPause={() => {
                setIsPlaying(false);
                setControlsVisible(true);
              }}
              className={`mooncast-video w-full h-full ${
                fitMode === 'cover' ? 'object-cover' : fitMode === 'fill' ? 'object-fill' : 'object-contain'
              }`}
            />
            <SubtitleOverlay
              videoRef={videoRef}
              rawVtt={activeSubRawVtt}
              offsetSec={subOffsetSec}
              controlsVisible={showBottomControls}
              isMobilePortrait={isMobilePortrait}
              isCompactLandscape={isCompactLandscape}
              fontScale={subStyle.fontScale}
              bottomPct={subStyle.bottomPct}
            />

            {/* COMPACT LANDSCAPE TOP BAR (Exit + Title + Telemetry Pill) */}
            <AnimatePresence>
              {isCompactLandscape && !isSubtitlePanelOpen && (controlsVisible || !isPlaying || telemetryOpen || scrubPct !== null) && (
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
                          flushHistory();
                          onExit();
                        }
                      }}
                      className="w-7 h-7 rounded-full bg-black/50 border border-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                      title="退出"
                    >
                      <ArrowLeft className="w-3.5 h-3.5" />
                    </button>
                    <span className="text-[12px] font-semibold truncate min-w-0">
                      {snapshot.media.title}
                      {roomState?.episode_name ? ` · ${roomState.episode_name}` : ''}
                    </span>
                  </div>

                  {playData && (
                    <div className="relative flex flex-col items-end shrink-0">
                      <button
                        type="button"
                        onClick={() =>
                          setTelemetryOpen((o) => {
                            const next = !o;
                            if (next) setOpenMenu(null);
                            return next;
                          })
                        }
                        className={`px-2.5 py-1 rounded-full border border-white/15 text-[10px] font-mono text-white/90 inline-flex items-center gap-1.5 shadow-lg cursor-pointer ${
                          isFullscreen ? 'bg-black/80 hover:bg-black/90' : 'bg-black/60 hover:bg-black/75 backdrop-blur-xl'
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
                              isFullscreen ? 'bg-black/90' : 'bg-black/82 backdrop-blur-2xl'
                            }`}
                          >
                            <div className="flex items-center justify-between text-white/50 pb-1 border-b border-white/10">
                              <span className="inline-flex items-center gap-1">
                                <Activity className="w-3 h-3 text-[#0A84FF]" /> 实时流遥测
                              </span>
                              <span>{(activeStream?.format || playData.container || '').toUpperCase()}</span>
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
                              <span>{playbackRate}x · {activeSubKey ? '开' : '关'}</span>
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
                  )}
                </motion.div>
              )}
            </AnimatePresence>

            {/* TOP-RIGHT HUD: Desktop & Mobile Portrait (Resolution + 4K Badge + Live Bitrate + Format + Expandable Telemetry) */}
            <AnimatePresence>
              {!isCompactLandscape && !isSubtitlePanelOpen && (controlsVisible || !isPlaying || telemetryOpen || scrubPct !== null) && playData && (
                <motion.div
                  initial={{ opacity: 0, y: -6, scale: 0.96 }}
                  animate={{ opacity: 1, y: 0, scale: 1 }}
                  exit={{ opacity: 0, y: -6, scale: 0.96 }}
                  transition={{ type: 'spring', stiffness: 420, damping: 32 }}
                  {...playerUiStopProps}
                  className={`absolute z-20 flex flex-col items-end ${
                    isMobilePortrait ? 'top-2 right-2 gap-1.5' : 'top-3.5 right-3.5 gap-2'
                  }`}
                  onClick={(e) => e.stopPropagation()}
                >
                  <button
                    type="button"
                    onClick={() =>
                      setTelemetryOpen((o) => {
                        const next = !o;
                        if (next) setOpenMenu(null);
                        return next;
                      })
                    }
                    className={`rounded-full border border-white/15 font-mono text-white/90 inline-flex items-center shadow-lg cursor-pointer transition-colors ${
                      isFullscreen ? 'bg-black/80 hover:bg-black/90' : 'bg-black/60 hover:bg-black/75 backdrop-blur-xl'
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
                    {(activeStream?.format || playData.container) && (
                      <>
                        <span className="text-white/40 hidden sm:inline">|</span>
                        <span className="text-white/60 uppercase hidden sm:inline">
                          {activeStream?.format || playData.container}
                        </span>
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
                          isFullscreen ? 'bg-black/88' : 'bg-black/75 backdrop-blur-2xl'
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
                          <span>{(activeStream?.format || playData.container || '').toUpperCase()}</span>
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
                          <span>{playbackRate}x · {activeSubKey ? '开' : '关'}</span>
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

            {/* IN-PLAYER Floating Popovers & Landscape / Subtitle Right Drawer (Quality / Rate / Episodes / Subtitles) */}
            <AnimatePresence>
              {openMenu && (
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
                            isFullscreen ? 'bg-black/92' : 'bg-black/88 backdrop-blur-2xl'
                          }`
                        : `absolute top-0 bottom-0 right-0 z-30 w-[320px] max-w-[82vw] border-l border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                            isFullscreen ? 'bg-black/92' : 'bg-black/88 backdrop-blur-2xl'
                          }`
                      : isMobilePortrait && isSubtitlePanelOpen
                      ? `fixed inset-x-2.5 bottom-2.5 z-50 max-h-[60dvh] rounded-2xl border border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                          isFullscreen ? 'bg-black/94' : 'bg-black/92 backdrop-blur-2xl'
                        }`
                      : isMobilePortrait
                      ? `absolute bottom-12 right-2 z-30 max-h-[calc(100%-3.5rem)] max-w-[calc(100%-1rem)] rounded-2xl border border-white/15 text-white shadow-2xl flex flex-col overflow-hidden ${
                          isFullscreen ? 'bg-black/90' : 'bg-black/85 backdrop-blur-2xl'
                        }`
                      : `absolute bottom-24 right-4 z-30 rounded-2xl border border-white/15 text-white shadow-2xl overflow-hidden ${
                          isFullscreen ? 'bg-black/90' : 'bg-black/82 backdrop-blur-2xl'
                        }`
                  }
                >
                  {openMenu === 'quality' && playData && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col p-2.5 space-y-1' : 'w-56 p-2 space-y-1 overflow-y-auto overscroll-contain'}>
                      <div className="px-2.5 py-1 flex items-center justify-between text-[11px] text-white/50 font-medium shrink-0">
                        <span>画质清晰度</span>
                        <div className="flex items-center gap-2">
                          <span className="text-[10px] text-sky-300">{localQualityOverride ? '仅本地' : '随房间'}</span>
                          {isDrawerPopover && (
                            <button type="button" onClick={() => setOpenMenu(null)} className="text-white/60 hover:text-white cursor-pointer">
                              <X className="w-3.5 h-3.5" />
                            </button>
                          )}
                        </div>
                      </div>
                      <div className={isDrawerPopover ? 'flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1' : 'space-y-1'}>
                      {(playData.transcodes || []).map((t) => {
                        const active = selectedRes === t.resolution;
                        return (
                          <button
                            key={t.resolution}
                            type="button"
                            onClick={() => handleSelectQuality(t.resolution, role !== 'host' && !allowMemberControl)}
                            className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 transition-colors cursor-pointer ${
                              active ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                            }`}
                          >
                            <span>{t.label || t.resolution}</span>
                            <span className="text-[10px] opacity-75 font-mono uppercase">
                              {t.width > 0 ? `${t.width}p` : t.format}
                            </span>
                          </button>
                        );
                      })}
                      {playData.original && (
                        <button
                          type="button"
                          onClick={() => handleSelectQuality('original', role !== 'host' && !allowMemberControl)}
                          className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 transition-colors cursor-pointer ${
                            selectedRes === 'original' ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                          }`}
                        >
                          <span>原画直链</span>
                          <span className="text-[10px] opacity-75 font-mono uppercase">RAW</span>
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => {
                          const next = !localQualityOverride;
                          setLocalQualityOverride(next);
                          if (!next && roomState?.preferred_resolution) setSelectedRes(roomState.preferred_resolution);
                          setOpenMenu(null);
                        }}
                        className="w-full px-3 py-1.5 rounded-xl text-left text-[11px] text-[#60A5FA] hover:bg-white/10 border-t border-white/10 mt-1 cursor-pointer"
                      >
                        {localQualityOverride ? '恢复跟随房间画质' : '仅本地独立切换画质'}
                      </button>
                      </div>
                    </div>
                  )}

                  {openMenu === 'episodes' && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col' : 'w-72 sm:w-80 max-h-72 flex flex-col'}>
                      <div className="px-3.5 py-2 border-b border-white/10 flex items-center justify-between text-[11px] text-white/60 shrink-0">
                        <span>房间选集（共 {snapshot.episodes.length} 集）</span>
                        {isDrawerPopover ? (
                          <button type="button" onClick={() => setOpenMenu(null)} className="text-white/60 hover:text-white cursor-pointer">
                            <X className="w-3.5 h-3.5" />
                          </button>
                        ) : (
                          <span className="text-white/40">{canControl ? '点击同步切集' : '仅房主可切集'}</span>
                        )}
                      </div>
                      {isDrawerPopover ? (
                        (() => {
                          const start = safeDrawerEpPage * drawerEpPageSize;
                          const end = Math.min(snapshot.episodes.length, start + drawerEpPageSize);
                          const pageEps = snapshot.episodes.slice(start, end);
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
                                      const pEnd = Math.min(snapshot.episodes.length, (pageIdx + 1) * drawerEpPageSize);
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
                                      const isCurrent = ep.id === (roomState?.episode_id || snapshot.state.episode_id);
                                      const shortNum = ep.episode_num > 0 ? String(ep.episode_num) : String(globalIdx + 1);
                                      return (
                                        <button
                                          key={ep.id}
                                          type="button"
                                          onClick={() => {
                                            handleSwitchEpisode(ep);
                                            setOpenMenu(null);
                                          }}
                                          title={ep.episode_num > 0 ? `第${ep.episode_num}集` : ep.file_name}
                                          className={`h-9 rounded-xl text-[12px] font-semibold relative flex items-center justify-center transition-colors cursor-pointer ${
                                            isCurrent
                                              ? 'bg-[#0A84FF] text-white shadow-sm'
                                              : 'bg-white/10 hover:bg-white/20 text-white/90'
                                          }`}
                                        >
                                          <span className="truncate px-1">{shortNum}</span>
                                        </button>
                                      );
                                    })}
                                  </div>
                                ) : (
                                  <div className="space-y-1.5">
                                    {pageEps.map((ep) => {
                                      const isCurrent = ep.id === (roomState?.episode_id || snapshot.state.episode_id);
                                      return (
                                        <button
                                          key={ep.id}
                                          type="button"
                                          onClick={() => {
                                            handleSwitchEpisode(ep);
                                            setOpenMenu(null);
                                          }}
                                          className={`w-full px-2.5 py-1.5 rounded-xl text-left text-[11.5px] flex items-center justify-between gap-1.5 transition-colors cursor-pointer ${
                                            isCurrent
                                              ? 'bg-[#0A84FF] text-white font-semibold'
                                              : 'bg-white/10 hover:bg-white/20 text-white/90'
                                          }`}
                                        >
                                          <span className="truncate">{ep.episode_num > 0 ? `第${ep.episode_num}集` : ep.file_name}</span>
                                          {isCurrent && <span className="text-[10px] shrink-0">播放中</span>}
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
                        <div className="p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1">
                          {snapshot.episodes.map((ep) => {
                            const isCurrent = ep.id === (roomState?.episode_id || snapshot.state.episode_id);
                            return (
                              <button
                                key={ep.id}
                                type="button"
                                onClick={() => {
                                  handleSwitchEpisode(ep);
                                  setOpenMenu(null);
                                }}
                                className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 transition-colors cursor-pointer ${
                                  isCurrent ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                                }`}
                              >
                                <span className="truncate">{ep.episode_num > 0 ? `第${ep.episode_num}集` : ep.file_name}</span>
                                {isCurrent && <span className="text-[10px] shrink-0">播放中</span>}
                              </button>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  )}

                  {openMenu === 'rate' && (
                    <div className={isDrawerPopover ? 'w-full flex-1 min-h-0 flex flex-col p-2.5 space-y-0.5' : 'w-36 p-2 space-y-0.5 overflow-y-auto overscroll-contain'}>
                      <div className="px-2.5 py-1 text-[11px] text-white/50 font-medium flex items-center justify-between shrink-0">
                        <span>房间倍速</span>
                        {isDrawerPopover && (
                          <button type="button" onClick={() => setOpenMenu(null)} className="text-white/60 hover:text-white cursor-pointer">
                            <X className="w-3.5 h-3.5" />
                          </button>
                        )}
                      </div>
                      <div className={isDrawerPopover ? 'flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-0.5' : 'space-y-0.5'}>
                      {RATES.map((r) => (
                        <button
                          key={r}
                          type="button"
                          onClick={() => handleUserRate(r)}
                          className={`w-full px-3 py-1.5 rounded-xl text-left text-[12px] flex items-center justify-between cursor-pointer ${
                            playbackRate === r ? 'bg-[#0A84FF] text-white font-semibold' : 'hover:bg-white/10 text-white/85'
                          }`}
                        >
                          <span>{r}x</span>
                          {playbackRate === r && <Check className="w-3.5 h-3.5" />}
                        </button>
                      ))}
                      </div>
                    </div>
                  )}

                  {openMenu === 'sub' && (
                    <div className="w-full flex-1 min-h-0 flex flex-col">
                      <div className="px-3 py-2 border-b border-white/10 shrink-0 space-y-1.5">
                        <div className="flex items-center justify-between text-[11px] text-white/60 gap-2">
                          <span className="font-medium text-white/85 truncate">多轨道字幕</span>
                          <div className="flex items-center gap-2 shrink-0">
                            <span className="text-white/40">{canControl ? '全员同步' : '跟随房间'}</span>
                            <button
                              type="button"
                              onClick={() => setOpenMenu(null)}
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
                            onClick={() => setSubMenuTab('tracks')}
                            className={`flex-1 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer ${
                              subMenuTab === 'tracks'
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
                              subMenuTab === 'online'
                                ? 'bg-[#0A84FF] text-white shadow-sm'
                                : 'text-white/70 hover:text-white'
                            }`}
                          >
                            在线搜
                          </button>
                          <button
                            type="button"
                            onClick={() => setSubMenuTab('adjust')}
                            className={`flex-1 py-1 rounded-md text-[11px] font-medium transition-colors cursor-pointer ${
                              subMenuTab === 'adjust'
                                ? 'bg-[#0A84FF] text-white shadow-sm'
                                : 'text-white/70 hover:text-white'
                            }`}
                          >
                            调整
                          </button>
                        </div>
                      </div>

                      {activeSubTrackLabel && (
                        <div className="px-3 py-1.5 border-b border-white/10 bg-emerald-500/12 flex items-center gap-1.5 text-[11px] text-emerald-300 shrink-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 shrink-0" />
                          <span className="truncate" title={activeSubTrackLabel}>
                            已启用：{activeSubTrackLabel}
                          </span>
                        </div>
                      )}

                      {subMenuTab !== 'adjust' && hasRoomSubActive && activeSubRawVtt && Math.abs(subOffsetSec) >= 0.05 && (
                        <div className="px-3 py-1 border-b border-white/10 bg-white/[0.04] flex items-center justify-between gap-2 text-[10.5px] shrink-0">
                          <span className="text-white/65">
                            时间轴偏移 <span className="font-mono text-[#60A5FA]">{formatOffsetLabel(subOffsetSec)}</span>
                          </span>
                          <button
                            type="button"
                            onClick={() => setSubMenuTab('adjust')}
                            className="text-[#60A5FA] hover:underline cursor-pointer shrink-0"
                          >
                            调整
                          </button>
                        </div>
                      )}

                      {subMenuTab === 'adjust' ? (
                        <SubtitleStyleAdjustPane
                          offsetSec={subOffsetSec}
                          onAdjustOffset={adjustSubOffset}
                          stylePrefs={subStyle}
                          onStyleChange={updateSubStyle}
                        />
                      ) : subMenuTab === 'online' ? (
                        <OnlineSubtitleSearchPane
                          query={onlineQuery}
                          onQueryChange={setOnlineQuery}
                          titleHint={roomTitleHint}
                          fileNameHint={roomFileNameHint}
                          searching={onlineSearching}
                          searchedOnce={onlineSearchedOnce}
                          errorMsg={onlineSearchErr}
                          items={onlineResults}
                          adoptingUrl={adoptingUrl}
                          activeSubLabel={activeLocalOnlineSub?.label}
                          isDrawer={isDrawerPopover}
                          page={onlinePage}
                          onPageChange={setOnlinePage}
                          onSearch={(kw) => void runOnlineSubtitleSearch(kw)}
                          onAdopt={(cand) => void handleAdoptOnlineSub(cand)}
                        />
                      ) : (
                        <div className="p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1">
                          <button
                            type="button"
                            onClick={() => handleSelectSubtitle('')}
                            className={`w-full px-3 py-1.5 rounded-xl text-left text-[12px] flex items-center justify-between cursor-pointer ${
                              !hasRoomSubActive
                                ? 'bg-white/15 text-white font-semibold'
                                : 'hover:bg-white/10 text-white/75'
                            }`}
                          >
                            <span>关闭字幕</span>
                            {!hasRoomSubActive && <Check className="w-3.5 h-3.5" />}
                          </button>

                          {!hasCloudSubs && cachedSubRecs.length > 0 && (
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

                          {cloudSubs.length === 0 && localOnlineSubs.length === 0 ? (
                            <div className="px-2.5 py-3 rounded-xl bg-white/[0.04] border border-white/10 space-y-2.5">
                              <p className="text-[11px] text-white/60 leading-relaxed">
                                当前夸克目录未检测到外挂字幕文件，可点击下方直接在线搜索匹配字幕。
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
                            <>
                              {cloudSubs.map((s) => {
                                const active = !activeLocalOnlineSub && activeSubKey === `cloud:${s.fid}`;
                                return (
                                  <button
                                    key={s.fid}
                                    type="button"
                                    onClick={() => handleSelectSubtitle(`cloud:${s.fid}`)}
                                    className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 cursor-pointer ${
                                      active
                                        ? 'bg-[#0A84FF] text-white font-semibold'
                                        : 'hover:bg-white/10 text-white/85'
                                    }`}
                                  >
                                    <span className="truncate">{s.file_name}</span>
                                    <span className="text-[10px] opacity-70 shrink-0">夸克</span>
                                  </button>
                                );
                              })}
                              {localOnlineSubs.map((ls) => {
                                const active = activeLocalOnlineSub?.id === ls.id;
                                return (
                                  <button
                                    key={ls.id}
                                    type="button"
                                    onClick={() => {
                                      setActiveLocalOnlineSub(ls);
                                      setSubOffsetSec(ls.defaultOffsetSec || 0);
                                      setActiveCachedSubId(ls.cachedId);
                                      setOpenMenu(null);
                                    }}
                                    className={`w-full px-3 py-2 rounded-xl text-left text-[12px] flex items-center justify-between gap-2 cursor-pointer ${
                                      active
                                        ? 'bg-[#0A84FF] text-white font-semibold'
                                        : 'hover:bg-white/10 text-white/85'
                                    }`}
                                  >
                                    <span className="truncate">{ls.label}</span>
                                    <span className="text-[10px] opacity-70 shrink-0">在线</span>
                                  </button>
                                );
                              })}
                            </>
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </motion.div>
              )}
            </AnimatePresence>

            {/* Dual-Layout Bottom Control Bar: Mobile Portrait Slim Bar vs Compact Landscape / Desktop Floating Dock */}
            <AnimatePresence>
              {showBottomControls && isMobilePortrait && (
                <motion.div
                  initial={{ opacity: 0, y: 8 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: 8 }}
                  transition={{ duration: 0.16 }}
                  {...playerUiStopProps}
                  onMouseMove={pokeControls}
                  onClick={(e) => e.stopPropagation()}
                  className="absolute inset-x-0 bottom-0 z-20 px-2.5 pt-2 pb-1.5 bg-gradient-to-t from-black/85 via-black/45 to-transparent text-white space-y-0.5"
                >
                  {/* Slim 60fps Draggable Progress Bar */}
                  <div
                    ref={progressBarRef}
                    onPointerDown={onBarPointerDown}
                    onPointerMove={onBarPointerMove}
                    onPointerUp={onBarPointerUp}
                    className="relative h-3.5 flex items-center cursor-pointer group touch-none select-none"
                  >
                    <div className="w-full h-1 rounded-full bg-white/25 overflow-hidden relative">
                      <div className="absolute inset-y-0 left-0 bg-white/35" style={{ width: `${bufferedPct}%` }} />
                      <div className="absolute inset-y-0 left-0 bg-[#0A84FF]" style={{ width: `${progressPct}%` }} />
                    </div>
                    <div
                      className={`absolute top-1/2 -translate-y-1/2 -translate-x-1/2 w-3 h-3 rounded-full bg-white shadow-md pointer-events-none transition-transform ${
                        scrubPct !== null ? 'scale-125 ring-4 ring-[#0A84FF]/40' : ''
                      }`}
                      style={{ left: `${progressPct}%` }}
                    />
                  </div>

                  {/* Ultra-slim single-row controls (Play + Time + Quality + Rate + Fullscreen) */}
                  <div className="flex items-center justify-between gap-1.5 flex-nowrap">
                    <div className="flex items-center gap-1.5 min-w-0">
                      <button
                        type="button"
                        onClick={handleUserTogglePlay}
                        className="w-7 h-7 rounded-full bg-white/15 hover:bg-white/25 flex items-center justify-center shrink-0 cursor-pointer"
                      >
                        {isPlaying ? <Pause className="w-3.5 h-3.5 fill-white" /> : <Play className="w-3.5 h-3.5 fill-white ml-0.5" />}
                      </button>
                      <span className="text-[10px] font-mono text-white/85 whitespace-nowrap tabular-nums">
                        {formatClock(displayTime)} <span className="text-white/40">/</span> {formatClock(duration)}
                      </span>
                    </div>

                    <div className="flex items-center gap-1 shrink-0">
                      {playData && (playData.transcodes?.length || 0) > 0 && (
                        <button
                          type="button"
                          onClick={() => toggleMenu('quality')}
                          className={`px-2 py-0.5 rounded-md text-[10px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                            openMenu === 'quality' ? 'bg-[#0A84FF] text-white' : 'bg-white/15 text-white'
                          }`}
                        >
                          {activeQualityLabel}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => toggleMenu('rate')}
                        className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                          openMenu === 'rate' ? 'bg-[#0A84FF] text-white' : 'bg-white/15 text-white'
                        }`}
                      >
                        {playbackRate}x
                      </button>
                      <button
                        type="button"
                        onClick={() => toggleMenu('sub')}
                        className={`relative px-1.5 py-0.5 rounded-md text-[10px] font-medium inline-flex items-center gap-0.5 whitespace-nowrap cursor-pointer transition-colors ${
                          hasRoomSubActive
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
                        onClick={handleToggleFullscreen}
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
                  onMouseMove={pokeControls}
                  onClick={(e) => e.stopPropagation()}
                  className={
                    isCompactLandscape
                      ? `absolute bottom-2 left-2.5 right-2.5 z-20 rounded-2xl border border-white/14 px-3 py-1.5 text-white shadow-2xl space-y-1 ${
                          isFullscreen ? 'bg-black/85' : 'bg-black/72 backdrop-blur-2xl'
                        }`
                      : `absolute bottom-3 left-3 right-3 z-20 rounded-2xl border border-white/14 px-3.5 py-2.5 text-white shadow-2xl space-y-2 ${
                          isFullscreen ? 'bg-black/82' : 'bg-black/68 backdrop-blur-2xl'
                        }`
                  }
                >
                  {/* 60fps Draggable Progress Bar */}
                  <div
                    ref={progressBarRef}
                    onPointerDown={onBarPointerDown}
                    onPointerMove={onBarPointerMove}
                    onPointerUp={onBarPointerUp}
                    onMouseMove={(e) => {
                      if (scrubPct !== null || !duration) return;
                      const pct = calcPct(e.clientX);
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
                      <div className="absolute inset-y-0 left-0 bg-[#0A84FF]" style={{ width: `${progressPct}%` }} />
                    </div>
                    <div
                      className={`absolute top-1/2 -translate-y-1/2 -translate-x-1/2 w-3.5 h-3.5 rounded-full bg-white shadow-md pointer-events-none transition-transform ${
                        scrubPct !== null ? 'scale-125 ring-4 ring-[#0A84FF]/40' : 'group-hover:scale-110'
                      }`}
                      style={{ left: `${progressPct}%` }}
                    />
                    {hoverTime && duration > 0 && (
                      <div
                        className="absolute -top-7 -translate-x-1/2 px-2 py-0.5 rounded bg-black/85 text-[10px] font-mono text-white pointer-events-none"
                        style={{ left: `${hoverTime.pct}%` }}
                      >
                        {formatClock(hoverTime.sec)}
                      </div>
                    )}
                  </div>

                  {/* Control Buttons Row */}
                  {isCompactLandscape ? (
                    <div className="flex items-center justify-between gap-1.5 flex-nowrap text-[11px]">
                      <div className="flex items-center gap-1.5 min-w-0 shrink-0">
                        <button
                          type="button"
                          onClick={handleUserTogglePlay}
                          className="w-7 h-7 rounded-full bg-white/12 hover:bg-white/22 flex items-center justify-center shrink-0 cursor-pointer"
                        >
                          {isPlaying ? <Pause className="w-3.5 h-3.5 fill-white" /> : <Play className="w-3.5 h-3.5 fill-white ml-0.5" />}
                        </button>
                        {hasPrevEp && (
                          <button
                            type="button"
                            onClick={() => handleSwitchEpisode(snapshot.episodes[currentEpIdx - 1])}
                            title="上一集"
                            className="w-6 h-6 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                          >
                            <SkipBack className="w-3.5 h-3.5" />
                          </button>
                        )}
                        {hasNextEp && (
                          <button
                            type="button"
                            onClick={() => handleSwitchEpisode(snapshot.episodes[currentEpIdx + 1])}
                            title="下一集"
                            className="w-6 h-6 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                          >
                            <SkipForward className="w-3.5 h-3.5" />
                          </button>
                        )}
                        <span className="font-mono text-[10px] text-white/80 whitespace-nowrap tabular-nums">
                          {formatClock(displayTime)} <span className="text-white/40">/</span> {formatClock(duration)}
                        </span>
                      </div>

                      <div className="flex items-center gap-1 flex-nowrap shrink-0">
                        {playData && (playData.transcodes?.length || 0) > 0 && (
                          <button
                            type="button"
                            onClick={() => toggleMenu('quality')}
                            className={`px-2 py-0.5 rounded-lg text-[11px] font-medium whitespace-nowrap cursor-pointer transition-colors ${
                              openMenu === 'quality' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                            }`}
                          >
                            {activeQualityLabel}
                          </button>
                        )}
                        {snapshot.episodes.length > 0 && (
                          <button
                            type="button"
                            onClick={() => toggleMenu('episodes')}
                            className={`px-2 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap cursor-pointer transition-colors ${
                              openMenu === 'episodes' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                            }`}
                          >
                            <ListVideo className="w-3 h-3" />
                            选集{snapshot.episodes.length > 1 ? `(${snapshot.episodes.length})` : ''}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => toggleMenu('rate')}
                          className={`px-1.5 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-0.5 whitespace-nowrap cursor-pointer transition-colors ${
                            openMenu === 'rate' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          {playbackRate}x
                        </button>
                        <button
                          type="button"
                          onClick={() => toggleMenu('sub')}
                          className={`relative px-2 py-0.5 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap cursor-pointer transition-colors ${
                            hasRoomSubActive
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
                              handleToggleFullscreen();
                            }
                          }}
                          title={isFullscreen || webFullscreen ? '退出全屏' : '全屏'}
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center shrink-0 cursor-pointer"
                        >
                          {isFullscreen || webFullscreen ? <Minimize className="w-3.5 h-3.5" /> : <Maximize className="w-3.5 h-3.5" />}
                        </button>
                      </div>
                    </div>
                  ) : (
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={handleUserTogglePlay}
                        className="w-8 h-8 rounded-full bg-white/12 hover:bg-white/22 flex items-center justify-center cursor-pointer"
                      >
                        {isPlaying ? <Pause className="w-4 h-4 fill-white" /> : <Play className="w-4 h-4 fill-white ml-0.5" />}
                      </button>

                      {hasPrevEp && (
                        <button
                          type="button"
                          onClick={() => handleSwitchEpisode(snapshot.episodes[currentEpIdx - 1])}
                          title="上一集"
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                        >
                          <SkipBack className="w-3.5 h-3.5" />
                        </button>
                      )}
                      {hasNextEp && (
                        <button
                          type="button"
                          onClick={() => handleSwitchEpisode(snapshot.episodes[currentEpIdx + 1])}
                          title="下一集"
                          className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                        >
                          <SkipForward className="w-3.5 h-3.5" />
                        </button>
                      )}

                      <span className="font-mono text-[11px] text-white/80 ml-0.5 tabular-nums">
                        {formatClock(displayTime)} <span className="text-white/40">/</span> {formatClock(duration)}
                      </span>
                    </div>

                    <div className="flex items-center gap-1.5 flex-wrap">
                      {/* Independent Local Volume */}
                      <button
                        type="button"
                        onClick={() => setMuted((m) => !m)}
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                        title="本地独立音量（不同步）"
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

                      {/* In-player Quality Button */}
                      {playData && (playData.transcodes?.length || 0) > 0 && (
                        <button
                          type="button"
                          onClick={() => toggleMenu('quality')}
                          className={`px-2.5 py-1 rounded-lg text-[11px] font-medium cursor-pointer transition-colors ${
                            openMenu === 'quality' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          {activeQualityLabel}
                        </button>
                      )}

                      {/* In-player Episodes Button */}
                      {snapshot.episodes.length > 0 && (
                        <button
                          type="button"
                          onClick={() => toggleMenu('episodes')}
                          className={`px-2.5 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                            openMenu === 'episodes' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                          }`}
                        >
                          <ListVideo className="w-3.5 h-3.5" />
                          选集{snapshot.episodes.length > 1 ? `(${snapshot.episodes.length})` : ''}
                        </button>
                      )}

                      {/* In-player Speed Button */}
                      <button
                        type="button"
                        onClick={() => toggleMenu('rate')}
                        className={`px-2 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                          openMenu === 'rate' ? 'bg-[#0A84FF] text-white' : 'bg-white/10 hover:bg-white/20 text-white'
                        }`}
                      >
                        <Gauge className="w-3 h-3" />
                        {playbackRate}x
                      </button>

                      {/* In-player Subtitle Button */}
                      <button
                        type="button"
                        onClick={() => toggleMenu('sub')}
                        className={`relative px-2 py-1 rounded-lg text-[11px] font-medium inline-flex items-center gap-1 cursor-pointer transition-colors ${
                          hasRoomSubActive
                            ? 'bg-[#0A84FF] text-white'
                            : 'bg-white/10 hover:bg-white/20 text-white'
                        }`}
                      >
                        <Subtitles className="w-3.5 h-3.5" />
                        字幕{cloudSubs.length > 0 ? `(${cloudSubs.length})` : ''}
                        {showSubBlueDot && (
                          <span className="absolute -top-0.5 -right-0.5 w-2 h-2 rounded-full bg-[#38BDF8] ring-2 ring-black/60 pointer-events-none" />
                        )}
                      </button>

                      {/* Aspect Fit */}
                      <button
                        type="button"
                        onClick={() => {
                          const modes: Array<'contain' | 'cover' | 'fill'> = ['contain', 'cover', 'fill'];
                          const next = modes[(modes.indexOf(fitMode) + 1) % modes.length];
                          setFitMode(next);
                          setSyncTip(next === 'contain' ? '适应画面' : next === 'cover' ? '铺满裁切' : '拉伸填满');
                        }}
                        className="px-2 py-1 rounded-lg bg-white/10 hover:bg-white/20 text-[11px] cursor-pointer hidden sm:inline-flex"
                      >
                        {fitMode === 'contain' ? '适应' : fitMode === 'cover' ? '铺满' : '拉伸'}
                      </button>

                      {/* PiP */}
                      <button
                        type="button"
                        onClick={handleTogglePiP}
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
                        onClick={handleToggleFullscreen}
                        title={isFullscreen ? '退出电脑全屏 (F)' : '电脑全屏 (F)'}
                        className="w-7 h-7 rounded-full hover:bg-white/15 flex items-center justify-center cursor-pointer"
                      >
                        {isFullscreen ? <Minimize className="w-4 h-4" /> : <Maximize className="w-4 h-4" />}
                      </button>
                    </div>
                  </div>
                  )}
                </motion.div>
              )}
            </AnimatePresence>
          </div>
          )}

          {/* Right Unified Sidebar (选集 / 成员 / 控台) */}
          {sidebarOpen && !isImmersiveLandscape && (
            <aside className="w-full lg:w-[320px] flex-1 lg:flex-none min-h-0 shrink-0 border-t lg:border-t-0 lg:border-l border-[var(--border-hairline)] bg-[var(--surface-glass)] flex flex-col overflow-hidden">
              <div className="p-3 border-b border-[var(--border-hairline)]">
                <MacSegmented
                  layoutId="room-side-tab"
                  fullWidth
                  value={sideTab}
                  onChange={(v) => setSideTab(v)}
                  options={[
                    { id: 'episodes', label: `选集 (${snapshot.episodes.length})` },
                    { id: 'members', label: `成员 (${members.length || snapshot.member_count}/${maxMembers})` },
                    { id: 'controls', label: '房间控台' },
                  ]}
                />
              </div>

              <div className="flex-1 min-h-0 overflow-y-auto p-3 space-y-2">
                {sideTab === 'episodes' && (
                  <div className="space-y-1.5">
                    {snapshot.episodes.map((ep) => {
                      const active = roomState?.episode_id === ep.id;
                      return (
                        <button
                          key={ep.id}
                          type="button"
                          onClick={() => handleSwitchEpisode(ep)}
                          className={`w-full text-left px-3 py-2.5 rounded-2xl text-xs transition cursor-pointer flex items-center justify-between gap-2 ${
                            active
                              ? 'bg-[#2563EB] text-white font-semibold shadow-sm'
                              : 'subtle-chip subtle-chip-hover'
                          }`}
                        >
                          <span className="truncate">{ep.title || ep.file_name}</span>
                          {active && <ListVideo className="w-3.5 h-3.5 shrink-0" />}
                        </button>
                      );
                    })}
                  </div>
                )}

                {sideTab === 'members' && (
                  <div className="space-y-2">
                    <div className="text-[11px] text-[var(--text-tertiary)] px-1">
                      房间号：{roomId}（上限 {maxMembers} 人，无人 3 分钟自动回收）
                    </div>
                    {members.map((m) => (
                      <div
                        key={m.user_id}
                        className="px-3.5 py-2.5 rounded-2xl subtle-chip flex items-center justify-between gap-2"
                      >
                        <div className="min-w-0">
                          <div className="text-xs font-semibold truncate">
                            {m.display_name || m.username}
                            {m.user_id === user.id ? '（我）' : ''}
                          </div>
                          <div className="text-[11px] text-[var(--text-tertiary)]">@{m.username}</div>
                        </div>
                        <span
                          className={`px-2 py-0.5 rounded-full text-[10px] font-semibold shrink-0 ${
                            m.role === 'host'
                              ? 'bg-amber-500/15 text-amber-600 dark:text-amber-300'
                              : 'bg-[#2563EB]/12 text-[#2563EB]'
                          }`}
                        >
                          {m.role === 'host' ? '房主' : '成员'}
                        </span>
                      </div>
                    ))}
                  </div>
                )}

                {sideTab === 'controls' && (
                  <div className="space-y-3 text-xs">
                    <div className="p-3.5 rounded-2xl subtle-chip space-y-2">
                      <div className="font-semibold flex items-center gap-1.5">
                        <Gauge className="w-3.5 h-3.5 text-[#2563EB]" /> 时间轴实时校准状态
                      </div>
                      <div className="text-[11px] text-[var(--text-secondary)] space-y-1">
                        <div>连接状态：{connected ? 'WebSocket 已连接' : '重连中...'}</div>
                        <div>同步状态：{driftText}{rttMs !== null ? `（往返延迟 ${rttMs} ms）` : ''}</div>
                        <div>权限模式：{allowMemberControl ? '房主与成员均可控进度' : '仅房主控场（成员锁定）'}</div>
                      </div>
                      <MacButton
                        size="sm"
                        className="w-full"
                        onClick={() => {
                          const st = latestRoomStateRef.current;
                          if (st) {
                            applyRemotePlayback(st, computeExpectedPosRef.current(st), false);
                            onNotify('已精准重新对齐房间时间轴');
                          }
                        }}
                      >
                        <RefreshCw className="w-3.5 h-3.5" /> 立即重新对齐时间轴
                      </MacButton>
                    </div>

                    <div className="p-3.5 rounded-2xl subtle-chip space-y-2">
                      <div className="font-semibold">快捷操作说明</div>
                      <ul className="text-[11px] text-[var(--text-secondary)] space-y-1 list-disc pl-4">
                        <li>空格键：播放 / 暂停；方向键 ←/→：快退/快进 10 秒</li>
                        <li>F 键：全屏；M 键：独立本地静音（不影响他人）</li>
                        <li>画质默认同步，可在画质菜单切换为仅本地生效</li>
                      </ul>
                    </div>
                  </div>
                )}
              </div>
            </aside>
          )}
        </div>
      </div>

      {/* Dissolve confirmation modal */}
      {confirmDissolve && (
        <div
          className="fixed inset-0 z-[70] bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
          onClick={() => setConfirmDissolve(false)}
        >
          <div
            className="w-full max-w-sm rounded-3xl glass-sheet border border-[var(--border-hairline)] p-6 space-y-4 shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <h3 className="text-base font-bold">确认解散当前房间？</h3>
            <p className="text-xs text-[var(--text-secondary)] leading-relaxed">
              解散后所有在线成员将被立即移出，原分享链接也会失效，服务端立即释放全部监听资源。
            </p>
            <div className="flex justify-end gap-2">
              <MacButton size="sm" onClick={() => setConfirmDissolve(false)}>
                取消
              </MacButton>
              <MacButton size="sm" variant="danger" disabled={dissolving} onClick={handleDissolve}>
                {dissolving ? '解散中...' : '确认解散'}
              </MacButton>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
