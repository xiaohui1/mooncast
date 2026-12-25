import React, { useEffect, useState } from 'react';
import { motion } from 'framer-motion';
import {
  AlertTriangle,
  Bell,
  Clock,
  FolderOpen,
  Link2,
  Plus,
  RefreshCw,
  Save,
  Trash2,
  Tv,
} from 'lucide-react';
import { api, isShareInvalidError } from '../api';
import type { TVSubscription, TrackSchedule } from '../types';
import { MacButton, MacSwitch } from './MacControls';
import { ReplaceSourceModal } from './ReplaceSourceModal';

interface SubscriptionsViewProps {
  isAdmin?: boolean;
  refreshTrigger?: number;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  onOpenLibrary?: () => void;
}

const WEEK_DAYS = [
  { v: 1, label: '周一' },
  { v: 2, label: '周二' },
  { v: 3, label: '周三' },
  { v: 4, label: '周四' },
  { v: 5, label: '周五' },
  { v: 6, label: '周六' },
  { v: 7, label: '周日' },
];

export const SubscriptionsView: React.FC<SubscriptionsViewProps> = ({
  isAdmin = false,
  refreshTrigger = 0,
  onNotify,
  onOpenLibrary,
}) => {
  const [subs, setSubs] = useState<TVSubscription[]>([]);
  const [schedules, setSchedules] = useState<TrackSchedule[]>([
    { mode: 'daily', days: [], time: '03:00' },
  ]);
  const [scheduleEnabled, setScheduleEnabled] = useState(true);
  const [autoFind, setAutoFind] = useState(false);
  const [loading, setLoading] = useState(true);
  const [savingSchedule, setSavingSchedule] = useState(false);
  const [runningAll, setRunningAll] = useState(false);
  const [runningId, setRunningId] = useState<number | null>(null);
  const [replaceTarget, setReplaceTarget] = useState<TVSubscription | null>(null);

  const isSourceInvalid = (sub: TVSubscription) => {
    const st = sub.last_status || '';
    return st.includes('已失效') || st.includes('41012') || st.includes('取消了分享');
  };

  const formatSubStatus = (sub: TVSubscription): string => {
    const raw = (sub.last_status || '').trim();
    if (isSourceInvalid(sub)) {
      if (raw.includes('自动找源') || raw.includes('自动换源')) {
        return raw;
      }
      return '原分享链接已失效，请点击「换源续追」绑定新源';
    }
    if (!raw) return '等待检查更新';
    if (raw.includes('{') || raw.includes('"message"')) {
      const m = raw.match(/"message"\s*:\s*"([^"]+)"/);
      if (m && m[1]) {
        return `检查失败：${m[1]}`;
      }
      const prefix = raw.split('{')[0]?.replace(/[:：\s]+$/, '').trim();
      return prefix || '检查失败，请稍后重试或换源';
    }
    return raw;
  };

  const load = async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const [subList, schedRes] = await Promise.all([
        api.listSubscriptions(),
        api.getTrackSchedule(),
      ]);
      setSubs(subList || []);
      if (schedRes?.schedules?.length) {
        setSchedules(schedRes.schedules);
      }
      setScheduleEnabled(schedRes?.enabled ?? true);
      setAutoFind(schedRes?.auto_find ?? false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载追更看板失败', 'error');
    } finally {
      if (!silent) setLoading(false);
    }
  };

  useEffect(() => {
    load(refreshTrigger > 0 && subs.length > 0);
  }, [refreshTrigger]);

  const addSchedule = () => {
    setSchedules((prev) => [...prev, { mode: 'daily', days: [], time: '20:00' }]);
  };

  const removeSchedule = (idx: number) => {
    setSchedules((prev) => (prev.length <= 1 ? prev : prev.filter((_, i) => i !== idx)));
  };

  const updateScheduleAt = (idx: number, patch: Partial<TrackSchedule>) => {
    setSchedules((prev) => prev.map((s, i) => (i === idx ? { ...s, ...patch } : s)));
  };

  const toggleDay = (idx: number, day: number) => {
    setSchedules((prev) =>
      prev.map((s, i) => {
        if (i !== idx) return s;
        const has = s.days.includes(day);
        const days = has ? s.days.filter((d) => d !== day) : [...s.days, day].sort((a, b) => a - b);
        return { ...s, days };
      })
    );
  };

  const handleToggleScheduleEnabled = async (next: boolean) => {
    const prev = scheduleEnabled;
    setScheduleEnabled(next);
    setSavingSchedule(true);
    try {
      const res = await api.updateTrackSchedule({ schedules, enabled: next });
      if (res?.schedules?.length) setSchedules(res.schedules);
      if (typeof res?.enabled === 'boolean') setScheduleEnabled(res.enabled);
      onNotify(next ? '已开启定时自动追更' : '已暂停定时自动追更');
    } catch (err: unknown) {
      setScheduleEnabled(prev);
      onNotify(err instanceof Error ? err.message : '更新自动追更开关失败', 'error');
    } finally {
      setSavingSchedule(false);
    }
  };

  const handleToggleAutoFind = async (next: boolean) => {
    const prev = autoFind;
    setAutoFind(next);
    setSavingSchedule(true);
    try {
      const res = await api.updateTrackSchedule({
        schedules,
        enabled: scheduleEnabled,
        auto_find: next,
      });
      if (typeof res?.auto_find === 'boolean') setAutoFind(res.auto_find);
      if (res?.schedules?.length) setSchedules(res.schedules);
      onNotify(next ? '已开启源失效自动找新源' : '已关闭源失效自动找新源');
    } catch (err: unknown) {
      setAutoFind(prev);
      onNotify(err instanceof Error ? err.message : '更新自动找源开关失败', 'error');
    } finally {
      setSavingSchedule(false);
    }
  };

  const handleSaveSchedule = async () => {
    setSavingSchedule(true);
    try {
      const res = await api.updateTrackSchedule({ schedules, enabled: scheduleEnabled });
      if (res?.schedules?.length) setSchedules(res.schedules);
      if (typeof res?.enabled === 'boolean') setScheduleEnabled(res.enabled);
      onNotify('自动刷新时间计划已保存');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '保存刷新计划失败', 'error');
    } finally {
      setSavingSchedule(false);
    }
  };

  const handleRunAll = async () => {
    setRunningAll(true);
    try {
      const res = await api.runAllSubscriptions();
      onNotify(
        res.added_count > 0
          ? `已巡检 ${res.checked} 部剧集，增量更新 ${res.added_count} 集`
          : `已巡检 ${res.checked} 部剧集，全部为最新`
      );
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '全部检查更新失败', 'error');
    } finally {
      setRunningAll(false);
    }
  };

  const handleToggle = async (sub: TVSubscription, enabled: boolean) => {
    try {
      await api.patchSubscription(sub.id, { enabled });
      setSubs((prev) => prev.map((s) => (s.id === sub.id ? { ...s, enabled } : s)));
      onNotify(enabled ? `已开启《${sub.task_name}》追更` : `已暂停《${sub.task_name}》追更`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '切换失败', 'error');
    }
  };

  const handleRunOne = async (sub: TVSubscription) => {
    setRunningId(sub.id);
    try {
      const res = await api.runSubscription(sub.id);
      const status = res.subscription?.last_status || '';
      onNotify(
        status.includes('已自动换源')
          ? `《${sub.task_name}》${status}`
          : res.added_count > 0
            ? `《${sub.task_name}》新增 ${res.added_count} 集`
            : `《${sub.task_name}》已是最新`
      );
      load();
    } catch (err: unknown) {
      if (isShareInvalidError(err)) {
        onNotify(`《${sub.task_name}》追更源已失效，请选择新的夸克分享源`, 'error');
        setReplaceTarget(sub);
        load();
      } else {
        onNotify(err instanceof Error ? err.message : '检查更新失败', 'error');
      }
    } finally {
      setRunningId(null);
    }
  };

  const handleDelete = async (sub: TVSubscription) => {
    try {
      await api.deleteSubscription(sub.id);
      setSubs((prev) => prev.filter((s) => s.id !== sub.id));
      onNotify('已移除追更记录');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '删除失败', 'error');
    }
  };

  return (
    <div className="max-w-6xl mx-auto pb-10 space-y-5">
      {onOpenLibrary && (
        <div className="md:hidden bento-card rounded-3xl px-4 py-3 flex items-center gap-2">
          <button
            type="button"
            onClick={onOpenLibrary}
            className="px-3.5 py-1.5 rounded-full text-[12.5px] font-medium subtle-chip subtle-chip-hover text-[var(--text-secondary)] cursor-pointer"
          >
            影库收藏
          </button>
          <span className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-full text-[12.5px] font-semibold bg-[#2563EB] text-white shadow-sm">
            <Tv className="w-3.5 h-3.5" />
            追更
          </span>
        </div>
      )}
      {/* Header + Run All */}
      <div className="bento-card rounded-3xl p-4 sm:p-5 flex flex-col md:flex-row md:items-center md:justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[18px] font-bold flex items-center gap-2">
            <Tv className="w-5 h-5 text-[#2563EB] shrink-0" />
            <span>追更剧集与定时自动刷新</span>
          </h2>
          <p className="text-[12px] text-[var(--text-secondary)] mt-0.5">
            在影库或收藏文件夹时开启追更即可自动绑定子文件夹，无需手动建任务；下方可设置每天或每周自动刷新时间。开启「源失效自动找源」后，原分享失效时会自动用片名搜索新源，并把缺失集数补进原目录，不重复转存已有集数。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2.5 shrink-0">
          {isAdmin ? (
            <div
              className="inline-flex items-center gap-2 px-3 py-1.5 rounded-full subtle-chip text-[12px] font-medium whitespace-nowrap"
              title="追更源失效时会自动通过 PanSou 搜索同剧新源并只补缺失集数；定时巡检无新增时也会尝试寻找更新更全的源"
            >
              <span>源失效自动找源（实验性）</span>
              <MacSwitch
                checked={autoFind}
                disabled={savingSchedule}
                onChange={handleToggleAutoFind}
              />
            </div>
          ) : (
            <div className="inline-flex items-center gap-2 px-3 py-1.5 rounded-full subtle-chip text-[12px] text-[var(--text-secondary)] whitespace-nowrap">
              <span>源失效自动找源（实验性）：{autoFind ? '已开启' : '已关闭'}</span>
            </div>
          )}
          {isAdmin ? (
            <div className="inline-flex items-center gap-2 px-3 py-1.5 rounded-full subtle-chip text-[12px] font-medium whitespace-nowrap">
              <span>定时自动追更</span>
              <MacSwitch
                checked={scheduleEnabled}
                disabled={savingSchedule}
                onChange={handleToggleScheduleEnabled}
              />
            </div>
          ) : (
            <div className="inline-flex items-center gap-2 px-3 py-1.5 rounded-full subtle-chip text-[12px] text-[var(--text-secondary)] whitespace-nowrap">
              <span>定时自动追更：{scheduleEnabled ? '已开启' : '已暂停'}</span>
            </div>
          )}
          <MacButton variant="primary" size="sm" onClick={handleRunAll} disabled={runningAll}>
            <RefreshCw className={`w-3.5 h-3.5 ${runningAll ? 'animate-spin' : ''}`} />
            {runningAll ? '巡检中...' : '全部检查更新'}
          </MacButton>
        </div>
      </div>

      {/* Visual Scheduler (No Cron needed) */}
      <section className="bento-card rounded-3xl p-5 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-[14px] font-bold">
            <Clock className="w-4 h-4 text-[#2563EB]" />
            自动刷新时间计划
          </div>
          {isAdmin ? (
            <div className="flex items-center gap-2">
              <MacButton size="sm" onClick={addSchedule} disabled={!scheduleEnabled}>
                <Plus className="w-3.5 h-3.5" /> 添加时段
              </MacButton>
              <MacButton variant="primary" size="sm" onClick={handleSaveSchedule} disabled={savingSchedule}>
                <Save className="w-3.5 h-3.5" />
                {savingSchedule ? '保存中...' : '保存计划'}
              </MacButton>
            </div>
          ) : (
            <span className="text-[11.5px] text-[var(--text-tertiary)]">
              全局追更计划仅管理员可修改
            </span>
          )}
        </div>

        {!scheduleEnabled && (
          <div className="rounded-2xl bg-amber-500/10 border border-amber-500/20 px-3.5 py-2 text-[12px] text-amber-700 dark:text-amber-300">
            已暂停定时自动追更，仍可随时点击「立即检查」手动更新
          </div>
        )}

        <div
          aria-disabled={!isAdmin || !scheduleEnabled}
          className={`space-y-2.5 transition-opacity ${
            !scheduleEnabled ? 'opacity-50 pointer-events-none select-none' : !isAdmin ? 'opacity-80 pointer-events-none select-none' : ''
          }`}
        >
          {schedules.map((sc, idx) => (
            <div
              key={idx}
              className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-3 flex flex-wrap items-center gap-3"
            >
              <div className="inline-flex rounded-full p-0.5 bg-black/5 dark:bg-white/10">
                <button
                  type="button"
                  disabled={!scheduleEnabled}
                  onClick={() => updateScheduleAt(idx, { mode: 'daily' })}
                  className={`px-3 py-1 rounded-full text-[12px] font-medium cursor-pointer transition-colors disabled:cursor-not-allowed ${
                    sc.mode === 'daily'
                      ? 'bg-white dark:bg-[#2563EB] text-[#2563EB] dark:text-white shadow-sm'
                      : 'text-[var(--text-secondary)]'
                  }`}
                >
                  每天
                </button>
                <button
                  type="button"
                  disabled={!scheduleEnabled}
                  onClick={() =>
                    updateScheduleAt(idx, {
                      mode: 'weekly',
                      days: sc.days.length ? sc.days : [1, 3, 5],
                    })
                  }
                  className={`px-3 py-1 rounded-full text-[12px] font-medium cursor-pointer transition-colors disabled:cursor-not-allowed ${
                    sc.mode === 'weekly'
                      ? 'bg-white dark:bg-[#2563EB] text-[#2563EB] dark:text-white shadow-sm'
                      : 'text-[var(--text-secondary)]'
                  }`}
                >
                  每周指定日
                </button>
              </div>

              {sc.mode === 'weekly' && (
                <div className="flex flex-wrap items-center gap-1">
                  {WEEK_DAYS.map((d) => {
                    const active = sc.days.includes(d.v);
                    return (
                      <button
                        key={d.v}
                        type="button"
                        disabled={!scheduleEnabled}
                        onClick={() => toggleDay(idx, d.v)}
                        className={`px-2 py-1 rounded-lg text-[11px] font-medium border cursor-pointer transition-colors disabled:cursor-not-allowed ${
                          active
                            ? 'bg-[#2563EB] text-white border-[#2563EB]'
                            : 'border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        }`}
                      >
                        {d.label}
                      </button>
                    );
                  })}
                </div>
              )}

              <div className="w-full sm:w-auto flex items-center justify-between sm:justify-end gap-1.5 sm:ml-auto pt-2 sm:pt-0 border-t sm:border-t-0 border-[var(--border-hairline)]">
                <span className="text-[11px] text-[var(--text-tertiary)]">刷新时间</span>
                <div className="flex items-center gap-1.5">
                  <input
                    type="time"
                    value={sc.time}
                    disabled={!scheduleEnabled}
                    onChange={(e) => updateScheduleAt(idx, { time: e.target.value })}
                    className="subtle-chip rounded-xl px-2.5 py-1 text-[12px] font-mono outline-none border border-[var(--border-hairline)] disabled:cursor-not-allowed"
                  />
                  {schedules.length > 1 && (
                    <button
                      type="button"
                      disabled={!scheduleEnabled}
                      onClick={() => removeSchedule(idx)}
                      title="移除该时段"
                      className="w-7 h-7 rounded-full hover:bg-rose-500/15 text-[var(--text-tertiary)] hover:text-rose-500 flex items-center justify-center cursor-pointer disabled:cursor-not-allowed"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* Tracked Series Dashboard */}
      {loading ? (
        <div className="bento-card rounded-3xl py-16 text-center text-[13px] text-[var(--text-tertiary)]">
          加载追更列表中...
        </div>
      ) : subs.length === 0 ? (
        <div className="bento-card rounded-3xl py-16 text-center space-y-2 text-[var(--text-tertiary)]">
          <Bell className="w-8 h-8 mx-auto opacity-40" />
          <div className="text-[13px]">暂无追更剧集</div>
          <div className="text-[11px]">请先在「搜片」收藏喜欢的子文件夹，然后在「影库」详情中点击「开启追更」</div>
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 min-w-0">
          {subs.map((sub, i) => {
            const invalid = isSourceInvalid(sub);
            return (
              <motion.div
                key={sub.id}
                initial={{ opacity: 0, y: 10 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ delay: i * 0.03 }}
                className={`bento-card rounded-2xl p-4 space-y-3 min-w-0 overflow-hidden ${
                  invalid ? 'border border-rose-500/35 bg-rose-500/[0.03]' : ''
                }`}
              >
                <div className="flex items-start justify-between gap-3 min-w-0">
                  <div className="min-w-0 flex-1 space-y-1.5">
                    <div className="text-[15px] font-bold leading-snug break-words">{sub.task_name}</div>
                    <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                      {invalid && (
                        <span className="inline-flex items-center gap-1 text-[11px] font-medium text-rose-600 dark:text-rose-400 bg-rose-500/12 border border-rose-500/20 px-2 py-0.5 rounded-full">
                          <AlertTriangle className="w-3 h-3 shrink-0" />
                          {autoFind ? '源已失效 · 自动找源重试中' : '源已失效 · 需换源'}
                        </span>
                      )}
                      {sub.share_sub_path && (
                        <div className="inline-flex items-center gap-1 text-[11px] text-[#2563EB] dark:text-[#60A5FA] bg-[#2563EB]/10 px-2 py-0.5 rounded-full max-w-full min-w-0">
                          <FolderOpen className="w-3 h-3 shrink-0" />
                          <span className="truncate">{sub.share_sub_path}</span>
                        </div>
                      )}
                    </div>
                  </div>
                  <MacSwitch checked={sub.enabled} onChange={(v) => handleToggle(sub, v)} />
                </div>

                <div className="flex flex-col gap-2.5 pt-2.5 border-t border-[var(--border-hairline)] min-w-0">
                  <div
                    title={sub.last_status || ''}
                    className={`text-[11px] leading-relaxed break-all line-clamp-2 min-w-0 w-full ${
                      invalid
                        ? 'text-rose-600 dark:text-rose-400 font-medium'
                        : 'text-[var(--text-secondary)]'
                    }`}
                  >
                    {formatSubStatus(sub)}
                  </div>
                  <div className="flex flex-wrap items-center justify-end gap-1.5 w-full">
                    {invalid ? (
                      <MacButton
                        variant="primary"
                        size="sm"
                        onClick={() => setReplaceTarget(sub)}
                      >
                        <Link2 className="w-3 h-3" />
                        换源续追
                      </MacButton>
                    ) : (
                      <MacButton
                        size="sm"
                        onClick={() => setReplaceTarget(sub)}
                      >
                        <Link2 className="w-3 h-3" />
                        换源
                      </MacButton>
                    )}
                    <MacButton
                      size="sm"
                      onClick={() => handleRunOne(sub)}
                      disabled={runningId === sub.id}
                    >
                      <RefreshCw className={`w-3 h-3 ${runningId === sub.id ? 'animate-spin' : ''}`} />
                      检查更新
                    </MacButton>
                    <button
                      type="button"
                      onClick={() => handleDelete(sub)}
                      className="w-7 h-7 rounded-full subtle-chip hover:text-rose-500 flex items-center justify-center cursor-pointer"
                      title="移除追更"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              </motion.div>
            );
          })}
        </div>
      )}

      <ReplaceSourceModal
        open={Boolean(replaceTarget)}
        targetType="subscription"
        targetId={replaceTarget?.id || 0}
        title={replaceTarget?.task_name || ''}
        existingCount={replaceTarget?.last_episode_count}
        currentStatus={replaceTarget?.last_status}
        onClose={() => setReplaceTarget(null)}
        onReplaced={() => load()}
        onNotify={onNotify}
      />
    </div>
  );
};
