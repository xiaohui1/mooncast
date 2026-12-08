import React, { useEffect, useMemo, useState } from 'react';
import { motion } from 'framer-motion';
import {
  Tv,
  RefreshCw,
  Sparkles,
  Zap,
  CheckCircle2,
  AlertTriangle,
  XCircle,
  Copy,
  Check,
  Loader2,
  Power,
  ShieldAlert,
  Trash2,
  Terminal,
  Link2,
  LayoutGrid,
  Play,
  Search,
  Database,
  Save,
  RotateCcw,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import type {
  FnMediaCacheStats,
  FnMediaConfig,
  FnMediaDoubanChartDef,
  FnMediaLogEntry,
  FnMediaSelfCheckResult,
  FnMediaStatus,
} from '../types';
import { copyToClipboard } from '../utils/clipboard';
import { MacButton, MacSwitch, MacSegmented } from './MacControls';

interface FnMediaPanelProps {
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

type LogFilter = 'all' | 'error' | 'nonok';

function parseNoiseKeywords(text: string): string[] {
  const parts = text
    .split(/[,，\n]/)
    .map((s) => s.trim())
    .filter(Boolean);
  return [...new Set(parts)];
}

function cloneConfig(cfg: FnMediaConfig): FnMediaConfig {
  return {
    ...cfg,
    enabled_chart_libs: [...(cfg.enabled_chart_libs || [])],
    custom_noise_keywords: [...(cfg.custom_noise_keywords || [])],
  };
}

const CHART_REFRESH_OPTIONS = [1, 2, 6, 12, 24] as const;

const CHART_REFRESH_SEG_OPTIONS = CHART_REFRESH_OPTIONS.map((h) => ({
  id: String(h) as `${(typeof CHART_REFRESH_OPTIONS)[number]}`,
  label: `${h}h`,
}));

const LOG_FILTER_OPTIONS = [
  { id: 'all' as const, label: '全部' },
  { id: 'error' as const, label: '仅看错误' },
  { id: 'nonok' as const, label: '仅看 api nonok' },
];

function renderCategoryBadge(category: string) {
  const styles: Record<string, string> = {
    movie: 'bg-violet-500/12 text-violet-600 dark:text-violet-400',
    tv: 'bg-sky-500/12 text-sky-600 dark:text-sky-400',
    variety: 'bg-amber-500/12 text-amber-600 dark:text-amber-400',
    anime: 'bg-pink-500/12 text-pink-600 dark:text-pink-400',
    documentary: 'bg-teal-500/12 text-teal-600 dark:text-teal-400',
  };
  const labels: Record<string, string> = {
    movie: '电影',
    tv: '电视剧',
    variety: '综艺',
    anime: '动漫',
    documentary: '纪录片',
  };
  return (
    <span
      className={`inline-flex items-center rounded-md px-1.5 py-0.5 text-[10px] font-medium ${
        styles[category] ?? 'bg-[var(--surface-subtle)] text-[var(--text-secondary)]'
      }`}
    >
      {labels[category] ?? category}
    </span>
  );
}

export const FnMediaPanel: React.FC<FnMediaPanelProps> = ({ onNotify }) => {
  const [status, setStatus] = useState<FnMediaStatus | null>(null);
  const [config, setConfig] = useState<FnMediaConfig | null>(null);
  const [savedConfig, setSavedConfig] = useState<FnMediaConfig | null>(null);
  const [chartDefs, setChartDefs] = useState<FnMediaDoubanChartDef[]>([]);
  const [cacheStats, setCacheStats] = useState<FnMediaCacheStats | null>(null);
  const [noiseKeywordsText, setNoiseKeywordsText] = useState('');

  const [loading, setLoading] = useState(true);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [toggling, setToggling] = useState(false);
  const [rebinding, setRebinding] = useState(false);
  const [checking, setChecking] = useState(false);
  const [coexistSaving, setCoexistSaving] = useState(false);
  const [savingConfig, setSavingConfig] = useState(false);
  const [refreshingCharts, setRefreshingCharts] = useState(false);
  const [clearingScope, setClearingScope] = useState<'all' | 'hls' | 'charts' | null>(null);

  const [copiedDiag, setCopiedDiag] = useState(false);
  const [selfCheck, setSelfCheck] = useState<FnMediaSelfCheckResult | null>(null);
  const [logs, setLogs] = useState<FnMediaLogEntry[]>([]);
  const [logFilter, setLogFilter] = useState<LogFilter>('all');
  const [loadingLogs, setLoadingLogs] = useState(false);
  const [copiedLogs, setCopiedLogs] = useState(false);

  const configBusy = loadingConfig || savingConfig;

  const dirty = useMemo(() => {
    if (!config || !savedConfig) return false;
    const draft: FnMediaConfig = {
      ...config,
      custom_noise_keywords: parseNoiseKeywords(noiseKeywordsText),
    };
    return JSON.stringify(draft) !== JSON.stringify(savedConfig);
  }, [config, savedConfig, noiseKeywordsText]);

  const isNeedRoot = Boolean(
    status && !status.can_enable && /root|权限/i.test(status.reason || '')
  );
  const isPluginConflict = Boolean(
    status && /插件|socket|上游|占用|冲突/i.test(status.reason || '')
  );

  const loadLogs = async (filter: LogFilter = logFilter) => {
    setLoadingLogs(true);
    try {
      const limit = filter === 'nonok' ? 200 : 100;
      const level = filter === 'error' ? 'error' : 'all';
      const res = await api.adminFnMediaLogs(level, limit);
      let items = res.items || [];
      if (filter === 'nonok') {
        items = items.filter((entry) => entry.stage === 'nonok');
      }
      setLogs(items);
    } catch {
      // silent refresh error
    } finally {
      setLoadingLogs(false);
    }
  };

  const loadStatus = async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const res = await api.adminFnMediaStatus();
      setStatus(res);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载飞牛影视接管状态失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  const loadConfig = async (silent = false) => {
    if (!silent) setLoadingConfig(true);
    try {
      const res = await api.adminFnMediaGetConfig();
      const cfg = cloneConfig(res.config);
      setConfig(cfg);
      setSavedConfig(cloneConfig(res.config));
      setChartDefs(res.chart_defs || []);
      setCacheStats(res.cache_stats || null);
      setNoiseKeywordsText((res.config.custom_noise_keywords || []).join(', '));
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载飞牛影视配置失败', 'error');
    } finally {
      setLoadingConfig(false);
    }
  };

  useEffect(() => {
    void loadStatus();
    void loadConfig();
    void loadLogs('all');
  }, []);

  useEffect(() => {
    void loadLogs(logFilter);
  }, [logFilter]);

  const patchConfig = <K extends keyof FnMediaConfig>(key: K, value: FnMediaConfig[K]) => {
    setConfig((prev) => (prev ? { ...prev, [key]: value } : prev));
  };

  const toggleChartLib = (id: string) => {
    setConfig((prev) => {
      if (!prev) return prev;
      const libs = [...(prev.enabled_chart_libs || [])];
      const idx = libs.indexOf(id);
      if (idx >= 0) libs.splice(idx, 1);
      else libs.push(id);
      return { ...prev, enabled_chart_libs: libs };
    });
  };

  const selectDefaultCharts = () => {
    const marked = chartDefs.filter((d) => 'default' in d && (d as { default?: boolean }).default);
    const ids =
      marked.length > 0
        ? marked.map((d) => d.id)
        : chartDefs.slice(0, 4).map((d) => d.id);
    patchConfig('enabled_chart_libs', ids);
  };

  const selectAllCharts = () => {
    patchConfig(
      'enabled_chart_libs',
      chartDefs.map((d) => d.id)
    );
  };

  const clearCharts = () => {
    patchConfig('enabled_chart_libs', []);
  };

  const handleToggle = async () => {
    if (!status) return;
    setToggling(true);
    try {
      if (status.active) {
        const next = await api.adminFnMediaDisable();
        setStatus(next);
        onNotify('已关闭飞牛影视接管并还原官方 socket');
      } else {
        if (!status.can_enable) {
          onNotify(status.reason || '当前非飞牛 OS 宿主机 root 环境，无法开启接管', 'error');
          return;
        }
        const next = await api.adminFnMediaEnable();
        setStatus(next);
        onNotify('已开启飞牛影视接管（默认夸克 4K · 302 直连）');
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '切换飞牛影视接管失败', 'error');
      void loadStatus(true);
    } finally {
      setToggling(false);
    }
  };

  const handleRebind = async () => {
    if (!status || !status.can_enable) {
      onNotify(status?.reason || '当前环境不支持接管', 'error');
      return;
    }
    setRebinding(true);
    try {
      const next = await api.adminFnMediaRebind();
      setStatus(next);
      onNotify('已完成飞牛影视 socket 重新接管');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '重新接管失败', 'error');
      void loadStatus(true);
    } finally {
      setRebinding(false);
    }
  };

  const handleSelfCheck = async () => {
    setChecking(true);
    try {
      const res = await api.adminFnMediaSelfCheck('庆余年');
      setSelfCheck(res);
      void loadStatus(true);
      void loadLogs(logFilter);
      onNotify(
        res.ok ? `搜索链路自检通过（${res.elapsed_ms} ms）` : res.message,
        res.ok ? 'info' : 'error'
      );
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '搜索链路自检失败', 'error');
    } finally {
      setChecking(false);
    }
  };

  const handleCoexistToggle = async () => {
    if (!config || coexistSaving) return;
    setCoexistSaving(true);
    try {
      const base = savedConfig ? cloneConfig(savedConfig) : cloneConfig(config);
      const nextConfig: FnMediaConfig = { ...base, coexist_upstream: !config.coexist_upstream };
      const res = await api.adminFnMediaUpdateConfig(nextConfig);
      const saved = cloneConfig(res.config);
      setSavedConfig(saved);
      setConfig((prev) =>
        prev ? { ...prev, coexist_upstream: saved.coexist_upstream } : cloneConfig(res.config)
      );
      setStatus(res.status);
      setCacheStats(res.cache_stats);
      onNotify(
        res.config.coexist_upstream
          ? '已开启红果短剧 / 上游扩展单链共存，可尝试开启接管'
          : '已关闭上游扩展单链共存'
      );
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '保存共存配置失败', 'error');
    } finally {
      setCoexistSaving(false);
    }
  };

  const handleSaveAllConfig = async () => {
    if (!config || savingConfig) return;
    setSavingConfig(true);
    try {
      const payload: FnMediaConfig = {
        ...config,
        custom_noise_keywords: parseNoiseKeywords(noiseKeywordsText),
      };
      const res = await api.adminFnMediaUpdateConfig(payload);
      const cfg = cloneConfig(res.config);
      setConfig(cfg);
      setSavedConfig(cloneConfig(res.config));
      setStatus(res.status);
      setCacheStats(res.cache_stats);
      setNoiseKeywordsText((res.config.custom_noise_keywords || []).join(', '));
      onNotify('全部配置已保存');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '保存配置失败', 'error');
    } finally {
      setSavingConfig(false);
    }
  };

  const handleRevertConfig = () => {
    if (!savedConfig) return;
    const cfg = cloneConfig(savedConfig);
    setConfig(cfg);
    setNoiseKeywordsText((savedConfig.custom_noise_keywords || []).join(', '));
    onNotify('已还原未保存的修改');
  };

  const handleRefreshCharts = async () => {
    setRefreshingCharts(true);
    try {
      const res = await api.adminFnMediaRefreshCharts();
      setCacheStats(res.cache_stats);
      onNotify(`热榜已刷新，共拉取 ${res.count} 条`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '刷新热榜失败', 'error');
    } finally {
      setRefreshingCharts(false);
    }
  };

  const handleClearCache = async (scope: 'all' | 'hls' | 'charts') => {
    setClearingScope(scope);
    try {
      const res = await api.adminFnMediaClearCache(scope);
      setCacheStats(res.cache_stats);
      const labels: Record<typeof scope, string> = {
        hls: 'HLS 缓存',
        charts: '热榜缓存',
        all: '全部缓存',
      };
      onNotify(`已清理${labels[scope]}`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清理缓存失败', 'error');
    } finally {
      setClearingScope(null);
    }
  };

  const handleCopyDiag = async () => {
    if (!status?.diagnostics_text) return;
    try {
      await copyToClipboard(status.diagnostics_text);
      setCopiedDiag(true);
      window.setTimeout(() => setCopiedDiag(false), 2000);
    } catch {
      onNotify('复制诊断信息失败', 'error');
    }
  };

  const handleCopyLogs = async () => {
    if (logs.length === 0) return;
    const text = logs
      .map(
        (e) =>
          `${e.time}\t${e.level}\t${e.stage}\t${e.client}${
            e.elapsed_ms > 0 ? `\t${e.elapsed_ms}ms` : ''
          }\t${e.message}`
      )
      .join('\n');
    try {
      await copyToClipboard(text);
      setCopiedLogs(true);
      window.setTimeout(() => setCopiedLogs(false), 2000);
    } catch {
      onNotify('复制日志失败', 'error');
    }
  };

  const handleClearLogs = async () => {
    try {
      await api.adminFnMediaClearLogs();
      setLogs([]);
      onNotify('已清空飞牛接管日志');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清空日志失败', 'error');
    }
  };

  const renderBadge = () => {
    if (loading) {
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-semibold subtle-chip text-[var(--text-secondary)]">
          <Loader2 className="w-3 h-3 animate-spin" />
          探测中
        </span>
      );
    }
    if (status?.active) {
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-semibold bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 border border-emerald-500/25">
          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
          接管中
        </span>
      );
    }
    return (
      <span className="inline-flex items-center rounded-full px-2.5 py-1 text-[11px] font-semibold subtle-chip text-[var(--text-secondary)]">
        未接管
      </span>
    );
  };

  const chartRefreshValue = String(config?.chart_refresh_hours ?? 6);

  return (
    <motion.div
      key="admin-fnmedia"
      initial={{ opacity: 0, y: 8 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0, y: -8 }}
      transition={{ type: 'spring', stiffness: 380, damping: 32 }}
      className="space-y-4"
    >
      {/* 卡片 1：飞牛影视接管总控与自检 */}
      <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
        <div className="flex flex-col lg:flex-row lg:items-start lg:justify-between gap-4">
          <div className="flex items-start gap-3 min-w-0">
            <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
              <Tv className="w-5 h-5" />
            </div>
            <div className="min-w-0">
              <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">飞牛影视接管</h3>
              <p className="text-[12px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
                可选插件模式：接管后飞牛影视搜索框直接出现【在线】片源，点开即播夸克 4K（302 直连，0 NAS
                上传流量）
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 shrink-0">
            {renderBadge()}
            <MacButton
              size="sm"
              variant={status?.active ? 'danger' : 'primary'}
              disabled={loading || toggling || (!status?.active && !status?.can_enable)}
              onClick={handleToggle}
            >
              {toggling ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Power className="w-3.5 h-3.5" />
              )}
              {status?.active ? '关闭接管' : '开启接管'}
            </MacButton>
            <MacButton size="sm" disabled={loading} onClick={() => void loadStatus()}>
              <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
              刷新
            </MacButton>
            <MacButton
              size="sm"
              disabled={loading || rebinding || !status?.can_enable}
              onClick={handleRebind}
            >
              {rebinding ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Sparkles className="w-3.5 h-3.5" />
              )}
              重新接管
            </MacButton>
            <MacButton size="sm" disabled={loading || checking} onClick={handleSelfCheck}>
              {checking ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Zap className="w-3.5 h-3.5" />
              )}
              搜索链路自检
            </MacButton>
          </div>
        </div>

        {status && !status.can_enable && (
          <div
            className={`rounded-2xl border px-4 py-3 text-[13px] flex items-start gap-2.5 ${
              isNeedRoot
                ? 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-200'
                : 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300'
            }`}
          >
            <ShieldAlert className="w-4 h-4 shrink-0 mt-0.5" />
            <div className="leading-relaxed space-y-1">
              <div>
                <strong>
                  {isNeedRoot
                    ? '已检测到飞牛影视环境，但当前进程缺少 root 权限：'
                    : '当前环境禁止开启飞牛影视接管：'}
                </strong>
                {status.reason ||
                  '仅支持在飞牛 fnOS 宿主机以 root 权限（.fpk 或宿主机二进制）运行。'}
              </div>
              {isNeedRoot && (
                <div className="text-[12px] opacity-90">
                  解决方法：飞牛 <code>.fpk</code> 安装包已默认以 <code>root</code> 运行；若为飞牛宿主机独立二进制部署，请改用{' '}
                  <code>systemd</code> 服务（默认 root）或 <code>sudo</code> 启动后再刷新本页即可开启。
                </div>
              )}
              {isPluginConflict && !config?.coexist_upstream && (
                <div className="text-[12px] opacity-90">
                  检测到第三方插件占用上游 socket。可开启下方「
                  <strong>红果短剧 / 上游扩展单链共存</strong>
                  」开关后重新尝试「开启接管」。
                </div>
              )}
            </div>
          </div>
        )}

        <div
          className={`rounded-2xl px-4 py-3 flex items-center justify-between gap-3 ${
            config?.coexist_upstream
              ? 'border border-cyan-500/30 bg-cyan-500/10'
              : 'subtle-chip'
          }`}
        >
          <div className="flex items-start gap-2.5 min-w-0">
            <Link2 className="w-4 h-4 text-cyan-600 dark:text-cyan-400 shrink-0 mt-0.5" />
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">
                红果短剧 / 上游扩展单链共存
              </div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
                与第三方飞牛扩展插件共享上游通道，无需卸载对方即可共存；开启后可直接尝试「开启接管」。
              </div>
            </div>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            {coexistSaving && <Loader2 className="w-4 h-4 animate-spin text-[var(--text-secondary)]" />}
            <MacSwitch
              checked={config?.coexist_upstream ?? false}
              onChange={() => void handleCoexistToggle()}
              disabled={configBusy || coexistSaving}
            />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <div className="subtle-chip rounded-2xl p-4 space-y-1">
            <div className="text-[12px] text-[var(--text-secondary)]">状态说明</div>
            <div className="text-[13px] font-semibold leading-snug break-words text-[var(--text-primary)]">
              {loading ? '正在探测飞牛影视运行环境...' : status?.status_text || '—'}
            </div>
          </div>
          <div className="subtle-chip rounded-2xl p-4 space-y-1">
            <div className="text-[12px] text-[var(--text-secondary)]">已注入在线条目</div>
            <div className="text-[18px] font-bold tabular-nums text-[var(--text-primary)]">
              {status ? `${status.injected_count} 部` : '—'}
            </div>
          </div>
          <div className="subtle-chip rounded-2xl p-4 space-y-1">
            <div className="text-[12px] text-[var(--text-secondary)]">默认播放画质与直连</div>
            <div className="text-[14px] font-semibold text-[var(--text-primary)]">
              {status?.quality_strategy || '夸克 4K · 302 直连'}
            </div>
            {status && status.last_resolve_ms > 0 && (
              <div className="text-[11px] text-[var(--text-secondary)]">
                最近 4K 解析耗时：{status.last_resolve_ms} ms · 命中{' '}
                {status.stats?.hits_302 ?? 0} 次
              </div>
            )}
          </div>
        </div>

        <div className="subtle-chip rounded-2xl p-4 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-[13px] font-semibold text-[var(--text-primary)]">接管自检</div>
            <MacButton size="sm" disabled={!status?.diagnostics_text} onClick={handleCopyDiag}>
              {copiedDiag ? (
                <Check className="w-3.5 h-3.5 text-emerald-500" />
              ) : (
                <Copy className="w-3.5 h-3.5" />
              )}
              {copiedDiag ? '已复制诊断信息' : '复制诊断信息'}
            </MacButton>
          </div>
          <div className="space-y-2.5">
            {loading ? (
              <div className="text-[12px] text-[var(--text-secondary)] flex items-center gap-2 py-2">
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                正在执行飞牛 OS 4 重环境校验...
              </div>
            ) : (
              (status?.checks || []).map((item) => (
                <div key={item.key} className="flex items-start gap-2 text-[13px] leading-relaxed">
                  {item.status === 'ok' ? (
                    <CheckCircle2 className="w-4 h-4 text-emerald-500 shrink-0 mt-0.5" />
                  ) : item.status === 'warn' ? (
                    <AlertTriangle className="w-4 h-4 text-amber-500 shrink-0 mt-0.5" />
                  ) : (
                    <XCircle className="w-4 h-4 text-rose-500 shrink-0 mt-0.5" />
                  )}
                  <div className="min-w-0 break-words">
                    <span className="font-medium text-[var(--text-primary)]">{item.label}</span>
                    <span className="mx-1.5 text-[var(--text-tertiary)]">·</span>
                    <span className="text-[var(--text-secondary)]">{item.detail}</span>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>

        {selfCheck && (
          <div
            className={`rounded-2xl border px-4 py-3.5 space-y-1.5 text-[13px] ${
              selfCheck.ok
                ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-800 dark:text-emerald-200'
                : 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-200'
            }`}
          >
            <div className="font-semibold">
              搜索链路自检（关键词「{selfCheck.keyword}」）：{selfCheck.message}
            </div>
            <div className="text-[12px] opacity-90">
              响应共 {selfCheck.total_count} 条，其中【在线】卡片 {selfCheck.online_count} 条
            </div>
            {selfCheck.samples?.length > 0 && (
              <div className="text-[12px] opacity-80 break-all">
                样例：{selfCheck.samples.join(' / ')}
              </div>
            )}
          </div>
        )}
      </section>

      {/* 卡片 2：虚拟媒体库管理 */}
      <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
        <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-3">
          <div className="flex items-start gap-3 min-w-0">
            <div className="w-10 h-10 rounded-2xl bg-indigo-500/12 text-indigo-600 dark:text-indigo-400 flex items-center justify-center shrink-0">
              <LayoutGrid className="w-5 h-5" />
            </div>
            <div>
              <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">虚拟媒体库管理</h3>
              <p className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                勾选要在飞牛影视左侧展示的豆瓣推荐菜单（共 {chartDefs.length} 项）
              </p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2 shrink-0">
            <MacButton size="sm" disabled={configBusy} onClick={selectDefaultCharts}>
              默认 4 项
            </MacButton>
            <MacButton size="sm" disabled={configBusy} onClick={selectAllCharts}>
              全选
            </MacButton>
            <MacButton size="sm" disabled={configBusy} onClick={clearCharts}>
              清空
            </MacButton>
            <MacButton
              size="sm"
              disabled={configBusy || refreshingCharts}
              onClick={handleRefreshCharts}
            >
              {refreshingCharts ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <RefreshCw className="w-3.5 h-3.5" />
              )}
              立即刷新热榜
            </MacButton>
          </div>
        </div>

        {loadingConfig ? (
          <div className="text-[12px] text-[var(--text-secondary)] flex items-center gap-2 py-4">
            <Loader2 className="w-3.5 h-3.5 animate-spin" />
            正在加载豆瓣菜单...
          </div>
        ) : (
          <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2.5">
            {chartDefs.map((def) => {
              const selected = (config?.enabled_chart_libs || []).includes(def.id);
              return (
                <button
                  key={def.id}
                  type="button"
                  onClick={() => toggleChartLib(def.id)}
                  disabled={configBusy}
                  className={`rounded-2xl p-3 text-left transition-colors disabled:opacity-50 ${
                    selected
                      ? 'bg-[#2563EB]/10 border border-[#2563EB]/35 text-[var(--text-primary)] shadow-sm'
                      : 'subtle-chip subtle-chip-hover'
                  }`}
                >
                  <div className="flex items-start justify-between gap-1.5">
                    <div className="text-[12px] font-semibold leading-snug line-clamp-2">{def.title}</div>
                    {selected && <Check className="w-3.5 h-3.5 text-[#2563EB] dark:text-[#0A84FF] shrink-0" />}
                  </div>
                  <div className="mt-1.5">{renderCategoryBadge(def.category)}</div>
                </button>
              );
            })}
          </div>
        )}

        <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
          <div>
            <div className="text-[12px] font-semibold text-[var(--text-primary)]">热榜缓存刷新周期</div>
            <div className="text-[11px] text-[var(--text-secondary)]">豆瓣热榜数据自动刷新间隔</div>
          </div>
          <div className={configBusy ? 'opacity-50 pointer-events-none' : ''}>
            <MacSegmented
              layoutId="fnmedia-refresh-seg"
              size="sm"
              options={CHART_REFRESH_SEG_OPTIONS}
              value={chartRefreshValue}
              onChange={(v) =>
                patchConfig('chart_refresh_hours', Number(v) as FnMediaConfig['chart_refresh_hours'])
              }
            />
          </div>
        </div>

        <div className="text-[12px] text-[var(--text-secondary)]">
          已选 {(config?.enabled_chart_libs || []).length} 个菜单 · 热榜缓存{' '}
          {cacheStats?.charts_count ?? 0} 条
        </div>

        <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3">
          <div className="min-w-0">
            <div className="text-[13px] font-semibold text-[var(--text-primary)]">开启原生分类/年份筛选</div>
            <div className="text-[11px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
              在飞牛影视虚拟库详情页启用豆瓣分类与年份筛选
            </div>
          </div>
          <MacSwitch
            checked={config?.enable_native_filter ?? false}
            onChange={(v) => patchConfig('enable_native_filter', v)}
            disabled={configBusy}
          />
        </div>
      </section>

      {/* 卡片 3：播放与选源策略 */}
      <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
        <div className="flex items-start gap-3">
          <div className="w-10 h-10 rounded-2xl bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 flex items-center justify-center shrink-0">
            <Play className="w-5 h-5" />
          </div>
          <div>
            <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">播放与选源策略</h3>
            <p className="text-[11px] text-[var(--text-secondary)] mt-0.5">
              控制多源目录与播放链路行为
            </p>
          </div>
        </div>

        <div className="space-y-2">
          <div className="text-[12px] font-semibold text-[var(--text-primary)]">多源选择方式</div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            {(
              [
                {
                  value: 'inline' as const,
                  title: '内联选源（推荐）',
                  desc: '点海报直接进入单季详情与选集，在播放器「画质/线路」菜单内无缝切换夸克源',
                },
                {
                  value: 'folder' as const,
                  title: '目录选源',
                  desc: '点海报先进入多源目录页手动挑源，再进入详情与选集',
                },
              ] as const
            ).map((opt) => {
              const selected = config?.source_select_mode === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  disabled={configBusy}
                  onClick={() => patchConfig('source_select_mode', opt.value)}
                  className={`rounded-2xl p-4 text-left transition-colors disabled:opacity-50 ${
                    selected
                      ? 'bg-[#2563EB]/10 border border-[#2563EB]/35 text-[var(--text-primary)] shadow-sm'
                      : 'subtle-chip subtle-chip-hover'
                  }`}
                >
                  <div className="text-[13px] font-semibold">{opt.title}</div>
                  <div className="text-[11px] text-[var(--text-secondary)] mt-1 leading-relaxed">
                    {opt.desc}
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">原画直连优先</div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                可用时优先使用夸克原画 302 直连
              </div>
            </div>
            <MacSwitch
              checked={config?.prefer_direct_original ?? false}
              onChange={(v) => patchConfig('prefer_direct_original', v)}
              disabled={configBusy}
            />
          </div>
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">
                HLS 首段预热与 Keepahead
              </div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                转码 HLS 起播前预拉首段与滑动窗口
              </div>
            </div>
            <MacSwitch
              checked={config?.enable_hls_prefetch ?? false}
              onChange={(v) => patchConfig('enable_hls_prefetch', v)}
              disabled={configBusy}
            />
          </div>
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3 sm:col-span-2">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">失败自动换源</div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                播放失败时自动尝试下一个夸克候选源
              </div>
            </div>
            <MacSwitch
              checked={config?.auto_fallback_on_error ?? false}
              onChange={(v) => patchConfig('auto_fallback_on_error', v)}
              disabled={configBusy}
            />
          </div>
        </div>

        <div className="subtle-chip rounded-2xl px-4 py-3 space-y-2">
          <label htmlFor="fnmedia-short-wait" className="text-[13px] font-semibold text-[var(--text-primary)]">
            起播等待秒数
          </label>
          <div className="text-[11px] text-[var(--text-secondary)]">
            转码链路最短等待时间（3–30 秒，默认 15）
          </div>
          <div className="flex items-center gap-3">
            <input
              id="fnmedia-short-wait"
              type="range"
              min={3}
              max={30}
              step={1}
              disabled={configBusy}
              value={config?.short_wait_sec ?? 15}
              onChange={(e) =>
                patchConfig('short_wait_sec', Math.min(30, Math.max(3, Number(e.target.value))))
              }
              className="flex-1 accent-[#2563EB]"
            />
            <span className="text-[13px] font-bold tabular-nums w-10 text-right text-[var(--text-primary)]">
              {config?.short_wait_sec ?? 15}s
            </span>
          </div>
        </div>
      </section>

      {/* 卡片 4：搜索注入与过滤设置 */}
      <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
        <div className="flex items-start gap-3">
          <div className="w-10 h-10 rounded-2xl bg-amber-500/12 text-amber-600 dark:text-amber-400 flex items-center justify-center shrink-0">
            <Search className="w-5 h-5" />
          </div>
          <div>
            <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">搜索注入设置</h3>
            <p className="text-[11px] text-[var(--text-secondary)] mt-0.5">
              飞牛影视搜索框在线片源注入行为
            </p>
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">
                开启飞牛搜索框在线注入
              </div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                在飞牛影视全局搜索中插入【在线】夸克片源卡片
              </div>
            </div>
            <MacSwitch
              checked={config?.search_inject_enabled ?? false}
              onChange={(v) => patchConfig('search_inject_enabled', v)}
              disabled={configBusy}
            />
          </div>
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">影片级豆瓣聚合</div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                同类资源合并为单张豆瓣海报卡片
              </div>
            </div>
            <MacSwitch
              checked={config?.search_aggregate_by_movie ?? false}
              onChange={(v) => patchConfig('search_aggregate_by_movie', v)}
              disabled={configBusy}
            />
          </div>
          <div className="subtle-chip rounded-2xl px-4 py-3 flex items-center justify-between gap-3 sm:col-span-2">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-[var(--text-primary)]">在线片源优先置顶</div>
              <div className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                搜索结果中【在线】卡片排在本地库之前
              </div>
            </div>
            <MacSwitch
              checked={config?.search_online_first ?? false}
              onChange={(v) => patchConfig('search_online_first', v)}
              disabled={configBusy}
            />
          </div>
        </div>

        <div className="subtle-chip rounded-2xl px-4 py-3 space-y-2">
          <label htmlFor="fnmedia-max-sources" className="text-[13px] font-semibold text-[var(--text-primary)]">
            单影片最大候选夸克源数
          </label>
          <div className="text-[11px] text-[var(--text-secondary)]">
            每部影片保留的在线候选源上限（1–12，默认 6）
          </div>
          <div className="flex items-center gap-3">
            <input
              id="fnmedia-max-sources"
              type="range"
              min={1}
              max={12}
              step={1}
              disabled={configBusy}
              value={config?.max_sources_per_title ?? 6}
              onChange={(e) =>
                patchConfig(
                  'max_sources_per_title',
                  Math.min(12, Math.max(1, Number(e.target.value)))
                )
              }
              className="flex-1 accent-[#2563EB]"
            />
            <span className="text-[13px] font-bold tabular-nums w-8 text-right text-[var(--text-primary)]">
              {config?.max_sources_per_title ?? 6}
            </span>
          </div>
        </div>

        <div className="space-y-2">
          <label
            htmlFor="fnmedia-noise-keywords"
            className="text-[13px] font-semibold text-[var(--text-primary)]"
          >
            自定义噪声过滤词
          </label>
          <div className="text-[11px] text-[var(--text-secondary)]">
            逗号或换行分隔，保存时自动去重；例如：枪版, 预告片, 花絮
          </div>
          <textarea
            id="fnmedia-noise-keywords"
            rows={3}
            disabled={configBusy}
            value={noiseKeywordsText}
            onChange={(e) => setNoiseKeywordsText(e.target.value)}
            placeholder="枪版, 预告片, 花絮"
            className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] resize-y min-h-[72px] focus:outline-none focus:ring-2 focus:ring-[#2563EB]/30 text-[var(--text-primary)]"
          />
        </div>

        <div
          className={`rounded-2xl px-4 py-3 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 ${
            dirty
              ? 'border border-amber-500/30 bg-amber-500/10'
              : 'subtle-chip'
          }`}
        >
          <div className="text-[12px]">
            {dirty ? (
              <span className="text-amber-700 dark:text-amber-300 font-medium">有未保存的配置修改</span>
            ) : (
              <span className="text-[var(--text-secondary)]">配置已与服务器同步</span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <MacButton
              size="sm"
              variant="secondary"
              disabled={!dirty || savingConfig}
              onClick={handleRevertConfig}
            >
              <RotateCcw className="w-3.5 h-3.5" />
              还原未保存修改
            </MacButton>
            <MacButton
              size="sm"
              variant="primary"
              disabled={!dirty || savingConfig || configBusy}
              onClick={handleSaveAllConfig}
            >
              {savingConfig ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Save className="w-3.5 h-3.5" />
              )}
              保存全部配置
            </MacButton>
          </div>
        </div>
      </section>

      {/* 卡片 5：数据维护与实时日志 */}
      <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
        <div className="flex items-start gap-3">
          <div className="w-10 h-10 rounded-2xl bg-sky-500/12 text-sky-600 dark:text-sky-400 flex items-center justify-center shrink-0">
            <Database className="w-5 h-5" />
          </div>
          <div>
            <h3 className="text-[15px] font-semibold text-[var(--text-primary)]">数据维护</h3>
            <p className="text-[11px] text-[var(--text-secondary)] mt-0.5">
              缓存与持久化统计 · 一键清理
            </p>
          </div>
        </div>

        <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-2.5">
          {(
            [
              { label: '已索引影片', value: cacheStats?.titles_count ?? 0 },
              { label: '豆瓣热榜缓存', value: cacheStats?.charts_count ?? 0 },
              { label: '收藏记录', value: cacheStats?.favorites_count ?? 0 },
              { label: '观影进度', value: cacheStats?.history_count ?? 0 },
              {
                label: 'HLS 分片缓存',
                value: formatBytes(cacheStats?.seg_cache_bytes || 0),
                isText: true,
              },
            ] as const
          ).map((item) => (
            <div key={item.label} className="subtle-chip rounded-2xl p-3 space-y-1">
              <div className="text-[10px] text-[var(--text-secondary)] leading-snug">{item.label}</div>
              <div
                className={`font-bold tabular-nums text-[var(--text-primary)] ${
                  'isText' in item && item.isText ? 'text-[12px]' : 'text-[16px]'
                }`}
              >
                {item.value}
              </div>
            </div>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <MacButton size="sm" disabled={clearingScope !== null} onClick={() => void handleClearCache('hls')}>
            {clearingScope === 'hls' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Trash2 className="w-3.5 h-3.5" />
            )}
            清理 HLS 缓存
          </MacButton>
          <MacButton
            size="sm"
            disabled={clearingScope !== null}
            onClick={() => void handleClearCache('charts')}
          >
            {clearingScope === 'charts' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Trash2 className="w-3.5 h-3.5" />
            )}
            清理热榜缓存
          </MacButton>
          <MacButton
            size="sm"
            variant="danger"
            disabled={clearingScope !== null}
            onClick={() => void handleClearCache('all')}
          >
            {clearingScope === 'all' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Trash2 className="w-3.5 h-3.5" />
            )}
            清理全部缓存
          </MacButton>
        </div>

        <div className="space-y-3 pt-1">
          <div className="flex flex-col gap-3">
            <div className="flex items-start gap-3">
              <div className="w-9 h-9 rounded-xl bg-[var(--surface-subtle)] border border-[var(--border-hairline)] text-[var(--text-secondary)] flex items-center justify-center shrink-0">
                <Terminal className="w-4 h-4" />
              </div>
              <div className="min-w-0">
                <div className="text-[13px] font-semibold text-[var(--text-primary)]">飞牛接管实时日志</div>
                <div className="text-[11px] text-[var(--text-secondary)]">
                  单独记录左侧虚拟库、搜索注入、4K 302/HLS 同源代理与播放报错详情（最多保留 200 条）
                </div>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <MacSegmented
                layoutId="fnmedia-log-filter-seg"
                size="sm"
                options={LOG_FILTER_OPTIONS}
                value={logFilter}
                onChange={setLogFilter}
              />
              <MacButton size="sm" disabled={loadingLogs} onClick={() => void loadLogs(logFilter)}>
                <RefreshCw className={`w-3.5 h-3.5 ${loadingLogs ? 'animate-spin' : ''}`} />
                刷新
              </MacButton>
              <MacButton size="sm" disabled={logs.length === 0} onClick={handleCopyLogs}>
                {copiedLogs ? (
                  <Check className="w-3.5 h-3.5 text-emerald-500" />
                ) : (
                  <Copy className="w-3.5 h-3.5" />
                )}
                {copiedLogs ? '已复制' : '复制'}
              </MacButton>
              <MacButton size="sm" disabled={logs.length === 0} onClick={handleClearLogs}>
                <Trash2 className="w-3.5 h-3.5" />
                清空
              </MacButton>
            </div>
          </div>

          <div className="subtle-chip rounded-2xl max-h-72 overflow-y-auto divide-y divide-[var(--border-hairline)]">
            {logs.length === 0 ? (
              <div className="py-8 text-center text-[12px] text-[var(--text-secondary)]">
                {loadingLogs
                  ? '正在加载飞牛接管日志...'
                  : logFilter === 'nonok'
                  ? '暂无 api nonok 日志'
                  : '暂无接管日志，在飞牛影视中搜索或点播后将在此实时显示'}
              </div>
            ) : (
              logs.map((entry) => {
                const badgeCls =
                  entry.level === 'error'
                    ? 'bg-rose-500/15 text-rose-600 dark:text-rose-400 border-rose-500/25'
                    : entry.level === 'warn'
                    ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/25'
                    : 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#0A84FF] border-[#2563EB]/20';
                return (
                  <div
                    key={entry.id}
                    className="px-3 py-2 text-[12px] flex flex-col sm:flex-row sm:items-center gap-1.5 sm:gap-2.5 leading-relaxed"
                  >
                    <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                      <span className="font-mono text-[11px] text-[var(--text-secondary)] tabular-nums">
                        {entry.time}
                      </span>
                      <span
                        className={`inline-flex items-center rounded-md border px-1.5 py-0.5 text-[10px] font-semibold uppercase ${badgeCls}`}
                      >
                        {entry.level}
                      </span>
                      <span className="inline-flex items-center rounded-md subtle-chip px-1.5 py-0.5 text-[10px] font-medium">
                        {entry.stage}
                      </span>
                      <span className="inline-flex items-center rounded-md subtle-chip px-1.5 py-0.5 text-[10px] text-[var(--text-secondary)]">
                        {entry.client}
                      </span>
                      {entry.elapsed_ms > 0 && (
                        <span className="font-mono text-[10px] text-[var(--text-secondary)] tabular-nums">
                          {entry.elapsed_ms}ms
                        </span>
                      )}
                    </div>
                    <div className="min-w-0 break-all text-[var(--text-primary)]">{entry.message}</div>
                  </div>
                );
              })
            )}
          </div>
        </div>
      </section>
    </motion.div>
  );
};
