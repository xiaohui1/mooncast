import { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, Film, Loader2, X } from 'lucide-react';
import { api } from '../api';
import type { ScraperCandidate, ScraperDetail, ScraperSources } from '../types';
import { useBackHandler } from '../utils/backHandler';
import { cleanSubtitleSearchTerm } from '../utils/subtitle';
import { MacButton } from './MacControls';

const sourceNames: Record<string, string> = { fnos: '飞牛', tmdb: 'TMDB', douban: '豆瓣' };
const field = 'min-w-0 subtle-chip rounded-xl px-2.5 py-2 text-sm border border-[var(--border-hairline)]';

interface Props {
  title: string;
  mediaType: string;
  busy: boolean;
  confirmLabel?: string;
  onConfirm: (hit: ScraperCandidate) => Promise<void>;
  onClose: () => void;
}

function key(hit: ScraperCandidate) {
  return [hit.source, hit.media_type, hit.source_id].join(':');
}

function detectKeywordMode(raw: string, forceTitle: boolean): { q: string; keywordType: 'title' | 'imdb_id' | 'tmdb_id' } {
  const s = raw.trim();
  if (/^tt[0-9]+$/i.test(s)) {
    return { q: s.toLowerCase(), keywordType: 'imdb_id' };
  }
  if (/^tmdb:\s*[1-9][0-9]*$/i.test(s)) {
    return { q: s.replace(/^tmdb:\s*/i, ''), keywordType: 'tmdb_id' };
  }
  if (!forceTitle && /^[1-9][0-9]{4,}$/.test(s)) {
    return { q: s, keywordType: 'tmdb_id' };
  }
  return { q: s, keywordType: 'title' };
}

function Poster({ path }: { path?: string }) {
  const [failed, setFailed] = useState<string>();
  return path && path !== failed ? (
    <img alt="" src={path} onError={() => setFailed(path)} loading="lazy" className="w-full aspect-[2/3] object-cover rounded-lg" />
  ) : (
    <div className="aspect-[2/3] rounded-lg subtle-chip grid place-items-center"><Film /></div>
  );
}

export function MetadataMatchDialog({ title, mediaType, busy, onClose, onConfirm, confirmLabel = '确认匹配' }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const pending = useRef<AbortController | null>(null);
  const [sources, setSources] = useState<ScraperSources['sources']>([]);
  const [source, setSource] = useState('auto');
  const initialQuery = /\.(mkv|mp4|avi|mov|m2ts|webm)$/i.test(title) ? cleanSubtitleSearchTerm(title) : title.trim();
  const [query, setQuery] = useState(initialQuery);
  const [forceTitle, setForceTitle] = useState(false);
  const [type, setType] = useState<'auto' | 'movie' | 'tv'>('auto');
  const [year, setYear] = useState('');
  const [hits, setHits] = useState<ScraperCandidate[] | null>(null);
  const [fetchedSource, setFetchedSource] = useState('');
  const [selected, setSelected] = useState<ScraperCandidate | null>(null);
  const [detail, setDetail] = useState<ScraperDetail | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    const el = dialog.current!;
    el.showModal();
    const request = new AbortController();
    api.scraperSources(request.signal).then(res => {
      if (!request.signal.aborted) {
        setSources(res.sources.filter(s => res.order.includes(s.id)).sort((a, b) => res.order.indexOf(a.id) - res.order.indexOf(b.id)));
      }
    }).catch(err => {
      if (!request.signal.aborted) setError(err.message);
    });
    return () => {
      request.abort();
      pending.current?.abort();
      el.close();
    };
  }, []);

  function reset(keepResults = false) {
    pending.current?.abort();
    setLoading(false);
    setError('');
    setSelected(null);
    setDetail(null);
    if (!keepResults) {
      setHits(null);
      setFetchedSource('');
    }
  }

  function back() {
    if (busy) return;
    if (selected) reset(true);
    else onClose();
  }
  useBackHandler(true, back);

  async function load(hit?: ScraperCandidate, overrideSource?: string, overrideForceTitle?: boolean) {
    reset(Boolean(hit));
    const controller = new AbortController();
    pending.current = controller;
    const { signal } = controller;
    setLoading(true);
    try {
      if (hit) {
        setSelected(hit);
        const data = await api.scraperDetail(hit, signal);
        if (!signal.aborted) {
          setDetail(data);
          if (data.poster_path) {
            setHits(prev => prev ? prev.map(item => key(item) === key(hit) ? { ...item, poster_path: data.poster_path } : item) : prev);
          }
        }
      } else {
        const useTitle = overrideForceTitle ?? forceTitle;
        const { q, keywordType } = detectKeywordMode(query, useTitle);
        if (!q) {
          setLoading(false);
          return;
        }
        const targetSource = overrideSource ?? source;
        const params: Record<string, string> = {
          q,
          source: targetSource,
          keyword_type: keywordType,
          type,
        };
        if (year.trim() && keywordType === 'title') {
          params.year = year.trim();
        }
        const results = await api.searchCandidates(params, signal);
        if (!signal.aborted) {
          setHits(results || []);
          setFetchedSource(targetSource);
        }
      }
    } catch (err) {
      if (!signal.aborted) setError(err instanceof Error ? err.message : '加载失败，请重试');
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }

  const isPureLongDigits = /^[1-9][0-9]{4,}$/.test(query.trim());
  const visibleHits = useMemo(() => {
    if (!hits) return null;
    if (source === 'auto') return hits;
    return hits.filter(h => h.source === source);
  }, [hits, source]);

  return (
    <dialog
      ref={dialog}
      aria-label="手动匹配元数据"
      onCancel={e => { e.preventDefault(); back(); }}
      onClick={e => { e.stopPropagation(); if (e.target === dialog.current) back(); }}
      onKeyDown={e => e.stopPropagation()}
      className="m-auto w-full max-w-4xl h-dvh sm:h-[min(90dvh,660px)] max-h-dvh sm:rounded-3xl bg-transparent text-[var(--text-primary)] shadow-2xl backdrop:bg-black/55 backdrop:backdrop-blur-sm"
    >
      <div className="glass-sheet flex flex-col h-full gap-3 p-4 pb-[max(1rem,env(safe-area-inset-bottom))] overscroll-contain overflow-y-auto">
        <header className="flex items-center gap-2">
          {selected && <button type="button" aria-label="返回列表" disabled={busy} onClick={back} className="p-2"><ArrowLeft size={18} /></button>}
          <div className="min-w-0 flex-1">
            <h3 className="font-bold">手动匹配元数据</h3>
            <p className="truncate text-xs text-[var(--text-secondary)]">当前 · {title}</p>
          </div>
          <button type="button" aria-label="关闭" disabled={busy} onClick={onClose} className="p-2"><X size={18} /></button>
        </header>

        {/* 极简搜索主栏：类型分段胶囊 + 智能输入框 + 搜索 */}
        <form
          className={`${selected ? 'hidden md:flex' : 'flex'} flex-wrap sm:flex-nowrap items-center gap-2`}
          onSubmit={e => { e.preventDefault(); void load(); }}
        >
          <div
            role="radiogroup"
            aria-label="影视类型"
            className="subtle-chip rounded-xl p-0.5 border border-[var(--border-hairline)] inline-flex items-center shrink-0"
          >
            {([['auto', '全部'], ['movie', '电影'], ['tv', '剧集']] as const).map(([val, label]) => (
              <button
                key={val}
                type="button"
                role="radio"
                aria-checked={type === val}
                disabled={busy}
                onClick={() => { setType(val); reset(); }}
                className={`px-2.5 py-1.5 rounded-[10px] text-xs font-medium transition cursor-pointer disabled:opacity-50 ${
                  type === val
                    ? 'bg-[#2563EB] text-white shadow-sm'
                    : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {label}
              </button>
            ))}
          </div>
          <input
            required
            aria-label="片名或 ID"
            disabled={busy}
            className={field + ' flex-1 min-w-[160px]'}
            value={query}
            placeholder="输入片名、IMDb (tt...) 或 TMDB ID"
            onChange={e => {
              setQuery(e.target.value);
              setForceTitle(false);
              reset();
            }}
          />
          <MacButton type="submit" size="sm" variant="primary" disabled={loading || busy || !query.trim()}>搜索</MacButton>
        </form>

        {/* 次级轻筛选：来源胶囊 + 可选年份（默认空，不阻挡跨年版本） */}
        <div className={`${selected ? 'hidden md:flex' : 'flex'} flex-wrap items-center justify-between gap-2 text-xs`}>
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => {
                setSource('auto');
                if (query.trim() && (!hits || fetchedSource !== 'auto')) void load(undefined, 'auto');
              }}
              className={`px-2.5 py-1 rounded-full transition cursor-pointer ${source === 'auto' ? 'bg-[#2563EB] text-white' : 'subtle-chip text-[var(--text-secondary)]'}`}
            >
              全部源
            </button>
            {sources.map(s => (
              <button
                type="button"
                key={s.id}
                title={s.available ? undefined : `${sourceNames[s.id] || s.id} 探测异常，点击可尝试实时搜索恢复`}
                onClick={() => {
                  setSource(s.id);
                  if (query.trim() && (!hits || (fetchedSource !== 'auto' && fetchedSource !== s.id))) {
                    void load(undefined, s.id);
                  }
                }}
                className={`px-2.5 py-1 rounded-full transition cursor-pointer ${source === s.id ? 'bg-[#2563EB] text-white' : 'subtle-chip text-[var(--text-secondary)]'} ${!s.available && source !== s.id ? 'opacity-60' : ''}`}
              >
                {sourceNames[s.id] || s.id}
              </button>
            ))}
            {isPureLongDigits && (
              <button
                type="button"
                onClick={() => {
                  const next = !forceTitle;
                  setForceTitle(next);
                  if (query.trim()) void load(undefined, source, next);
                }}
                className="px-2 py-1 text-[11px] text-[#2563EB] hover:underline cursor-pointer"
              >
                {forceTitle ? '按片名查（点击改按 TMDB ID）' : '按 TMDB ID 查（点击改按片名）'}
              </button>
            )}
          </div>
          <input
            aria-label="年份筛选"
            placeholder="年份"
            inputMode="numeric"
            maxLength={4}
            value={year}
            onChange={e => { setYear(e.target.value.replace(/[^0-9]/g, '')); reset(); }}
            className="w-16 subtle-chip rounded-full px-2.5 py-1 text-center text-xs border border-[var(--border-hairline)] outline-none"
          />
        </div>

        {error && (
          <div role="alert" className="text-sm text-red-500 flex flex-wrap items-center gap-2">
            <span>{error}</span>
            {error.includes('过期') && query.trim() && (
              <MacButton type="button" size="sm" onClick={() => void load()}>重新搜索</MacButton>
            )}
          </div>
        )}

        <div className="min-h-28 flex-1 flex gap-4">
          <div className={`${selected ? 'hidden md:block md:w-2/5' : 'w-full'} min-h-0 overflow-y-auto overscroll-contain space-y-2`}>
            {!selected && loading && <Loader2 className="animate-spin mx-auto" />}
            {!loading && !error && !visibleHits?.length && (
              <p className="text-center py-8 text-sm text-[var(--text-secondary)]">
                {hits ? '未找到匹配结果，试试切换来源或去掉年份' : '点击「搜索」查看候选结果并预览详情'}
              </p>
            )}
            {visibleHits?.map(hit => (
              <button type="button" key={key(hit)} disabled={busy} onClick={() => void load(hit)}
                className={`w-full flex items-center gap-3 text-left rounded-xl p-2 subtle-chip subtle-chip-hover ${selected && key(hit) === key(selected) ? 'ring-1 ring-inset ring-blue-500' : ''}`}>
                <div className="w-12 shrink-0"><Poster path={hit.poster_path || hit.poster_url} /></div>
                <div className="min-w-0 flex-1">
                  <div className="font-semibold text-sm break-words">{hit.title}</div>
                  <div className="text-xs text-[var(--text-secondary)] mt-1 flex flex-wrap items-center gap-1.5">
                    <span className="px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-[10px]">
                      {sourceNames[hit.source] || hit.source}
                    </span>
                    <span>{hit.media_type === 'movie' ? '电影' : '剧集'}</span>
                    <span>· {hit.year || '年份未知'}</span>
                    {!!hit.season_count && <span>· {hit.season_count} 季</span>}
                  </div>
                </div>
              </button>
            ))}
          </div>
          {selected && (
            <section className="flex-1 min-w-0 flex flex-col gap-3">
              <div className="flex-1 overflow-y-auto overscroll-contain">
                <div className="float-left w-1/3 max-w-36 mr-4 mb-2"><Poster path={detail ? detail.poster_path : (selected.poster_path || selected.poster_url)} /></div>
                <h4 className="font-semibold break-words">{detail?.title || selected.title}</h4>
                <p className="text-xs text-[var(--text-secondary)] my-2">
                  {sourceNames[selected.source] || selected.source} · {selected.media_type === 'movie' ? '电影' : '剧集'} · {detail?.year || selected.year || '年份未知'}
                  {!!(detail?.season_count || selected.season_count) && ` · ${detail?.season_count || selected.season_count} 季`}
                  {detail?.genres ? ` · ${detail.genres}` : ''}
                </p>
                {detail?.director && <p className="text-xs text-[var(--text-secondary)] mb-1">导演：{detail.director}</p>}
                {detail?.cast && <p className="text-xs text-[var(--text-secondary)] mb-2 break-words">主演：{detail.cast}</p>}
                {loading && <Loader2 className="animate-spin" />}
                {detail && !detail.poster_path && <p className="text-xs text-amber-600">海报暂不可用，换片后将使用占位图。<button type="button" className="ml-2 underline" disabled={busy} onClick={() => void load(selected)}>重试</button></p>}
                {detail && <p className="text-sm leading-relaxed break-words">{detail.overview || '暂无简介'}</p>}
                {!detail && error && <MacButton size="sm" onClick={() => void load(selected)}>重试</MacButton>}
              </div>
              <MacButton variant="primary" disabled={busy || !detail}
                onClick={() => void onConfirm(selected).catch(err => setError(err instanceof Error ? err.message : '保存失败'))}>
                {busy && <Loader2 className="animate-spin" size={16} />}{confirmLabel}
              </MacButton>
            </section>
          )}
        </div>
      </div>
    </dialog>
  );
}
