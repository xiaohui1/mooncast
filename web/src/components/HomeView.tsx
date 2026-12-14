import React, { useCallback, useEffect, useRef, useState } from 'react';
import { motion } from 'framer-motion';
import {
  Search,
  Star,
  Play,
  Loader2,
  Sparkles,
  Clock,
  ChevronRight,
  Flame,
  Film,
} from 'lucide-react';
import { api, ApiError } from '../api';
import type { DoubanItem, DoubanTab, NavTab, UserMe, WatchHistoryItem } from '../types';
import type { TheaterInput } from './PreviewTheater';
import { isHistoryFinished, resolveHistoryTheaterInput } from '../utils/historyPlay';
import { MacButton } from './MacControls';

interface HomeViewProps {
  user: UserMe;
  refreshTrigger?: number;
  onSelectTitle: (title: string, posterUrl?: string) => void;
  onGoSearch: () => void;
  onNavigate?: (tab: NavTab) => void;
  onPlayHistory: (input: TheaterInput) => void;
  onNeedSwitchSource?: (h: WatchHistoryItem) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export const HomeView: React.FC<HomeViewProps> = ({
  user,
  refreshTrigger = 0,
  onSelectTitle,
  onGoSearch,
  onNavigate,
  onPlayHistory,
  onNeedSwitchSource,
  onNotify,
}) => {
  const [tabs, setTabs] = useState<DoubanTab[]>([]);
  const [activeTab, setActiveTab] = useState('tv_hot');
  const [items, setItems] = useState<DoubanItem[]>([]);
  const [page, setPage] = useState(1);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [history, setHistory] = useState<WatchHistoryItem[]>([]);
  const [spotKw, setSpotKw] = useState('');
  const [resumingFid, setResumingFid] = useState<string | null>(null);
  const [brokenImages, setBrokenImages] = useState<Record<string, boolean>>({});
  const markImageBroken = (src?: string) => {
    if (!src) return;
    setBrokenImages((prev) => (prev[src] ? prev : { ...prev, [src]: true }));
  };
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  const loadingMoreRef = useRef(false);

  useEffect(() => {
    let mounted = true;
    if (items.length === 0) setLoading(true);
    api
      .doubanHome()
      .then((res) => {
        if (!mounted) return;
        setTabs(res.tabs || []);
        setActiveTab(res.active_tab || 'tv_hot');
        setItems(res.category?.items || []);
        setPage(res.category?.page || 1);
        setHasMore(Boolean(res.category?.has_more));
      })
      .catch((err: unknown) => {
        if (mounted) onNotify(err instanceof Error ? err.message : '加载豆瓣影视榜单失败', 'error');
      })
      .finally(() => {
        if (mounted) setLoading(false);
      });
    return () => {
      mounted = false;
    };
  }, [refreshTrigger]);

  useEffect(() => {
    if (!user.authenticated) {
      setHistory([]);
      return;
    }
    api
      .listHistory()
      .then((list) => setHistory((list || []).filter((h) => !isHistoryFinished(h)).slice(0, 6)))
      .catch(() => {});
  }, [user.authenticated, refreshTrigger]);

  const switchCategory = async (tabId: string) => {
    if (tabId === activeTab && items.length > 0) return;
    setActiveTab(tabId);
    setLoading(true);
    try {
      const cat = await api.doubanCategory(tabId, 1);
      setItems(cat.items || []);
      setPage(cat.page || 1);
      setHasMore(Boolean(cat.has_more));
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '切换榜单失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  const loadMore = useCallback(async () => {
    if (loadingMoreRef.current || !hasMore || loading) return;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    try {
      const next = page + 1;
      const cat = await api.doubanCategory(activeTab, next);
      setItems((prev) => {
        const seen = new Set(prev.map((x) => x.id));
        const merged = [...prev];
        for (const it of cat.items || []) {
          if (!seen.has(it.id)) {
            seen.add(it.id);
            merged.push(it);
          }
        }
        return merged;
      });
      setPage(cat.page || next);
      setHasMore(Boolean(cat.has_more));
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载更多失败', 'error');
    } finally {
      loadingMoreRef.current = false;
      setLoadingMore(false);
    }
  }, [activeTab, hasMore, loading, onNotify, page]);

  useEffect(() => {
    const el = sentinelRef.current;
    if (!el || !hasMore || loading) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries[0]?.isIntersecting) {
          void loadMore();
        }
      },
      { rootMargin: '360px 0px' }
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasMore, loading, loadMore]);

  const handleResumeHistory = async (h: WatchHistoryItem) => {
    setResumingFid(h.quark_fid || String(h.id));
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
      setResumingFid(null);
    }
  };

  const heroItem = items[0];
  const continueHistory = history.filter((h) => !isHistoryFinished(h));

  return (
    <div className="space-y-6 pb-12">
      {/* Top Featured Douban Spotlight + Quick Search Bar */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        <div className="lg:col-span-8 bento-card rounded-[26px] p-5 sm:p-6 relative overflow-hidden flex flex-col justify-between gap-4 min-h-[210px]">
          {heroItem?.poster_url && !brokenImages[heroItem.poster_url] && (
            <img
              src={heroItem.poster_url}
              alt=""
              aria-hidden
              onError={() => markImageBroken(heroItem.poster_url)}
              className="absolute right-0 top-0 h-full w-1/2 object-cover opacity-15 blur-xl pointer-events-none select-none"
            />
          )}

          <div className="relative z-10 flex flex-wrap items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] text-[12px] font-medium">
              <Flame className="w-3.5 h-3.5" /> 豆瓣热映发现
            </span>
            <button
              type="button"
              onClick={onGoSearch}
              className="text-[12px] text-[var(--text-secondary)] hover:text-[#2563EB] inline-flex items-center gap-1 cursor-pointer"
            >
              前往搜片页 <ChevronRight className="w-3.5 h-3.5" />
            </button>
          </div>

          {heroItem ? (
            <div className="relative z-10 flex items-center gap-4">
              {heroItem.poster_url && !brokenImages[heroItem.poster_url] ? (
                <img
                  src={heroItem.poster_url}
                  alt={heroItem.title}
                  onClick={() => onSelectTitle(heroItem.title, heroItem.poster_url)}
                  onError={() => markImageBroken(heroItem.poster_url)}
                  className="w-20 sm:w-24 aspect-[2/3] object-cover rounded-2xl shadow-lg cursor-pointer hover:scale-[1.03] transition-transform shrink-0"
                />
              ) : (
                <div
                  onClick={() => onSelectTitle(heroItem.title, heroItem.poster_url)}
                  className="w-20 sm:w-24 aspect-[2/3] rounded-2xl subtle-chip flex flex-col items-center justify-center p-2 text-center shadow-lg cursor-pointer shrink-0"
                >
                  <Film className="w-6 h-6 text-[var(--text-tertiary)] mb-1" />
                  <span className="text-[10px] text-[var(--text-secondary)] font-medium line-clamp-2">
                    {heroItem.title}
                  </span>
                </div>
              )}
              <div className="min-w-0 space-y-2">
                <div className="flex flex-wrap items-center gap-2">
                  <h1 className="text-[20px] sm:text-[24px] font-bold tracking-tight truncate">
                    {heroItem.title}
                  </h1>
                  {heroItem.rating > 0 && (
                    <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-amber-500/15 text-amber-600 dark:text-amber-300 text-[12px] font-semibold">
                      <Star className="w-3 h-3 fill-current" /> {heroItem.rating.toFixed(1)}
                    </span>
                  )}
                </div>
                <p className="text-[12px] text-[var(--text-secondary)] line-clamp-2">
                  {heroItem.subtitle || heroItem.remarks || '豆瓣热门精选，点击即刻全网聚合搜索夸克 4K 资源'}
                </p>
                <div className="pt-1 flex flex-wrap items-center gap-2">
                  <MacButton
                    variant="primary"
                    size="sm"
                    onClick={() => onSelectTitle(heroItem.title, heroItem.poster_url)}
                    className="min-h-[38px] lg:min-h-0"
                  >
                    <Play className="w-3.5 h-3.5 fill-current" /> 立即搜源预览
                  </MacButton>
                  {heroItem.remarks && (
                    <span className="subtle-chip px-2.5 py-1 rounded-full text-[11px] text-[var(--text-secondary)]">
                      {heroItem.remarks}
                    </span>
                  )}
                </div>
              </div>
            </div>
          ) : (
            <div className="relative z-10 py-6 text-[13px] text-[var(--text-secondary)] flex items-center gap-2">
              {loading ? <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" /> : <Sparkles className="w-4 h-4 text-[#2563EB]" />}
              {loading ? '正在同步豆瓣影视榜单...' : '直接输入片名即可搜索 112+ 夸克网盘资源'}
            </div>
          )}
        </div>

        {/* Right Spotlight Search Card */}
        <div className="lg:col-span-4 bento-card rounded-[26px] p-5 sm:p-6 flex flex-col justify-between gap-4">
          <div>
            <h2 className="text-[15px] font-bold tracking-tight">直达夸克 4K 片源</h2>
            <p className="text-[12px] text-[var(--text-secondary)] mt-1">
              <span className="lg:hidden">点击上方或下方任意海报，</span>
              <span className="hidden lg:inline">点击左侧或下方任意海报，</span>
              自动携带片名进入搜片页并并发验活筛选可用直链。
            </p>
          </div>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (spotKw.trim()) {
                onSelectTitle(spotKw.trim());
              } else {
                onGoSearch();
              }
            }}
            className="space-y-2.5"
          >
            <div className="subtle-chip rounded-2xl px-3.5 py-2.5 flex items-center gap-2 focus-within:ring-2 focus-within:ring-[#2563EB]/40">
              <Search className="w-4 h-4 text-[#2563EB] shrink-0" />
              <input
                type="text"
                value={spotKw}
                onChange={(e) => setSpotKw(e.target.value)}
                placeholder="输入片名，如：两京十五日"
                className="flex-1 min-w-0 bg-transparent text-[13px] outline-none"
              />
            </div>
            <MacButton type="submit" variant="primary" size="sm" className="w-full min-h-[38px] lg:min-h-0">
              <Search className="w-3.5 h-3.5" /> 搜索全网夸克资源
            </MacButton>
          </form>
        </div>
      </div>

      {/* Continue Watching (authenticated users with history) */}
      {user.authenticated && continueHistory.length > 0 && (
        <section className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-[14px] font-bold">
              <Clock className="w-4 h-4 text-[#2563EB]" /> 继续观看
            </div>
            {onNavigate && (
              <button
                type="button"
                onClick={() => onNavigate('history')}
                className="text-[12px] text-[var(--text-secondary)] hover:text-[#2563EB] inline-flex items-center gap-0.5 cursor-pointer transition-colors"
              >
                查看全部 <ChevronRight className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
            {continueHistory.map((h, idx) => (
              <motion.button
                key={h.id}
                type="button"
                whileHover={{ y: -2 }}
                whileTap={{ scale: 0.985 }}
                onClick={() => handleResumeHistory(h)}
                disabled={resumingFid === h.quark_fid}
                className={`bento-card rounded-2xl p-3 items-center gap-3 text-left cursor-pointer ${
                  idx >= 2 ? 'hidden md:flex' : 'flex'
                }`}
              >
                <div className="w-11 h-15 rounded-xl bg-black/10 dark:bg-white/10 overflow-hidden shrink-0 flex items-center justify-center">
                  {h.poster_path && !brokenImages[h.poster_path] ? (
                    <img
                      src={h.poster_path}
                      alt={h.title}
                      onError={() => markImageBroken(h.poster_path)}
                      className="w-full h-full object-cover"
                    />
                  ) : (
                    <Play className="w-4 h-4 text-[#2563EB]" />
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-semibold truncate">{h.title}</div>
                  <div className="text-[11px] text-[var(--text-secondary)] truncate mt-0.5">
                    {h.episode_name || '正片'} · 已播 {Math.floor(h.position_sec / 60)} 分钟
                  </div>
                </div>
                {resumingFid === h.quark_fid ? (
                  <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] shrink-0" />
                ) : (
                  <Play className="w-4 h-4 text-[#2563EB] shrink-0" />
                )}
              </motion.button>
            ))}
          </div>
        </section>
      )}

      {/* Douban Category Pills */}
      <section className="space-y-4">
        <div className="flex items-center gap-2 overflow-x-auto pb-1 no-scrollbar">
          {tabs.map((t) => {
            const active = activeTab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => switchCategory(t.id)}
                className={`relative px-3.5 py-1.5 rounded-full text-[13px] font-medium shrink-0 transition-colors cursor-pointer ${
                  active
                    ? 'text-white'
                    : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {active && (
                  <motion.span
                    layoutId="douban-cat-pill"
                    transition={{ type: 'spring', stiffness: 450, damping: 34 }}
                    className="absolute inset-0 rounded-full bg-gradient-to-b from-[#3B82F6] to-[#2563EB] shadow-sm shadow-blue-500/25"
                  />
                )}
                <span className="relative z-10">{t.name}</span>
              </button>
            );
          })}
        </div>

        {/* Poster Wall Grid */}
        {loading ? (
          <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-4">
            {Array.from({ length: 12 }).map((_, i) => (
              <div key={i} className="space-y-2 animate-pulse">
                <div className="aspect-[2/3] rounded-2xl bg-black/5 dark:bg-white/10" />
                <div className="h-3.5 w-3/4 rounded bg-black/5 dark:bg-white/10" />
              </div>
            ))}
          </div>
        ) : items.length === 0 ? (
          <div className="bento-card rounded-3xl py-16 text-center text-[13px] text-[var(--text-secondary)]">
            该榜单暂未拉取到条目，可切换其他分类或点击顶部「搜片」直接检索
          </div>
        ) : (
          <>
            <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-4">
              {items.map((it, idx) => (
                <motion.button
                  key={`${it.id}-${idx}`}
                  type="button"
                  initial={{ opacity: 0, y: 10 }}
                  animate={{ opacity: 1, y: 0 }}
                  transition={{ type: 'spring', stiffness: 400, damping: 32, delay: Math.min(idx * 0.015, 0.25) }}
                  whileHover={{ y: -4 }}
                  whileTap={{ scale: 0.97 }}
                  onClick={() => onSelectTitle(it.title, it.poster_url)}
                  className="group text-left cursor-pointer focus:outline-none"
                >
                  <div className="relative aspect-[2/3] rounded-2xl overflow-hidden bento-card shadow-sm">
                    {it.poster_url && !brokenImages[it.poster_url] ? (
                      <img
                        src={it.poster_url}
                        alt={it.title}
                        loading="lazy"
                        onError={() => markImageBroken(it.poster_url)}
                        className="w-full h-full object-cover group-hover:scale-105 transition-transform duration-300"
                      />
                    ) : (
                      <div className="w-full h-full flex flex-col items-center justify-center p-4 text-center bg-gradient-to-br from-[#2563EB]/10 to-transparent">
                        <Film className="w-8 h-8 text-[var(--text-tertiary)] mb-2" />
                        <span className="text-[12px] text-[var(--text-secondary)] font-medium line-clamp-2">
                          {it.title}
                        </span>
                      </div>
                    )}
                    <div className="absolute inset-0 bg-gradient-to-t from-black/75 via-transparent to-black/20 opacity-85 group-hover:opacity-100 transition-opacity" />

                    {it.rating > 0 && (
                      <span className="absolute top-2 left-2 px-2 py-0.5 rounded-full bg-black/60 backdrop-blur-md text-amber-300 text-[11px] font-semibold inline-flex items-center gap-0.5">
                        <Star className="w-2.5 h-2.5 fill-current" />
                        {it.rating.toFixed(1)}
                      </span>
                    )}

                    {(it.remarks || it.year) && (
                      <span className="absolute bottom-2 right-2 max-w-[85%] truncate px-2 py-0.5 rounded-md bg-black/60 backdrop-blur-md text-white/90 text-[10px]">
                        {it.remarks || it.year}
                      </span>
                    )}

                    <div className="absolute inset-0 flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity">
                      <div className="w-11 h-11 rounded-full bg-white/90 text-[#2563EB] shadow-xl flex items-center justify-center">
                        <Play className="w-5 h-5 fill-current ml-0.5" />
                      </div>
                    </div>
                  </div>
                  <div className="mt-2 px-0.5">
                    <div className="text-[13px] font-semibold truncate group-hover:text-[#2563EB] transition-colors">
                      {it.title}
                    </div>
                    {it.subtitle && (
                      <div className="text-[11px] text-[var(--text-tertiary)] truncate">{it.subtitle}</div>
                    )}
                  </div>
                </motion.button>
              ))}
            </div>

            <div ref={sentinelRef} className="py-5 flex items-center justify-center">
              {hasMore ? (
                <div className="inline-flex items-center gap-2 text-[12px] text-[var(--text-tertiary)]">
                  <Loader2 className={`w-4 h-4 text-[#2563EB] ${loadingMore ? 'animate-spin' : 'opacity-50'}`} />
                  <span>{loadingMore ? '正在自动加载更多榜单...' : '继续向下滚动自动加载更多'}</span>
                </div>
              ) : (
                <span className="text-[11px] text-[var(--text-tertiary)]">已展示当前分类全部榜单</span>
              )}
            </div>
          </>
        )}
      </section>
    </div>
  );
};
