import React, { useEffect, useState } from 'react';
import { motion } from 'framer-motion';
import { Clock, Play, Trash2, Loader2, Sparkles } from 'lucide-react';
import { api, ApiError } from '../api';
import type { WatchHistoryItem } from '../types';
import type { TheaterInput } from './PreviewTheater';
import { fmtClock } from '../utils/playerMetrics';
import { isHistoryFinished, resolveHistoryTheaterInput } from '../utils/historyPlay';
import { MacButton } from './MacControls';

interface HistoryViewProps {
  refreshTrigger?: number;
  onPlayHistory: (input: TheaterInput) => void;
  onNeedSwitchSource?: (h: WatchHistoryItem) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export const HistoryView: React.FC<HistoryViewProps> = ({
  refreshTrigger = 0,
  onPlayHistory,
  onNeedSwitchSource,
  onNotify,
}) => {
  const [items, setItems] = useState<WatchHistoryItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [playingFid, setPlayingFid] = useState<string | null>(null);
  const [backfilling, setBackfilling] = useState(false);
  const [brokenImages, setBrokenImages] = useState<Record<string, boolean>>({});
  const markImageBroken = (src?: string) => {
    if (!src) return;
    setBrokenImages((prev) => (prev[src] ? prev : { ...prev, [src]: true }));
  };

  const load = async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const list = await api.listHistory();
      setBrokenImages({});
      setItems(list || []);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载观影历史失败', 'error');
    } finally {
      if (!silent) setLoading(false);
    }
  };

  useEffect(() => {
    load(refreshTrigger > 0 && items.length > 0);
  }, [refreshTrigger]);

  const resumePlay = async (h: WatchHistoryItem) => {
    setPlayingFid(h.quark_fid || String(h.id));
    try {
      const res = await api.resumeHistory({ history_id: h.id });
      const theaterInput = await resolveHistoryTheaterInput(h, res);
      onPlayHistory(theaterInput);
      if (res.mode === 'rebuilt') {
        onNotify('已自动重新载入临时缓存并续播');
      }
    } catch (err: unknown) {
      if (err instanceof ApiError && err.errCode === 'share_invalid_need_switch' && onNeedSwitchSource) {
        onNeedSwitchSource(h);
        return;
      }
      onNotify(err instanceof Error ? err.message : '续播解析失败', 'error');
    } finally {
      setPlayingFid(null);
    }
  };

  const remove = async (id: number) => {
    try {
      await api.deleteHistory(id);
      setItems((prev) => prev.filter((x) => x.id !== id));
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '删除失败', 'error');
    }
  };

  const handleBackfillPosters = async () => {
    if (backfilling) return;
    setBackfilling(true);
    try {
      const res = await api.backfillHistoryPosters();
      if (Array.isArray(res.items)) {
        setBrokenImages({});
        setItems(res.items);
      }
      onNotify(`已为 ${res.updated} 条历史记录补全封面`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '补全封面失败', 'error');
    } finally {
      setBackfilling(false);
    }
  };

  const hasMissingPosters = !loading && items.some((h) => !h.poster_path || brokenImages[h.poster_path]);

  return (
    <div className="max-w-5xl mx-auto pb-16 space-y-5">
      <div className="bento-card rounded-2xl p-4 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[16px] font-bold">个人观影历史</h2>
          <p className="text-[12px] text-[var(--text-secondary)] mt-0.5">
            每位用户的观影进度均独立隔离存储并支持多端同步
          </p>
        </div>
        {hasMissingPosters && (
          <MacButton
            size="sm"
            onClick={handleBackfillPosters}
            disabled={backfilling}
            className="self-start sm:self-auto shrink-0"
          >
            {backfilling ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Sparkles className="w-3.5 h-3.5 text-[#2563EB]" />
            )}
            {backfilling ? '补全中...' : '补全缺失封面'}
          </MacButton>
        )}
      </div>

      {loading ? (
        <div className="py-16 flex justify-center">
          <Loader2 className="w-6 h-6 animate-spin text-[#2563EB]" />
        </div>
      ) : items.length === 0 ? (
        <div className="bento-card rounded-[26px] py-16 text-center space-y-2">
          <Clock className="w-8 h-8 mx-auto text-[var(--text-tertiary)]" />
          <p className="text-[14px] text-[var(--text-secondary)]">暂无观影记录</p>
        </div>
      ) : (
        <div className="space-y-2.5">
          {items.map((h, idx) => {
            const pct = h.duration_sec > 0 ? Math.min(100, (h.position_sec / h.duration_sec) * 100) : 0;
            const finished = isHistoryFinished(h);
            return (
              <motion.div
                key={h.id}
                initial={{ opacity: 0, y: 8 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ type: 'spring', stiffness: 380, damping: 32, delay: idx * 0.03 }}
                className="bento-card rounded-2xl p-4 flex items-center justify-between gap-4"
              >
                <div className="flex items-center gap-3.5 min-w-0 flex-1">
                  {h.poster_path && !brokenImages[h.poster_path] ? (
                    <img
                      src={h.poster_path}
                      alt={h.title}
                      onError={() => markImageBroken(h.poster_path)}
                      className="w-11 h-16 rounded-xl object-cover shrink-0 shadow-sm"
                    />
                  ) : (
                    <div className="w-11 h-16 rounded-xl subtle-chip flex flex-col items-center justify-center p-1 text-center shrink-0">
                      <Clock className="w-4 h-4 text-[var(--text-tertiary)]" />
                    </div>
                  )}
                  <div className="min-w-0 flex-1 space-y-1.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <div className="text-[14px] font-semibold truncate">{h.title}</div>
                      {finished && (
                        <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20 whitespace-nowrap shrink-0">
                          已看完
                        </span>
                      )}
                    </div>
                    <div className="text-[11px] text-[var(--text-tertiary)] truncate">
                      {h.episode_name} · 已看 {fmtClock(h.position_sec)}
                      {h.duration_sec > 0 ? ` / ${fmtClock(h.duration_sec)}` : ''}
                    </div>
                    {pct > 0 && (
                      <div className="h-1.5 rounded-full bg-[var(--surface-subtle)] overflow-hidden max-w-xs">
                        <motion.div
                          initial={{ width: 0 }}
                          animate={{ width: `${pct}%` }}
                          className="h-full bg-[#2563EB] rounded-full"
                        />
                      </div>
                    )}
                  </div>
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  {h.quark_fid && (
                    <MacButton
                      variant="primary"
                      size="sm"
                      onClick={() => resumePlay(h)}
                      disabled={playingFid === h.quark_fid}
                    >
                      {playingFid === h.quark_fid ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      ) : (
                        <Play className="w-3.5 h-3.5 fill-current" />
                      )}
                      续播
                    </MacButton>
                  )}
                  <motion.button
                    whileTap={{ scale: 0.9 }}
                    onClick={() => remove(h.id)}
                    className="w-8 h-8 rounded-xl subtle-chip subtle-chip-hover hover:text-rose-500 flex items-center justify-center cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </motion.button>
                </div>
              </motion.div>
            );
          })}
        </div>
      )}
    </div>
  );
};