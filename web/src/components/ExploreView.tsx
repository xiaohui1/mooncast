import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import {
  Search,
  Sparkles,
  Copy,
  Check,
  Lock,
  FolderOpen,
  Film,
  Loader2,
  RefreshCw,
  KeyRound,
  ChevronRight,
  Clock,
  ShieldCheck,
  X,
  Link2,
} from 'lucide-react';
import { api, ApiError, formatBytes } from '../api';
import { useViewport } from '../hooks/useViewport';
import { copyToClipboard } from '../utils/clipboard';
import type { NavTab, PrepareResponse, SearchItem, SearchStats, ShareFileItem, UserMe } from '../types';
import { MacButton } from './MacControls';
import { ShareFileBrowser, type ShareFolderContext } from './ShareFileBrowser';
import { useBackHandler } from '../utils/backHandler';

export interface OpenPreviewPayload {
  folderPath?: string;
  prepared: PrepareResponse;
  siblingVideos?: ShareFileItem[];
  siblingSubtitles?: ShareFileItem[];
  folderName?: string;
  posterPath?: string;
  preferredSubtitleName?: string;
  preferredSubtitleFid?: string;
}

interface ExploreViewProps {
  user: UserMe;
  onNavigate: (tab: NavTab) => void;
  onOpenAuth: () => void;
  onOpenTheater: (payload: OpenPreviewPayload) => void;
  onCollectedFolder?: (title: string) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  focusSearchSignal: number;
  externalSearch?: { kw: string; posterUrl?: string; nonce: number } | null;
  onConsumeExternalSearch?: () => void;
}

type PublicStatsData = {
  plugin_count: number;
  channel_count: number;
  tg_reachable: boolean;
};

const PUBLIC_STATS_CACHE_TTL_MS = 5 * 60 * 1000;
let cachedPublicStats: PublicStatsData | null = null;
let cachedPublicStatsAt = 0;

const AUTO_FILL_TARGET = 60;
const SEARCH_PAGE_LIMIT = 20;
const AUTO_FILL_DELAY_MS = 300;
const MAX_HISTORY_ITEMS = 20;
const EMPTY_FILES: ShareFileItem[] = [];
const MANUAL_SOURCE = '手动添加';

function parseManualShareInput(raw: string, pwdInput: string): { url: string; pwd: string } {
  const text = raw.trim();
  let url = '';
  const urlMatch = text.match(/https?:\/\/[^\s，,。；;）)]+/i);
  if (urlMatch) {
    url = urlMatch[0];
  } else {
    const token = text.split(/\s+/)[0] || '';
    if (/pan\.quark\.cn\//i.test(token)) url = `https://${token.replace(/^\/+/, '')}`;
  }
  url = url.replace(/[.,，。；;）)]+$/, '');
  let pwd = pwdInput.trim();
  if (!pwd) {
    const fromText = text.match(/(?:提取码|密码|访问码|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4})/i);
    const fromQuery = url.match(/[?&]pwd=([A-Za-z0-9]{4})/i);
    pwd = fromText?.[1] || fromQuery?.[1] || '';
  }
  return { url, pwd };
}

function deriveManualTitle(rawTitle: string, files: ShareFileItem[]): string {
  const title = rawTitle.trim();
  if (title) return title;
  const firstVideo = files.find((f) => f.is_video && f.file_name);
  if (firstVideo?.file_name) return firstVideo.file_name.replace(/\.[^.]+$/, '');
  return '手动添加的分享';
}

function formatNowLabel(): string {
  const d = new Date();
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function deriveManualTags(title: string, files: ShareFileItem[]): string[] {
  const text = `${title} ${files.map((f) => f.file_name).join(' ')}`;
  const tags: string[] = [];
  if (/4k|2160p/i.test(text)) tags.push('4K');
  if (/杜比|dolby|\bdv\b/i.test(text)) tags.push('杜比');
  if (/hdr/i.test(text)) tags.push('HDR');
  return tags;
}

const SEARCH_STAGE_STEPS = [
  { label: '聚合片源', text: '正在聚合全网影视片源…' },
  { label: '并发验活', text: '正在温和并发验活夸克有效链接…' },
  { label: '智能排序', text: '正在按画质、集数与真实体积智能排序…' },
] as const;

const SKELETON_TITLE_WIDTHS = [
  'w-4/5 sm:w-80',
  'w-3/4 sm:w-72',
  'w-5/6 sm:w-96',
  'w-2/3 sm:w-64',
] as const;

type SearchResultFilter = 'all' | 'smooth' | '4k' | 'dolby' | 'latest';

const SEARCH_FILTER_OPTIONS: ReadonlyArray<{ id: SearchResultFilter; label: string }> = [
  { id: 'all', label: '综合推荐' },
  { id: 'smooth', label: '流畅优先 (<15GB)' },
  { id: '4k', label: '4K 高码' },
  { id: 'dolby', label: '杜比视界' },
  { id: 'latest', label: '最新更新' },
];

const FIFTEEN_GB_BYTES = 15 * 1024 * 1024 * 1024;
const TWO_HUNDRED_MB_BYTES = 200 * 1024 * 1024;

function parseTextSizeBytes(text: string): number {
  const re = /(\d+(?:\.\d+)?)\s*(TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M)(?![A-Za-z0-9])/gi;
  let maxBytes = 0;
  for (const m of text.matchAll(re)) {
    const num = parseFloat(m[1]);
    if (!Number.isFinite(num) || num <= 0) continue;
    const unit = m[2].toUpperCase();
    let bytes = 0;
    if (unit === 'TB' || unit === 'TIB' || unit === 'T') bytes = num * 1024 * 1024 * 1024 * 1024;
    else if (unit === 'GB' || unit === 'GIB' || unit === 'G') bytes = num * 1024 * 1024 * 1024;
    else if (unit === 'MB' || unit === 'MIB' || unit === 'M') bytes = num * 1024 * 1024;
    else if (unit === 'KB' || unit === 'KIB') bytes = num * 1024;
    if (bytes > maxBytes) maxBytes = bytes;
  }
  return maxBytes;
}

function getPlayableSizeBytes(item: SearchItem): number {
  if (typeof item.unit_size_bytes === 'number' && item.unit_size_bytes > 0) {
    return item.unit_size_bytes;
  }
  if (typeof item.share_size === 'number' && item.share_size > 0) {
    if (typeof item.episode_count === 'number' && item.episode_count > 1) {
      return item.share_size / item.episode_count;
    }
    return item.share_size;
  }
  return parseTextSizeBytes(`${item.title || ''} ${(item.tags || []).join(' ')}`);
}

function getSortTotalBytes(item: SearchItem): number {
  if (typeof item.share_size === 'number' && item.share_size > 0) {
    return item.share_size;
  }
  if (typeof item.unit_size_bytes === 'number' && item.unit_size_bytes > 0) {
    return item.unit_size_bytes;
  }
  return parseTextSizeBytes(`${item.title || ''} ${(item.tags || []).join(' ')}`);
}

function parseSearchDatetimeMs(dt?: string): number {
  if (!dt) return 0;
  const s = dt.trim();
  if (!s) return 0;
  if (/^\d{10,13}$/.test(s)) {
    const n = Number(s);
    return s.length === 10 ? n * 1000 : n;
  }
  const normalized = s.replace(/\//g, '-');
  let ms = Date.parse(normalized);
  if (Number.isNaN(ms) && normalized.includes(' ')) {
    ms = Date.parse(normalized.replace(' ', 'T'));
  }
  if (!Number.isNaN(ms)) return ms;
  const now = Date.now();
  if (s === '刚刚') return now;
  if (s === '昨天') return now - 24 * 3600 * 1000;
  const rel = s.match(/^(\d+)\s*(秒|分钟|小时|天|周|个月|年)前$/);
  if (rel) {
    const n = Number(rel[1]);
    const unit = rel[2];
    const mult =
      unit === '秒'
        ? 1000
        : unit === '分钟'
          ? 60 * 1000
          : unit === '小时'
            ? 3600 * 1000
            : unit === '天'
              ? 24 * 3600 * 1000
              : unit === '周'
                ? 7 * 24 * 3600 * 1000
                : unit === '个月'
                  ? 30 * 24 * 3600 * 1000
                  : 365 * 24 * 3600 * 1000;
    return now - n * mult;
  }
  return 0;
}

function formatCompactBytes(bytes: number, shortUnit = false): string {
  if (!bytes || bytes <= 0) return '—';
  const units = shortUnit ? ['B', 'K', 'M', 'G', 'T'] : ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  const text = val.toFixed(idx >= 2 ? 1 : 0);
  return shortUnit ? `${text}${units[idx]}` : `${text} ${units[idx]}`;
}

interface SearchResultCardProps {
  item: SearchItem;
  isNarrow: boolean;
  isExpanded: boolean;
  isInspecting: boolean;
  files: ShareFileItem[];
  isCopied: boolean;
  preparingKey: string | null;
  collectingKey: string | null;
  onToggleInspect: (item: SearchItem) => void;
  onCopy: (item: SearchItem) => void;
  onPreviewFiles: (
    item: SearchItem,
    fileIds: string[],
    titleHint: string,
    busyKey: string,
    ctx?: ShareFolderContext
  ) => void;
  onCollectFolder: (
    item: SearchItem,
    fileIds: string[],
    folderName: string,
    busyKey: string,
    subPath?: string
  ) => void;
}

const SearchResultCard = React.memo<SearchResultCardProps>(({
  item,
  isNarrow,
  isExpanded,
  isInspecting,
  files,
  isCopied,
  preparingKey,
  collectingKey,
  onToggleInspect,
  onCopy,
  onPreviewFiles,
  onCollectFolder,
}) => {
  const handlePreview = useCallback(
    (fids: string[], titleHint: string, busyKey: string, ctx?: ShareFolderContext) => {
      onPreviewFiles(item, fids, titleHint, busyKey, ctx);
    },
    [item, onPreviewFiles]
  );

  const handleCollect = useCallback(
    (fids: string[], folderName: string, busyKey: string, subPath?: string) => {
      onCollectFolder(item, fids, folderName, busyKey, subPath);
    },
    [item, onCollectFolder]
  );

  return (
    <div className="bento-card rounded-2xl overflow-hidden">
      <div className="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div className="min-w-0 flex-1 cursor-pointer" onClick={() => onToggleInspect(item)}>
          <div className="flex items-center gap-2 flex-wrap">
            <h3 className="text-[14px] sm:text-[15px] font-semibold text-[var(--text-primary)] leading-snug">
              {item.title}
            </h3>
            {item.password && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] bg-amber-500/12 text-amber-600 dark:text-amber-300 border border-amber-500/20">
                <KeyRound className="w-3 h-3" /> {item.password}
              </span>
            )}
          </div>
          <div className="mt-2 flex items-center flex-wrap gap-1.5">
            {item.verified && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 whitespace-nowrap shrink-0">
                <ShieldCheck className="w-3 h-3" />
                已验活
              </span>
            )}
            {typeof item.share_size === 'number' && item.share_size > 0 && (
              <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium bg-violet-500/12 text-violet-700 dark:text-violet-300 tabular-nums whitespace-nowrap shrink-0">
                {typeof item.episode_count === 'number' &&
                item.episode_count > 1 &&
                typeof item.unit_size_bytes === 'number' &&
                item.unit_size_bytes > 0
                  ? isNarrow
                    ? `${formatCompactBytes(item.share_size)} · 均${formatCompactBytes(item.unit_size_bytes, true)}/集`
                    : `${formatBytes(item.share_size)} · 均 ${formatBytes(item.unit_size_bytes)}/集`
                  : formatBytes(item.share_size)}
              </span>
            )}
            {typeof item.season_span === 'number' &&
              item.season_span >= 2 &&
              !item.tags?.some((tg) => /^全\d+季$/.test(tg)) && (
                <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium bg-indigo-500/12 text-indigo-700 dark:text-indigo-300 whitespace-nowrap shrink-0">
                  全 {item.season_span} 季
                </span>
              )}
            {item.tags?.map((tag) => (
              <span
                key={tag}
                className={`px-2 py-0.5 rounded-md text-[11px] font-medium ${
                  tag === '4K' || tag === '杜比' || tag === 'HDR'
                    ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                    : 'subtle-chip text-[var(--text-secondary)]'
                }`}
              >
                {tag}
              </span>
            ))}
            <span className="text-[11px] text-[var(--text-tertiary)] ml-1">
              {item.source} {item.datetime ? `· ${item.datetime}` : ''}
            </span>
          </div>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <MacButton
            variant="primary"
            size="sm"
            onClick={() => onToggleInspect(item)}
            className="h-8"
          >
            <FolderOpen className="w-3.5 h-3.5" />
            {isExpanded ? '收起选集' : '展开选集'}
            <span
              className={`inline-flex transition-transform duration-150 ${
                isExpanded ? 'rotate-90' : ''
              }`}
            >
              <ChevronRight className="w-3.5 h-3.5" />
            </span>
          </MacButton>

          <button
            type="button"
            onClick={() => onCopy(item)}
            title={item.password ? `复制链接与提取码 (${item.password})` : '复制夸克分享链接'}
            className={`h-8 inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-xl text-[12px] font-medium border transition-colors cursor-pointer whitespace-nowrap shrink-0 active:scale-95 ${
              isCopied
                ? 'bg-emerald-500/12 border-emerald-500/30 text-emerald-700 dark:text-emerald-300'
                : 'subtle-chip border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
            }`}
          >
            {isCopied ? (
              <span className="inline-flex items-center gap-1">
                <Check className="w-3.5 h-3.5" />
                已复制
              </span>
            ) : (
              <span className="inline-flex items-center gap-1">
                <Copy className="w-3.5 h-3.5" />
                复制链接
              </span>
            )}
          </button>
        </div>
      </div>

      {isExpanded && (
        <div className="border-t border-[var(--border-hairline)] bg-white/65 dark:bg-white/[0.04] px-4 py-3">
          {isInspecting ? (
            <div className="flex items-center gap-2 py-3 text-[12px] text-[var(--text-secondary)]">
              <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
              正在读取夸克分享文件目录...
            </div>
          ) : (
            <ShareFileBrowser
              shareUrl={item.url}
              shareTitle={item.title}
              files={files}
              preparingKey={preparingKey}
              collectingKey={collectingKey}
              onPreviewFiles={handlePreview}
              onCollectFolder={handleCollect}
            />
          )}
        </div>
      )}
    </div>
  );
});

function isAbortError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false;
  return (err as { name?: string }).name === 'AbortError';
}

function appendUniqueItems(prev: SearchItem[], incoming: SearchItem[]): SearchItem[] {
  if (incoming.length === 0) return prev;
  const seen = new Set(prev.map((it) => it.url));
  const fresh: SearchItem[] = [];
  for (const it of incoming) {
    if (!it.url || seen.has(it.url)) continue;
    seen.add(it.url);
    fresh.push(it);
  }
  if (fresh.length === 0) return prev;
  const merged = [...prev, ...fresh];
  // 跨页合并时保持「已验活」始终稳定置顶，避免自动补齐后已验活条目夹在中间
  merged.sort((a, b) => (b.verified ? 1 : 0) - (a.verified ? 1 : 0));
  return merged;
}

function mergeBatchStats(
  prevStats: SearchStats | null,
  incomingStats: SearchStats | undefined,
  isFirstPage: boolean
): SearchStats | null {
  if (!incomingStats) return prevStats;
  if (isFirstPage || !prevStats) {
    return {
      ...incomingStats,
      total: incomingStats.total ?? 0,
      verified_count: incomingStats.verified_count ?? 0,
      filtered_invalid: incomingStats.filtered_invalid ?? 0,
      filtered_noise: incomingStats.filtered_noise ?? 0,
    };
  }
  return {
    ...incomingStats,
    total: Math.max(prevStats.total ?? 0, incomingStats.total ?? 0),
    verified_count: (prevStats.verified_count ?? 0) + (incomingStats.verified_count ?? 0),
    filtered_invalid: (prevStats.filtered_invalid ?? 0) + (incomingStats.filtered_invalid ?? 0),
    filtered_noise: Math.max(prevStats.filtered_noise ?? 0, incomingStats.filtered_noise ?? 0),
  };
}

function readSearchHistory(storageKey: string): string[] {
  try {
    const raw = localStorage.getItem(storageKey);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter((x): x is string => typeof x === 'string' && x.trim().length > 0)
      .slice(0, MAX_HISTORY_ITEMS);
  } catch {
    return [];
  }
}

export const ExploreView: React.FC<ExploreViewProps> = ({
  user,
  onNavigate,
  onOpenAuth,
  onOpenTheater,
  onCollectedFolder,
  onNotify,
  focusSearchSignal,
  externalSearch,
  onConsumeExternalSearch,
}) => {
  const [query, setQuery] = useState('');
  const [hasSearched, setHasSearched] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchStage, setSearchStage] = useState<0 | 1 | 2>(0);
  const [autoFilling, setAutoFilling] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [items, setItems] = useState<SearchItem[]>([]);
  const [stats, setStats] = useState<SearchStats | null>(null);
  const [publicStats, setPublicStats] = useState<PublicStatsData | null>(() =>
    cachedPublicStats && Date.now() - cachedPublicStatsAt < PUBLIC_STATS_CACHE_TTL_MS
      ? cachedPublicStats
      : null
  );

  const [expandedURL, setExpandedURL] = useState<string | null>(null);
  const [inspectingURL, setInspectingURL] = useState<string | null>(null);
  const [inspectedFiles, setInspectedFiles] = useState<Record<string, ShareFileItem[]>>({});
  const [preparingKey, setPreparingKey] = useState<string | null>(null);
  const [copiedUrl, setCopiedUrl] = useState<string | null>(null);
  const [guestLimitModal, setGuestLimitModal] = useState<{
    message: string;
    shareUrl: string;
    sharePwd?: string;
  } | null>(null);
  const [collectingKey, setCollectingKey] = useState<string | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [resultFilter, setResultFilter] = useState<SearchResultFilter>('all');
  const [manualOpen, setManualOpen] = useState(false);
  const [manualUrl, setManualUrl] = useState('');
  const [manualPwd, setManualPwd] = useState('');
  const [manualParsing, setManualParsing] = useState(false);

  const historyStorageKey = useMemo(
    () => `mooncast.search_history.u_${user.authenticated && user.id ? user.id : 'guest'}`,
    [user.authenticated, user.id]
  );
  const [searchHistory, setSearchHistory] = useState<string[]>(() =>
    readSearchHistory(
      `mooncast.search_history.u_${user.authenticated && user.id ? user.id : 'guest'}`
    )
  );

  const { width } = useViewport();
  const isNarrow = width < 640;

  const inputRef = useRef<HTMLInputElement>(null);
  const searchBarRef = useRef<HTMLDivElement>(null);
  const loadMoreSentinelRef = useRef<HTMLDivElement>(null);
  const searchSeqRef = useRef(0);
  const abortCtrlRef = useRef<AbortController | null>(null);
  const autoFillTimerRef = useRef<number | null>(null);
  const activeQueryRef = useRef('');
  const activeSearchPosterUrlRef = useRef('');
  const nextCursorRef = useRef(0);
  const itemsRef = useRef<SearchItem[]>([]);
  const statsRef = useRef<SearchStats | null>(null);
  const loadingMoreLockRef = useRef(false);
  const lastExternalNonceRef = useRef(0);
  const expandedURLRef = useRef<string | null>(null);
  expandedURLRef.current = expandedURL;
  const inspectedFilesRef = useRef<Record<string, ShareFileItem[]>>({});
  inspectedFilesRef.current = inspectedFiles;

  useEffect(() => {
    itemsRef.current = items;
  }, [items]);

  useEffect(() => {
    statsRef.current = stats;
  }, [stats]);

  useEffect(() => {
    if (user.authenticated) {
      let cancelled = false;
      (async () => {
        try {
          const res = await api.listSearchHistory();
          if (!cancelled) {
            const items = (res.items || []).slice(0, MAX_HISTORY_ITEMS);
            setSearchHistory(items);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(items));
            } catch {
              // ignore
            }
          }
        } catch {
          if (!cancelled) {
            setSearchHistory(readSearchHistory(historyStorageKey));
          }
        }
      })();
      return () => {
        cancelled = true;
      };
    }
    setSearchHistory(readSearchHistory(historyStorageKey));
  }, [historyStorageKey, user.authenticated]);

  const persistHistory = useCallback(
    (next: string[]) => {
      const normalized = next.slice(0, MAX_HISTORY_ITEMS);
      setSearchHistory(normalized);
      try {
        localStorage.setItem(historyStorageKey, JSON.stringify(normalized));
      } catch {
        // ignore storage quota errors
      }
    },
    [historyStorageKey]
  );

  const recordHistory = useCallback(
    (kw: string) => {
      const trimmed = kw.trim();
      if (!trimmed) return;
      if (user.authenticated) {
        void api.addSearchHistory(trimmed).then((res) => {
          const items = (res.items || []).slice(0, MAX_HISTORY_ITEMS);
          persistHistory(items);
        }).catch(() => {
          setSearchHistory((prev) => {
            const next = [
              trimmed,
              ...prev.filter((item) => item.toLowerCase() !== trimmed.toLowerCase()),
            ].slice(0, MAX_HISTORY_ITEMS);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(next));
            } catch {
              // ignore
            }
            return next;
          });
        });
        return;
      }
      setSearchHistory((prev) => {
        const next = [
          trimmed,
          ...prev.filter((item) => item.toLowerCase() !== trimmed.toLowerCase()),
        ].slice(0, MAX_HISTORY_ITEMS);
        try {
          localStorage.setItem(historyStorageKey, JSON.stringify(next));
        } catch {
          // ignore
        }
        return next;
      });
    },
    [historyStorageKey, persistHistory, user.authenticated]
  );

  const removeHistory = useCallback(
    (kw: string) => {
      if (user.authenticated) {
        void api.deleteSearchHistory(kw).then((res) => {
          persistHistory((res.items || []).slice(0, MAX_HISTORY_ITEMS));
        }).catch(() => {
          setSearchHistory((prev) => {
            const next = prev.filter((item) => item !== kw);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(next));
            } catch {
              // ignore
            }
            return next;
          });
        });
        return;
      }
      setSearchHistory((prev) => {
        const next = prev.filter((item) => item !== kw);
        try {
          localStorage.setItem(historyStorageKey, JSON.stringify(next));
        } catch {
          // ignore
        }
        return next;
      });
    },
    [historyStorageKey, persistHistory, user.authenticated]
  );

  const clearHistory = useCallback(() => {
    if (user.authenticated) {
      void api.deleteSearchHistory().then((res) => {
        persistHistory((res.items || []).slice(0, MAX_HISTORY_ITEMS));
        setHistoryOpen(false);
      }).catch(() => {
        persistHistory([]);
        setHistoryOpen(false);
      });
      return;
    }
    persistHistory([]);
    setHistoryOpen(false);
  }, [persistHistory, user.authenticated]);

  const cancelActiveSearch = useCallback(() => {
    searchSeqRef.current += 1;
    if (autoFillTimerRef.current !== null) {
      window.clearTimeout(autoFillTimerRef.current);
      autoFillTimerRef.current = null;
    }
    if (abortCtrlRef.current) {
      abortCtrlRef.current.abort();
      abortCtrlRef.current = null;
    }
    loadingMoreLockRef.current = false;
    setAutoFilling(false);
    setLoadingMore(false);
  }, []);

  const clearSearchResults = useCallback(() => {
    cancelActiveSearch();
    activeQueryRef.current = '';
    activeSearchPosterUrlRef.current = '';
    nextCursorRef.current = 0;
    itemsRef.current = [];
    statsRef.current = null;
    setHasSearched(false);
    setSearching(false);
    setHasMore(false);
    setItems([]);
    setStats(null);
    setExpandedURL(null);
    setHistoryOpen(false);
    setResultFilter('all');
  }, [cancelActiveSearch]);

  useBackHandler(hasSearched, clearSearchResults);
  useBackHandler(Boolean(expandedURL), () => setExpandedURL(null));
  useBackHandler(historyOpen, () => setHistoryOpen(false));
  useBackHandler(Boolean(guestLimitModal), () => setGuestLimitModal(null));
  useBackHandler(manualOpen, () => {
    if (!manualParsing) setManualOpen(false);
  });

  const formatQuarkCopyText = (url: string, pwd?: string) => {
    const cleanPwd = (pwd || '').trim();
    return cleanPwd ? `${url} 提取码: ${cleanPwd}` : url;
  };

  const handleCopyQuarkLink = useCallback(
    async (url: string, pwd?: string) => {
      const text = formatQuarkCopyText(url, pwd);
      const ok = await copyToClipboard(text);
      if (!ok) {
        onNotify('复制失败，请手动长按复制链接', 'error');
        return;
      }
      setCopiedUrl(url);
      onNotify(pwd?.trim() ? '已复制夸克链接及提取码' : '已复制夸克分享链接');
      window.setTimeout(() => {
        setCopiedUrl((prev) => (prev === url ? null : prev));
      }, 1800);
    },
    [onNotify]
  );

  const handleCopyItem = useCallback(
    (item: SearchItem) => {
      handleCopyQuarkLink(item.url, item.password);
    },
    [handleCopyQuarkLink]
  );

  useEffect(() => {
    if (cachedPublicStats && Date.now() - cachedPublicStatsAt < PUBLIC_STATS_CACHE_TTL_MS) {
      setPublicStats(cachedPublicStats);
      return;
    }
    let cancelled = false;
    api
      .publicStats()
      .then((res) => {
        cachedPublicStats = res;
        cachedPublicStatsAt = Date.now();
        if (!cancelled) {
          setPublicStats(res);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    return () => {
      cancelActiveSearch();
    };
  }, [cancelActiveSearch]);

  useEffect(() => {
    if (!searching || items.length > 0) {
      setSearchStage(0);
      return;
    }
    setSearchStage(0);
    const t1 = window.setTimeout(() => setSearchStage(1), 1400);
    const t2 = window.setTimeout(() => setSearchStage(2), 2800);
    return () => {
      window.clearTimeout(t1);
      window.clearTimeout(t2);
    };
  }, [searching, items.length]);

  useEffect(() => {
    if (focusSearchSignal > 0 && typeof window !== 'undefined' && window.innerWidth >= 768) {
      inputRef.current?.focus();
    }
  }, [focusSearchSignal]);

  useEffect(() => {
    if (!historyOpen) return;
    const handleOutside = (e: MouseEvent | TouchEvent) => {
      if (searchBarRef.current && !searchBarRef.current.contains(e.target as Node)) {
        setHistoryOpen(false);
      }
    };
    const handleEsc = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setHistoryOpen(false);
      }
    };
    document.addEventListener('mousedown', handleOutside);
    document.addEventListener('touchstart', handleOutside, { passive: true });
    window.addEventListener('keydown', handleEsc);
    return () => {
      document.removeEventListener('mousedown', handleOutside);
      document.removeEventListener('touchstart', handleOutside);
      window.removeEventListener('keydown', handleEsc);
    };
  }, [historyOpen]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const greeting = useMemo(() => {
    const h = new Date().getHours();
    if (h < 12) return '上午好';
    if (h < 18) return '下午好';
    return '晚上好';
  }, []);

  const todayLabel = useMemo(() => {
    const d = new Date();
    const weeks = ['星期日', '星期一', '星期二', '星期三', '星期四', '星期五', '星期六'];
    return `${d.getMonth() + 1}月${d.getDate()}日 · ${weeks[d.getDay()]}`;
  }, []);

  const scheduleAutoFill = useCallback(
    (seq: number, kw: string, cursor: number) => {
      if (seq !== searchSeqRef.current) return;
      setAutoFilling(true);
      autoFillTimerRef.current = window.setTimeout(async () => {
        autoFillTimerRef.current = null;
        if (seq !== searchSeqRef.current) return;

        const ctrl = new AbortController();
        abortCtrlRef.current = ctrl;
        try {
          const res = await api.search(kw, false, {
            cursor,
            limit: SEARCH_PAGE_LIMIT,
            signal: ctrl.signal,
          });
          if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

          const incoming = res.items || [];
          const nextList = appendUniqueItems(itemsRef.current, incoming);
          itemsRef.current = nextList;
          setItems(nextList);

          const nextStats = mergeBatchStats(statsRef.current, res.stats, false);
          statsRef.current = nextStats;
          setStats(nextStats);

          const nextCur =
            typeof res.next_cursor === 'number' ? res.next_cursor : cursor + incoming.length;
          const canContinue = Boolean(res.has_more) && (nextCur > cursor || incoming.length > 0);
          nextCursorRef.current = nextCur;
          setHasMore(canContinue);

          const rateLimited = Boolean(res.stats?.rate_limited);
          if (canContinue && !rateLimited && nextList.length < AUTO_FILL_TARGET) {
            scheduleAutoFill(seq, kw, nextCur);
          } else {
            setAutoFilling(false);
          }
        } catch (err: unknown) {
          if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
          setAutoFilling(false);
        }
      }, AUTO_FILL_DELAY_MS);
    },
    []
  );

  const guestSearchBlocked = !user.authenticated && user.guest_search_enabled === false;

  const runSearch = useCallback(
    async (kw: string, refresh = false, posterUrl?: string) => {
      if (guestSearchBlocked) {
        onNotify('管理员已关闭游客搜片功能，请登录后使用', 'error');
        onOpenAuth();
        return;
      }
      const trimmed = kw.trim();
      if (!trimmed) return;

      const prevKw = activeQueryRef.current;
      if (posterUrl !== undefined) {
        activeSearchPosterUrlRef.current = posterUrl;
      } else if (!(refresh && trimmed === prevKw)) {
        activeSearchPosterUrlRef.current = '';
      }

      cancelActiveSearch();
      const seq = searchSeqRef.current;
      const ctrl = new AbortController();
      abortCtrlRef.current = ctrl;
      activeQueryRef.current = trimmed;
      nextCursorRef.current = 0;

      recordHistory(trimmed);
      setHistoryOpen(false);
      setQuery(trimmed);
      setHasSearched(true);
      setSearching(true);
      setExpandedURL(null);
      setHasMore(false);
      setResultFilter('all');
      itemsRef.current = [];
      statsRef.current = null;
      setItems([]);
      setStats(null);

      try {
        const res = await api.search(trimmed, refresh, {
          cursor: 0,
          limit: SEARCH_PAGE_LIMIT,
          signal: ctrl.signal,
        });
        if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

        const firstItems = appendUniqueItems([], res.items || []);
        itemsRef.current = firstItems;
        setItems(firstItems);

        const nextStats = mergeBatchStats(null, res.stats, true);
        statsRef.current = nextStats;
        setStats(nextStats);

        const nextCur =
          typeof res.next_cursor === 'number' ? res.next_cursor : firstItems.length;
        const more = Boolean(res.has_more) && (nextCur > 0 || firstItems.length > 0);
        nextCursorRef.current = nextCur;
        setHasMore(more);

        if (more && !res.stats?.rate_limited && firstItems.length < AUTO_FILL_TARGET) {
          scheduleAutoFill(seq, trimmed, nextCur);
        }
      } catch (err: unknown) {
        if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
        if (err instanceof ApiError && err.errCode === 'guest_search_disabled') {
          onNotify(err.message || '管理员已关闭游客搜片功能，请登录后使用', 'error');
          onOpenAuth();
          return;
        }
        onNotify(err instanceof Error ? err.message : '搜索失败', 'error');
      } finally {
        if (seq === searchSeqRef.current) {
          setSearching(false);
        }
      }
    },
    [cancelActiveSearch, guestSearchBlocked, onNotify, onOpenAuth, recordHistory, scheduleAutoFill]
  );

  const loadMore = useCallback(async () => {
    if (loadingMoreLockRef.current || searching || autoFilling || !hasMore) return;
    const kw = activeQueryRef.current;
    if (!kw) return;

    const seq = searchSeqRef.current;
    const cursor = nextCursorRef.current;
    const ctrl = new AbortController();
    abortCtrlRef.current = ctrl;
    loadingMoreLockRef.current = true;
    setLoadingMore(true);

    try {
      const res = await api.search(kw, false, {
        cursor,
        limit: SEARCH_PAGE_LIMIT,
        signal: ctrl.signal,
      });
      if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

      const incoming = res.items || [];
      const nextList = appendUniqueItems(itemsRef.current, incoming);
      itemsRef.current = nextList;
      setItems(nextList);

      const nextStats = mergeBatchStats(statsRef.current, res.stats, false);
      statsRef.current = nextStats;
      setStats(nextStats);

      const nextCur =
        typeof res.next_cursor === 'number' ? res.next_cursor : cursor + incoming.length;
      const more = Boolean(res.has_more) && (nextCur > cursor || incoming.length > 0);
      nextCursorRef.current = nextCur;
      setHasMore(more);
    } catch (err: unknown) {
      if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
      onNotify(err instanceof Error ? err.message : '加载更多资源失败', 'error');
    } finally {
      if (seq === searchSeqRef.current) {
        loadingMoreLockRef.current = false;
        setLoadingMore(false);
      }
    }
  }, [autoFilling, hasMore, onNotify, searching]);

  useEffect(() => {
    if (
      externalSearch?.nonce &&
      externalSearch.nonce !== lastExternalNonceRef.current &&
      externalSearch.kw.trim()
    ) {
      lastExternalNonceRef.current = externalSearch.nonce;
      runSearch(externalSearch.kw.trim(), false, externalSearch.posterUrl || '');
      onConsumeExternalSearch?.();
    }
  }, [externalSearch?.nonce, externalSearch?.kw, externalSearch?.posterUrl, runSearch, onConsumeExternalSearch]);

  useEffect(() => {
    const el = loadMoreSentinelRef.current;
    if (!el || !hasSearched || !hasMore || searching || autoFilling) return;
    if (typeof IntersectionObserver === 'undefined') return;

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          loadMore();
        }
      },
      { rootMargin: '240px' }
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasSearched, hasMore, searching, autoFilling, items.length, loadMore]);

  const dropDeadIfMatched = useCallback((url: string, err: unknown) => {
    const msg = err instanceof Error ? err.message : String(err || '');
    const low = msg.toLowerCase();
    if (
      low.includes('41012') ||
      low.includes('41004') ||
      low.includes('41010') ||
      low.includes('41011') ||
      low.includes('http 404') ||
      msg.includes('失效') ||
      msg.includes('已取消') ||
      msg.includes('不存在') ||
      msg.includes('已过期')
    ) {
      setItems((prev) => prev.filter((it) => it.url !== url));
      setExpandedURL((prev) => (prev === url ? null : prev));
    }
  }, []);

  const handleToggleInspect = useCallback(
    async (item: SearchItem) => {
      if (guestSearchBlocked) {
        onNotify('管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
        onOpenAuth();
        return;
      }
      if (expandedURLRef.current === item.url) {
        setExpandedURL(null);
        return;
      }
      setExpandedURL(item.url);
      if (inspectedFilesRef.current[item.url]) return;

      setInspectingURL(item.url);
      try {
        const res = await api.inspectShare(item.url, item.password);
        const files = res.files || [];
        if (!files.some((f) => f.is_video)) {
          const hasUnexpandedDir = Boolean(res.truncated) || files.some((f) => f.is_dir);
          if (hasUnexpandedDir) {
            setInspectedFiles((prev) => ({ ...prev, [item.url]: files }));
            onNotify('目录层级过深或子目录过多，暂未完全展开，已保留该结果');
            return;
          }
          setItems((prev) => prev.filter((it) => it.url !== item.url));
          setExpandedURL((prev) => (prev === item.url ? null : prev));
          onNotify('该分享链接不含可播放视频文件，已自动移除');
          return;
        }
        setInspectedFiles((prev) => ({ ...prev, [item.url]: files }));
      } catch (err: unknown) {
        if (err instanceof ApiError && err.errCode === 'guest_search_disabled') {
          onNotify(err.message || '管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
          setExpandedURL(null);
          onOpenAuth();
          return;
        }
        dropDeadIfMatched(item.url, err);
        onNotify(err instanceof Error ? err.message : '解析分享文件列表失败', 'error');
        setExpandedURL(null);
      } finally {
        setInspectingURL(null);
      }
    },
    [dropDeadIfMatched, guestSearchBlocked, onNotify, onOpenAuth]
  );

  const openManualDialog = useCallback(() => {
    if (guestSearchBlocked) {
      onNotify('管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
      onOpenAuth();
      return;
    }
    setManualOpen(true);
  }, [guestSearchBlocked, onNotify, onOpenAuth]);

  const handleManualParse = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (manualParsing) return;
    if (guestSearchBlocked) {
      onNotify('管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
      onOpenAuth();
      return;
    }
    const { url, pwd } = parseManualShareInput(manualUrl, manualPwd);
    if (!url) {
      onNotify('请粘贴有效的夸克分享链接', 'error');
      return;
    }
    setManualParsing(true);
    try {
      const res = await api.inspectShare(url, pwd);
      const files = res.files || [];
      const hasVideo = files.some((f) => f.is_video);
      const hasDir = files.some((f) => f.is_dir);
      if (files.length === 0) {
        onNotify('分享目录为空或未解析到任何文件', 'error');
        return;
      }
      if (!hasVideo && !hasDir) {
        onNotify('该分享链接不含可播放视频文件', 'error');
        return;
      }
      const title = deriveManualTitle(res.title || '', files);
      const videos = files.filter((f) => f.is_video);
      const totalSize = videos.reduce((sum, f) => sum + (Number(f.size) || 0), 0);
      const manualItem: SearchItem = {
        url,
        password: pwd,
        title,
        source: MANUAL_SOURCE,
        datetime: formatNowLabel(),
        tags: deriveManualTags(title, files),
        score: 0,
        episode_count: videos.length > 0 ? videos.length : undefined,
        share_size: totalSize > 0 ? totalSize : undefined,
        unit_size_bytes:
          totalSize > 0 && videos.length > 0 ? Math.round(totalSize / videos.length) : undefined,
        verified: true,
      };
      setInspectedFiles((prev) => ({ ...prev, [url]: files }));
      setExpandedURL(url);
      setItems((prev) => [manualItem, ...prev.filter((it) => it.url !== url)]);
      setHasSearched(true);
      setResultFilter('all');
      setManualOpen(false);
      setManualUrl('');
      setManualPwd('');
      onNotify(
        hasVideo
          ? `已解析「${title}」，已加入结果列表`
          : '已解析到子目录，展开后可继续查看视频文件'
      );
    } catch (err: unknown) {
      if (err instanceof ApiError && err.errCode === 'guest_search_disabled') {
        onNotify(err.message || '管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
        setManualOpen(false);
        onOpenAuth();
        return;
      }
      onNotify(err instanceof Error ? err.message : '解析分享链接失败', 'error');
    } finally {
      setManualParsing(false);
    }
  };

  const handlePreview = useCallback(
    async (
      item: SearchItem,
      fileIds?: string[],
      fileTitle?: string,
      customBusyKey?: string,
      folderCtx?: ShareFolderContext
    ) => {
      const key = customBusyKey || (fileIds?.length ? `${item.url}#ep:${fileIds[0]}` : item.url);
      setPreparingKey(key);
      try {
        let sibVideos = folderCtx?.siblingVideos;
        let sibSubs = folderCtx?.siblingSubtitles;
        const folderName = folderCtx?.folderName;
        // 如果未先展开「选集」直接点极速预览，也优先复用已缓存目录列表
        const cachedFiles = inspectedFilesRef.current[item.url];
        if (!sibVideos && cachedFiles) {
          sibVideos = cachedFiles.filter((f) => f.is_video);
          sibSubs = cachedFiles.filter(
            (f) => f.is_subtitle || /\.(srt|ass|ssa|vtt)$/i.test(f.file_name || '')
          );
        }
        const prepared = await api.preparePreview({
          share_url: item.url,
          share_pwd: item.password,
          file_ids: fileIds,
          title_hint: fileTitle || item.title,
        });
        const activeSearchKw = activeQueryRef.current.trim();
        const isManualItem = item.source === MANUAL_SOURCE;
        onOpenTheater({
          prepared,
          siblingVideos: sibVideos,
          siblingSubtitles: sibSubs,
          folderName: isManualItem ? folderName || item.title : activeSearchKw || folderName || item.title,
          folderPath: folderCtx?.folderPath,
          posterPath: isManualItem ? undefined : activeSearchPosterUrlRef.current || undefined,
          preferredSubtitleName: folderCtx?.preferredSubtitleName,
          preferredSubtitleFid: folderCtx?.preferredSubtitleFid,
        });
      } catch (err: unknown) {
        if (err instanceof ApiError && err.errCode === 'guest_limit_reached') {
          setGuestLimitModal({
            message: err.message,
            shareUrl: item.url,
            sharePwd: item.password,
          });
          return;
        }
        dropDeadIfMatched(item.url, err);
        onNotify(err instanceof Error ? err.message : '临时转存预览失败', 'error');
      } finally {
        setPreparingKey(null);
      }
    },
    [dropDeadIfMatched, onNotify, onOpenTheater]
  );

  const handleCollectFolder = useCallback(
    async (
      item: SearchItem,
      fileIds: string[],
      folderTitle: string,
      busyKey: string,
      subPath?: string
    ) => {
      if (!user.authenticated) {
        onOpenAuth();
        return;
      }
      setCollectingKey(busyKey);
      try {
        const res = await api.collectShareDirect({
          share_url: item.url,
          share_pwd: item.password,
          file_ids: fileIds,
          title: folderTitle || item.title,
          share_sub_path: subPath || '',
        });
        onCollectedFolder?.(res.media_item.title);
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '收藏子文件夹失败', 'error');
      } finally {
        setCollectingKey(null);
      }
    },
    [onCollectedFolder, onNotify, onOpenAuth, user.authenticated]
  );

  const filteredItems = useMemo(() => {
    if (resultFilter === 'all') return items;
    const searchText = (it: SearchItem) => `${it.title || ''} ${(it.tags || []).join(' ')}`;

    if (resultFilter === 'smooth') {
      return items
        .filter((it) => {
          const txt = searchText(it);
          if (/remux/i.test(txt)) return false;
          const sz = getPlayableSizeBytes(it);
          return sz > 0 && sz <= FIFTEEN_GB_BYTES;
        })
        .sort((a, b) => {
          const vDiff = (b.verified ? 1 : 0) - (a.verified ? 1 : 0);
          if (vDiff !== 0) return vDiff;
          const sa = getPlayableSizeBytes(a);
          const sb = getPlayableSizeBytes(b);
          const aReasonable = sa >= TWO_HUNDRED_MB_BYTES ? 0 : 1;
          const bReasonable = sb >= TWO_HUNDRED_MB_BYTES ? 0 : 1;
          if (aReasonable !== bReasonable) return aReasonable - bReasonable;
          return sa - sb;
        });
    }

    if (resultFilter === '4k') {
      return items
        .filter((it) => /4k|2160p|高码/i.test(searchText(it)))
        .sort((a, b) => {
          const vDiff = (b.verified ? 1 : 0) - (a.verified ? 1 : 0);
          if (vDiff !== 0) return vDiff;
          return getSortTotalBytes(b) - getSortTotalBytes(a);
        });
    }

    if (resultFilter === 'dolby') {
      return items.filter((it) => /杜比|dovi|dolby|hdr/i.test(searchText(it)));
    }

    if (resultFilter === 'latest') {
      return [...items].sort((a, b) => {
        const vDiff = (b.verified ? 1 : 0) - (a.verified ? 1 : 0);
        if (vDiff !== 0) return vDiff;
        return parseSearchDatetimeMs(b.datetime) - parseSearchDatetimeMs(a.datetime);
      });
    }

    return items;
  }, [items, resultFilter]);

  return (
    <div className="max-w-6xl mx-auto pb-10 space-y-5">
      {/* Top Hero Bento Grid (when idle) OR Compact Search Bar (after search) */}
      <AnimatePresence mode="wait">
        {!hasSearched ? (
          <motion.div
            key="hero-bento"
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -12, scale: 0.985 }}
            transition={{ type: 'spring', stiffness: 360, damping: 32 }}
            className="space-y-5"
          >
            <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
              {/* Left Main Greeting + Spotlight Bento Card */}
              <div className="lg:col-span-8 bento-card rounded-[26px] p-6 sm:p-7 flex flex-col justify-between gap-6">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div>
                    <div className="text-[12px] text-[var(--text-tertiary)] font-medium">{todayLabel}</div>
                    <h1 className="text-[26px] sm:text-[30px] font-bold tracking-tight mt-1">
                      {greeting}，{user.authenticated ? user.display_name || user.username : '月光映'}
                    </h1>
                  </div>
                  <span className="px-3 py-1 rounded-full bg-[#2563EB]/10 text-[#2563EB] dark:text-[#60A5FA] text-[12px] font-medium inline-flex items-center gap-1.5">
                    <Sparkles className="w-3.5 h-3.5" />
                    云端 4K 阅后即焚
                  </span>
                </div>

                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    runSearch(query, false);
                  }}
                >
                  <div className="rounded-2xl bg-[var(--surface-subtle)] border border-[var(--border-hairline)] px-3 sm:px-4 py-2.5 sm:py-3 flex items-center gap-2 sm:gap-3 focus-within:ring-2 focus-within:ring-[#2563EB]/45 focus-within:bg-white/90 dark:focus-within:bg-white/10 transition-all">
                    <Search className="w-5 h-5 text-[#2563EB] shrink-0" />
                    <input
                      ref={inputRef}
                      type="text"
                      value={query}
                      disabled={guestSearchBlocked}
                      onChange={(e) => setQuery(e.target.value)}
                      placeholder={
                        guestSearchBlocked
                          ? '游客搜片已关闭，请先登录后搜索'
                          : isNarrow
                            ? '搜索电影、剧集、4K 资源...'
                            : '搜索电影、剧集、4K 原盘 / 杜比视界...'
                      }
                      className="w-full min-w-0 bg-transparent text-[15px] outline-none placeholder:text-[var(--text-tertiary)] disabled:cursor-not-allowed"
                    />
                    {!guestSearchBlocked && (
                      <kbd className="hidden sm:inline-flex px-2 py-0.5 text-[11px] text-[var(--text-tertiary)] bg-white/70 dark:bg-white/10 rounded-md border border-black/5 dark:border-white/10">
                        ⌘K
                      </kbd>
                    )}
                    <MacButton type="submit" variant="primary" size="sm">
                      {guestSearchBlocked ? '登录后搜片' : '搜片'}
                    </MacButton>
                  </div>
                </form>

                <div className="flex items-center justify-end">
                  <button
                    type="button"
                    onClick={openManualDialog}
                    className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-secondary)] hover:text-[#2563EB] dark:hover:text-[#60A5FA] transition-colors cursor-pointer"
                  >
                    <Link2 className="w-3.5 h-3.5" />
                    已有夸克分享链接？手动解析添加
                  </button>
                </div>

                {guestSearchBlocked && (
                  <div className="rounded-2xl bg-amber-500/10 border border-amber-500/25 px-4 py-3 flex flex-wrap items-center justify-between gap-2.5">
                    <div className="flex items-center gap-2 min-w-0 text-[12.5px] text-amber-700 dark:text-amber-300">
                      <Lock className="w-4 h-4 shrink-0" />
                      <span>管理员已关闭游客搜片与分享解析功能，请登录后使用。</span>
                    </div>
                    <MacButton variant="primary" size="sm" onClick={onOpenAuth}>
                      立即登录
                    </MacButton>
                  </div>
                )}

                {searchHistory.length > 0 && (
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
                        <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)]" />
                        最近搜索
                      </span>
                      <button
                        type="button"
                        onClick={clearHistory}
                        className="text-[11.5px] text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer px-1.5 py-0.5 rounded-md"
                      >
                        清空
                      </button>
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {searchHistory.map((kw) => (
                        <div
                          key={kw}
                          className="inline-flex items-center rounded-full subtle-chip border border-[var(--border-hairline)] hover:border-[#2563EB]/35 transition-colors group max-w-full"
                        >
                          <button
                            type="button"
                            onClick={() => runSearch(kw, false)}
                            title={kw}
                            className="pl-3 pr-1 py-1.5 sm:py-1 text-[12px] text-[var(--text-secondary)] group-hover:text-[var(--text-primary)] truncate max-w-[200px] sm:max-w-[240px] cursor-pointer"
                          >
                            {kw}
                          </button>
                          <button
                            type="button"
                            aria-label={`删除搜索历史 ${kw}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              removeHistory(kw);
                            }}
                            className="pr-2 pl-1 py-1.5 sm:py-1 text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer shrink-0 flex items-center justify-center"
                          >
                            <X className="w-3 h-3" />
                          </button>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 pt-1">
                  {[
                    { label: '搜索插件', value: publicStats?.plugin_count ?? 112 },
                    { label: '聚合频道', value: publicStats?.channel_count ?? 140 },
                    { label: '直连规格', value: '4K 302' },
                    { label: 'NAS 代理流量', value: '0 MB' },
                  ].map((m) => (
                    <div key={m.label} className="subtle-chip rounded-2xl px-3.5 py-2.5">
                      <div className="text-[11px] text-[var(--text-tertiary)]">{m.label}</div>
                      <div className="text-[20px] font-bold tracking-tight mt-0.5">{m.value}</div>
                    </div>
                  ))}
                </div>
              </div>

              {/* Right Engine Status Bento Card */}
              <div className="lg:col-span-4 bento-card rounded-[26px] p-6 flex flex-col justify-between gap-4">
                <div className="flex items-center justify-between">
                  <span className="text-[13px] font-semibold">云端观影引擎</span>
                  <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-emerald-500">
                    <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse" />
                    {publicStats?.tg_reachable === false ? '插件在线' : '全通道就绪'}
                  </span>
                </div>

                <div className="flex items-center gap-4 py-1">
                  <div className="relative w-16 h-16 shrink-0">
                    <svg viewBox="0 0 64 64" className="w-full h-full -rotate-90">
                      <circle cx="32" cy="32" r="26" stroke="currentColor" strokeOpacity="0.1" strokeWidth="6" fill="none" />
                      <motion.circle
                        cx="32"
                        cy="32"
                        r="26"
                        stroke="#2563EB"
                        strokeWidth="6"
                        strokeLinecap="round"
                        fill="none"
                        strokeDasharray={163.36}
                        initial={{ strokeDashoffset: 163.36 }}
                        animate={{ strokeDashoffset: 163.36 * 0.08 }}
                        transition={{ duration: 0.9, ease: 'easeOut' }}
                      />
                    </svg>
                    <div className="absolute inset-0 flex items-center justify-center text-[12px] font-bold">
                      4K
                    </div>
                  </div>
                  <div className="space-y-1 text-[12px]">
                    <div className="font-semibold">QuarkTV 302 极速直连</div>
                    <p className="text-[11px] text-[var(--text-secondary)] leading-relaxed">
                      搜索后临时转存试看，关闭即刻清除网盘与回收站；收藏才刮削入库。
                    </p>
                  </div>
                </div>

                <div className="flex gap-2">
                  {user.authenticated ? (
                    <>
                      <MacButton className="flex-1" size="sm" onClick={() => onNavigate('library')}>
                        <Film className="w-3.5 h-3.5 text-[#2563EB]" /> 我的影库
                      </MacButton>
                      <MacButton className="flex-1" size="sm" onClick={() => onNavigate('history')}>
                        <Clock className="w-3.5 h-3.5 text-amber-500" /> 继续观看
                      </MacButton>
                    </>
                  ) : (
                    <MacButton variant="primary" className="w-full" size="sm" onClick={onOpenAuth}>
                      <ShieldCheck className="w-3.5 h-3.5" /> 登录开通私人影库与追更
                    </MacButton>
                  )}
                </div>
              </div>
            </div>
          </motion.div>
        ) : (
          <motion.div
            key="search-results"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="space-y-4"
          >
            {/* Compact Top Search Bar + History Dropdown */}
            <div ref={searchBarRef} className="relative z-30">
              <div className="bento-card rounded-2xl p-3 flex flex-wrap items-center justify-between gap-2.5 sm:gap-3">
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    setHistoryOpen(false);
                    inputRef.current?.blur();
                    runSearch(query, false);
                  }}
                  className="flex-1 min-w-[200px] flex items-center gap-2.5 px-2"
                >
                  {searching ? (
                    <Loader2 className="w-4 h-4 text-[#2563EB] animate-spin shrink-0" />
                  ) : (
                    <Search className="w-4 h-4 text-[#2563EB] shrink-0" />
                  )}
                  <input
                    ref={inputRef}
                    type="text"
                    value={query}
                    onFocus={() => {
                      if (searchHistory.length > 0) setHistoryOpen(true);
                    }}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder="继续搜索夸克影视资源..."
                    className="w-full min-w-0 bg-transparent text-[14px] outline-none"
                  />
                </form>

                <div className="flex items-center gap-2 flex-wrap">
                  {stats && (
                    <div className="hidden sm:flex items-center gap-2 text-[12px] text-[var(--text-secondary)] px-1">
                      <span>
                        命中 <strong className="text-[#2563EB]">{stats.total}</strong> 条
                      </span>
                      {typeof stats.verified_count === 'number' && stats.verified_count > 0 && (
                        <span className="px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 font-medium">
                          已验活 {stats.verified_count}
                        </span>
                      )}
                      {typeof stats.filtered_invalid === 'number' && stats.filtered_invalid > 0 && (
                        <span className="px-2 py-0.5 rounded-full bg-amber-500/12 text-amber-600 dark:text-amber-300 font-medium">
                          已过滤 {stats.filtered_invalid} 条失效链接
                        </span>
                      )}
                    </div>
                  )}
                  {autoFilling && (
                    <span className="hidden md:inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-[#2563EB]/10 text-[#2563EB] dark:text-[#60A5FA] text-[11.5px] font-medium">
                      <Loader2 className="w-3 h-3 animate-spin" />
                      后台补齐更多资源中… 已就绪 {items.length} 条
                    </span>
                  )}
                  <MacButton size="sm" onClick={openManualDialog} disabled={searching}>
                    <Link2 className="w-3.5 h-3.5" />
                    手动解析
                  </MacButton>
                  <MacButton size="sm" onClick={() => runSearch(query, true)} disabled={searching}>
                    <RefreshCw className={`w-3.5 h-3.5 ${searching ? 'animate-spin' : ''}`} />
                    刷新
                  </MacButton>
                  <MacButton size="sm" onClick={clearSearchResults}>
                    返回
                  </MacButton>
                </div>

                {/* Mobile compact stats & background autofill status */}
                {(stats || autoFilling) && (
                  <div className="flex sm:hidden w-full items-center flex-wrap gap-1.5 px-2 pt-0.5 text-[11px] text-[var(--text-secondary)]">
                    {stats && (
                      <>
                        <span>
                          命中 <strong className="text-[#2563EB]">{stats.total}</strong>
                        </span>
                        {typeof stats.verified_count === 'number' && stats.verified_count > 0 && (
                          <span className="px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 font-medium">
                            已验活 {stats.verified_count}
                          </span>
                        )}
                        {typeof stats.filtered_invalid === 'number' && stats.filtered_invalid > 0 && (
                          <span className="px-2 py-0.5 rounded-full bg-amber-500/12 text-amber-600 dark:text-amber-300 font-medium">
                            过滤失效 {stats.filtered_invalid}
                          </span>
                        )}
                      </>
                    )}
                    {autoFilling && (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-[#2563EB]/10 text-[#2563EB] dark:text-[#60A5FA] font-medium">
                        <Loader2 className="w-3 h-3 animate-spin" />
                        补齐中 · 已就绪 {items.length} 条
                      </span>
                    )}
                  </div>
                )}
              </div>

              {/* Search History Dropdown */}
              <AnimatePresence>
                {historyOpen && searchHistory.length > 0 && (
                  <motion.div
                    initial={{ opacity: 0, y: -6, scale: 0.985 }}
                    animate={{ opacity: 1, y: 0, scale: 1 }}
                    exit={{ opacity: 0, y: -6, scale: 0.985 }}
                    transition={{ type: 'spring', stiffness: 420, damping: 32 }}
                    className="absolute left-0 right-0 top-full mt-2 z-30 rounded-2xl glass-sheet border border-[var(--border-hairline)] shadow-2xl p-2.5 sm:p-3"
                  >
                    <div className="flex items-center justify-between gap-2 px-1.5 pb-2 border-b border-[var(--border-hairline)]">
                      <span className="inline-flex items-center gap-1.5 text-[11.5px] font-medium text-[var(--text-secondary)]">
                        <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)]" />
                        最近搜索
                      </span>
                      <button
                        type="button"
                        onClick={clearHistory}
                        className="text-[11.5px] text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer px-1.5 py-0.5 rounded-md"
                      >
                        清空
                      </button>
                    </div>
                    <div className="mt-1.5 max-h-60 overflow-y-auto space-y-1">
                      {searchHistory.map((kw) => (
                        <div
                          key={kw}
                          className="flex items-center justify-between gap-2 rounded-xl hover:bg-white/75 dark:hover:bg-white/10 transition-colors group"
                        >
                          <button
                            type="button"
                            onClick={() => {
                              setHistoryOpen(false);
                              inputRef.current?.blur();
                              runSearch(kw, false);
                            }}
                            className="flex-1 min-w-0 flex items-center gap-2 px-2.5 py-2 sm:py-1.5 text-left text-[13px] text-[var(--text-primary)] cursor-pointer"
                          >
                            <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
                            <span className="truncate">{kw}</span>
                          </button>
                          <button
                            type="button"
                            aria-label={`删除搜索历史 ${kw}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              removeHistory(kw);
                            }}
                            className="p-2 sm:p-1.5 mr-1 rounded-lg text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 hover:bg-rose-500/10 transition-colors cursor-pointer shrink-0"
                          >
                            <X className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>
            </div>

            {searching && items.length === 0 && (
              <div className="space-y-3">
                <div className="bento-card rounded-2xl p-4 sm:px-5 sm:py-4 space-y-3">
                  <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2.5">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <span className="relative flex h-2.5 w-2.5 shrink-0">
                        <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-[#2563EB] opacity-65" />
                        <span className="relative inline-flex rounded-full h-2.5 w-2.5 bg-[#2563EB]" />
                      </span>
                      <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] shrink-0" />
                      <span className="text-[13px] sm:text-[13.5px] font-medium text-[var(--text-primary)] truncate">
                        {SEARCH_STAGE_STEPS[searchStage].text}
                      </span>
                    </div>

                    <div className="grid grid-cols-3 sm:inline-flex items-center gap-1.5 w-full sm:w-auto shrink-0">
                      {SEARCH_STAGE_STEPS.map((step, idx) => {
                        const isDone = idx < searchStage;
                        const isCurrent = idx === searchStage;
                        return (
                          <span
                            key={step.label}
                            className={`inline-flex items-center justify-center gap-1 px-2 sm:px-2.5 py-1 rounded-full text-[11px] font-medium border whitespace-nowrap transition-colors duration-300 ${
                              isDone
                                ? 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 border-emerald-500/25'
                                : isCurrent
                                ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border-[#2563EB]/25'
                                : 'subtle-chip text-[var(--text-tertiary)] border-[var(--border-hairline)]'
                            }`}
                          >
                            {isDone ? (
                              <Check className="w-3 h-3 shrink-0" />
                            ) : (
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                  isCurrent ? 'bg-[#2563EB] animate-pulse' : 'bg-current opacity-40'
                                }`}
                              />
                            )}
                            <span>{step.label}</span>
                          </span>
                        );
                      })}
                    </div>
                  </div>

                  <div className="relative h-1.5 w-full rounded-full bg-slate-900/[0.06] dark:bg-white/[0.08] overflow-hidden">
                    <div
                      className="absolute inset-y-0 left-0 rounded-full bg-[#2563EB]/25 transition-[width] duration-700 ease-out"
                      style={{ width: searchStage === 0 ? '34%' : searchStage === 1 ? '68%' : '92%' }}
                    />
                    <div className="absolute inset-y-0 left-0 w-1/3 rounded-full bg-gradient-to-r from-transparent via-[#3B82F6] to-sky-400 search-flow-bar" />
                  </div>
                </div>

                <div className="space-y-2.5" aria-hidden="true">
                  {SKELETON_TITLE_WIDTHS.map((titleWidth, idx) => (
                    <div
                      key={idx}
                      className="bento-card rounded-2xl p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3"
                    >
                      <div className="min-w-0 flex-1 space-y-2.5 animate-pulse">
                        <div
                          className={`h-4 sm:h-[18px] max-w-full rounded-lg bg-slate-900/[0.08] dark:bg-white/[0.1] ${titleWidth}`}
                        />
                        <div className="flex items-center flex-wrap gap-1.5">
                          <div className="h-5 w-14 rounded-md bg-emerald-500/12" />
                          <div className="h-5 w-20 rounded-md bg-violet-500/12" />
                          <div className="h-5 w-12 rounded-md bg-[#2563EB]/12" />
                          <div className="h-5 w-16 rounded-md bg-slate-900/[0.06] dark:bg-white/[0.08]" />
                        </div>
                      </div>
                      <div className="flex items-center gap-2 shrink-0 animate-pulse">
                        <div className="h-8 flex-1 sm:flex-none sm:w-24 rounded-xl bg-[#2563EB]/14" />
                        <div className="h-8 flex-1 sm:flex-none sm:w-24 rounded-xl bg-slate-900/[0.06] dark:bg-white/[0.08]" />
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {!searching && autoFilling && items.length === 0 && (
              <div className="bento-card rounded-3xl py-16 flex flex-col items-center justify-center gap-2.5 text-[14px] text-[var(--text-secondary)]">
                <Loader2 className="w-5 h-5 animate-spin text-[#2563EB]" />
                <span>正在后台验活补齐有效影视资源...</span>
              </div>
            )}

            {!searching && !autoFilling && items.length === 0 && (
              <div className="bento-card rounded-3xl py-16 px-4 text-center space-y-3 text-[14px] text-[var(--text-secondary)]">
                <p>未找到相关夸克资源，可尝试更换关键词或点击刷新</p>
                <MacButton variant="primary" size="sm" onClick={openManualDialog}>
                  <Link2 className="w-3.5 h-3.5" />
                  已有分享链接？手动解析添加
                </MacButton>
              </div>
            )}

            {items.length > 0 && (
              <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap no-scrollbar pb-0.5">
                {SEARCH_FILTER_OPTIONS.map((opt) => {
                  const active = resultFilter === opt.id;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => setResultFilter(opt.id)}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium shrink-0 whitespace-nowrap inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
                        active
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      }`}
                    >
                      <span>{opt.label}</span>
                      {active && opt.id !== 'all' && (
                        <span className="px-1.5 py-0.5 rounded-full bg-white/20 text-[10px] leading-none tabular-nums">
                          {filteredItems.length}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            )}

            {items.length > 0 && filteredItems.length === 0 ? (
              <div className="bento-card rounded-3xl py-12 px-4 text-center space-y-3">
                <p className="text-[14px] text-[var(--text-secondary)]">
                  当前「{SEARCH_FILTER_OPTIONS.find((o) => o.id === resultFilter)?.label}」筛选下暂无匹配资源（共搜到 {items.length} 条）
                </p>
                <MacButton variant="primary" size="sm" onClick={() => setResultFilter('all')}>
                  返回综合推荐
                </MacButton>
              </div>
            ) : (
              <div className="space-y-2.5">
                {filteredItems.map((item) => {
                  const isExpanded = expandedURL === item.url;
                  return (
                    <SearchResultCard
                      key={item.url}
                      item={item}
                      isNarrow={isNarrow}
                      isExpanded={isExpanded}
                      isInspecting={isExpanded && inspectingURL === item.url}
                      files={inspectedFiles[item.url] ?? EMPTY_FILES}
                      isCopied={copiedUrl === item.url}
                      preparingKey={isExpanded ? preparingKey : null}
                      collectingKey={isExpanded ? collectingKey : null}
                      onToggleInspect={handleToggleInspect}
                      onCopy={handleCopyItem}
                      onPreviewFiles={handlePreview}
                      onCollectFolder={handleCollectFolder}
                    />
                  );
                })}
              </div>
            )}

            {items.length > 0 && (
              <div className="pt-2 flex flex-col items-center justify-center gap-2">
                {hasMore && !autoFilling && !searching && (
                  <div ref={loadMoreSentinelRef} className="w-full h-1" aria-hidden="true" />
                )}
                {autoFilling ? (
                  <div className="inline-flex items-center gap-2 px-4 py-2 rounded-full subtle-chip border border-[var(--border-hairline)] text-[12px] text-[var(--text-secondary)]">
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2563EB]" />
                    <span>后台补齐更多资源中… 已就绪 {items.length} 条</span>
                  </div>
                ) : loadingMore ? (
                  <div className="inline-flex items-center gap-2 px-4 py-2 rounded-full subtle-chip border border-[var(--border-hairline)] text-[12.5px] text-[var(--text-secondary)] shadow-sm">
                    <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
                    <span>正在验活加载更多资源...</span>
                  </div>
                ) : hasMore ? (
                  <MacButton variant="secondary" size="sm" onClick={() => loadMore()}>
                    加载更多资源
                  </MacButton>
                ) : (
                  !searching && (
                    <div className="py-2 text-[12px] text-[var(--text-tertiary)] text-center">
                      已展示全部有效影视资源（共 {items.length} 条）
                    </div>
                  )
                )}
              </div>
            )}
          </motion.div>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {manualOpen && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => {
              if (!manualParsing) setManualOpen(false);
            }}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-lg rounded-3xl glass-sheet border border-[var(--border-hairline)] p-5 sm:p-6 space-y-4 shadow-2xl max-h-[90dvh] overflow-y-auto"
            >
              <div className="flex items-start gap-3">
                <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                  <Link2 className="w-5 h-5" />
                </div>
                <div className="min-w-0">
                  <h3 className="text-[16px] font-bold">手动解析夸克分享</h3>
                  <p className="text-[12px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
                    粘贴分享链接（可一并粘贴提取码文字），解析后会和搜片结果一样支持展开选集、预览和收藏。
                  </p>
                </div>
              </div>

              <form onSubmit={handleManualParse} className="space-y-3">
                <label className="block space-y-1.5">
                  <span className="text-[12px] font-medium text-[var(--text-secondary)]">夸克分享链接</span>
                  <textarea
                    value={manualUrl}
                    onChange={(e) => setManualUrl(e.target.value)}
                    rows={3}
                    autoFocus
                    placeholder="https://pan.quark.cn/s/... 提取码: xxxx"
                    className="w-full resize-none rounded-2xl bg-[var(--surface-subtle)] border border-[var(--border-hairline)] px-3.5 py-2.5 text-[13px] outline-none focus:ring-2 focus:ring-[#2563EB]/45 transition-shadow"
                  />
                </label>
                <label className="block space-y-1.5">
                  <span className="text-[12px] font-medium text-[var(--text-secondary)]">提取码（可选）</span>
                  <input
                    type="text"
                    value={manualPwd}
                    onChange={(e) => setManualPwd(e.target.value)}
                    placeholder="如 abcd（未填时会自动从上方文字识别）"
                    className="w-full rounded-2xl bg-[var(--surface-subtle)] border border-[var(--border-hairline)] px-3.5 py-2.5 text-[13px] outline-none focus:ring-2 focus:ring-[#2563EB]/45 transition-shadow"
                  />
                </label>
                <div className="flex items-center justify-end gap-2 pt-1">
                  <MacButton
                    type="button"
                    variant="secondary"
                    size="sm"
                    disabled={manualParsing}
                    onClick={() => setManualOpen(false)}
                  >
                    取消
                  </MacButton>
                  <MacButton type="submit" variant="primary" size="sm" disabled={manualParsing}>
                    {manualParsing ? (
                      <>
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        正在解析...
                      </>
                    ) : (
                      <>
                        <Link2 className="w-3.5 h-3.5" />
                        解析并加入列表
                      </>
                    )}
                  </MacButton>
                </div>
              </form>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {guestLimitModal && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => setGuestLimitModal(null)}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-md rounded-3xl glass-sheet border border-[var(--border-hairline)] p-6 space-y-4 shadow-2xl"
            >
              <div className="flex items-center gap-3">
                <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                  <Lock className="w-5 h-5" />
                </div>
                <div>
                  <h3 className="text-[15px] font-bold">游客试看额度已达上限</h3>
                  <p className="text-[12px] text-[var(--text-secondary)] mt-0.5">{guestLimitModal.message}</p>
                </div>
              </div>
              <div className="flex flex-wrap items-center justify-end gap-2 pt-2">
                <MacButton
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    handleCopyQuarkLink(guestLimitModal.shareUrl, guestLimitModal.sharePwd);
                    setGuestLimitModal(null);
                  }}
                >
                  <Copy className="w-3.5 h-3.5" />
                  复制原夸克链接
                </MacButton>
                <MacButton
                  variant="primary"
                  size="sm"
                  onClick={() => {
                    setGuestLimitModal(null);
                    onOpenAuth();
                  }}
                >
                  登录解锁无限 4K
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
};