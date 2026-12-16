import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'framer-motion';
import {
  Check,
  ChevronDown,
  Copy,
  Filter,
  Loader2,
  RefreshCw,
  RotateCcw,
  Search,
  Trash2,
  User,
  X,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import type {
  LogDaySummary,
  LogFacets,
  LogLevel,
  LogLevelCounts,
  LogRecord,
} from '../types';
import { copyToClipboard } from '../utils/clipboard';
import { MacButton, MacSegmented } from './MacControls';

interface AdminLogsPanelProps {
  onNotify: (msg: string, type?: 'error') => void;
}

type DatePreset = 'today' | '3d' | '7d' | '14d' | 'all' | 'custom';
type LogCategory = 'all' | 'server' | 'player';

const PAGE_SIZE = 100;
const EMPTY_COUNTS: LogLevelCounts = { all: 0, action: 0, warn: 0, error: 0 };
const EMPTY_FACETS: LogFacets = { modules: [], users: [] };

const DESKTOP_DATE_PRESETS: Array<{ id: Exclude<DatePreset, 'custom'>; label: string }> = [
  { id: 'today', label: '今天' },
  { id: '3d', label: '近 3 天' },
  { id: '7d', label: '近 7 天' },
  { id: '14d', label: '近 14 天' },
  { id: 'all', label: '全部' },
];

const MOBILE_DATE_PRESETS: Array<{ id: Exclude<DatePreset, 'custom' | '14d'>; label: string }> = [
  { id: 'today', label: '今天' },
  { id: '3d', label: '近 3 天' },
  { id: '7d', label: '近 7 天' },
  { id: 'all', label: '全部' },
];

const CATEGORY_OPTIONS: Array<{ id: LogCategory; label: string }> = [
  { id: 'all', label: '全部来源' },
  { id: 'server', label: '系统服务' },
  { id: 'player', label: '播放诊断' },
];

function formatLocalDate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

function getLocalToday(): string {
  return formatLocalDate(new Date());
}

function addDays(dateStr: string, delta: number): string {
  const parts = dateStr.split('-').map(Number);
  if (parts.length !== 3 || parts.some(Number.isNaN)) return dateStr;
  const d = new Date(parts[0], parts[1] - 1, parts[2]);
  d.setDate(d.getDate() + delta);
  return formatLocalDate(d);
}

function resolvePresetRange(
  preset: Exclude<DatePreset, 'custom'>,
  days: LogDaySummary[],
  todayStr: string
): { start: string; end: string } {
  switch (preset) {
    case 'today':
      return { start: todayStr, end: todayStr };
    case '3d':
      return { start: addDays(todayStr, -2), end: todayStr };
    case '7d':
      return { start: addDays(todayStr, -6), end: todayStr };
    case '14d':
      return { start: addDays(todayStr, -13), end: todayStr };
    case 'all': {
      if (days.length > 0) {
        const sorted = days.map((d) => d.date).filter(Boolean).sort();
        if (sorted.length > 0) {
          return { start: sorted[0], end: sorted[sorted.length - 1] };
        }
      }
      return { start: addDays(todayStr, -59), end: todayStr };
    }
  }
}

function formatLogTime(ts: string, showDate: boolean): string {
  if (!ts) return '—';
  const spaceIdx = ts.indexOf(' ');
  if (spaceIdx < 0) return ts;
  const datePart = ts.slice(0, spaceIdx);
  const timePart = ts.slice(spaceIdx + 1);
  if (!showDate) return timePart || ts;
  const mmdd = datePart.length >= 10 ? datePart.slice(5, 10) : datePart;
  return `${mmdd} ${timePart}`.trim();
}

function getLevelMeta(level: LogRecord['level']) {
  if (level === 'error') {
    return {
      text: 'Error',
      badge: 'bg-rose-500/14 text-rose-600 dark:text-rose-400 border-rose-500/25',
    };
  }
  if (level === 'warn') {
    return {
      text: '警告',
      badge: 'bg-amber-500/14 text-amber-600 dark:text-amber-300 border-amber-500/25',
    };
  }
  return {
    text: '操作',
    badge: 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border-[#2563EB]/20',
  };
}

function formatArchiveBytes(bytes: number): string {
  return bytes > 0 ? formatBytes(bytes) : '0 B';
}

function getUserFilterLabel(userFilter: string): string {
  if (userFilter === '__real__') return '仅真实用户';
  if (userFilter === 'system') return '仅 system';
  return userFilter;
}

function getCategoryLabel(cat: LogCategory): string {
  if (cat === 'server') return '系统服务';
  if (cat === 'player') return '播放诊断';
  return '全部来源';
}

export const AdminLogsPanel: React.FC<AdminLogsPanelProps> = ({ onNotify }) => {
  const initialToday = useMemo(() => getLocalToday(), []);

  const [logDays, setLogDays] = useState<LogDaySummary[]>([]);
  const [datePreset, setDatePreset] = useState<DatePreset>('today');
  const [startDate, setStartDate] = useState<string>(initialToday);
  const [endDate, setEndDate] = useState<string>(initialToday);
  const [level, setLevel] = useState<LogLevel>('all');
  const [moduleFilter, setModuleFilter] = useState<string>('');
  const [userFilter, setUserFilter] = useState<string>('');
  const [category, setCategory] = useState<LogCategory>('all');
  const [keyword, setKeyword] = useState<string>('');
  const [submittedKeyword, setSubmittedKeyword] = useState<string>('');

  const [records, setRecords] = useState<LogRecord[]>([]);
  const [total, setTotal] = useState<number>(0);
  const [hasMore, setHasMore] = useState<boolean>(false);
  const [truncated, setTruncated] = useState<boolean>(false);
  const [counts, setCounts] = useState<LogLevelCounts>(EMPTY_COUNTS);
  const [facets, setFacets] = useState<LogFacets>(EMPTY_FACETS);

  const [loading, setLoading] = useState<boolean>(false);
  const [loadingMore, setLoadingMore] = useState<boolean>(false);
  const [cleaningUp, setCleaningUp] = useState<boolean>(false);
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [mobileDateCustomOpen, setMobileDateCustomOpen] = useState<boolean>(false);
  const [mobileFilterOpen, setMobileFilterOpen] = useState<boolean>(false);

  const requestSeqRef = useRef(0);
  const isComposingRef = useRef(false);
  const onNotifyRef = useRef(onNotify);
  onNotifyRef.current = onNotify;

  const commitKeywordImmediately = (nextKw: string) => {
    setKeyword(nextKw);
    setSubmittedKeyword(nextKw);
  };

  const fetchDays = useCallback(async () => {
    try {
      const days = await api.adminLogDays();
      setLogDays(days || []);
    } catch {
      // Keep existing days if summary refresh fails; main log query reports errors.
    }
  }, []);

  const fetchLogs = useCallback(
    async (opts?: { append?: boolean; offset?: number }) => {
      const append = Boolean(opts?.append);
      const offset = opts?.offset ?? 0;
      const seq = ++requestSeqRef.current;

      if (append) {
        setLoadingMore(true);
      } else {
        setLoading(true);
        setExpandedKey(null);
      }

      try {
        const res = await api.adminReadLog({
          start_date: startDate,
          end_date: endDate,
          category,
          level,
          module: moduleFilter || undefined,
          user: userFilter || undefined,
          q: submittedKeyword.trim() || undefined,
          offset,
          limit: PAGE_SIZE,
        });

        if (seq !== requestSeqRef.current) return;

        const nextRecords = res.records || [];
        setRecords((prev) => (append ? [...prev, ...nextRecords] : nextRecords));
        setTotal(typeof res.total === 'number' ? res.total : nextRecords.length);
        setHasMore(Boolean(res.has_more));
        setTruncated(Boolean(res.truncated));
        setCounts(res.counts || EMPTY_COUNTS);
        setFacets(res.facets || EMPTY_FACETS);
      } catch (err: unknown) {
        if (seq !== requestSeqRef.current) return;
        onNotifyRef.current(err instanceof Error ? err.message : '加载日志失败', 'error');
      } finally {
        if (seq === requestSeqRef.current) {
          setLoading(false);
          setLoadingMore(false);
        }
      }
    },
    [startDate, endDate, category, level, moduleFilter, userFilter, submittedKeyword]
  );

  useEffect(() => {
    fetchDays();
  }, [fetchDays]);

  useEffect(() => {
    fetchLogs({ append: false, offset: 0 });
  }, [fetchLogs]);

  // Close mobile filter drawer on Escape
  useEffect(() => {
    if (!mobileFilterOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMobileFilterOpen(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [mobileFilterOpen]);

  const handleRefresh = () => {
    fetchDays();
    fetchLogs({ append: false, offset: 0 });
  };

  const handleCleanupLogs = async () => {
    setCleaningUp(true);
    try {
      const res = await api.adminCleanupLogs();
      onNotify(`已清理 ${res.removed} 个过期日期日志目录（保留最近 ${res.retention_days} 天）`);
      handleRefresh();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清理日志失败', 'error');
    } finally {
      setCleaningUp(false);
    }
  };

  const applyPreset = (preset: Exclude<DatePreset, 'custom'>) => {
    const today = getLocalToday();
    const range = resolvePresetRange(preset, logDays, today);
    setDatePreset(preset);
    setStartDate(range.start);
    setEndDate(range.end);
    setMobileDateCustomOpen(false);
  };

  const handleStartDateChange = (nextStart: string) => {
    if (!nextStart) return;
    setDatePreset('custom');
    setStartDate(nextStart);
    if (nextStart > endDate) {
      setEndDate(nextStart);
    }
  };

  const handleEndDateChange = (nextEnd: string) => {
    if (!nextEnd) return;
    setDatePreset('custom');
    setEndDate(nextEnd);
    if (nextEnd < startDate) {
      setStartDate(nextEnd);
    }
  };

  const resetAllFilters = () => {
    const today = getLocalToday();
    setDatePreset('today');
    setStartDate(today);
    setEndDate(today);
    setLevel('all');
    setModuleFilter('');
    setUserFilter('');
    setCategory('all');
    commitKeywordImmediately('');
    setMobileDateCustomOpen(false);
  };

  const clearSecondaryFilters = () => {
    setModuleFilter('');
    setUserFilter('');
    setCategory('all');
  };

  const totalArchiveBytes = useMemo(
    () => logDays.reduce((acc, d) => acc + (d.total_bytes || 0), 0),
    [logDays]
  );

  const sortedArchiveDates = useMemo(
    () => logDays.map((d) => d.date).filter(Boolean).sort(),
    [logDays]
  );

  const archiveMinDate = sortedArchiveDates[0];
  const archiveMaxDate = useMemo(() => {
    const today = getLocalToday();
    const newest = sortedArchiveDates[sortedArchiveDates.length - 1];
    return newest && newest > today ? newest : today;
  }, [sortedArchiveDates]);

  const { activeModules, zeroModules } = useMemo(() => {
    const list = [...(facets.modules || [])];
    if (!list.some((m) => m.name === '播放记录')) {
      list.unshift({ name: '播放记录', count: 0 });
    }
    if (moduleFilter && !list.some((m) => m.name === moduleFilter)) {
      list.unshift({ name: moduleFilter, count: 0 });
    }
    const isPinnedOrActive = (m: { name: string; count: number }) =>
      m.name === '播放记录' || m.count > 0 || m.name === moduleFilter;
    const active = list.filter(isPinnedOrActive).sort((a, b) => {
      if ((a.name === '播放记录') !== (b.name === '播放记录')) {
        return a.name === '播放记录' ? -1 : 1;
      }
      return 0;
    });
    return {
      activeModules: active,
      zeroModules: list.filter((m) => !isPinnedOrActive(m)),
    };
  }, [facets.modules, moduleFilter]);

  const { realUsers, systemUser } = useMemo(() => {
    const list = facets.users || [];
    const real = list.filter((u) => !u.is_system && u.name !== 'system');
    if (
      userFilter &&
      userFilter !== '__real__' &&
      userFilter !== 'system' &&
      !real.some((u) => u.name === userFilter)
    ) {
      real.unshift({ name: userFilter, count: 0, is_system: false });
    }
    const sys = list.find((u) => u.is_system || u.name === 'system');
    return { realUsers: real, systemUser: sys };
  }, [facets.users, userFilter]);

  const hasActiveFilter =
    level !== 'all' ||
    moduleFilter !== '' ||
    userFilter !== '' ||
    submittedKeyword !== '' ||
    keyword !== '' ||
    category !== 'all' ||
    datePreset !== 'today';

  const mobileActiveDrawerCount =
    (moduleFilter ? 1 : 0) + (userFilter ? 1 : 0) + (category !== 'all' ? 1 : 0);

  const isCrossDay = startDate !== endDate;
  const todayStr = getLocalToday();
  const latestArchiveDay = logDays[0]?.date;

  const levelOptions = useMemo(
    () => [
      { id: 'all' as LogLevel, label: `全部 (${counts.all})` },
      { id: 'action' as LogLevel, label: `操作 (${counts.action})` },
      { id: 'warn' as LogLevel, label: `警告 (${counts.warn})` },
      { id: 'error' as LogLevel, label: `Error (${counts.error})` },
    ],
    [counts]
  );

  const handleCopyRecord = async (rec: LogRecord, key: string) => {
    const lvlText = getLevelMeta(rec.level).text;
    const operator = rec.user?.trim() || 'system';
    const full = `[${rec.ts}] [${lvlText}] [${rec.module}] [${operator}] ${rec.title}${
      rec.detail ? ' | ' + rec.detail : ''
    }`;
    const ok = await copyToClipboard(full);
    if (ok) {
      setCopiedKey(key);
      window.setTimeout(() => {
        setCopiedKey((curr) => (curr === key ? null : curr));
      }, 1500);
    } else {
      onNotify('复制失败，请手动长按选择文本复制', 'error');
    }
  };

  const renderExpandedDetail = (rec: LogRecord, key: string) => {
    const operator = rec.user?.trim() || 'system';
    return (
      <div className="px-3.5 sm:px-4 pb-3 pt-1">
        <div className="subtle-chip rounded-xl p-3 text-[11px] text-[var(--text-secondary)] space-y-2.5">
          <div className="space-y-1 min-w-0 break-all">
            <div>
              <strong className="text-[var(--text-primary)]">完整时间：</strong>
              {rec.ts} · <strong className="text-[var(--text-primary)]">分类：</strong>
              {rec.category === 'player' ? 'player.log' : 'server.log'} ({rec.raw_level}) ·{' '}
              <strong className="text-[var(--text-primary)]">操作人：</strong>
              {operator}
            </div>
            <div>
              <strong className="text-[var(--text-primary)]">事件：</strong>
              {rec.title}
            </div>
            {rec.detail && (
              <div className="text-[var(--text-tertiary)]">
                <strong className="text-[var(--text-secondary)]">详情字段：</strong>
                {rec.detail}
              </div>
            )}
          </div>
          <div className="flex flex-wrap items-center justify-end gap-1.5 pt-1 border-t border-[var(--border-hairline)]">
            <button
              type="button"
              onClick={() => setUserFilter(operator)}
              className="px-2.5 py-1 rounded-lg subtle-chip subtle-chip-hover text-[11px] text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
            >
              只看此人
            </button>
            <button
              type="button"
              onClick={() => setModuleFilter(rec.module)}
              className="px-2.5 py-1 rounded-lg subtle-chip subtle-chip-hover text-[11px] text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
            >
              只看此模块
            </button>
            <button
              type="button"
              onClick={() => handleCopyRecord(rec, key)}
              className="px-2.5 py-1 rounded-lg subtle-chip hover:bg-[#2563EB]/10 text-[11px] inline-flex items-center gap-1 cursor-pointer"
            >
              {copiedKey === key ? (
                <Check className="w-3 h-3 text-emerald-500" />
              ) : (
                <Copy className="w-3 h-3" />
              )}
              {copiedKey === key ? '已复制' : '复制'}
            </button>
          </div>
        </div>
      </div>
    );
  };

  return (
    <motion.section
      key="admin-logs"
      initial={{ opacity: 0, y: 8 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0, y: -8 }}
      transition={{ type: 'spring', stiffness: 380, damping: 32 }}
      className="bento-card rounded-[24px] p-4 sm:p-6 space-y-3.5 sm:space-y-4"
    >
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0 flex-1">
          <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">
            运行日志与操作审计
          </h3>
          <p className="text-[12px] text-[var(--text-secondary)] mt-0.5 break-words">
            已归档 {logDays.length} 天 · 共 {formatArchiveBytes(totalArchiveBytes)} · 每 6
            小时自动清理过期目录
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <MacButton size="sm" onClick={handleRefresh} disabled={loading}>
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
          </MacButton>
          <MacButton
            variant="danger"
            size="sm"
            onClick={handleCleanupLogs}
            disabled={cleaningUp}
          >
            <Trash2 className="w-3.5 h-3.5" /> {cleaningUp ? '清理中...' : '立即清理过期日志'}
          </MacButton>
        </div>
      </div>

      {/* Desktop Filter Row 1: Time Range */}
      <div className="hidden sm:flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-1.5">
          {DESKTOP_DATE_PRESETS.map((p) => {
            const active = datePreset === p.id;
            return (
              <button
                key={p.id}
                type="button"
                onClick={() => applyPreset(p.id)}
                className={`px-3 py-1 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                  active
                    ? 'bg-[#2563EB] text-white shadow-sm'
                    : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {p.label}
              </button>
            );
          })}
        </div>

        <div className="flex items-center gap-1.5 text-[12px]">
          <input
            type="date"
            aria-label="开始日期"
            value={startDate}
            min={archiveMinDate}
            max={archiveMaxDate}
            onChange={(e) => handleStartDateChange(e.target.value)}
            className="subtle-chip rounded-xl px-2.5 py-1 text-[12px] text-[var(--text-primary)] outline-none cursor-pointer"
          />
          <span className="text-[var(--text-tertiary)]">~</span>
          <input
            type="date"
            aria-label="结束日期"
            value={endDate}
            min={archiveMinDate}
            max={archiveMaxDate}
            onChange={(e) => handleEndDateChange(e.target.value)}
            className="subtle-chip rounded-xl px-2.5 py-1 text-[12px] text-[var(--text-primary)] outline-none cursor-pointer"
          />
        </div>
      </div>

      {/* Desktop Filter Row 2: Level + Module + User + Search + Reset (NO category segmented on desktop) */}
      <div className="hidden sm:flex flex-wrap items-center justify-between gap-2.5">
        <div className="max-w-full overflow-x-auto no-scrollbar">
          <MacSegmented
            layoutId="admin-log-lvl-seg"
            size="sm"
            value={level}
            onChange={setLevel}
            options={levelOptions}
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="按操作类型筛选"
            value={moduleFilter}
            onChange={(e) => setModuleFilter(e.target.value)}
            className="subtle-chip rounded-xl px-2.5 py-1.5 text-[12px] text-[var(--text-primary)] outline-none cursor-pointer max-w-[175px]"
          >
            <option value="">全部操作类型</option>
            {activeModules.map((m) => (
              <option key={m.name} value={m.name}>
                {m.name} ({m.count})
              </option>
            ))}
            {zeroModules.length > 0 && (
              <optgroup label="当前范围无记录">
                {zeroModules.map((m) => (
                  <option
                    key={m.name}
                    value={m.name}
                    className="text-[var(--text-tertiary)]"
                  >
                    {m.name} (0)
                  </option>
                ))}
              </optgroup>
            )}
          </select>

          <select
            aria-label="按操作人筛选"
            value={userFilter}
            onChange={(e) => setUserFilter(e.target.value)}
            className="subtle-chip rounded-xl px-2.5 py-1.5 text-[12px] text-[var(--text-primary)] outline-none cursor-pointer max-w-[195px]"
          >
            <option value="">全部人员</option>
            <option value="__real__">仅看真实用户（隐藏 system）</option>
            {realUsers.map((u) => (
              <option key={u.name} value={u.name}>
                {u.name} ({u.count})
              </option>
            ))}
            {(systemUser || userFilter === 'system') && (
              <>
                <option disabled>──────────</option>
                <option value="system">system ({systemUser?.count ?? 0})</option>
              </>
            )}
          </select>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (isComposingRef.current) return;
              commitKeywordImmediately(keyword);
            }}
            className="subtle-chip rounded-full px-3 py-1 flex items-center gap-1.5 min-w-[200px]"
          >
            <Search className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
            <input
              type="text"
              value={keyword}
              onCompositionStart={() => {
                isComposingRef.current = true;
              }}
              onCompositionEnd={() => {
                isComposingRef.current = false;
              }}
              onChange={(e) => setKeyword(e.target.value)}
              placeholder="搜片名 / 用户 / 错误（回车）"
              className="w-44 bg-transparent text-[12px] text-[var(--text-primary)] outline-none"
            />
            {keyword && (
              <button
                type="button"
                aria-label="清空关键词"
                onClick={() => commitKeywordImmediately('')}
                className="text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer shrink-0"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </form>

          {hasActiveFilter && (
            <button
              type="button"
              onClick={resetAllFilters}
              className="px-2.5 py-1.5 rounded-xl subtle-chip subtle-chip-hover text-[12px] text-[var(--text-secondary)] hover:text-[var(--text-primary)] inline-flex items-center gap-1 cursor-pointer"
            >
              <RotateCcw className="w-3 h-3" /> 重置筛选
            </button>
          )}
        </div>
      </div>

      {/* Mobile Quick Time Strip */}
      <div className="sm:hidden space-y-2">
        <div className="flex items-center gap-1.5 overflow-x-auto no-scrollbar pb-0.5">
          {MOBILE_DATE_PRESETS.map((p) => {
            const active = datePreset === p.id && !mobileDateCustomOpen;
            return (
              <button
                key={p.id}
                type="button"
                onClick={() => applyPreset(p.id)}
                className={`px-3 py-1 rounded-full text-[12px] font-medium whitespace-nowrap shrink-0 cursor-pointer transition-colors ${
                  active
                    ? 'bg-[#2563EB] text-white shadow-sm'
                    : 'subtle-chip text-[var(--text-secondary)]'
                }`}
              >
                {p.label}
              </button>
            );
          })}
          <button
            type="button"
            onClick={() => setMobileDateCustomOpen((v) => !v)}
            className={`px-3 py-1 rounded-full text-[12px] font-medium whitespace-nowrap shrink-0 cursor-pointer transition-colors ${
              datePreset === 'custom' || mobileDateCustomOpen
                ? 'bg-[#2563EB] text-white shadow-sm'
                : 'subtle-chip text-[var(--text-secondary)]'
            }`}
          >
            自定义{mobileDateCustomOpen ? '▴' : '▾'}
          </button>
        </div>

        {mobileDateCustomOpen && (
          <div className="grid grid-cols-2 gap-2">
            <label className="subtle-chip rounded-xl px-2.5 py-1.5 text-[11px] text-[var(--text-secondary)] flex flex-col gap-0.5">
              <span>开始日期</span>
              <input
                type="date"
                value={startDate}
                min={archiveMinDate}
                max={archiveMaxDate}
                onChange={(e) => handleStartDateChange(e.target.value)}
                className="bg-transparent text-[12px] text-[var(--text-primary)] outline-none w-full"
              />
            </label>
            <label className="subtle-chip rounded-xl px-2.5 py-1.5 text-[11px] text-[var(--text-secondary)] flex flex-col gap-0.5">
              <span>结束日期</span>
              <input
                type="date"
                value={endDate}
                min={archiveMinDate}
                max={archiveMaxDate}
                onChange={(e) => handleEndDateChange(e.target.value)}
                className="bg-transparent text-[12px] text-[var(--text-primary)] outline-none w-full"
              />
            </label>
          </div>
        )}

        {/* Mobile Single-Row Search + Filter Drawer Button */}
        <div className="flex items-center gap-2">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (isComposingRef.current) return;
              commitKeywordImmediately(keyword);
            }}
            className="flex-1 min-w-0 subtle-chip rounded-full px-3 py-1.5 flex items-center gap-1.5"
          >
            <Search className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
            <input
              type="text"
              value={keyword}
              onCompositionStart={() => {
                isComposingRef.current = true;
              }}
              onCompositionEnd={() => {
                isComposingRef.current = false;
              }}
              onChange={(e) => setKeyword(e.target.value)}
              placeholder="搜片名 / 用户 / 错误（回车）"
              className="flex-1 min-w-0 bg-transparent text-[12px] text-[var(--text-primary)] outline-none"
            />
            {keyword && (
              <button
                type="button"
                aria-label="清空关键词"
                onClick={() => commitKeywordImmediately('')}
                className="text-[var(--text-tertiary)] hover:text-[var(--text-primary)] shrink-0 cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </form>

          <button
            type="button"
            onClick={() => setMobileFilterOpen(true)}
            className={`px-3 py-1.5 rounded-full text-[12px] font-medium inline-flex items-center gap-1.5 whitespace-nowrap shrink-0 cursor-pointer transition-colors ${
              mobileActiveDrawerCount > 0
                ? 'bg-[#2563EB]/14 text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/30'
                : 'subtle-chip text-[var(--text-primary)]'
            }`}
          >
            <Filter className="w-3.5 h-3.5" />
            <span>
              筛选{mobileActiveDrawerCount > 0 ? ` · ${mobileActiveDrawerCount}` : ''}
            </span>
          </button>
        </div>

        {/* Mobile Horizontal Scrollable Level Strip */}
        <div className="max-w-full overflow-x-auto no-scrollbar">
          <MacSegmented
            layoutId="admin-log-lvl-seg-mobile"
            size="sm"
            value={level}
            onChange={setLevel}
            options={levelOptions}
          />
        </div>

        {/* Mobile Active Filter Chips */}
        {(moduleFilter || userFilter || category !== 'all') && (
          <div className="flex items-center gap-1.5 overflow-x-auto no-scrollbar">
            {userFilter && (
              <button
                type="button"
                onClick={() => setUserFilter('')}
                className="px-2.5 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/25 text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap shrink-0 cursor-pointer"
              >
                <span>人员: {getUserFilterLabel(userFilter)}</span>
                <X className="w-3 h-3" />
              </button>
            )}
            {moduleFilter && (
              <button
                type="button"
                onClick={() => setModuleFilter('')}
                className="px-2.5 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/25 text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap shrink-0 cursor-pointer"
              >
                <span>模块: {moduleFilter}</span>
                <X className="w-3 h-3" />
              </button>
            )}
            {category !== 'all' && (
              <button
                type="button"
                onClick={() => setCategory('all')}
                className="px-2.5 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border border-[#2563EB]/25 text-[11px] font-medium inline-flex items-center gap-1 whitespace-nowrap shrink-0 cursor-pointer"
              >
                <span>来源: {getCategoryLabel(category)}</span>
                <X className="w-3 h-3" />
              </button>
            )}
            <button
              type="button"
              onClick={clearSecondaryFilters}
              className="px-2.5 py-1 rounded-full subtle-chip text-[11px] text-[var(--text-secondary)] whitespace-nowrap shrink-0 cursor-pointer"
            >
              清空
            </button>
          </div>
        )}
      </div>

      {/* Structured Log Table / Mobile 3-Row Cards */}
      <div className="rounded-2xl border border-[var(--border-hairline)] bg-white/65 dark:bg-white/[0.03] overflow-hidden">
        <div className="hidden sm:grid grid-cols-12 gap-2 px-4 py-2.5 text-[11px] font-semibold text-[var(--text-tertiary)] border-b border-[var(--border-hairline)] bg-[var(--surface-subtle)]">
          <div className="col-span-2">时间</div>
          <div className="col-span-1">等级</div>
          <div className="col-span-2">模块</div>
          <div className="col-span-5">事件摘要</div>
          <div className="col-span-2 text-right">用户 / 详情</div>
        </div>

        <div className="max-h-[480px] overflow-y-auto divide-y divide-[var(--border-hairline)]">
          {loading ? (
            <div className="py-16 flex items-center justify-center text-[13px] text-[var(--text-secondary)]">
              <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] mr-2" /> 正在解析结构化日志...
            </div>
          ) : records.length === 0 ? (
            <div className="py-14 px-4 text-center space-y-3">
              <div className="text-[13px] text-[var(--text-tertiary)]">
                当前筛选条件下暂无日志记录
              </div>
              <div className="flex flex-wrap items-center justify-center gap-2">
                {datePreset === 'today' && latestArchiveDay && latestArchiveDay !== todayStr && (
                  <>
                    <MacButton
                      size="sm"
                      onClick={() => {
                        setDatePreset('custom');
                        setStartDate(latestArchiveDay);
                        setEndDate(latestArchiveDay);
                      }}
                    >
                      查看最近有日志的一天 ({latestArchiveDay})
                    </MacButton>
                    <MacButton size="sm" onClick={() => applyPreset('3d')}>
                      切换近 3 天
                    </MacButton>
                  </>
                )}
                {hasActiveFilter && (
                  <MacButton size="sm" onClick={resetAllFilters}>
                    <RotateCcw className="w-3.5 h-3.5" /> 重置筛选
                  </MacButton>
                )}
              </div>
            </div>
          ) : (
            records.map((rec, idx) => {
              const rowKey = `${rec.ts}|${rec.category}|${rec.module}|${idx}`;
              const isExpanded = expandedKey === rowKey;
              const lvl = getLevelMeta(rec.level);
              const displayTime = formatLogTime(rec.ts, isCrossDay);
              const operator = rec.user?.trim() || 'system';
              const isSystemUser = operator === 'system';

              return (
                <div
                  key={rowKey}
                  className="transition-colors hover:bg-black/[0.02] dark:hover:bg-white/[0.03]"
                >
                  {/* Desktop 12-column row */}
                  <button
                    type="button"
                    onClick={() => setExpandedKey(isExpanded ? null : rowKey)}
                    className="hidden sm:grid w-full text-left grid-cols-12 gap-2 px-4 py-2.5 items-center text-[12px] cursor-pointer"
                  >
                    <div
                      className="col-span-2 text-[11px] text-[var(--text-tertiary)] tabular-nums truncate"
                      title={rec.ts}
                    >
                      {displayTime}
                    </div>
                    <div className="col-span-1">
                      <span
                        className={`inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-semibold border whitespace-nowrap ${lvl.badge}`}
                      >
                        {lvl.text}
                      </span>
                    </div>
                    <div className="col-span-2">
                      <span className="subtle-chip px-2 py-0.5 rounded-md text-[11px] text-[var(--text-secondary)] truncate inline-block max-w-full">
                        {rec.module}
                      </span>
                    </div>
                    <div className="col-span-5 font-medium text-[var(--text-primary)] truncate">
                      {rec.title}
                    </div>
                    <div className="col-span-2 flex items-center justify-end gap-1.5 text-[11px]">
                      <span
                        className={`truncate max-w-[88px] ${
                          isSystemUser
                            ? 'text-[var(--text-tertiary)]'
                            : 'text-[#2563EB] dark:text-[#60A5FA] font-medium'
                        }`}
                      >
                        {operator}
                      </span>
                      <motion.span
                        animate={{ rotate: isExpanded ? 180 : 0 }}
                        className="text-[var(--text-tertiary)] shrink-0"
                      >
                        <ChevronDown className="w-3.5 h-3.5" />
                      </motion.span>
                    </div>
                  </button>

                  {/* Mobile 3-row card */}
                  <button
                    type="button"
                    onClick={() => setExpandedKey(isExpanded ? null : rowKey)}
                    className="sm:hidden w-full text-left px-3.5 py-3 cursor-pointer"
                  >
                    {/* Row 1: time + level + module + chevron */}
                    <div className="flex items-center gap-2 min-w-0">
                      <span
                        className="font-mono text-[11px] text-[var(--text-tertiary)] tabular-nums shrink-0"
                        title={rec.ts}
                      >
                        {displayTime}
                      </span>
                      <span
                        className={`inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-semibold border whitespace-nowrap shrink-0 ${lvl.badge}`}
                      >
                        {lvl.text}
                      </span>
                      <span className="subtle-chip px-2 py-0.5 rounded-md text-[11px] text-[var(--text-secondary)] truncate max-w-[120px]">
                        {rec.module}
                      </span>
                      <motion.span
                        animate={{ rotate: isExpanded ? 180 : 0 }}
                        className="ml-auto text-[var(--text-tertiary)] shrink-0"
                      >
                        <ChevronDown className="w-3.5 h-3.5" />
                      </motion.span>
                    </div>

                    {/* Row 2: title */}
                    <div className="text-[13px] font-medium text-[var(--text-primary)] leading-snug line-clamp-2 break-words mt-1.5">
                      {rec.title}
                    </div>

                    {/* Row 3: operator pill + player.log badge */}
                    <div className="flex flex-wrap items-center gap-1.5 mt-2">
                      <span
                        className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] border ${
                          isSystemUser
                            ? 'subtle-chip text-[var(--text-tertiary)]'
                            : 'bg-[#2563EB]/10 text-[#2563EB] dark:text-[#60A5FA] border-[#2563EB]/20 font-medium'
                        }`}
                      >
                        <User className="w-2.5 h-2.5 shrink-0" />
                        <span className="truncate max-w-[140px]">{operator}</span>
                      </span>
                      {rec.category === 'player' && (
                        <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-violet-500/12 text-violet-600 dark:text-violet-300 border border-violet-500/20">
                          player.log
                        </span>
                      )}
                    </div>
                  </button>

                  <AnimatePresence initial={false}>
                    {isExpanded && (
                      <motion.div
                        initial={{ height: 0, opacity: 0 }}
                        animate={{ height: 'auto', opacity: 1 }}
                        exit={{ height: 0, opacity: 0 }}
                        transition={{ type: 'spring', stiffness: 420, damping: 34 }}
                        className="overflow-hidden"
                      >
                        {renderExpandedDetail(rec, rowKey)}
                      </motion.div>
                    )}
                  </AnimatePresence>
                </div>
              );
            })
          )}
        </div>

        {/* Bottom Pagination & Status Bar */}
        {!loading && (records.length > 0 || truncated) && (
          <div className="px-3.5 sm:px-4 py-2.5 border-t border-[var(--border-hairline)] bg-[var(--surface-subtle)] flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-[11px] text-[var(--text-secondary)]">
            <div className="flex flex-wrap items-center gap-2">
              <span>
                已显示 {records.length} / {total} 条
              </span>
              {truncated && (
                <span className="px-2 py-0.5 rounded-md bg-amber-500/12 text-amber-600 dark:text-amber-300 border border-amber-500/20">
                  单次扫描上限已截断，建议缩小日期或筛选条件
                </span>
              )}
            </div>
            {hasMore && (
              <MacButton
                size="sm"
                onClick={() => fetchLogs({ append: true, offset: records.length })}
                disabled={loadingMore}
              >
                {loadingMore ? (
                  <>
                    <Loader2 className="w-3.5 h-3.5 animate-spin" /> 加载中...
                  </>
                ) : (
                  '加载更多'
                )}
              </MacButton>
            )}
          </div>
        )}
      </div>

      {/* Mobile Bottom Sheet Filter Drawer (Portal to document.body to avoid transform/backdrop trapping) */}
      {typeof document !== 'undefined' &&
        createPortal(
          <AnimatePresence>
            {mobileFilterOpen && (
              <motion.div
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                onClick={() => setMobileFilterOpen(false)}
                className="fixed inset-0 z-[70] sm:hidden bg-black/50 backdrop-blur-sm flex items-end justify-center"
              >
            <motion.div
              initial={{ y: '100%' }}
              animate={{ y: 0 }}
              exit={{ y: '100%' }}
              transition={{ type: 'spring', stiffness: 420, damping: 36 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-h-[82dvh] flex flex-col rounded-t-[24px] glass-sheet border-t border-[var(--border-hairline)] overflow-hidden shadow-2xl"
            >
              {/* Sheet Header */}
              <div className="px-4 py-3 border-b border-[var(--border-hairline)] flex items-center justify-between shrink-0">
                <div className="text-[14px] font-semibold text-[var(--text-primary)]">
                  筛选日志条件
                </div>
                <button
                  type="button"
                  aria-label="关闭筛选抽屉"
                  onClick={() => setMobileFilterOpen(false)}
                  className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              {/* Scrollable Sheet Body */}
              <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-4">
                {/* Group 1: 时间范围 */}
                <div className="space-y-2">
                  <div className="text-[12px] font-semibold text-[var(--text-secondary)]">
                    时间范围
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {DESKTOP_DATE_PRESETS.map((p) => {
                      const active = datePreset === p.id;
                      return (
                        <button
                          key={p.id}
                          type="button"
                          onClick={() => applyPreset(p.id)}
                          className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                            active
                              ? 'bg-[#2563EB] text-white shadow-sm'
                              : 'subtle-chip text-[var(--text-secondary)]'
                          }`}
                        >
                          {p.label}
                        </button>
                      );
                    })}
                  </div>
                  <div className="grid grid-cols-2 gap-2">
                    <label className="subtle-chip rounded-xl px-2.5 py-1.5 text-[11px] text-[var(--text-secondary)] flex flex-col gap-0.5">
                      <span>开始日期</span>
                      <input
                        type="date"
                        value={startDate}
                        min={archiveMinDate}
                        max={archiveMaxDate}
                        onChange={(e) => handleStartDateChange(e.target.value)}
                        className="bg-transparent text-[12px] text-[var(--text-primary)] outline-none w-full"
                      />
                    </label>
                    <label className="subtle-chip rounded-xl px-2.5 py-1.5 text-[11px] text-[var(--text-secondary)] flex flex-col gap-0.5">
                      <span>结束日期</span>
                      <input
                        type="date"
                        value={endDate}
                        min={archiveMinDate}
                        max={archiveMaxDate}
                        onChange={(e) => handleEndDateChange(e.target.value)}
                        className="bg-transparent text-[12px] text-[var(--text-primary)] outline-none w-full"
                      />
                    </label>
                  </div>
                </div>

                {/* Group 2: 操作人 */}
                <div className="space-y-2">
                  <div className="text-[12px] font-semibold text-[var(--text-secondary)]">
                    操作人
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <button
                      type="button"
                      onClick={() => setUserFilter('')}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                        userFilter === ''
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip text-[var(--text-secondary)]'
                      }`}
                    >
                      全部
                    </button>
                    <button
                      type="button"
                      onClick={() => setUserFilter('__real__')}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                        userFilter === '__real__'
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip text-[var(--text-secondary)]'
                      }`}
                    >
                      仅真实用户（隐藏 system）
                    </button>
                    <button
                      type="button"
                      onClick={() => setUserFilter('system')}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                        userFilter === 'system'
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip text-[var(--text-secondary)]'
                      }`}
                    >
                      仅 system{systemUser ? ` (${systemUser.count})` : ''}
                    </button>
                    {realUsers.map((u) => (
                      <button
                        key={u.name}
                        type="button"
                        onClick={() => setUserFilter(u.name)}
                        className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                          userFilter === u.name
                            ? 'bg-[#2563EB] text-white shadow-sm'
                            : 'subtle-chip text-[var(--text-secondary)]'
                        }`}
                      >
                        {u.name} ({u.count})
                      </button>
                    ))}
                  </div>
                </div>

                {/* Group 3: 操作类型（模块） */}
                <div className="space-y-2">
                  <div className="text-[12px] font-semibold text-[var(--text-secondary)]">
                    操作类型（模块）
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <button
                      type="button"
                      onClick={() => setModuleFilter('')}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                        moduleFilter === ''
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip text-[var(--text-secondary)]'
                      }`}
                    >
                      全部
                    </button>
                    {activeModules.map((m) => (
                      <button
                        key={m.name}
                        type="button"
                        onClick={() => setModuleFilter(m.name)}
                        className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                          moduleFilter === m.name
                            ? 'bg-[#2563EB] text-white shadow-sm'
                            : 'subtle-chip text-[var(--text-primary)]'
                        }`}
                      >
                        {m.name} ({m.count})
                      </button>
                    ))}
                    {zeroModules.map((m) => (
                      <button
                        key={m.name}
                        type="button"
                        onClick={() => setModuleFilter(m.name)}
                        className={`px-3 py-1.5 rounded-full text-[12px] font-medium opacity-55 cursor-pointer transition-colors ${
                          moduleFilter === m.name
                            ? 'bg-[#2563EB] text-white opacity-100 shadow-sm'
                            : 'subtle-chip text-[var(--text-tertiary)]'
                        }`}
                      >
                        {m.name} (0)
                      </button>
                    ))}
                  </div>
                </div>

                {/* Group 4: 日志来源 */}
                <div className="space-y-2">
                  <div className="text-[12px] font-semibold text-[var(--text-secondary)]">
                    日志来源
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {CATEGORY_OPTIONS.map((opt) => (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => setCategory(opt.id)}
                        className={`px-3 py-1.5 rounded-full text-[12px] font-medium cursor-pointer transition-colors ${
                          category === opt.id
                            ? 'bg-[#2563EB] text-white shadow-sm'
                            : 'subtle-chip text-[var(--text-secondary)]'
                        }`}
                      >
                        {opt.label}
                      </button>
                    ))}
                  </div>
                </div>
              </div>

              {/* Sticky Footer */}
              <div className="px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] border-t border-[var(--border-hairline)] flex items-center gap-2.5 bg-[var(--surface-elevated)] shrink-0">
                <MacButton onClick={resetAllFilters} className="flex-1">
                  重置
                </MacButton>
                <MacButton
                  variant="primary"
                  onClick={() => setMobileFilterOpen(false)}
                  className="flex-[2]"
                >
                  查看结果 ({total})
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
            )}
          </AnimatePresence>,
          document.body
        )}
    </motion.section>
  );
};
