import React, { useEffect, useState } from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import { Key, KeyRound, Tv, Download, ExternalLink, Activity, Film, Globe, HardDrive, ShieldAlert, Trash2, QrCode, Loader2, CheckCircle2, Users, Plus, Shield, RefreshCw, X, FileText, Search, ChevronDown, ChevronRight, Copy, Check, Database } from 'lucide-react';
import { api, formatBytes } from '../api';
import type { AdminCacheStats, AdminLibraryStorageItem, AdminPreviewSessionDetail, AdminStorageScope, AdminUser, CacheClearScope, LogDaySummary, LogLevel, LogLevelCounts, LogRecord, QuarkProfile, SettingsResponse } from '../types';
import { copyToClipboard } from '../utils/clipboard';
import { MacButton, MacSegmented, MacSwitch } from './MacControls';
import { AdminResetPasswordModal } from './PasswordModals';

interface SettingsViewProps {
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

function formatCacheBytes(bytes?: number): string {
  if (typeof bytes !== 'number') return '—';
  return bytes > 0 ? formatBytes(bytes) : '0 B';
}

const PREVIEW_CACHE_HOUR_PRESETS = ['0', '12', '24', '72', '168'] as const;

function formatPoolGB(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 GB';
  const gb = bytes / (1024 * 1024 * 1024);
  if (gb < 0.01) {
    return formatBytes(bytes);
  }
  if (gb >= 0.5 && Math.abs(gb - Math.round(gb)) < 0.005) {
    return `${Math.round(gb)} GB`;
  }
  return `${gb.toFixed(gb >= 10 ? 1 : 2)} GB`;
}

function formatCacheUpdatedAt(ts?: number): string {
  if (!ts || ts <= 0) return '';
  const ms = ts > 1e12 ? ts : ts * 1000;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

const CACHE_SCOPE_LABELS: Record<CacheClearScope, string> = {
  search: '搜片缓存',
  douban: '豆瓣榜单缓存',
  posters: '海报图片缓存',
  subtitles: '在线字幕缓存',
};

export const SettingsView: React.FC<SettingsViewProps> = ({ onNotify }) => {
  const [subTab, setSubTab] = useState<'system' | 'users' | 'logs'>('system');
  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [profile, setProfile] = useState<QuarkProfile | null>(null);
  const [cookieInput, setCookieInput] = useState('');
  const [savingCookie, setSavingCookie] = useState(false);

  const [tmdbApiKey, setTmdbApiKey] = useState('');
  const [tmdbApiHost, setTmdbApiHost] = useState('https://api.themoviedb.org');
  const [tmdbImageHost, setTmdbImageHost] = useState('https://image.tmdb.org');
  const [tmdbLanguage, setTmdbLanguage] = useState('zh-CN');
  const [tmdbProxy, setTmdbProxy] = useState('');
  const [testingTmdb, setTestingTmdb] = useState(false);
  const [testingProxy, setTestingProxy] = useState(false);
  const [pansouProxy, setPansouProxy] = useState('');
  const [logRetentionDays, setLogRetentionDays] = useState('14');
  const [allowRegister, setAllowRegister] = useState(false);
  const [tmpQuarkPath, setTmpQuarkPath] = useState('/_MoonCast_Tmp');
  const [libraryQuarkPath, setLibraryQuarkPath] = useState('/MoonCast_Library');
  const [guestHourlyLimit, setGuestHourlyLimit] = useState('3');
  const [guestDailyLimit, setGuestDailyLimit] = useState('8');
  const [guestMaxConcurrent, setGuestMaxConcurrent] = useState('1');
  const [guestMaxResolution, setGuestMaxResolution] = useState('4k');
  const [previewCacheHours, setPreviewCacheHours] = useState('72');
  const [previewCacheCustomMode, setPreviewCacheCustomMode] = useState(false);
  const [previewCacheMaxGB, setPreviewCacheMaxGB] = useState('500');
  const [savingSys, setSavingSys] = useState(false);

  const [logDays, setLogDays] = useState<LogDaySummary[]>([]);
  const [logDate, setLogDate] = useState('');
  const [logCategory, setLogCategory] = useState<'all' | 'player' | 'server'>('all');
  const [logLevel, setLogLevel] = useState<LogLevel>('all');
  const [logKeyword, setLogKeyword] = useState('');
  const [logCounts, setLogCounts] = useState<LogLevelCounts>({ all: 0, action: 0, warn: 0, error: 0 });
  const [logRecords, setLogRecords] = useState<LogRecord[]>([]);
  const [expandedLogIdx, setExpandedLogIdx] = useState<number | null>(null);
  const [copiedLogIdx, setCopiedLogIdx] = useState<number | null>(null);
  const [loadingLogs, setLoadingLogs] = useState(false);

  const [cookieQrToken, setCookieQrToken] = useState('');
  const [cookieQrImg, setCookieQrImg] = useState('');
  const [cookieQrStatus, setCookieQrStatus] = useState('');
  const [cookieQrLoading, setCookieQrLoading] = useState(false);

  const [qrToken, setQrToken] = useState('');
  const [qrImg, setQrImg] = useState('');
  const [qrStatus, setQrStatus] = useState('');
  const [tvQrLoading, setTvQrLoading] = useState(false);

  const [users, setUsers] = useState<AdminUser[]>([]);
  const [newUsername, setNewUsername] = useState('');
  const [newDisplay, setNewDisplay] = useState('');
  const [newUserPwd, setNewUserPwd] = useState('');
  const [newUserRole, setNewUserRole] = useState<'user' | 'admin'>('user');
  const [resetPwdUser, setResetPwdUser] = useState<AdminUser | null>(null);

  const [cacheStats, setCacheStats] = useState<AdminCacheStats | null>(null);
  const [loadingCacheStats, setLoadingCacheStats] = useState(false);
  const [clearingScope, setClearingScope] = useState<CacheClearScope | null>(null);
  const [confirmClearScope, setConfirmClearScope] = useState<CacheClearScope | null>(null);

  const [detailScope, setDetailScope] = useState<AdminStorageScope | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [previewDetails, setPreviewDetails] = useState<AdminPreviewSessionDetail[]>([]);
  const [libraryDetails, setLibraryDetails] = useState<AdminLibraryStorageItem[]>([]);
  const [libraryFilter, setLibraryFilter] = useState<'all' | 'movie' | 'tv'>('all');
  const [destroyingSid, setDestroyingSid] = useState<string | null>(null);

  const openStorageDetail = async (scope: AdminStorageScope) => {
    setDetailScope(scope);
    if (scope === 'library') {
      setLibraryFilter('all');
    }
    setDetailLoading(true);
    try {
      const res = await api.getAdminStorageDetails(scope);
      if (scope === 'library') {
        setLibraryDetails((res.items || []) as AdminLibraryStorageItem[]);
      } else {
        setPreviewDetails((res.items || []) as AdminPreviewSessionDetail[]);
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取明细失败', 'error');
    } finally {
      setDetailLoading(false);
    }
  };

  const handleForceDestroySession = async (sessionId: string) => {
    setDestroyingSid(sessionId);
    try {
      await api.forceDestroyPreview(sessionId);
      setPreviewDetails((prev) => prev.filter((item) => item.id !== sessionId));
      onNotify('已强制清理该缓存会话');
      void loadCacheStats(false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '强制清理失败', 'error');
    } finally {
      setDestroyingSid(null);
    }
  };

  useEffect(() => {
    if (!detailScope) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setDetailScope(null);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [detailScope]);

  const loadCacheStats = async (notifyOnError = false) => {
    setLoadingCacheStats(true);
    try {
      const res = await api.getAdminCacheStats();
      setCacheStats(res);
    } catch (err: unknown) {
      if (notifyOnError) {
        onNotify(err instanceof Error ? err.message : '加载缓存统计失败', 'error');
      }
    } finally {
      setLoadingCacheStats(false);
    }
  };

  const handleClearCache = async (scope: CacheClearScope) => {
    setClearingScope(scope);
    setConfirmClearScope(null);
    try {
      const res = await api.clearAdminCache(scope);
      if (res?.stats) {
        setCacheStats(res.stats);
      } else {
        void loadCacheStats(false);
      }
      onNotify(`已清空${CACHE_SCOPE_LABELS[scope]}`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : `清空${CACHE_SCOPE_LABELS[scope]}失败`, 'error');
    } finally {
      setClearingScope(null);
    }
  };

  const load = async () => {
    try {
      const [s, uList] = await Promise.all([
        api.getSettings(),
        api.adminListUsers(),
      ]);
      setSettings(s);
      setTmdbApiHost(s.tmdb_api_host || 'https://api.themoviedb.org');
      setTmdbImageHost(s.tmdb_image_host || 'https://image.tmdb.org');
      setTmdbLanguage(s.tmdb_language || 'zh-CN');
      setTmdbProxy(s.tmdb_proxy_url || '');
      setPansouProxy(s.pansou_proxy || '');
      setLogRetentionDays(s.log_retention_days || '14');
      setAllowRegister(s.allow_register);
      setTmpQuarkPath(s.tmp_quark_path || '/_MoonCast_Tmp');
      setLibraryQuarkPath(s.library_quark_path || '/MoonCast_Library');
      setGuestHourlyLimit(s.guest_hourly_limit || '3');
      setGuestDailyLimit(s.guest_daily_limit || '8');
      setGuestMaxConcurrent(s.guest_max_concurrent || '1');
      setGuestMaxResolution(s.guest_max_resolution || '4k');
      const rawHoursTrimmed =
        s.preview_cache_hours == null ? '' : String(s.preview_cache_hours).trim();
      const rawHours = rawHoursTrimmed !== '' ? rawHoursTrimmed : '72';
      const isPresetHours = (PREVIEW_CACHE_HOUR_PRESETS as readonly string[]).includes(rawHours);
      setPreviewCacheHours(rawHours);
      setPreviewCacheCustomMode(!isPresetHours);
      setPreviewCacheMaxGB(s.preview_cache_max_gb || '500');
      setUsers(uList || []);
      if (s.has_quark_cookie) {
        api.getQuarkProfile().then(setProfile).catch(() => {});
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载管理设置失败', 'error');
    }
  };

  useEffect(() => {
    load();
    loadCacheStats();
  }, []);

  useEffect(() => {
    if (!cookieQrToken) return;
    let cancelled = false;
    let timer: number | undefined;
    const pollOnce = async () => {
      try {
        const r = await api.pollCookieQR(cookieQrToken);
        if (cancelled) return;
        if (r.status === 'confirmed') {
          setCookieQrToken('');
          setCookieQrImg('');
          setCookieQrStatus('');
          if (r.profile) setProfile(r.profile);
          onNotify(r.message || '扫码登录成功，夸克 Cookie 已更新');
          load();
          return;
        }
        if (r.status === 'expired' || r.status === 'failed') {
          const msg = r.message || '二维码已失效，请点击刷新重新获取';
          setCookieQrStatus(msg);
          setCookieQrToken('');
          onNotify(msg, 'error');
          return;
        }
      } catch (err: unknown) {
        if (cancelled) return;
        setCookieQrStatus(err instanceof Error ? err.message : '轮询扫码状态失败，请重试');
      }
      if (!cancelled) {
        timer = window.setTimeout(pollOnce, 2000);
      }
    };
    timer = window.setTimeout(pollOnce, 2000);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [cookieQrToken]);

  useEffect(() => {
    if (!qrToken) return;
    let cancelled = false;
    let timer: number | undefined;
    const pollOnce = async () => {
      try {
        const r = await api.pollQuarkTVQR(qrToken);
        if (cancelled) return;
        if (r.status === 'confirmed') {
          setQrToken('');
          setQrImg('');
          setQrStatus('');
          onNotify('夸克 TV 4K 凭证绑定成功');
          load();
          return;
        }
        if (r.status === 'expired' || r.status === 'failed') {
          const msg = r.message || '二维码已失效，请重新获取';
          setQrStatus(msg);
          setQrToken('');
          onNotify(msg, 'error');
          return;
        }
      } catch (err: unknown) {
        if (cancelled) return;
        setQrStatus(err instanceof Error ? err.message : '轮询 TV 扫码失败，请重试');
      }
      if (!cancelled) {
        timer = window.setTimeout(pollOnce, 2000);
      }
    };
    timer = window.setTimeout(pollOnce, 2000);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [qrToken]);

  const handleSaveCookie = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!cookieInput.trim() || savingCookie) return;
    setSavingCookie(true);
    try {
      const p = await api.updateCookie(cookieInput.trim());
      setProfile(p);
      setCookieInput('');
      onNotify(`唯一夸克 Cookie 已验证生效（${p.nickname} · ${p.membership}）`);
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : 'Cookie 验证失败', 'error');
    } finally {
      setSavingCookie(false);
    }
  };

  const handleTVPref = async (res: string, dolby: boolean) => {
    try {
      const st = await api.updateQuarkTV(res, dolby);
      setSettings((prev) => (prev ? { ...prev, quarktv: st } : prev));
      onNotify('夸克 TV 画质偏好已更新');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '更新失败', 'error');
    }
  };

  const handleStartCookieQR = async () => {
    if (cookieQrLoading) return;
    setCookieQrLoading(true);
    try {
      const res = await api.startCookieQR();
      setCookieQrToken(res.token);
      setCookieQrImg(res.qr_image);
      setCookieQrStatus('请使用夸克 App 扫码并确认网页登录，成功后将自动写入并校验 Cookie');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取 Cookie 登录二维码失败', 'error');
    } finally {
      setCookieQrLoading(false);
    }
  };

  const handleStartQR = async () => {
    if (tvQrLoading) return;
    setTvQrLoading(true);
    try {
      const res = await api.startQuarkTVQR();
      setQrToken(res.token);
      setQrImg(res.qr_image);
      setQrStatus('请使用夸克 App 扫码授权 TV 4K 播控');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取 TV 二维码失败', 'error');
    } finally {
      setTvQrLoading(false);
    }
  };



  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [updateChecking, setUpdateChecking] = useState(false);
  const [updateInfo, setUpdateInfo] = useState<Awaited<ReturnType<typeof api.checkSystemUpdate>> | null>(null);
  const [selectedNode, setSelectedNode] = useState('auto');
  const [nodeList, setNodeList] = useState<Array<{ id: string; name: string; latency_ms: number; ok: boolean }>>([]);
  const [probingNodes, setProbingNodes] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [updatePct, setUpdatePct] = useState(0);
  const [updateLogs, setUpdateLogs] = useState<string[]>([]);
  const [showUpdateLogs, setShowUpdateLogs] = useState(false);
  const [updateStatusText, setUpdateStatusText] = useState('');

  const openSystemUpdate = async () => {
    setUpdateModalOpen(true);
    setUpdateChecking(true);
    setUpdateStatusText('');
    try {
      const info = await api.checkSystemUpdate(selectedNode);
      setUpdateInfo(info);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '检查更新失败', 'error');
    } finally {
      setUpdateChecking(false);
    }
  };

  const handleProbeNodes = async () => {
    setProbingNodes(true);
    try {
      const res = await api.probeUpdateNodes();
      setNodeList(res.nodes || []);
      onNotify('已完成更新节点延迟测速');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '测速失败', 'error');
    } finally {
      setProbingNodes(false);
    }
  };

  const handleApplyUpdate = async () => {
    setUpdating(true);
    setUpdatePct(25);
    setShowUpdateLogs(true);
    setUpdateStatusText('正在下载更新包并校验 SHA256...');
    setUpdateLogs(['[start] 正在发起系统更新...']);
    try {
      const res = await api.applySystemUpdate(selectedNode);
      setUpdateLogs(res.logs || []);
      if (!res.ok) {
        setUpdatePct(0);
        setUpdateStatusText(res.error || '更新未能完成');
        onNotify(res.error || '更新失败', 'error');
        setUpdating(false);
        return;
      }
      setUpdatePct(75);
      setUpdateStatusText('服务重启中，正在检测健康状态...');
      for (let i = 0; i < 16; i++) {
        await new Promise((r) => setTimeout(r, 800));
        try {
          const h = await api.health();
          if (h.status === 'ok') {
            setUpdatePct(100);
            setUpdateStatusText(`已成功升级至 v${h.version || res.target_version}，服务健康验收通过！`);
            setUpdateLogs((prev) => [...prev, `[health] status=${h.status} version=${h.version || res.target_version}`]);
            const latest = await api.checkSystemUpdate(selectedNode).catch(() => null);
            if (latest) setUpdateInfo(latest);
            setUpdating(false);
            return;
          }
        } catch {
          // restarting
        }
      }
      setUpdateStatusText('服务重启超时，请手动刷新页面确认');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '更新失败', 'error');
    } finally {
      setUpdating(false);
    }
  };

  const handleTestTmdb = async () => {
    setTestingTmdb(true);
    try {
      const res = await api.testTMDB();
      onNotify(`${res.message || "刮削源连通正常"}（耗时 ${res.elapsed_ms} ms）`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : 'TMDB 连通性测试失败', 'error');
    } finally {
      setTestingTmdb(false);
    }
  };

  const handleTestProxy = async () => {
    setTestingProxy(true);
    try {
      const res = await api.testProxy(pansouProxy.trim());
      onNotify(`${res.message || "代理连通正常"}（耗时 ${res.elapsed_ms} ms）`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : "代理连通性测试失败", "error");
    } finally {
      setTestingProxy(false);
    }
  };

  const handleSaveSys = async (e: React.FormEvent) => {
    e.preventDefault();
    const parsedHours = Number(previewCacheHours);
    const normalizedPreviewHours =
      previewCacheHours.trim() !== '' && Number.isFinite(parsedHours)
        ? String(Math.max(0, Math.min(720, Math.round(parsedHours))))
        : '72';
    setSavingSys(true);
    try {
      await api.updateSettings({
        tmdb_api_key: tmdbApiKey.trim() || undefined,
        tmdb_api_host: tmdbApiHost,
        tmdb_image_host: tmdbImageHost,
        tmdb_language: tmdbLanguage,
        tmdb_proxy_url: tmdbProxy,
        pansou_proxy: pansouProxy,
        log_retention_days: logRetentionDays,
        allow_register: allowRegister,
        tmp_quark_path: tmpQuarkPath,
        library_quark_path: libraryQuarkPath,
        guest_hourly_limit: guestHourlyLimit,
        guest_daily_limit: guestDailyLimit,
        guest_max_concurrent: guestMaxConcurrent,
        guest_max_resolution: guestMaxResolution,
        preview_cache_hours: normalizedPreviewHours,
        preview_cache_max_gb: previewCacheMaxGB,
      });
      onNotify('系统配置已保存');
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '保存失败', 'error');
    } finally {
      setSavingSys(false);
    }
  };

  const handleCleanupTmp = async () => {
    try {
      const res = await api.cleanupTmp();
      onNotify(`已彻底清理 ${res.cleaned} 项临时预览文件（含回收站）`);
      void loadCacheStats(false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清理失败', 'error');
    }
  };

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newUsername.trim() || !newUserPwd.trim()) return;
    try {
      await api.adminCreateUser({
        username: newUsername.trim(),
        display_name: newDisplay.trim(),
        password: newUserPwd,
        role: newUserRole,
      });
      setNewUsername('');
      setNewDisplay('');
      setNewUserPwd('');
      onNotify('用户已创建');
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '创建用户失败', 'error');
    }
  };

  const toggleDisableUser = async (u: AdminUser) => {
    try {
      await api.adminPatchUser(u.id, { disabled: !u.disabled });
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '操作失败', 'error');
    }
  };

  const toggleUserRole = async (u: AdminUser) => {
    try {
      await api.adminPatchUser(u.id, { role: u.role === 'admin' ? 'user' : 'admin' });
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '修改角色失败', 'error');
    }
  };

  const loadLogs = async (
    targetDate?: string,
    targetCat?: 'all' | 'player' | 'server',
    targetLevel?: LogLevel,
    targetKw?: string
  ) => {
    setLoadingLogs(true);
    setExpandedLogIdx(null);
    try {
      const days = await api.adminLogDays();
      setLogDays(days || []);
      const pickedDate = targetDate ?? (logDate || days?.[0]?.date || '');
      const pickedCat = targetCat ?? logCategory;
      const pickedLvl = targetLevel ?? logLevel;
      const pickedKw = targetKw ?? logKeyword;
      if (pickedDate) {
        setLogDate(pickedDate);
        const res = await api.adminReadLog(pickedDate, pickedCat, pickedLvl, pickedKw, 300);
        setLogRecords(res.records || []);
        setLogCounts(res.counts || { all: 0, action: 0, warn: 0, error: 0 });
      } else {
        setLogRecords([]);
        setLogCounts({ all: 0, action: 0, warn: 0, error: 0 });
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载日志失败', 'error');
    } finally {
      setLoadingLogs(false);
    }
  };

  useEffect(() => {
    if (subTab === 'logs') {
      loadLogs();
    }
  }, [subTab]);

  const handleCleanupLogs = async () => {
    try {
      const res = await api.adminCleanupLogs();
      onNotify(`已清理 ${res.removed} 个过期日期日志目录（保留最近 ${res.retention_days} 天）`);
      loadLogs();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清理日志失败', 'error');
    }
  };

  const removeUser = async (u: AdminUser) => {
    try {
      await api.adminDeleteUser(u.id);
      onNotify(`已删除用户 ${u.username}`);
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '删除失败', 'error');
    }
  };

  if (!settings) {
    return (
      <div className="py-20 flex justify-center">
        <Loader2 className="w-6 h-6 animate-spin text-[#2563EB]" />
      </div>
    );
  }

  return (
    <div className="max-w-5xl mx-auto pb-16 space-y-5">
      <div className="bento-card rounded-2xl p-4 flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[16px] font-bold">管理员控制中心</h2>
          <p className="text-[12px] text-[var(--text-secondary)]">
            全局夸克凭证、引擎代理与多用户权限边界管理
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2 max-w-full">
          <MacButton size="sm" onClick={openSystemUpdate}>
            <Download className="w-3.5 h-3.5 text-[#2563EB]" />
            系统更新
          </MacButton>
          <div className="max-w-full overflow-x-auto no-scrollbar">
            <MacSegmented
              layoutId="admin-subtab-seg"
              value={subTab}
              onChange={setSubTab}
              options={[
                { id: 'system', label: '系统配置' },
                { id: 'users', label: `用户管理 (${users.length})`, icon: <Users className="w-3.5 h-3.5" /> },
                { id: 'logs', label: '运行日志', icon: <FileText className="w-3.5 h-3.5" /> },
              ]}
            />
          </div>
        </div>
      </div>

      <AnimatePresence mode="wait">
        {subTab === 'system' ? (
          <motion.div
            key="admin-system"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -8 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="space-y-4"
          >
            {(!settings.has_quark_cookie || settings.quark_cookie_status === 'expired') && (
              <div className="rounded-[20px] border border-rose-500/35 bg-rose-500/10 px-4 py-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="text-[13px] text-rose-700 dark:text-rose-300 leading-relaxed">
                  <strong>{settings.has_quark_cookie ? '夸克 PC Cookie 已失效或即将过期' : '尚未配置夸克 PC Cookie'}</strong>
                  ：{settings.quark_cookie_reason || '请尽快重新扫码更新，否则搜片转存、收藏追更与原生 4K 直连将无法使用。'}
                </div>
                <MacButton size="sm" variant="primary" onClick={handleStartCookieQR} disabled={cookieQrLoading} className="shrink-0 self-start sm:self-auto">
                  <QrCode className="w-3.5 h-3.5" />
                  一键扫码更新
                </MacButton>
              </div>
            )}

            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                    <Key className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="text-[15px] font-semibold">统一夸克凭证中心</h3>
                      <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-[#2563EB]/12 text-[#2563EB]">必选 · 网盘管家</span>
                    </div>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      负责搜片转存、临时缓存自动清理、影库收藏追更及原生客户端 4K 原画直连（系统自动定期保活续期）
                    </p>
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2 shrink-0">
                  {profile && (
                    <span className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 text-[12px] font-medium">
                      <CheckCircle2 className="w-3.5 h-3.5" />
                      {profile.nickname} · {profile.membership}
                    </span>
                  )}
                  <MacButton size="sm" onClick={handleStartCookieQR} disabled={cookieQrLoading}>
                    {cookieQrLoading ? (
                      <Loader2 className="w-3.5 h-3.5 animate-spin" />
                    ) : (
                      <QrCode className="w-3.5 h-3.5" />
                    )}
                    扫码登录更新 Cookie
                  </MacButton>
                </div>
              </div>

              <AnimatePresence>
                {(cookieQrImg || cookieQrStatus) && (
                  <motion.div
                    initial={{ opacity: 0, height: 0, scale: 0.98 }}
                    animate={{ opacity: 1, height: 'auto', scale: 1 }}
                    exit={{ opacity: 0, height: 0, scale: 0.98 }}
                    transition={{ type: 'spring', stiffness: 360, damping: 30 }}
                    className="overflow-hidden"
                  >
                    <div className="subtle-chip rounded-2xl p-4 flex flex-col sm:flex-row items-center gap-4">
                      {cookieQrImg && (
                        <img
                          src={cookieQrImg}
                          alt="Quark Cookie QR"
                          className="w-36 h-36 rounded-2xl bg-white p-2 shadow-sm shrink-0"
                        />
                      )}
                      <div className="flex-1 text-center sm:text-left space-y-2">
                        <div className="text-[13px] font-semibold flex items-center justify-center sm:justify-start gap-2">
                          {cookieQrToken && <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2563EB]" />}
                          夸克网页端扫码登录
                        </div>
                        <p className="text-[12px] text-[var(--text-secondary)]">{cookieQrStatus}</p>
                        <div className="flex items-center justify-center sm:justify-start gap-2 pt-1">
                          <MacButton size="sm" onClick={handleStartCookieQR} disabled={cookieQrLoading}>
                            <RefreshCw className={`w-3.5 h-3.5 ${cookieQrLoading ? 'animate-spin' : ''}`} />
                            刷新二维码
                          </MacButton>
                          <MacButton
                            size="sm"
                            onClick={() => {
                              setCookieQrToken('');
                              setCookieQrImg('');
                              setCookieQrStatus('');
                            }}
                          >
                            <X className="w-3.5 h-3.5" />
                            关闭
                          </MacButton>
                        </div>
                      </div>
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>

              {profile && profile.total_bytes > 0 && (
                <div className="subtle-chip rounded-2xl p-3.5 space-y-1.5">
                  <div className="flex justify-between text-[12px]">
                    <span className="text-[var(--text-secondary)]">网盘容量</span>
                    <span className="font-medium">
                      {formatBytes(profile.used_bytes)} / {formatBytes(profile.total_bytes)}
                    </span>
                  </div>
                  <div className="h-2 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                    <div
                      className="h-full bg-[#2563EB] rounded-full"
                      style={{ width: `${Math.min(100, (profile.used_bytes / profile.total_bytes) * 100)}%` }}
                    />
                  </div>
                </div>
              )}

              <form onSubmit={handleSaveCookie} className="flex flex-col sm:flex-row gap-2">
                <input
                  type="text"
                  value={cookieInput}
                  onChange={(e) => setCookieInput(e.target.value)}
                  placeholder={
                    settings.has_quark_cookie
                      ? `当前已配置 (${settings.quark_cookie_preview})，粘贴新 Cookie 可替换`
                      : '粘贴完整夸克网盘 Cookie'
                  }
                  className="flex-1 subtle-chip rounded-xl px-3.5 py-2 text-[13px] outline-none"
                />
                <MacButton type="submit" variant="primary" size="sm" disabled={savingCookie || !cookieInput.trim()}>
                  {savingCookie ? '验证中...' : '保存并校验'}
                </MacButton>
              </form>
            </section>

            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-amber-500/12 text-amber-500 flex items-center justify-center shrink-0">
                    <Tv className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="text-[15px] font-semibold">夸克 TV 4K 302 播放引擎</h3>
                      <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-amber-500/14 text-amber-600 dark:text-amber-400">推荐 · 免 Cookie 302</span>
                    </div>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      {settings.quarktv.bound
                        ? `已绑定账号：${settings.quarktv.tv_nickname || settings.quarktv.tv_uid} · 驱动网页端多清晰度云转码与免 Cookie 302 直连（更抗风控、0 NAS 流量）`
                        : '未绑定 · 扫码后可开启网页端 4K/2K/1080P 云转码与免 Cookie 302 直连（更抗风控、0 NAS 流量）'}
                    </p>
                  </div>
                </div>
                <MacButton size="sm" onClick={handleStartQR} disabled={tvQrLoading} className="self-start sm:self-auto">
                  {tvQrLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <QrCode className="w-3.5 h-3.5" />}
                  {settings.quarktv.bound ? '重新扫码绑定' : '扫码绑定'}
                </MacButton>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-3">
                <MacSegmented
                  layoutId="quarktv-res-seg"
                  size="sm"
                  value={settings.quarktv.preferred_resolution || '4k'}
                  onChange={(r) => handleTVPref(r, settings.quarktv.allow_dolby)}
                  options={[
                    { id: '4k', label: '4K 极清' },
                    { id: '2k', label: '2K 超清' },
                    { id: 'super', label: '1080P' },
                  ]}
                />

                <div className="inline-flex items-center gap-2.5 text-[12px]">
                  <span>允许杜比视界档位</span>
                  <MacSwitch
                    checked={settings.quarktv.allow_dolby}
                    onChange={(v) => handleTVPref(settings.quarktv.preferred_resolution, v)}
                  />
                </div>
              </div>

              <AnimatePresence>
                {(qrImg || qrStatus) && (
                  <motion.div
                    initial={{ opacity: 0, height: 0, scale: 0.98 }}
                    animate={{ opacity: 1, height: 'auto', scale: 1 }}
                    exit={{ opacity: 0, height: 0, scale: 0.98 }}
                    transition={{ type: 'spring', stiffness: 360, damping: 30 }}
                    className="overflow-hidden"
                  >
                    <div className="subtle-chip rounded-2xl p-4 flex flex-col sm:flex-row items-center gap-4">
                      {qrImg && (
                        <img
                          src={qrImg}
                          alt="QuarkTV QR"
                          className="w-36 h-36 rounded-2xl bg-white p-2 shadow-sm shrink-0"
                        />
                      )}
                      <div className="flex-1 text-center sm:text-left space-y-2">
                        <div className="text-[13px] font-semibold flex items-center justify-center sm:justify-start gap-2">
                          {qrToken && <Loader2 className="w-3.5 h-3.5 animate-spin text-amber-500" />}
                          夸克 TV 4K 扫码授权
                        </div>
                        <p className="text-[12px] text-[var(--text-secondary)]">{qrStatus}</p>
                        <div className="flex items-center justify-center sm:justify-start gap-2 pt-1">
                          <MacButton size="sm" onClick={handleStartQR} disabled={tvQrLoading}>
                            <RefreshCw className={`w-3.5 h-3.5 ${tvQrLoading ? 'animate-spin' : ''}`} />
                            刷新二维码
                          </MacButton>
                          <MacButton
                            size="sm"
                            onClick={() => {
                              setQrToken('');
                              setQrImg('');
                              setQrStatus('');
                            }}
                          >
                            <X className="w-3.5 h-3.5" />
                            关闭
                          </MacButton>
                        </div>
                      </div>
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>
            </section>

            {/* 3. TMDB 与元数据刮削设置 */}
            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-violet-500/12 text-violet-500 flex items-center justify-center shrink-0">
                    <Film className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">TMDB 与刮削设置</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      Key 状态：{settings.has_tmdb_key ? `已配置 (${settings.tmdb_api_key_preview})` : '未配置（将自动使用豆瓣直连刮削）'}
                    </p>
                  </div>
                </div>
                <MacButton size="sm" onClick={handleTestTmdb} disabled={testingTmdb} className="self-start sm:self-auto">
                  <RefreshCw className={`w-3.5 h-3.5 ${testingTmdb ? 'animate-spin' : ''}`} />
                  {testingTmdb ? '测试中...' : '测试连通性'}
                </MacButton>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB API Key（留空保持不变）</label>
                  <input
                    type="password"
                    value={tmdbApiKey}
                    onChange={(e) => setTmdbApiKey(e.target.value)}
                    placeholder={settings.has_tmdb_key ? settings.tmdb_api_key_preview : '填写 v3 API Key'}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">搜索语言</label>
                  <select
                    value={tmdbLanguage}
                    onChange={(e) => setTmdbLanguage(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  >
                    <option value="zh-CN">简体中文 (zh-CN)</option>
                    <option value="zh-TW">繁体中文 (zh-TW)</option>
                    <option value="en-US">English (en-US)</option>
                  </select>
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB API 主域名</label>
                  <input
                    type="text"
                    value={tmdbApiHost}
                    onChange={(e) => setTmdbApiHost(e.target.value)}
                    placeholder="https://api.themoviedb.org"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB 图片主域名</label>
                  <input
                    type="text"
                    value={tmdbImageHost}
                    onChange={(e) => setTmdbImageHost(e.target.value)}
                    placeholder="https://image.tmdb.org"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB 代理地址（留空直连）</label>
                  <input
                    type="text"
                    value={tmdbProxy}
                    onChange={(e) => setTmdbProxy(e.target.value)}
                    placeholder="如 http://127.0.0.1:7890"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="flex items-end justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存刮削设置'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 4. 夸克存储路径与临时缓存池 */}
            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-sky-500/12 text-sky-500 flex items-center justify-center shrink-0">
                    <HardDrive className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">夸克存储路径与临时缓存池</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      路径带 / 为多级目录，不带为根目录；追更与收藏不建 u_xxx 子文件夹
                    </p>
                  </div>
                </div>
                <MacButton variant="danger" size="sm" onClick={handleCleanupTmp} className="self-start sm:self-auto">
                  <Trash2 className="w-3.5 h-3.5" /> 一键清空临时目录
                </MacButton>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">夸克临时预览路径</label>
                  <input
                    value={tmpQuarkPath}
                    onChange={(e) => setTmpQuarkPath(e.target.value)}
                    placeholder="/_MoonCast_Tmp"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">夸克追更与收藏根路径</label>
                  <input
                    value={libraryQuarkPath}
                    onChange={(e) => setLibraryQuarkPath(e.target.value)}
                    placeholder="/MoonCast_Library"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时缓存保留时长</label>
                  <div className="flex flex-col sm:flex-row gap-2">
                    <select
                      value={previewCacheCustomMode ? 'custom' : previewCacheHours}
                      onChange={(e) => {
                        const v = e.target.value;
                        if (v === 'custom') {
                          setPreviewCacheCustomMode(true);
                        } else {
                          setPreviewCacheCustomMode(false);
                          setPreviewCacheHours(v);
                        }
                      }}
                      className="w-full sm:w-auto sm:flex-1 min-w-0 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                    >
                      <option value="0">即播即焚 (0 小时，关闭即删)</option>
                      <option value="12">12 小时</option>
                      <option value="24">1 天 (24 小时)</option>
                      <option value="72">3 天 (72 小时 · 推荐)</option>
                      <option value="168">7 天 (168 小时)</option>
                      <option value="custom">自定义</option>
                    </select>
                    {previewCacheCustomMode && (
                      <div className="flex items-center gap-1.5 sm:w-36 shrink-0">
                        <input
                          type="number"
                          min={0}
                          max={720}
                          value={previewCacheHours}
                          onChange={(e) => setPreviewCacheHours(e.target.value)}
                          placeholder="0~720"
                          className="w-full min-w-0 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums"
                        />
                        <span className="text-[12px] text-[var(--text-secondary)] shrink-0">小时</span>
                      </div>
                    )}
                  </div>
                  <p className="text-[11px] text-[var(--text-tertiary)] mt-1.5 leading-relaxed">
                    所有非收藏临时缓存（含观看历史）最长保留此时长；设为 0 则关闭预览后立即删除云盘文件，后续点击历史仍可自动重转存。
                  </p>
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时目录容量上限（GB）</label>
                  <input
                    type="number"
                    min={10}
                    max={5000}
                    value={previewCacheMaxGB}
                    onChange={(e) => setPreviewCacheMaxGB(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums"
                  />
                </div>
                <div className="flex items-end justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys} className="w-full sm:w-auto">
                    {savingSys ? '保存中...' : '保存路径与缓存设置'}
                  </MacButton>
                </div>
              </form>

              {cacheStats?.preview_pool && (() => {
                const pool = cacheStats.preview_pool;
                const pct =
                  pool.max_bytes > 0
                    ? Math.min(100, Math.max(0, (pool.total_bytes / pool.max_bytes) * 100))
                    : 0;
                return (
                  <div className="subtle-chip rounded-2xl p-3.5 sm:p-4 space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                      <span className="font-semibold text-[var(--text-primary)]">夸克临时缓存池实时占用</span>
                      <span className="font-medium tabular-nums text-[var(--text-secondary)]">
                        {formatPoolGB(pool.total_bytes)} / {pool.max_bytes > 0 ? formatPoolGB(pool.max_bytes) : '不限'}
                      </span>
                    </div>
                    <div className="h-2 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-[#2563EB] rounded-full transition-all duration-300"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
                      <button
                        type="button"
                        onClick={() => openStorageDetail('active')}
                        title="点击查看活跃播放明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`活跃播放中 ${pool.active_count}`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('history_cached')}
                        title="点击查看历史关联缓存明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`历史关联缓存 ${pool.history_cached_count} (${formatCacheBytes(pool.history_cached_bytes)})`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('normal_cached')}
                        title="点击查看普通临时缓存明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-black/5 dark:bg-white/10 text-[var(--text-secondary)] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`普通临时缓存 ${pool.normal_cached_count} (${formatCacheBytes(pool.normal_cached_bytes)})`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                    </div>
                  </div>
                );
              })()}

              {cacheStats?.library_pool && (() => {
                const lib = cacheStats.library_pool;
                const totalBytes = profile?.total_bytes ?? 0;
                const usedBytes = profile?.used_bytes ?? 0;
                const pct = totalBytes > 0 ? Math.min(100, Math.max(0, (lib.total_bytes / totalBytes) * 100)) : 0;
                const formatPct = (num: number, den: number) => {
                  if (den <= 0 || num <= 0) return '0.0';
                  const ratio = (num / den) * 100;
                  return ratio < 0.1 ? '<0.1' : ratio.toFixed(1);
                };
                const pctLabel = formatPct(lib.total_bytes, totalBytes);
                const usedPctLabel = formatPct(lib.total_bytes, usedBytes);
                return (
                  <div className="subtle-chip rounded-2xl p-3.5 sm:p-4 space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                      <span className="font-semibold text-[var(--text-primary)]">夸克收藏库占总网盘容量</span>
                      <span className="font-medium tabular-nums text-[var(--text-secondary)]">
                        {totalBytes > 0
                          ? `${formatPoolGB(lib.total_bytes)} / ${formatPoolGB(totalBytes)}（${pctLabel}%）`
                          : `${formatPoolGB(lib.total_bytes)}（待绑定夸克获取总容量）`}
                      </span>
                    </div>
                    <div className="h-2 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-indigo-500 rounded-full transition-all duration-300"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
                      <button
                        type="button"
                        onClick={() => openStorageDetail('library')}
                        title="点击查看收藏库影视详情"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-indigo-500/12 text-indigo-700 dark:text-indigo-300 font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`影视 ${lib.item_count} 部（电影 ${lib.movie_count} · 剧集 ${lib.tv_count}）`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('library')}
                        title="点击查看云端文件与收藏明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-black/5 dark:bg-white/10 text-[var(--text-secondary)] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`云端去重文件 ${lib.unique_files} 个`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      {usedBytes > 0 && (
                        <span className="px-2.5 py-1 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-medium whitespace-nowrap">
                          {`占夸克已用 ${usedPctLabel}%`}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })()}
            </section>

            {/* 5. 游客防风控与注册权限 */}
            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex items-center gap-3 min-w-0">
                <div className="w-10 h-10 rounded-2xl bg-amber-500/12 text-amber-500 flex items-center justify-center shrink-0">
                  <ShieldAlert className="w-5 h-5" />
                </div>
                <div className="min-w-0 flex-1">
                  <h3 className="text-[15px] font-semibold">游客防风控与注册权限</h3>
                  <p className="text-[12px] text-[var(--text-secondary)]">
                    控制未登录游客的试看配额、画质上限与开放自助注册开关
                  </p>
                </div>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客每小时预览上限（0=禁用）</label>
                  <input
                    type="number"
                    min={0}
                    max={999}
                    value={guestHourlyLimit}
                    onChange={(e) => setGuestHourlyLimit(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客每天预览上限（0=禁用）</label>
                  <input
                    type="number"
                    min={0}
                    max={999}
                    value={guestDailyLimit}
                    onChange={(e) => setGuestDailyLimit(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客最高画质限制</label>
                  <select
                    value={guestMaxResolution}
                    onChange={(e) => setGuestMaxResolution(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  >
                    <option value="4k">4K 极清（不限制，默认）</option>
                    <option value="super">1080P 高清</option>
                    <option value="high">720P 清晰</option>
                    <option value="low">360P 流畅</option>
                  </select>
                </div>
                <div className="sm:col-span-3 flex flex-wrap items-center justify-between gap-3 pt-1">
                  <div className="inline-flex items-center gap-2.5 text-[12px]">
                    <span>允许游客自助注册新用户账号</span>
                    <MacSwitch checked={allowRegister} onChange={setAllowRegister} />
                  </div>
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存风控与权限'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 6. 搜索引擎与日志设置 */}
            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-emerald-500/12 text-emerald-500 flex items-center justify-center shrink-0">
                    <Globe className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">搜索引擎与日志设置</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      内置搜索引擎已加载 {settings.pansou_stats.plugin_count} 个插件 · {settings.pansou_channels_count} 个频道
                    </p>
                  </div>
                </div>
                <MacButton size="sm" onClick={handleTestProxy} disabled={testingProxy} className="self-start sm:self-auto">
                  <RefreshCw className={`w-3.5 h-3.5 ${testingProxy ? "animate-spin" : ""}`} />
                  {testingProxy ? "测试中..." : "测试代理连通性"}
                </MacButton>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">搜索引擎代理地址</label>
                  <input
                    type="text"
                    value={pansouProxy}
                    onChange={(e) => setPansouProxy(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">按天日志保留天数</label>
                  <input
                    type="number"
                    min={1}
                    max={365}
                    value={logRetentionDays}
                    onChange={(e) => setLogRetentionDays(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="flex items-end justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存搜索与日志'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 7. 本地缓存管理 */}
            <section className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                    <Database className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">本地缓存管理</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      查看本地磁盘与内存缓存占用，按需独立清理以测试冷启动搜片速度或刷新数据
                    </p>
                  </div>
                </div>
                <MacButton
                  size="sm"
                  onClick={() => loadCacheStats(true)}
                  disabled={loadingCacheStats}
                  className="self-start sm:self-auto"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${loadingCacheStats ? 'animate-spin' : ''}`} />
                  {loadingCacheStats ? '刷新中...' : '刷新统计'}
                </MacButton>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                {[
                  {
                    scope: 'search' as const,
                    title: '搜片缓存',
                    bytes: cacheStats?.search.disk_bytes,
                    bytesHighlight: true,
                    meta: `候选池 ${cacheStats?.search.pool_count ?? 0} 词 · 验活缓存 ${cacheStats?.search.checker_count ?? 0} 条`,
                    hint: '清空后可立即测试冷启动首次搜片速度',
                    btnLabel: '清空搜片缓存',
                    variant: 'primary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'douban' as const,
                    title: '豆瓣榜单缓存',
                    bytes: cacheStats?.douban.disk_bytes,
                    bytesHighlight: false,
                    meta: `缓存文件 ${cacheStats?.douban.disk_files ?? 0} 个${
                      cacheStats?.douban.updated_at
                        ? ` · 更新于 ${formatCacheUpdatedAt(cacheStats.douban.updated_at)}`
                        : ''
                    }`,
                    hint: '清空后下次访问首页将重新拉取榜单数据',
                    btnLabel: '清空豆瓣缓存',
                    variant: 'secondary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'posters' as const,
                    title: '海报图片缓存',
                    bytes: cacheStats?.posters.disk_bytes,
                    bytesHighlight: false,
                    meta:
                      typeof cacheStats?.posters.protected_files === 'number' &&
                      typeof cacheStats?.posters.clearable_files === 'number'
                        ? `本地海报 ${cacheStats?.posters.disk_files ?? 0} 张（受保护 ${cacheStats.posters.protected_files} 张 · 可清理 ${cacheStats.posters.clearable_files} 张）`
                        : `本地海报 ${cacheStats?.posters.disk_files ?? 0} 张`,
                    hint: '自动保护已收藏影库与观看历史封面，仅清理临时海报缓存',
                    btnLabel: '清空海报缓存',
                    variant: 'secondary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'subtitles' as const,
                    title: '在线字幕缓存',
                    bytes: cacheStats?.subtitles?.disk_bytes,
                    bytesHighlight: false,
                    meta: `已缓存 ${cacheStats?.subtitles?.disk_files ?? 0} 个文件 · ${cacheStats?.subtitles?.record_count ?? 0} 条片名关联`,
                    hint: '清空后已下载字幕与片名推荐关联将被移除',
                    btnLabel: '清空字幕缓存',
                    variant: 'secondary' as const,
                    requireConfirm: true,
                  },
                ].map((card) => {
                  const isClearing = clearingScope === card.scope;
                  const isConfirming = confirmClearScope === card.scope;
                  return (
                    <div key={card.scope} className="subtle-chip rounded-2xl p-4 flex flex-col justify-between gap-3">
                      <div className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[13px] font-semibold text-[var(--text-primary)]">{card.title}</span>
                          <span
                            className={`text-[13px] font-bold tabular-nums ${
                              card.bytesHighlight
                                ? 'text-[#2563EB] dark:text-[#60A5FA]'
                                : 'text-[var(--text-primary)]'
                            }`}
                          >
                            {formatCacheBytes(card.bytes)}
                          </span>
                        </div>
                        <p className="text-[12px] text-[var(--text-secondary)] tabular-nums">{card.meta}</p>
                        <p className="text-[11px] text-[var(--text-tertiary)]">{card.hint}</p>
                      </div>
                      {isConfirming ? (
                        <div className="flex items-center gap-2">
                          <MacButton
                            variant="danger"
                            size="sm"
                            onClick={() => handleClearCache(card.scope)}
                            disabled={clearingScope !== null}
                            className="flex-1"
                          >
                            {isClearing ? (
                              <>
                                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                                清空中...
                              </>
                            ) : (
                              '确认清空'
                            )}
                          </MacButton>
                          <MacButton
                            variant="secondary"
                            size="sm"
                            onClick={() => setConfirmClearScope(null)}
                            disabled={clearingScope !== null}
                            className="shrink-0"
                          >
                            取消
                          </MacButton>
                        </div>
                      ) : (
                        <MacButton
                          variant={card.variant}
                          size="sm"
                          onClick={() => {
                            if (card.requireConfirm) {
                              setConfirmClearScope(card.scope);
                            } else {
                              void handleClearCache(card.scope);
                            }
                          }}
                          disabled={clearingScope !== null}
                          className="w-full"
                        >
                          {isClearing ? (
                            <>
                              <Loader2 className="w-3.5 h-3.5 animate-spin" />
                              清空中...
                            </>
                          ) : (
                            <>
                              <Trash2 className="w-3.5 h-3.5" />
                              {card.btnLabel}
                            </>
                          )}
                        </MacButton>
                      )}
                    </div>
                  );
                })}
              </div>
            </section>

          </motion.div>
        ) : subTab === 'logs' ? (
          <motion.section
            key="admin-logs"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -8 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="bento-card rounded-[24px] p-4 sm:p-6 space-y-4"
          >
            <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
              <div className="min-w-0 flex-1">
                <h3 className="text-[15px] font-semibold">按天分类日志与定时清理</h3>
                <p className="text-[12px] text-[var(--text-secondary)]">
                  自动按 YYYY-MM-DD 分目录归档，支持「操作 / 警告 / Error」分级筛选与每 6 小时过期目录清理
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <MacButton size="sm" onClick={() => loadLogs(logDate, logCategory, logLevel, logKeyword)} disabled={loadingLogs}>
                  <RefreshCw className={`w-3.5 h-3.5 ${loadingLogs ? 'animate-spin' : ''}`} /> 刷新
                </MacButton>
                <MacButton variant="danger" size="sm" onClick={handleCleanupLogs}>
                  <Trash2 className="w-3.5 h-3.5" /> 立即清理过期日志
                </MacButton>
              </div>
            </div>

            {/* Date Pills */}
            <div className="flex flex-wrap items-center gap-1.5">
              {logDays.map((d) => (
                <button
                  key={d.date}
                  type="button"
                  onClick={() => {
                    setLogDate(d.date);
                    loadLogs(d.date, logCategory, logLevel, logKeyword);
                  }}
                  className={`px-3 py-1 rounded-full text-[12px] cursor-pointer transition-colors ${
                    logDate === d.date
                      ? 'bg-[#2563EB] text-white shadow-sm'
                      : 'subtle-chip text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                  }`}
                >
                  {d.date} · {formatBytes(d.total_bytes)}
                </button>
              ))}
            </div>

            {/* Level + Category + Search Filters */}
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="max-w-full overflow-x-auto no-scrollbar">
                <MacSegmented
                  layoutId="admin-log-lvl-seg"
                  size="sm"
                  value={logLevel}
                  onChange={(lvl) => {
                    setLogLevel(lvl);
                    if (logDate) loadLogs(logDate, logCategory, lvl, logKeyword);
                  }}
                  options={[
                    { id: 'all', label: `全部 (${logCounts.all})` },
                    { id: 'action', label: `操作 (${logCounts.action})` },
                    { id: 'warn', label: `警告 (${logCounts.warn})` },
                    { id: 'error', label: `Error (${logCounts.error})` },
                  ]}
                />
              </div>

              <div className="flex flex-wrap items-center gap-2 max-w-full w-full sm:w-auto">
                <div className="max-w-full overflow-x-auto no-scrollbar">
                  <MacSegmented
                    layoutId="admin-log-cat-seg"
                    size="sm"
                    value={logCategory}
                    onChange={(cat) => {
                      setLogCategory(cat);
                      if (logDate) loadLogs(logDate, cat, logLevel, logKeyword);
                    }}
                    options={[
                      { id: 'all', label: '全部来源' },
                      { id: 'player', label: '播放诊断' },
                      { id: 'server', label: '系统服务' },
                    ]}
                  />
                </div>

                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    loadLogs(logDate, logCategory, logLevel, logKeyword);
                  }}
                  className="subtle-chip rounded-full px-3 py-1 flex items-center gap-1.5 flex-1 sm:flex-initial min-w-[160px]"
                >
                  <Search className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
                  <input
                    type="text"
                    value={logKeyword}
                    onChange={(e) => setLogKeyword(e.target.value)}
                    placeholder="过滤片名 / 用户 / 错误..."
                    className="w-full sm:w-44 bg-transparent text-[12px] outline-none"
                  />
                </form>
              </div>
            </div>

            {/* Structured macOS Frosted Table / Scrollable List */}
            <div className="rounded-2xl border border-[var(--border-hairline)] bg-white/65 dark:bg-white/[0.03] overflow-hidden">
              <div className="hidden sm:grid grid-cols-12 gap-2 px-4 py-2.5 text-[11px] font-semibold text-[var(--text-tertiary)] border-b border-[var(--border-hairline)] bg-[var(--surface-subtle)]">
                <div className="col-span-2">时间</div>
                <div className="col-span-1">等级</div>
                <div className="col-span-2">模块</div>
                <div className="col-span-5">事件摘要</div>
                <div className="col-span-2 text-right">用户 / 详情</div>
              </div>

              <div className="max-h-[460px] overflow-y-auto divide-y divide-[var(--border-hairline)]">
                {loadingLogs ? (
                  <div className="py-16 flex items-center justify-center text-[13px] text-[var(--text-secondary)]">
                    <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] mr-2" /> 正在解析结构化日志...
                  </div>
                ) : logRecords.length === 0 ? (
                  <div className="py-16 text-center text-[13px] text-[var(--text-tertiary)]">
                    当前筛选条件下暂无日志记录
                  </div>
                ) : (
                  logRecords.map((rec, idx) => {
                    const isExpanded = expandedLogIdx === idx;
                    const lvlBadge =
                      rec.level === 'error'
                        ? 'bg-rose-500/14 text-rose-600 dark:text-rose-400 border-rose-500/25'
                        : rec.level === 'warn'
                        ? 'bg-amber-500/14 text-amber-600 dark:text-amber-300 border-amber-500/25'
                        : 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border-[#2563EB]/20';
                    const lvlText =
                      rec.level === 'error' ? 'Error' : rec.level === 'warn' ? '警告' : '操作';
                    const shortTime = rec.ts.includes(' ') ? rec.ts.split(' ')[1] : rec.ts;

                    return (
                      <div key={idx} className="transition-colors hover:bg-black/[0.02] dark:hover:bg-white/[0.03]">
                        {/* Desktop 12-column row */}
                        <button
                          type="button"
                          onClick={() => setExpandedLogIdx(isExpanded ? null : idx)}
                          className="hidden sm:grid w-full text-left grid-cols-12 gap-2 px-4 py-2.5 items-center text-[12px] cursor-pointer"
                        >
                          <div className="col-span-2 text-[11px] text-[var(--text-tertiary)] tabular-nums truncate" title={rec.ts}>
                            {shortTime || '—'}
                          </div>
                          <div className="col-span-1">
                            <span className={`inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-semibold border whitespace-nowrap ${lvlBadge}`}>
                              {lvlText}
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
                          <div className="col-span-2 flex items-center justify-end gap-1.5 text-[11px] text-[var(--text-tertiary)]">
                            <span className="truncate max-w-[78px]">{rec.user || 'system'}</span>
                            <motion.span animate={{ rotate: isExpanded ? 180 : 0 }}>
                              <ChevronDown className="w-3.5 h-3.5" />
                            </motion.span>
                          </div>
                        </button>

                        {/* Mobile 2-Row Card */}
                        <button
                          type="button"
                          onClick={() => setExpandedLogIdx(isExpanded ? null : idx)}
                          className="sm:hidden w-full text-left px-3.5 py-3 cursor-pointer"
                        >
                          <div className="flex items-center gap-2 min-w-0">
                            <span className="font-mono text-[11px] text-[var(--text-tertiary)] tabular-nums shrink-0" title={rec.ts}>
                              {shortTime || '—'}
                            </span>
                            <span className={`inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-semibold border whitespace-nowrap shrink-0 ${lvlBadge}`}>
                              {lvlText}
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
                          <div className="text-[13px] font-medium text-[var(--text-primary)] leading-snug line-clamp-2 break-words mt-1.5">
                            {rec.title}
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
                              <div className="px-3.5 sm:px-4 pb-3 pt-1">
                                <div className="subtle-chip rounded-xl p-3 text-[11px] text-[var(--text-secondary)] flex items-start justify-between gap-3">
                                  <div className="space-y-1 min-w-0 flex-1 break-all">
                                    <div>
                                      <strong className="text-[var(--text-primary)]">完整时间：</strong>
                                      {rec.ts} · <strong className="text-[var(--text-primary)]">分类：</strong>
                                      {rec.category === 'player' ? 'player.log' : 'server.log'} ({rec.raw_level})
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
                                  <button
                                    type="button"
                                    onClick={async () => {
                                      const full = `[${rec.ts}] [${lvlText}] [${rec.module}] ${rec.title}${rec.detail ? ' | ' + rec.detail : ''}`;
                                      const ok = await copyToClipboard(full);
                                      if (ok) {
                                        setCopiedLogIdx(idx);
                                        setTimeout(() => setCopiedLogIdx(null), 1500);
                                      } else {
                                        onNotify('复制失败，请手动长按选择文本复制', 'error');
                                      }
                                    }}
                                    className="px-2.5 py-1 rounded-lg subtle-chip hover:bg-[#2563EB]/10 text-[11px] inline-flex items-center gap-1 shrink-0 cursor-pointer"
                                  >
                                    {copiedLogIdx === idx ? <Check className="w-3 h-3 text-emerald-500" /> : <Copy className="w-3 h-3" />}
                                    {copiedLogIdx === idx ? '已复制' : '复制'}
                                  </button>
                                </div>
                              </div>
                            </motion.div>
                          )}
                        </AnimatePresence>
                      </div>
                    );
                  })
                )}
              </div>
            </div>
          </motion.section>
        ) : (
          <motion.section
            key="admin-users"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -8 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="bento-card rounded-[24px] p-4 sm:p-6 space-y-5"
          >
            <form onSubmit={handleCreateUser} className="subtle-chip rounded-2xl p-4 space-y-3">
              <div className="text-[13px] font-semibold inline-flex items-center gap-1.5">
                <Plus className="w-4 h-4 text-[#2563EB]" /> 新增用户账号
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-4 gap-2.5">
                <input
                  type="text"
                  value={newUsername}
                  onChange={(e) => setNewUsername(e.target.value)}
                  placeholder="用户名"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <input
                  type="text"
                  value={newDisplay}
                  onChange={(e) => setNewDisplay(e.target.value)}
                  placeholder="昵称（可选）"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <input
                  type="password"
                  value={newUserPwd}
                  onChange={(e) => setNewUserPwd(e.target.value)}
                  placeholder="初始密码（≥4位）"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <div className="flex gap-2">
                  <select
                    value={newUserRole}
                    onChange={(e) => setNewUserRole(e.target.value as 'user' | 'admin')}
                    className="subtle-chip rounded-xl px-2.5 py-2 text-[12px] outline-none bg-transparent"
                  >
                    <option value="user" className="text-black">普通用户</option>
                    <option value="admin" className="text-black">管理员</option>
                  </select>
                  <MacButton type="submit" variant="primary" size="sm" className="flex-1">
                    创建
                  </MacButton>
                </div>
              </div>
            </form>

            <div className="space-y-2">
              {users.map((u) => (
                <div
                  key={u.id}
                  className="subtle-chip rounded-2xl p-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <div
                      className={`w-9 h-9 rounded-full flex items-center justify-center shrink-0 text-white ${
                        u.role === 'admin'
                          ? 'bg-gradient-to-br from-amber-400 to-orange-500'
                          : 'bg-gradient-to-br from-blue-500 to-indigo-500'
                      }`}
                    >
                      {u.role === 'admin' ? <Shield className="w-4 h-4" /> : <Users className="w-4 h-4" />}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                        <span className="text-[14px] font-semibold truncate max-w-[160px] sm:max-w-none">{u.display_name || u.username}</span>
                        <span className="text-[11px] text-[var(--text-tertiary)] truncate">@{u.username}</span>
                        <span
                          className={`px-2 py-0.5 rounded-full text-[10px] font-medium whitespace-nowrap ${
                            u.role === 'admin'
                              ? 'bg-amber-500/15 text-amber-600 dark:text-amber-300'
                              : 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                          }`}
                        >
                          {u.role === 'admin' ? '管理员' : '普通用户'}
                        </span>
                        {u.disabled && (
                          <span className="px-2 py-0.5 rounded-full text-[10px] bg-rose-500/15 text-rose-500 whitespace-nowrap">
                            已停用
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-end sm:justify-start gap-2 shrink-0">
                    <MacButton size="sm" onClick={() => setResetPwdUser(u)}>
                      <KeyRound className="w-3.5 h-3.5" />
                      重置密码
                    </MacButton>
                    <MacButton size="sm" onClick={() => toggleUserRole(u)}>
                      {u.role === 'admin' ? '设为普通用户' : '设为管理员'}
                    </MacButton>
                    <MacSwitch checked={!u.disabled} onChange={() => toggleDisableUser(u)} />
                    <motion.button
                      whileTap={{ scale: 0.9 }}
                      onClick={() => removeUser(u)}
                      className="w-8 h-8 rounded-xl subtle-chip subtle-chip-hover hover:text-rose-500 flex items-center justify-center cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </motion.button>
                  </div>
                </div>
              ))}
            </div>
          </motion.section>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {updateModalOpen && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => setUpdateModalOpen(false)}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-2xl max-h-[88dvh] rounded-3xl glass-sheet border border-[var(--border-hairline)] overflow-hidden flex flex-col shadow-2xl"
            >
              <div className="px-6 py-4 border-b border-[var(--border-hairline)] flex items-center justify-between">
                <div>
                  <h3 className="text-[16px] font-bold">系统更新</h3>
                  <p className="text-[12px] text-[var(--text-tertiary)]">
                    当前版本：{updateInfo?.current_version ? `v${updateInfo.current_version}` : '检测中...'} · 最新正式版：{updateInfo?.latest_version ? `v${updateInfo.latest_version}` : '...'}
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={openSystemUpdate}
                    disabled={updateChecking}
                    className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                    title="重新检查"
                  >
                    <RefreshCw className={`w-4 h-4 ${updateChecking ? 'animate-spin' : ''}`} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setUpdateModalOpen(false)}
                    className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                  >
                    <X className="w-4 h-4" />
                  </button>
                </div>
              </div>

              <div className="flex-1 min-h-0 overflow-y-auto p-6 space-y-4">
                <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-3">
                  <div className="flex items-center gap-3">
                    <div className={`w-10 h-10 rounded-2xl flex items-center justify-center shrink-0 ${
                      updateInfo?.has_update ? 'bg-[#2563EB]/15 text-[#2563EB]' : 'bg-emerald-500/15 text-emerald-600'
                    }`}>
                      <CheckCircle2 className="w-5 h-5" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[15px] font-bold">
                          {!updateInfo
                            ? '正在检查更新...'
                            : updateInfo.has_update
                              ? `发现新版本 v${updateInfo.latest_version}`
                              : `当前已是最新版本 v${updateInfo.current_version}`}
                        </span>
                        <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-emerald-500/15 text-emerald-600 dark:text-emerald-300">
                          {updateInfo?.deploy_mode === 'docker' ? 'Docker 部署模式' : '一键更新就绪'}
                        </span>
                      </div>
                      <div className="text-[11px] text-[var(--text-tertiary)] mt-0.5">
                        {updateInfo?.published_at ? `发布时间：${updateInfo.published_at}` : '已连接月映官方发布源'}
                        {updateInfo?.asset_size ? ` · 更新包 ${(updateInfo.asset_size / (1024 * 1024)).toFixed(1)} MB` : ''}
                      </div>
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-[12px] font-semibold">更新日志</div>
                    <pre className="rounded-xl bg-black/5 dark:bg-black/30 p-3 text-[12px] text-[var(--text-secondary)] whitespace-pre-wrap max-h-44 overflow-y-auto font-sans leading-relaxed">
                      {updateInfo?.notes ? updateInfo.notes : (updateChecking ? '正在读取更新日志...' : '暂无更新说明')}
                    </pre>
                    <a
                      href={updateInfo?.release_url || 'https://github.com/xiaohui1/mooncast/releases'}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 text-[12px] text-[#2563EB] hover:underline"
                    >
                      查看完整发布信息 <ExternalLink className="w-3.5 h-3.5" />
                    </a>
                  </div>
                </div>

                {(updating || updatePct > 0 || updateStatusText) && (
                  <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-2">
                    <div className="flex items-center justify-between text-[13px] font-semibold">
                      <span>{updatePct === 100 ? '更新已完成' : '更新进度'}</span>
                      <span>{updatePct}%</span>
                    </div>
                    <div className="w-full h-2 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-emerald-500 transition-all duration-300"
                        style={{ width: `${updatePct}%` }}
                      />
                    </div>
                    <div className="flex items-center justify-between text-[12px] text-[var(--text-secondary)]">
                      <span>{updateStatusText}</span>
                      <button
                        type="button"
                        onClick={() => setShowUpdateLogs((v) => !v)}
                        className="text-[#2563EB] hover:underline cursor-pointer"
                      >
                        {showUpdateLogs ? '收起更新日志' : '查看详细更新日志'}
                      </button>
                    </div>
                    {showUpdateLogs && updateLogs.length > 0 && (
                      <pre className="rounded-xl bg-slate-900 text-slate-100 p-3 text-[11px] font-mono max-h-36 overflow-y-auto">
                        {updateLogs.join('\n')}
                      </pre>
                    )}
                  </div>
                )}

                <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-2.5">
                  <div className="flex items-center justify-between text-[13px] font-semibold">
                    <span>更新线路：{updateInfo?.selected_node || '自动选择'}</span>
                  </div>
                  <div className="flex flex-wrap sm:flex-nowrap items-center gap-2">
                    <select
                      value={selectedNode}
                      onChange={(e) => setSelectedNode(e.target.value)}
                      className="flex-1 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)]"
                    >
                      <option value="auto">自动选择（优先 Gitee 国内源）</option>
                      <option value="gitee">Gitee 国内高速源（推荐）</option>
                      <option value="direct">GitHub 官方直连</option>
                      <option value="ghfast">加速节点 1 (ghfast.top)</option>
                      <option value="ghproxy">加速节点 2 (gh-proxy.com)</option>
                    </select>
                    <MacButton size="sm" onClick={handleProbeNodes} disabled={probingNodes}>
                      <Activity className={`w-3.5 h-3.5 ${probingNodes ? 'animate-pulse' : ''}`} />
                      {probingNodes ? '测速中...' : '检测延迟'}
                    </MacButton>
                  </div>
                  {nodeList.length > 0 && (
                    <div className="flex flex-wrap gap-2 text-[11px]">
                      {nodeList.map((n) => (
                        <span
                          key={n.id}
                          className={`px-2 py-0.5 rounded-full ${
                            n.ok ? 'bg-emerald-500/12 text-emerald-600' : 'bg-rose-500/12 text-rose-500'
                          }`}
                        >
                          {n.name}: {n.ok ? `${n.latency_ms}ms` : '超时'}
                        </span>
                      ))}
                    </div>
                  )}
                  <p className="text-[11px] text-[var(--text-tertiary)]">
                    自动选择会并发实测并剔除超时节点；下载中途遇卡顿会自动切换备用线路。
                  </p>
                </div>
              </div>

              <div className="px-6 py-3.5 border-t border-[var(--border-hairline)] flex items-center justify-end gap-2">
                <MacButton size="sm" onClick={() => setUpdateModalOpen(false)}>
                  关闭
                </MacButton>
                {updateInfo?.has_update && (
                  <MacButton variant="primary" size="sm" onClick={handleApplyUpdate} disabled={updating}>
                    <Download className="w-3.5 h-3.5" />
                    {updating ? '更新中...' : '立即更新'}
                  </MacButton>
                )}
                <MacButton variant="primary" size="sm" onClick={openSystemUpdate} disabled={updateChecking}>
                  重新检查
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>

      <AdminResetPasswordModal
        open={Boolean(resetPwdUser)}
        targetUser={resetPwdUser}
        onClose={() => setResetPwdUser(null)}
        onNotify={onNotify}
      />

      <AnimatePresence>
        {detailScope && (() => {
          const isLibrary = detailScope === 'library';
          const dirCounts = new Map<string, number>();
          if (isLibrary) {
            for (const it of libraryDetails) {
              const fid = (it.quark_dir_fid || '').trim();
              if (fid) dirCounts.set(fid, (dirCounts.get(fid) || 0) + 1);
            }
          }
          const filteredLib = libraryDetails.filter((it) =>
            libraryFilter === 'all' ? true : it.media_type === libraryFilter
          );
          const totalDisplayBytes = isLibrary
            ? filteredLib.reduce((sum, it) => sum + (it.total_bytes || 0), 0)
            : previewDetails.reduce((sum, it) => sum + (it.total_bytes || 0), 0);
          const itemCount = isLibrary ? filteredLib.length : previewDetails.length;
          const totalQuarkBytes = profile?.total_bytes ?? 0;

          return (
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="fixed inset-0 z-50 bg-black/45 backdrop-blur-sm flex items-end sm:items-center justify-center p-0 sm:p-4"
              onClick={() => setDetailScope(null)}
            >
              <motion.div
                initial={{ opacity: 0, y: 24, scale: 0.98 }}
                animate={{ opacity: 1, y: 0, scale: 1 }}
                exit={{ opacity: 0, y: 24, scale: 0.98 }}
                transition={{ duration: 0.18 }}
                onClick={(e) => e.stopPropagation()}
                className="bento-card w-full sm:max-w-xl max-h-[85dvh] [@media(max-height:500px)]:max-h-[92dvh] rounded-t-[24px] sm:rounded-[24px] flex flex-col overflow-hidden shadow-2xl"
              >
                {/* 固定头部 */}
                <div className="shrink-0 px-4 sm:px-5 pt-4 pb-3 border-b border-black/5 dark:border-white/10 space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <h3 className="text-[15px] font-semibold text-[var(--text-primary)] truncate">
                        {isLibrary ? '夸克收藏库影视明细' : '夸克临时缓存池明细'}
                      </h3>
                      <p className="text-[11px] text-[var(--text-tertiary)] mt-0.5 tabular-nums">
                        {`共 ${itemCount} 条记录 · 合计 ${formatPoolGB(totalDisplayBytes)}`}
                      </p>
                    </div>
                    <button
                      type="button"
                      onClick={() => setDetailScope(null)}
                      className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] shrink-0 cursor-pointer"
                      aria-label="关闭弹窗"
                    >
                      <X className="w-4 h-4" />
                    </button>
                  </div>

                  {/* 快捷切换栏（移动端横向滑动不折行） */}
                  <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap pb-0.5 [-ms-overflow-style:none] [scrollbar-width:none]">
                    {isLibrary ? (
                      <>
                        {(
                          [
                            ['all', `全部 (${libraryDetails.length})`],
                            ['movie', `电影 (${libraryDetails.filter((i) => i.media_type === 'movie').length})`],
                            ['tv', `剧集 (${libraryDetails.filter((i) => i.media_type === 'tv').length})`],
                          ] as const
                        ).map(([key, label]) => (
                          <button
                            key={key}
                            type="button"
                            onClick={() => setLibraryFilter(key)}
                            className={`px-3 py-1 rounded-full text-[11px] font-medium transition shrink-0 cursor-pointer ${
                              libraryFilter === key
                                ? 'bg-[#2563EB] text-white'
                                : 'subtle-chip text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                            }`}
                          >
                            {label}
                          </button>
                        ))}
                      </>
                    ) : (
                      <>
                        {(
                          [
                            ['active', '活跃播放中'],
                            ['history_cached', '历史关联缓存'],
                            ['normal_cached', '普通临时缓存'],
                          ] as const
                        ).map(([key, label]) => (
                          <button
                            key={key}
                            type="button"
                            onClick={() => openStorageDetail(key)}
                            className={`px-3 py-1 rounded-full text-[11px] font-medium transition shrink-0 cursor-pointer ${
                              detailScope === key
                                ? 'bg-[#2563EB] text-white'
                                : 'subtle-chip text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                            }`}
                          >
                            {label}
                          </button>
                        ))}
                      </>
                    )}
                  </div>
                </div>

                {/* 可滚动内容区 */}
                <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain p-4 space-y-2.5">
                  {detailLoading ? (
                    <div className="py-12 flex flex-col items-center justify-center gap-2 text-[var(--text-tertiary)] text-[12px]">
                      <Loader2 className="w-5 h-5 animate-spin text-[#2563EB]" />
                      <span>正在读取云端存储明细...</span>
                    </div>
                  ) : itemCount === 0 ? (
                    <div className="py-12 text-center text-[12px] text-[var(--text-tertiary)]">
                      当前分类暂无记录
                    </div>
                  ) : isLibrary ? (
                    filteredLib.map((it) => {
                      const shared = Boolean(it.quark_dir_fid && (dirCounts.get(it.quark_dir_fid) || 0) > 1);
                      const pctStr =
                        totalQuarkBytes > 0 && it.total_bytes > 0
                          ? (() => {
                              const r = (it.total_bytes / totalQuarkBytes) * 100;
                              return r < 0.1 ? '<0.1%' : `${r.toFixed(1)}%`;
                            })()
                          : '';
                      return (
                        <div
                          key={it.id}
                          className="subtle-chip rounded-2xl p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
                        >
                          <div className="min-w-0 space-y-1">
                            <div className="flex items-start sm:items-center gap-1.5 flex-wrap">
                              <span
                                className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium shrink-0 ${
                                  it.media_type === 'tv'
                                    ? 'bg-indigo-500/12 text-indigo-600 dark:text-indigo-300'
                                    : 'bg-sky-500/12 text-sky-600 dark:text-sky-300'
                                }`}
                              >
                                {it.media_type === 'tv' ? '剧集' : '电影'}
                              </span>
                              <span className="text-[13px] font-medium text-[var(--text-primary)] break-words line-clamp-2">
                                {it.title}
                              </span>
                              {it.year && (
                                <span className="text-[11px] text-[var(--text-tertiary)] shrink-0">
                                  {`(${it.year})`}
                                </span>
                              )}
                              {shared && (
                                <span className="px-1.5 py-0.5 rounded-md text-[10px] font-medium bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 shrink-0">
                                  同源共享
                                </span>
                              )}
                            </div>
                            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-[var(--text-tertiary)] tabular-nums">
                              <span>{`用户：${it.username}`}</span>
                              <span>{`分集：${it.episode_count} 集`}</span>
                              {it.updated_at > 0 && <span>{`更新：${formatCacheUpdatedAt(it.updated_at)}`}</span>}
                            </div>
                          </div>
                          <div className="flex sm:flex-col items-center sm:items-end justify-between gap-1 shrink-0 tabular-nums border-t sm:border-t-0 border-black/5 dark:border-white/5 pt-2 sm:pt-0">
                            <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                              {formatCacheBytes(it.total_bytes)}
                            </span>
                            {pctStr && (
                              <span className="text-[11px] text-[var(--text-tertiary)]">{`占总盘 ${pctStr}`}</span>
                            )}
                          </div>
                        </div>
                      );
                    })
                  ) : (
                    previewDetails.map((sess) => {
                      const isDestroying = destroyingSid === sess.id;
                      return (
                        <div
                          key={sess.id}
                          className="subtle-chip rounded-2xl p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
                        >
                          <div className="min-w-0 space-y-1 flex-1">
                            <div className="flex items-start sm:items-center gap-1.5 flex-wrap">
                              <span
                                className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium shrink-0 ${
                                  sess.category === 'active'
                                    ? 'bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
                                    : sess.category === 'history_cached'
                                      ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                                      : 'bg-black/8 dark:bg-white/10 text-[var(--text-secondary)]'
                                }`}
                              >
                                {sess.category === 'active'
                                  ? '播放中'
                                  : sess.category === 'history_cached'
                                    ? '历史缓存'
                                    : '普通缓存'}
                              </span>
                              <span className="text-[13px] font-medium text-[var(--text-primary)] break-words line-clamp-2">
                                {sess.file_name || '未命名影片'}
                              </span>
                            </div>
                            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-[var(--text-tertiary)] tabular-nums">
                              <span>{`用户：${sess.username}`}</span>
                              <span>{`体积：${formatCacheBytes(sess.total_bytes)}`}</span>
                              <span>{`文件数：${sess.file_count}`}</span>
                              {sess.last_heartbeat_at > 0 && (
                                <span>{`活跃：${formatCacheUpdatedAt(sess.last_heartbeat_at)}`}</span>
                              )}
                            </div>
                          </div>
                          <div className="flex items-center justify-end shrink-0 border-t sm:border-t-0 border-black/5 dark:border-white/5 pt-2 sm:pt-0">
                            <MacButton
                              type="button"
                              size="sm"
                              variant="danger"
                              disabled={isDestroying}
                              onClick={() => handleForceDestroySession(sess.id)}
                            >
                              <Trash2 className="w-3.5 h-3.5" />
                              {isDestroying ? '清理中...' : '强制清理'}
                            </MacButton>
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>

                {/* 固定底部 */}
                <div className="shrink-0 px-4 sm:px-5 py-3 border-t border-black/5 dark:border-white/10 flex items-center justify-between gap-2">
                  <span className="text-[11px] text-[var(--text-tertiary)] truncate">
                    {isLibrary ? '注：同源共享文件在云端只占一份空间' : '强制清理会立刻删除该临时网盘目录'}
                  </span>
                  <div className="flex items-center gap-2 shrink-0">
                    <MacButton
                      type="button"
                      size="sm"
                      variant="secondary"
                      disabled={detailLoading}
                      onClick={() => openStorageDetail(detailScope)}
                    >
                      <RefreshCw className={`w-3.5 h-3.5 ${detailLoading ? 'animate-spin' : ''}`} />
                      刷新
                    </MacButton>
                    <MacButton type="button" size="sm" variant="primary" onClick={() => setDetailScope(null)}>
                      关闭
                    </MacButton>
                  </div>
                </div>
              </motion.div>
            </motion.div>
          );
        })()}
      </AnimatePresence>
    </div>
  );
};
