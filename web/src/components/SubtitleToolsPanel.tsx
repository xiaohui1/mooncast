import React, { useEffect, useMemo, useState } from 'react';
import { Check, ChevronLeft, ChevronRight, Loader2, RotateCcw, Search, Sparkles } from 'lucide-react';
import type { CachedSubtitleRec, OnlineSubtitleCandidate } from '../types';
import { cleanSubtitleSearchTerm, parseVttCues } from '../utils/subtitle';

export interface SubtitleStylePrefs {
  fontScale: number;
  bottomPct: number;
}

export const SUBTITLE_STYLE_STORAGE_KEY = 'mooncast.sub.style';

export const DEFAULT_SUBTITLE_STYLE_PREFS: SubtitleStylePrefs = {
  fontScale: 1,
  bottomPct: 0,
};

function clampSubtitleStylePrefs(raw: Partial<SubtitleStylePrefs> | null | undefined): SubtitleStylePrefs {
  const fs = Number(raw?.fontScale);
  const bp = Number(raw?.bottomPct);
  return {
    fontScale: Number.isFinite(fs) ? Math.max(0.7, Math.min(1.5, Math.round(fs * 100) / 100)) : 1,
    bottomPct: Number.isFinite(bp) ? Math.max(0, Math.min(45, Math.round(bp))) : 0,
  };
}

export function loadSubtitleStylePrefs(): SubtitleStylePrefs {
  try {
    const raw = localStorage.getItem(SUBTITLE_STYLE_STORAGE_KEY);
    if (!raw) return { ...DEFAULT_SUBTITLE_STYLE_PREFS };
    return clampSubtitleStylePrefs(JSON.parse(raw) as Partial<SubtitleStylePrefs>);
  } catch {
    return { ...DEFAULT_SUBTITLE_STYLE_PREFS };
  }
}

export function saveSubtitleStylePrefs(p: SubtitleStylePrefs): void {
  try {
    const clamped = clampSubtitleStylePrefs(p);
    localStorage.setItem(SUBTITLE_STYLE_STORAGE_KEY, JSON.stringify(clamped));
  } catch {
    // ignore storage errors
  }
}

export function formatOffsetLabel(offsetSec: number): string {
  const rounded = Math.round(offsetSec * 10) / 10;
  if (Math.abs(rounded) < 0.05) return '0.0s';
  return `${rounded > 0 ? '+' : ''}${rounded.toFixed(1)}s`;
}

interface SubtitleStyleAdjustPaneProps {
  offsetSec: number;
  onAdjustOffset: (deltaOrReset: number | 'reset') => void;
  stylePrefs: SubtitleStylePrefs;
  onStyleChange: (next: SubtitleStylePrefs) => void;
}

export const SubtitleStyleAdjustPane: React.FC<SubtitleStyleAdjustPaneProps> = ({
  offsetSec,
  onAdjustOffset,
  stylePrefs,
  onStyleChange,
}) => {
  const isOffsetZero = Math.abs(offsetSec) < 0.05;
  const isStyleDefault =
    Math.abs(stylePrefs.fontScale - DEFAULT_SUBTITLE_STYLE_PREFS.fontScale) < 0.01 &&
    Math.abs(stylePrefs.bottomPct - DEFAULT_SUBTITLE_STYLE_PREFS.bottomPct) < 0.5;
  const allDefault = isOffsetZero && isStyleDefault;

  const stepBtnCls =
    'px-2 py-1.5 min-h-[28px] rounded-lg bg-white/10 hover:bg-white/20 active:scale-95 text-[11px] font-mono text-white/90 cursor-pointer transition-colors shrink-0';

  return (
    <div className="p-3 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-4">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[11px] font-medium text-white/60">字幕时间与外观</span>
        <button
          type="button"
          disabled={allDefault}
          onClick={() => {
            if (!isOffsetZero) onAdjustOffset('reset');
            if (!isStyleDefault) onStyleChange({ ...DEFAULT_SUBTITLE_STYLE_PREFS });
          }}
          className={`px-2 py-1 rounded-lg text-[10.5px] inline-flex items-center gap-1 transition-colors ${
            allDefault
              ? 'bg-white/5 text-white/25 cursor-not-allowed'
              : 'bg-white/10 hover:bg-white/20 text-white/85 cursor-pointer'
          }`}
        >
          <RotateCcw className="w-3 h-3" />
          重置全部
        </button>
      </div>

      {/* 时间轴偏移 */}
      <div className="p-2.5 rounded-xl bg-white/[0.05] border border-white/10 space-y-2">
        <div className="flex items-center justify-between text-[11.5px]">
          <span className="text-white/80 font-medium">时间轴偏移</span>
          <span
            className={`px-1.5 py-0.5 rounded-md text-[10.5px] font-mono font-semibold tabular-nums ${
              isOffsetZero ? 'bg-white/10 text-white/65' : 'bg-[#0A84FF]/25 text-[#60A5FA]'
            }`}
          >
            {formatOffsetLabel(offsetSec)}
          </span>
        </div>
        <div className="flex items-center justify-between gap-1 flex-wrap">
          <button type="button" onClick={() => onAdjustOffset(-2)} className={stepBtnCls} title="提前 2 秒">
            -2s
          </button>
          <button type="button" onClick={() => onAdjustOffset(-0.5)} className={stepBtnCls} title="提前 0.5 秒">
            -0.5s
          </button>
          <span className="px-1.5 py-1 text-[11px] font-mono text-white/75 tabular-nums">
            {formatOffsetLabel(offsetSec)}
          </span>
          <button type="button" onClick={() => onAdjustOffset(0.5)} className={stepBtnCls} title="延后 0.5 秒">
            +0.5s
          </button>
          <button type="button" onClick={() => onAdjustOffset(2)} className={stepBtnCls} title="延后 2 秒">
            +2s
          </button>
          <button
            type="button"
            disabled={isOffsetZero}
            onClick={() => onAdjustOffset('reset')}
            title="时间轴归零"
            className={`px-2 py-1.5 min-h-[28px] rounded-lg text-[11px] inline-flex items-center gap-0.5 transition-colors shrink-0 ${
              isOffsetZero
                ? 'bg-white/5 text-white/25 cursor-not-allowed'
                : 'bg-white/10 hover:bg-white/20 text-white/85 cursor-pointer'
            }`}
          >
            归零
          </button>
        </div>
      </div>

      {/* 位置滑块 */}
      <div className="p-2.5 rounded-xl bg-white/[0.05] border border-white/10 space-y-2">
        <div className="flex items-center justify-between text-[11.5px]">
          <span className="text-white/80 font-medium">字幕位置</span>
          <span className="font-mono text-[11px] text-[#60A5FA] tabular-nums">
            {stylePrefs.bottomPct === 0 ? '默认底部' : `上移 ${stylePrefs.bottomPct}%`}
          </span>
        </div>
        <input
          type="range"
          min={0}
          max={45}
          step={1}
          value={stylePrefs.bottomPct}
          onChange={(e) =>
            onStyleChange({
              ...stylePrefs,
              bottomPct: Number(e.target.value),
            })
          }
          className="w-full accent-[#0A84FF] cursor-pointer"
        />
        <div className="flex items-center justify-between text-[10px] text-white/45">
          <span>底部</span>
          <span>顶部</span>
        </div>
      </div>

      {/* 字号滑块 */}
      <div className="p-2.5 rounded-xl bg-white/[0.05] border border-white/10 space-y-2">
        <div className="flex items-center justify-between text-[11.5px]">
          <span className="text-white/80 font-medium">字幕字号</span>
          <span className="font-mono text-[11px] text-[#60A5FA] tabular-nums">
            {Math.round(stylePrefs.fontScale * 100)}%
          </span>
        </div>
        <input
          type="range"
          min={0.7}
          max={1.5}
          step={0.05}
          value={stylePrefs.fontScale}
          onChange={(e) =>
            onStyleChange({
              ...stylePrefs,
              fontScale: Number(e.target.value),
            })
          }
          className="w-full accent-[#0A84FF] cursor-pointer"
        />
        <div className="flex items-center justify-between text-[10px] text-white/45">
          <span>最小</span>
          <span>标准</span>
          <span>最大</span>
        </div>
      </div>
    </div>
  );
};

interface SubtitleOffsetBarProps {
  offsetSec: number;
  onAdjust: (deltaOrReset: number | 'reset') => void;
  compact?: boolean;
}

export const SubtitleOffsetBar: React.FC<SubtitleOffsetBarProps> = ({
  offsetSec,
  onAdjust,
  compact = false,
}) => {
  const isZero = Math.abs(offsetSec) < 0.05;
  const btnCls = compact
    ? 'px-1.5 py-1 min-h-[26px] rounded-md bg-white/10 hover:bg-white/20 active:scale-95 text-[10px] font-mono text-white/90 cursor-pointer transition-colors shrink-0'
    : 'px-2 py-1 min-h-[26px] rounded-lg bg-white/10 hover:bg-white/20 active:scale-95 text-[11px] font-mono text-white/90 cursor-pointer transition-colors shrink-0';

  return (
    <div className="px-3 py-2 border-b border-white/10 bg-white/[0.04] shrink-0 space-y-1.5">
      <div className="flex items-center justify-between gap-1.5 flex-wrap">
        <span className="text-[10.5px] text-white/55 font-medium shrink-0">时间轴</span>
        <div className="flex items-center gap-1 flex-wrap">
          <button type="button" onClick={() => onAdjust(-2)} className={btnCls} title="提前 2 秒">
            -2s
          </button>
          <button type="button" onClick={() => onAdjust(-0.5)} className={btnCls} title="提前 0.5 秒">
            -0.5s
          </button>
          <span
            className={`px-1.5 py-0.5 rounded-md text-[10.5px] font-mono font-semibold tabular-nums shrink-0 ${
              isZero ? 'bg-white/10 text-white/65' : 'bg-[#0A84FF]/25 text-[#60A5FA]'
            }`}
          >
            {formatOffsetLabel(offsetSec)}
          </span>
          <button type="button" onClick={() => onAdjust(0.5)} className={btnCls} title="延后 0.5 秒">
            +0.5s
          </button>
          <button type="button" onClick={() => onAdjust(2)} className={btnCls} title="延后 2 秒">
            +2s
          </button>
          <button
            type="button"
            disabled={isZero}
            onClick={() => onAdjust('reset')}
            title="时间轴归零"
            className={`px-1.5 py-1 min-h-[26px] rounded-md text-[10.5px] inline-flex items-center gap-0.5 transition-colors shrink-0 ${
              isZero
                ? 'bg-white/5 text-white/25 cursor-not-allowed'
                : 'bg-white/10 hover:bg-white/20 text-white/85 cursor-pointer'
            }`}
          >
            <RotateCcw className="w-2.5 h-2.5" />
            归零
          </button>
        </div>
      </div>
    </div>
  );
};

interface CachedSubtitleRecsListProps {
  items: CachedSubtitleRec[];
  loadingId: number | null;
  activeCachedId: number | null;
  isDrawer: boolean;
  page: number;
  onPageChange: (page: number) => void;
  onSelect: (rec: CachedSubtitleRec) => void;
}

export const CachedSubtitleRecsList: React.FC<CachedSubtitleRecsListProps> = ({
  items,
  loadingId,
  activeCachedId,
  isDrawer,
  page,
  onPageChange,
  onSelect,
}) => {
  if (items.length === 0) return null;

  const pageSize = 4;
  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(page, totalPages - 1);
  const visibleItems = isDrawer
    ? items.slice(safePage * pageSize, (safePage + 1) * pageSize)
    : items;

  return (
    <div className="space-y-1.5 pb-1.5 mb-1.5 border-b border-white/10">
      <div className="px-1 flex items-center justify-between text-[10.5px] text-[#38BDF8] font-medium">
        <span className="inline-flex items-center gap-1">
          <Sparkles className="w-3 h-3" />
          本地已匹配推荐 ({items.length})
        </span>
      </div>
      {visibleItems.map((rec) => {
        const active = activeCachedId === rec.id;
        const busy = loadingId === rec.id;
        const hasOffset = Math.abs(rec.offset_sec) >= 0.05;
        return (
          <button
            key={rec.id}
            type="button"
            disabled={busy}
            onClick={() => onSelect(rec)}
            className={`w-full px-2.5 py-2 rounded-xl text-left text-[11.5px] space-y-1 cursor-pointer transition-colors ${
              active ? 'bg-[#0A84FF] text-white' : 'bg-[#38BDF8]/10 hover:bg-[#38BDF8]/20 text-white/90'
            }`}
          >
            <div className="flex items-center justify-between gap-1.5">
              <div className="flex items-center gap-1 flex-wrap min-w-0">
                {rec.language && (
                  <span className="px-1.5 py-0.5 rounded bg-white/15 text-[9.5px] font-medium shrink-0">
                    {rec.language}
                  </span>
                )}
                {rec.release_tag && (
                  <span className="px-1.5 py-0.5 rounded bg-white/15 text-[9.5px] font-mono shrink-0">
                    {rec.release_tag}
                  </span>
                )}
                {rec.version_match && (
                  <span className="px-1.5 py-0.5 rounded bg-emerald-500/25 text-emerald-200 text-[9.5px] font-medium shrink-0">
                    同源
                  </span>
                )}
                {hasOffset && (
                  <span className="px-1.5 py-0.5 rounded bg-amber-500/25 text-amber-200 text-[9.5px] font-mono shrink-0">
                    偏移 {formatOffsetLabel(rec.offset_sec)}
                  </span>
                )}
              </div>
              <span className="text-[10px] shrink-0 text-white/75">
                {busy ? <Loader2 className="w-3 h-3 animate-spin" /> : active ? <Check className="w-3.5 h-3.5" /> : '秒载'}
              </span>
            </div>
            <div className="truncate font-medium">{rec.subtitle_name}</div>
          </button>
        );
      })}
      {isDrawer && totalPages > 1 && (
        <div className="flex items-center justify-between gap-2 pt-1 text-[10.5px] text-white/70">
          <button
            type="button"
            disabled={safePage <= 0}
            onClick={() => onPageChange(Math.max(0, safePage - 1))}
            className={`px-2 py-1 rounded-lg bg-white/10 inline-flex items-center gap-0.5 ${
              safePage <= 0 ? 'opacity-35 cursor-not-allowed' : 'hover:bg-white/20 cursor-pointer'
            }`}
          >
            <ChevronLeft className="w-3 h-3" /> 上页
          </button>
          <span className="tabular-nums">
            {safePage + 1} / {totalPages}
          </span>
          <button
            type="button"
            disabled={safePage >= totalPages - 1}
            onClick={() => onPageChange(Math.min(totalPages - 1, safePage + 1))}
            className={`px-2 py-1 rounded-lg bg-white/10 inline-flex items-center gap-0.5 ${
              safePage >= totalPages - 1 ? 'opacity-35 cursor-not-allowed' : 'hover:bg-white/20 cursor-pointer'
            }`}
          >
            下页 <ChevronRight className="w-3 h-3" />
          </button>
        </div>
      )}
    </div>
  );
};

interface OnlineSubtitleSearchPaneProps {
  query: string;
  onQueryChange: (q: string) => void;
  titleHint: string;
  fileNameHint: string;
  searching: boolean;
  searchedOnce: boolean;
  errorMsg: string;
  items: OnlineSubtitleCandidate[];
  adoptingUrl: string | null;
  activeSubLabel?: string;
  isDrawer: boolean;
  page: number;
  onPageChange: (page: number) => void;
  onSearch: (kw: string) => void;
  onAdopt: (cand: OnlineSubtitleCandidate) => void;
}

export const OnlineSubtitleSearchPane: React.FC<OnlineSubtitleSearchPaneProps> = ({
  query,
  onQueryChange,
  titleHint,
  fileNameHint,
  searching,
  searchedOnce,
  errorMsg,
  items,
  adoptingUrl,
  activeSubLabel,
  isDrawer,
  page,
  onPageChange,
  onSearch,
  onAdopt,
}) => {
  const drawerPageSize = 5;
  const totalPages = Math.max(1, Math.ceil(items.length / drawerPageSize));
  const safePage = Math.min(page, totalPages - 1);
  const displayItems = isDrawer
    ? items.slice(safePage * drawerPageSize, (safePage + 1) * drawerPageSize)
    : items;

  const titleSearchTerm = cleanSubtitleSearchTerm(titleHint) || (titleHint || '').trim();
  const fileSearchTerm = cleanSubtitleSearchTerm(fileNameHint) || (fileNameHint || '').trim();

  return (
    <div className={`flex flex-col flex-1 min-h-0 ${isDrawer ? 'overflow-hidden' : ''}`}>
      {/* Search Form + Quick Switch Chips */}
      <div className="px-2.5 pt-2 pb-2 border-b border-white/10 space-y-1.5 shrink-0">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            onSearch(query);
          }}
          className="flex items-center gap-1.5"
        >
          <input
            type="text"
            value={query}
            onChange={(e) => onQueryChange(e.target.value)}
            placeholder="输入片名或英文压制名..."
            className="flex-1 min-w-0 px-2.5 py-1.5 rounded-lg bg-white/10 border border-white/10 text-[11.5px] text-white placeholder:text-white/35 outline-none focus:border-[#0A84FF]"
          />
          <button
            type="submit"
            disabled={searching || !query.trim()}
            className="px-2.5 py-1.5 rounded-lg bg-[#0A84FF] hover:bg-[#0071E3] disabled:opacity-50 text-white text-[11px] font-medium inline-flex items-center gap-1 shrink-0 cursor-pointer"
          >
            {searching ? <Loader2 className="w-3 h-3 animate-spin" /> : <Search className="w-3 h-3" />}
            搜索
          </button>
        </form>
        <div className="flex items-center gap-1.5 flex-wrap">
          {titleSearchTerm && (
            <button
              type="button"
              onClick={() => {
                onQueryChange(titleSearchTerm);
                onSearch(titleSearchTerm);
              }}
              className="px-2 py-0.5 rounded-md bg-white/10 hover:bg-white/20 text-[10px] text-white/80 cursor-pointer transition-colors"
            >
              按片名搜
            </button>
          )}
          {fileSearchTerm && fileSearchTerm !== titleSearchTerm && (
            <button
              type="button"
              onClick={() => {
                onQueryChange(fileSearchTerm);
                onSearch(fileSearchTerm);
              }}
              className="px-2 py-0.5 rounded-md bg-white/10 hover:bg-white/20 text-[10px] text-white/80 cursor-pointer transition-colors"
            >
              按文件名搜
            </button>
          )}
        </div>
      </div>

      {/* Results Area: Tap-Paginated (No Scroll) in Landscape Drawer vs Smooth Scroll on PC */}
      <div
        className={
          isDrawer
            ? 'p-2 flex-1 min-h-0 overflow-hidden flex flex-col justify-between gap-1.5'
            : 'p-2 flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y space-y-1.5'
        }
      >
        {searching ? (
          <div className="py-8 flex flex-col items-center justify-center gap-2 text-[11.5px] text-white/60">
            <Loader2 className="w-5 h-5 animate-spin text-[#38BDF8]" />
            <span>正在全网搜索匹配字幕...</span>
          </div>
        ) : errorMsg ? (
          <div className="px-3 py-4 text-[11.5px] text-rose-300 leading-relaxed">{errorMsg}</div>
        ) : items.length === 0 ? (
          <div className="px-3 py-6 text-center text-[11.5px] text-white/45 leading-relaxed">
            {searchedOnce
              ? '未找到匹配的在线字幕，可尝试切换「按片名搜」或缩短关键词重试'
              : '输入片名或点击「按片名搜」开始搜索在线字幕'}
          </div>
        ) : (
          <>
            <div className={isDrawer ? 'space-y-1 flex-1 min-h-0 overflow-hidden' : 'space-y-1.5'}>
              {displayItems.map((cand, idx) => {
                const adopting = adoptingUrl === cand.url;
                const isCurrent = Boolean(activeSubLabel && activeSubLabel === cand.name);
                return (
                  <button
                    key={`${cand.url}-${idx}`}
                    type="button"
                    disabled={adoptingUrl !== null}
                    onClick={() => onAdopt(cand)}
                    className={`w-full px-2.5 ${
                      isDrawer ? 'py-1.5' : 'py-2'
                    } rounded-xl text-left text-[11.5px] space-y-1 cursor-pointer transition-colors ${
                      isCurrent
                        ? 'bg-[#0A84FF] text-white'
                        : 'bg-white/[0.06] hover:bg-white/14 text-white/90'
                    }`}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="flex items-center gap-1 flex-wrap min-w-0">
                        {cand.language && (
                          <span className="px-1.5 py-0.5 rounded bg-white/15 text-[9.5px] font-medium shrink-0">
                            {cand.language}
                          </span>
                        )}
                        {cand.ext && (
                          <span className="px-1.5 py-0.5 rounded bg-white/15 text-[9.5px] font-mono uppercase shrink-0">
                            {cand.ext}
                          </span>
                        )}
                        {cand.version_match && (
                          <span className="px-1.5 py-0.5 rounded bg-emerald-500/25 text-emerald-200 text-[9.5px] font-medium shrink-0">
                            同源匹配
                          </span>
                        )}
                        {cand.release_tag && (
                          <span className="px-1.5 py-0.5 rounded bg-white/10 text-[9.5px] text-white/70 font-mono shrink-0">
                            {cand.release_tag}
                          </span>
                        )}
                      </div>
                      <span className="text-[10px] shrink-0 text-white/75">
                        {adopting ? (
                          <Loader2 className="w-3 h-3 animate-spin" />
                        ) : isCurrent ? (
                          <Check className="w-3.5 h-3.5" />
                        ) : (
                          cand.provider || '试看'
                        )}
                      </span>
                    </div>
                    <div className="truncate font-medium" title={cand.name}>
                      {cand.name}
                    </div>
                  </button>
                );
              })}
            </div>

            {isDrawer && totalPages > 1 && (
              <div className="pt-1 border-t border-white/10 flex items-center justify-between gap-2 text-[11px] text-white/80 shrink-0">
                <button
                  type="button"
                  disabled={safePage <= 0}
                  onClick={() => onPageChange(Math.max(0, safePage - 1))}
                  className={`px-2.5 py-1 rounded-lg bg-white/10 inline-flex items-center gap-0.5 ${
                    safePage <= 0 ? 'opacity-35 cursor-not-allowed' : 'hover:bg-white/20 cursor-pointer'
                  }`}
                >
                  <ChevronLeft className="w-3.5 h-3.5" /> 上页
                </button>
                <span className="tabular-nums text-[10.5px] text-white/65">
                  {safePage + 1} / {totalPages}
                </span>
                <button
                  type="button"
                  disabled={safePage >= totalPages - 1}
                  onClick={() => onPageChange(Math.min(totalPages - 1, safePage + 1))}
                  className={`px-2.5 py-1 rounded-lg bg-white/10 inline-flex items-center gap-0.5 ${
                    safePage >= totalPages - 1 ? 'opacity-35 cursor-not-allowed' : 'hover:bg-white/20 cursor-pointer'
                  }`}
                >
                  下页 <ChevronRight className="w-3.5 h-3.5" />
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
};

interface SubtitleOverlayProps {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  rawVtt: string;
  offsetSec: number;
  controlsVisible: boolean;
  isMobilePortrait?: boolean;
  isCompactLandscape?: boolean;
  fontScale?: number;
  bottomPct?: number;
}

const SUBTITLE_TEXT_SHADOW =
  '0 1px 2px rgba(0,0,0,0.98), 0 0 6px rgba(0,0,0,0.92), 1px 1px 0 rgba(0,0,0,0.9), -1px -1px 0 rgba(0,0,0,0.9), 1px -1px 0 rgba(0,0,0,0.9), -1px 1px 0 rgba(0,0,0,0.9)';

export const SubtitleOverlay: React.FC<SubtitleOverlayProps> = ({
  videoRef,
  rawVtt,
  offsetSec,
  controlsVisible,
  isMobilePortrait = false,
  isCompactLandscape = false,
  fontScale = 1,
  bottomPct = 0,
}) => {
  const cues = useMemo(() => parseVttCues(rawVtt), [rawVtt]);
  const [activeLines, setActiveLines] = useState<string[]>([]);

  useEffect(() => {
    const video = videoRef.current;
    if (!rawVtt || cues.length === 0 || !video) {
      setActiveLines((prev) => (prev.length === 0 ? prev : []));
      return;
    }

    const syncCues = () => {
      const t = video.currentTime;
      if (!Number.isFinite(t)) return;
      const collected: string[] = [];
      for (let i = 0; i < cues.length; i++) {
        const c = cues[i];
        if (t >= c.start + offsetSec && t <= c.end + offsetSec) {
          for (let j = 0; j < c.lines.length; j++) {
            const line = c.lines[j];
            if (line && !collected.includes(line)) {
              collected.push(line);
            }
          }
        }
      }
      setActiveLines((prev) => {
        if (
          prev.length === collected.length &&
          prev.every((line, idx) => line === collected[idx])
        ) {
          return prev;
        }
        return collected;
      });
    };

    syncCues();
    video.addEventListener('timeupdate', syncCues);
    video.addEventListener('seeked', syncCues);
    video.addEventListener('loadedmetadata', syncCues);
    return () => {
      video.removeEventListener('timeupdate', syncCues);
      video.removeEventListener('seeked', syncCues);
      video.removeEventListener('loadedmetadata', syncCues);
    };
  }, [videoRef, rawVtt, cues, offsetSec]);

  if (!rawVtt || activeLines.length === 0) return null;

  const safeFontScale = Number.isFinite(fontScale) ? Math.max(0.7, Math.min(1.5, fontScale)) : 1;
  const safeBottomPct = Number.isFinite(bottomPct) ? Math.max(0, Math.min(45, bottomPct)) : 0;

  const baseBottomPx = controlsVisible
    ? isMobilePortrait
      ? 48
      : isCompactLandscape
        ? 80
        : 108
    : isMobilePortrait
      ? 10
      : isCompactLandscape
        ? 16
        : 24;

  const bottomStyle =
    safeBottomPct > 0 ? `calc(${baseBottomPx}px + ${safeBottomPct}%)` : `${baseBottomPx}px`;

  const baseFontPx = isMobilePortrait ? 13 : isCompactLandscape ? 16 : 22;
  const primaryFontPx = Math.round(baseFontPx * safeFontScale * 10) / 10;
  const secondaryFontPx = Math.round(primaryFontPx * 0.82 * 10) / 10;

  return (
    <div
      style={{ bottom: bottomStyle }}
      className="pointer-events-none select-none absolute inset-x-3 sm:inset-x-8 z-[15] flex flex-col items-center text-center transition-[bottom] duration-200"
    >
      {activeLines.map((line, idx) => {
        const isSecondaryEnglish =
          idx > 0 && /[a-zA-Z]/.test(line) && !/[\u4e00-\u9fff]/.test(line);
        return (
          <div
            key={`${idx}-${line}`}
            className={`bg-transparent font-semibold max-w-[92%] whitespace-pre-wrap break-words leading-snug ${
              isSecondaryEnglish ? 'text-[#F5C16C]' : 'text-white'
            }`}
            style={{
              fontSize: `${isSecondaryEnglish ? secondaryFontPx : primaryFontPx}px`,
              textShadow: SUBTITLE_TEXT_SHADOW,
            }}
          >
            {line}
          </div>
        );
      })}
    </div>
  );
};
