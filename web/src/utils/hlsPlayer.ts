import Hls, { type ErrorData, type HlsConfig } from 'hls.js';
import { bufferedAheadSec } from './playerMetrics';

/**
 * 长播优化 hls.js 配置：
 * - 限制 backBufferLength 与 maxBufferSize 防止 4K 长播撑爆 MSE 内存
 * - 放宽分片/清单重试与缓冲洞容忍，提升弱网与 CDN 抖动下的连续播放稳定性
 */
export const HLS_LONG_PLAY_CONFIG: Partial<HlsConfig> = {
  enableWorker: true,
  lowLatencyMode: false,
  backBufferLength: 30,
  maxBufferLength: 45,
  maxMaxBufferLength: 90,
  maxBufferSize: 120 * 1000 * 1000,
  maxBufferHole: 0.5,
  nudgeOffset: 0.15,
  nudgeMaxRetry: 8,
  fragLoadingMaxRetry: 6,
  fragLoadingRetryDelay: 1000,
  fragLoadingMaxRetryTimeout: 15000,
  fragLoadingTimeOut: 25000,
  manifestLoadingMaxRetry: 4,
  manifestLoadingTimeOut: 15000,
  levelLoadingMaxRetry: 4,
};

const RECOVER_WINDOW_MS = 60_000;
const MAX_RECOVER_IN_WINDOW = 3;
const HARD_RELOAD_COOLDOWN_MS = 45_000;
const NON_FATAL_RECOVER_COOLDOWN_MS = 5_000;
const HEALTHY_RESET_SEC = 30;

// 跨热重建实例共享冷却记录（按 video 元素 + 规范化基础 URL 维系 45s 硬重建冷却）
const hardReloadHistory = new WeakMap<HTMLVideoElement, { baseUrl: string; at: number }>();

function stripReloadParam(url: string): string {
  return url.replace(/([?&])_r=\d+(&|$)/, (_m, p1: string, p2: string) => (p1 === '?' && p2 === '&' ? '?' : p2 ? p1 : ''));
}

function getLastHardReloadAt(video: HTMLVideoElement, src: string): number {
  const rec = hardReloadHistory.get(video);
  if (!rec) return 0;
  return rec.baseUrl === stripReloadParam(src) ? rec.at : 0;
}

function markHardReloadAt(video: HTMLVideoElement, src: string, now: number): void {
  hardReloadHistory.set(video, { baseUrl: stripReloadParam(src), at: now });
}

function pruneWindow(timestamps: number[], now: number): number[] {
  return timestamps.filter((ts) => now - ts < RECOVER_WINDOW_MS);
}

/**
 * 热重建流 URL 缓存破坏：nonce > 0 时追加 `_r=<nonce>`
 */
export function appendReloadCacheBust(url: string, nonce: number): string {
  if (!url || nonce <= 0) return url;
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}_r=${nonce}`;
}

/**
 * 安全清理媒体源并释放旧 MediaSource 内存
 */
export function resetVideoElement(video: HTMLVideoElement | null): void {
  if (!video) return;
  try {
    video.pause();
  } catch {
    // ignore
  }
  try {
    video.removeAttribute('src');
    video.load();
  } catch {
    // ignore
  }
}

export interface ManagedHlsOptions {
  video: HTMLVideoElement;
  src: string;
  isExternalSeeking?: () => boolean;
  onManifestParsed?: (hls: Hls) => void;
  onSubtitleTracksUpdated?: (hls: Hls) => void;
  onSoftRecover?: (reason: string) => void;
  onHardReload?: (resumeTimeSec: number, reason: string) => void;
  onFatalError?: (data: ErrorData) => void;
  config?: Partial<HlsConfig>;
}

export interface ManagedHlsHandle {
  hls: Hls;
  destroy: () => void;
}

/**
 * 挂载托管版 hls.js：
 * - 60 秒滑动窗口错误自愈（网络/媒体错误各最多 3 次，连续正常播放 30s 自动重置）
 * - 非致命 BUFFER_APPEND_ERROR / QuotaExceeded 自动冷却回收缓冲
 * - 三阶主动卡顿看门狗（4s 唤醒加载 -> 8s 跨洞微跳 -> >=14s 热重建续播）
 */
export function attachManagedHls(opts: ManagedHlsOptions): ManagedHlsHandle {
  const { video, src } = opts;
  const hls = new Hls({
    ...HLS_LONG_PLAY_CONFIG,
    ...opts.config,
  });

  let destroyed = false;
  let netRecoverTs: number[] = [];
  let mediaRecoverTs: number[] = [];
  let lastNonFatalRecoverAt = 0;

  let lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
  let stallSec = 0;
  let healthySec = 0;
  let nudgeGraceUntil = 0;

  const tryHardReload = (resumeTimeSec: number, reason: string): boolean => {
    if (!opts.onHardReload) return false;
    const now = Date.now();
    if (now - getLastHardReloadAt(video, src) < HARD_RELOAD_COOLDOWN_MS) {
      return false;
    }
    markHardReloadAt(video, src, now);
    stallSec = 0;
    opts.onHardReload(resumeTimeSec, reason);
    return true;
  };

  hls.on(Hls.Events.MANIFEST_PARSED, () => {
    if (destroyed) return;
    opts.onManifestParsed?.(hls);
  });

  hls.on(Hls.Events.SUBTITLE_TRACKS_UPDATED, () => {
    if (destroyed) return;
    opts.onSubtitleTracksUpdated?.(hls);
  });

  hls.on(Hls.Events.ERROR, (_ev, data) => {
    if (destroyed) return;

    if (!data.fatal) {
      const errDetailText = [
        data.reason,
        data.error instanceof Error ? data.error.message : String(data.error || ''),
      ]
        .filter(Boolean)
        .join(' ');
      const isBufferQuotaErr =
        data.details === Hls.ErrorDetails.BUFFER_APPEND_ERROR ||
        /QuotaExceeded/i.test(errDetailText);
      if (isBufferQuotaErr) {
        const now = Date.now();
        if (now - lastNonFatalRecoverAt >= NON_FATAL_RECOVER_COOLDOWN_MS) {
          lastNonFatalRecoverAt = now;
          opts.onSoftRecover?.('buffer_quota_recover');
          try {
            hls.recoverMediaError();
          } catch {
            // ignore
          }
        }
      }
      return;
    }

    const now = Date.now();
    const curTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;

    if (data.type === Hls.ErrorTypes.NETWORK_ERROR) {
      netRecoverTs = pruneWindow(netRecoverTs, now);
      if (netRecoverTs.length < MAX_RECOVER_IN_WINDOW) {
        netRecoverTs.push(now);
        opts.onSoftRecover?.('network_retry');
        try {
          hls.startLoad();
        } catch {
          // ignore
        }
        return;
      }
      if (tryHardReload(curTime, 'network_fatal')) return;
      opts.onFatalError?.(data);
      return;
    }

    if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
      mediaRecoverTs = pruneWindow(mediaRecoverTs, now);
      if (mediaRecoverTs.length < MAX_RECOVER_IN_WINDOW) {
        mediaRecoverTs.push(now);
        opts.onSoftRecover?.('media_recover');
        try {
          hls.recoverMediaError();
        } catch {
          // ignore
        }
        return;
      }
      if (tryHardReload(curTime, 'media_fatal')) return;
      opts.onFatalError?.(data);
      return;
    }

    opts.onFatalError?.(data);
  });

  const watchdogTimer = window.setInterval(() => {
    if (destroyed) return;
    if (
      video.paused ||
      video.ended ||
      opts.isExternalSeeking?.() ||
      video.readyState === 0
    ) {
      stallSec = 0;
      lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
      return;
    }
    if (video.seeking) {
      if (Date.now() < nudgeGraceUntil) return;
      stallSec = 0;
      lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
      return;
    }

    const cur = Number.isFinite(video.currentTime) ? video.currentTime : 0;
    if (Math.abs(cur - lastTime) >= 0.05) {
      lastTime = cur;
      stallSec = 0;
      healthySec += 1;
      if (healthySec >= HEALTHY_RESET_SEC) {
        netRecoverTs = [];
        mediaRecoverTs = [];
        healthySec = 0;
      }
      return;
    }

    healthySec = 0;
    if (bufferedAheadSec(video) < 1.5 || video.readyState < 3) {
      stallSec += 1;
      if (stallSec === 4) {
        opts.onSoftRecover?.('stall_start_load');
        try {
          hls.startLoad(Math.max(0, cur));
        } catch {
          // ignore
        }
      } else if (stallSec === 8) {
        if (Number.isFinite(video.duration) && cur + 0.5 < video.duration) {
          try {
            const target = cur + 0.12;
            video.currentTime = target;
            lastTime = target;
            nudgeGraceUntil = Date.now() + 2000;
          } catch {
            // ignore
          }
        }
        opts.onSoftRecover?.('stall_nudge');
        try {
          hls.startLoad();
        } catch {
          // ignore
        }
      } else if (stallSec >= 14) {
        tryHardReload(cur, 'stall_watchdog');
      }
    }
  }, 1000);

  hls.loadSource(src);
  hls.attachMedia(video);

  const destroy = () => {
    if (destroyed) return;
    destroyed = true;
    window.clearInterval(watchdogTimer);
    try {
      hls.stopLoad();
    } catch {
      // ignore
    }
    try {
      hls.detachMedia();
    } catch {
      // ignore
    }
    try {
      hls.destroy();
    } catch {
      // ignore
    }
  };

  return { hls, destroy };
}

export interface NativeStallWatchdogOptions {
  src?: string;
  isExternalSeeking?: () => boolean;
  onSoftRecover?: (reason: string) => void;
  onHardReload?: (resumeTimeSec: number, reason: string) => void;
}

/**
 * Safari 原生 HLS / MP4 直链卡顿看门狗：
 * - 停滞 >= 10s 尝试跨洞微跳 0.12s
 * - 停滞 >= 18s 触发热重建续播（带 45s 冷却）
 */
export function attachNativeStallWatchdog(
  video: HTMLVideoElement,
  opts: NativeStallWatchdogOptions = {}
): () => void {
  let destroyed = false;
  let lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
  let stallSec = 0;
  let nudgeGraceUntil = 0;
  const keySrc = opts.src || video.currentSrc || video.src || 'native';

  const timer = window.setInterval(() => {
    if (destroyed) return;
    if (
      video.paused ||
      video.ended ||
      opts.isExternalSeeking?.() ||
      video.readyState === 0
    ) {
      stallSec = 0;
      lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
      return;
    }
    if (video.seeking) {
      if (Date.now() < nudgeGraceUntil) return;
      stallSec = 0;
      lastTime = Number.isFinite(video.currentTime) ? video.currentTime : 0;
      return;
    }

    const cur = Number.isFinite(video.currentTime) ? video.currentTime : 0;
    if (Math.abs(cur - lastTime) >= 0.05) {
      lastTime = cur;
      stallSec = 0;
      return;
    }

    if (bufferedAheadSec(video) < 1.5 || video.readyState < 3) {
      stallSec += 1;
      if (stallSec === 10) {
        if (Number.isFinite(video.duration) && cur + 0.5 < video.duration) {
          try {
            const target = cur + 0.12;
            video.currentTime = target;
            lastTime = target;
            nudgeGraceUntil = Date.now() + 2000;
          } catch {
            // ignore
          }
        }
        opts.onSoftRecover?.('native_stall_nudge');
      } else if (stallSec >= 18) {
        const now = Date.now();
        if (opts.onHardReload && now - getLastHardReloadAt(video, keySrc) >= HARD_RELOAD_COOLDOWN_MS) {
          markHardReloadAt(video, keySrc, now);
          stallSec = 0;
          opts.onHardReload(cur, 'native_stall');
        }
      }
    }
  }, 1000);

  return () => {
    if (destroyed) return;
    destroyed = true;
    window.clearInterval(timer);
  };
}
