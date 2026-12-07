import React, { useEffect, useMemo, useState } from 'react';
import {
  Check,
  ChevronRight,
  Film,
  Folder,
  FolderOpen,
  Link2,
  Loader2,
  Play,
  Star,
  Subtitles,
} from 'lucide-react';
import { formatBytes } from '../api';
import { useViewport } from '../hooks/useViewport';
import { pickBestSubtitle } from '../utils/subtitle';
import type { ShareFileItem } from '../types';

export interface ShareFolderContext {
  folderPath?: string;
  siblingVideos: ShareFileItem[];
  siblingSubtitles: ShareFileItem[];
  folderName: string;
  preferredSubtitleName?: string;
  preferredSubtitleFid?: string;
}

interface ShareFileBrowserProps {
  shareUrl: string;
  shareTitle: string;
  files: ShareFileItem[];
  preparingKey?: string | null;
  collectingKey?: string | null;
  mode?: 'browse' | 'bind-source';
  bindingKey?: string | null;
  onPreviewFiles?: (
    fileIds: string[],
    titleHint: string,
    busyKey: string,
    ctx?: ShareFolderContext
  ) => void;
  onCollectFolder?: (fileIds: string[], folderName: string, busyKey: string, subPath?: string) => void;
  onSelectSourceFolder?: (subPath: string, folderName: string) => void;
}

interface FolderNode {
  name: string;
  path: string;
  children: FolderNode[];
  files: ShareFileItem[];
  subtitles: ShareFileItem[];
  allVideos: ShareFileItem[];
  allSubtitles: ShareFileItem[];
  allFids: string[];
  isDolby: boolean;
  totalVideos: number;
  totalSize: number;
}

type ViewMode = 'folder' | 'flat';

const VIEW_MODE_STORAGE_KEY = 'mooncast_share_view_mode';

function naturalCompare(a: string, b: string): number {
  return a.localeCompare(b, 'zh-CN', { numeric: true, sensitivity: 'base' });
}

export function isDolbyVisionName(name: string): boolean {
  const cleaned = (name || '').replace(
    /杜比全景声|杜比音效|杜比数字|杜比声|杜比环绕|杜比视听|dolby[\s._-]*(?:atmos|digital|audio|truehd|surround)/gi,
    ' '
  );
  return (
    /杜比|dolby[\s._-]*vision|\bdv\b/i.test(cleaned) ||
    /(?:^|[^a-z0-9])dovi(?:[^a-z0-9]|$)/i.test(cleaned)
  );
}

export function folderPriorityScore(name: string): number {
  if (isDolbyVisionName(name)) return 10;
  const has4k = /4k|2160p?|uhd/i.test(name);
  const has60 = /60\s*(帧|fps|hz)/i.test(name);
  const hasHigh = /高码|原盘|remux|蓝光|hq/i.test(name);
  const hasHdr = /hdr/i.test(name);
  const has1080 = /1080p?/i.test(name);
  if (has4k && has60 && hasHigh) return 400;
  if (has4k && has60) return 300;
  if (has4k && hasHigh) return 250;
  if (has4k && hasHdr) return 230;
  if (has4k) return 220;
  if (has1080) return 200;
  return 150;
}

function splitParentPath(relPath: string, fileName: string): string {
  const raw = (relPath || '').replace(/^\/+/, '');
  const idx = raw.lastIndexOf('/');
  if (idx <= 0) return '';
  const dir = raw.slice(0, idx);
  return dir === fileName ? '' : dir;
}

function buildFolderTree(allFiles: ShareFileItem[]): {
  root: FolderNode;
  hasFolders: boolean;
  allFolderPaths: string[];
  allFids: string[];
  allSubtitles: ShareFileItem[];
} {
  interface MutableNode {
    name: string;
    path: string;
    childMap: Map<string, MutableNode>;
    files: ShareFileItem[];
    subtitles: ShareFileItem[];
  }

  const rootMut: MutableNode = {
    name: '',
    path: '',
    childMap: new Map(),
    files: [],
    subtitles: [],
  };

  let hasFolders = false;
  const allSubtitles: ShareFileItem[] = [];

  for (const f of allFiles) {
    const isSub = Boolean(f.is_subtitle || /\.(srt|ass|ssa|vtt)$/i.test(f.file_name || ''));
    if (!f.is_video && !isSub) continue;
    if (isSub) allSubtitles.push(f);

    const rawRel = (f.rel_path || f.file_name || '').replace(/^\/+/, '');
    const parts = rawRel.split('/').filter(Boolean);
    if (parts.length <= 1) {
      if (f.is_video) rootMut.files.push(f);
      else rootMut.subtitles.push(f);
      continue;
    }
    hasFolders = true;
    let cur = rootMut;
    let curPath = '';
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      curPath = curPath ? `${curPath}/${seg}` : seg;
      let next = cur.childMap.get(seg);
      if (!next) {
        next = {
          name: seg,
          path: curPath,
          childMap: new Map(),
          files: [],
          subtitles: [],
        };
        cur.childMap.set(seg, next);
      }
      cur = next;
    }
    if (f.is_video) cur.files.push(f);
    else cur.subtitles.push(f);
  }

  const allFolderPaths: string[] = [];

  function finalize(m: MutableNode): FolderNode {
    const rawChildren = Array.from(m.childMap.values()).map(finalize);
    const liftedSubs: ShareFileItem[] = [];
    const children = rawChildren
      .filter((ch) => {
        if (ch.totalVideos > 0) return true;
        // 将纯字幕子目录（如 Sub / Subs / 字幕）里的外挂字幕提升至父目录，避免被过滤丢失
        liftedSubs.push(...ch.allSubtitles);
        return false;
      })
      .sort((a, b) => {
        const scoreDiff = folderPriorityScore(b.name) - folderPriorityScore(a.name);
        if (scoreDiff !== 0) return scoreDiff;
        const avgA = a.totalVideos > 0 ? a.totalSize / a.totalVideos : 0;
        const avgB = b.totalVideos > 0 ? b.totalSize / b.totalVideos : 0;
        const avgDiff = avgB - avgA;
        if (avgDiff !== 0) return avgDiff;
        return naturalCompare(a.name, b.name);
      });
    const sortedFiles = [...m.files].sort((a, b) =>
      naturalCompare(a.file_name || a.rel_path, b.file_name || b.rel_path)
    );
    const sortedSubs = [...m.subtitles, ...liftedSubs].sort((a, b) =>
      naturalCompare(a.file_name || a.rel_path, b.file_name || b.rel_path)
    );

    let totalVideos = sortedFiles.length;
    let totalSize = sortedFiles.reduce((acc, item) => acc + (item.size || 0), 0);
    const allVideos: ShareFileItem[] = [];
    const allNodeSubtitles: ShareFileItem[] = [];
    for (const child of children) {
      totalVideos += child.totalVideos;
      totalSize += child.totalSize;
      allVideos.push(...child.allVideos);
      allNodeSubtitles.push(...child.allSubtitles);
    }
    allVideos.push(...sortedFiles);
    allNodeSubtitles.push(...sortedSubs);

    const allNodeFids = [
      ...allVideos.map((v) => v.fid),
      ...allNodeSubtitles.map((s) => s.fid),
    ];

    if (m.path !== '' && totalVideos > 0) {
      allFolderPaths.push(m.path);
    }

    return {
      name: m.name,
      path: m.path,
      children,
      files: sortedFiles,
      subtitles: sortedSubs,
      allVideos,
      allSubtitles: allNodeSubtitles,
      allFids: allNodeFids,
      isDolby: isDolbyVisionName(m.name),
      totalVideos,
      totalSize,
    };
  }

  const root = finalize(rootMut);
  const allFids = root.allVideos.map((f) => f.fid);

  return { root, hasFolders, allFolderPaths, allFids, allSubtitles };
}

function computeInitialExpanded(root: FolderNode, allFolderPaths: string[]): Set<string> {
  const expanded = new Set<string>();
  if (allFolderPaths.length === 0) return expanded;

  if (allFolderPaths.length === 1) {
    expanded.add(allFolderPaths[0]);
    return expanded;
  }

  let cur: FolderNode | null = root;
  while (cur && cur.children.length === 1 && cur.files.length === 0) {
    const onlyChild: FolderNode = cur.children[0];
    expanded.add(onlyChild.path);
    cur = onlyChild;
  }

  return expanded;
}

export const ShareFileBrowser = React.memo<ShareFileBrowserProps>(({
  shareUrl,
  shareTitle,
  files,
  preparingKey = null,
  collectingKey = null,
  mode = 'browse',
  bindingKey = null,
  onPreviewFiles,
  onCollectFolder,
  onSelectSourceFolder,
}) => {
  const { width } = useViewport();
  const isCompact = width < 640;

  const videoFiles = useMemo(() => files.filter((f) => f.is_video), [files]);

  const { root, hasFolders, allFolderPaths, allFids, allSubtitles } = useMemo(
    () => buildFolderTree(files),
    [files]
  );

  const flatSortedFiles = useMemo(
    () =>
      [...videoFiles].sort((a, b) =>
        naturalCompare(a.rel_path || a.file_name, b.rel_path || b.file_name)
      ),
    [videoFiles]
  );

  const flatSortedSubtitles = useMemo(
    () =>
      [...allSubtitles].sort((a, b) =>
        naturalCompare(a.rel_path || a.file_name, b.rel_path || b.file_name)
      ),
    [allSubtitles]
  );

  const [viewMode] = useState<ViewMode>(() => {
    try {
      const saved = localStorage.getItem(VIEW_MODE_STORAGE_KEY);
      if (saved === 'flat' || saved === 'folder') return saved;
    } catch {
      // ignore
    }
    return 'folder';
  });

  const effectiveMode: ViewMode = hasFolders ? viewMode : 'flat';

  const [expandedPaths, setExpandedPaths] = useState<Set<string>>(() =>
    computeInitialExpanded(root, allFolderPaths)
  );

  useEffect(() => {
    setExpandedPaths(computeInitialExpanded(root, allFolderPaths));
  }, [shareUrl, root, allFolderPaths]);

  const toggleFolder = (path: string) => {
    setExpandedPaths((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const allExpanded =
    allFolderPaths.length > 0 && allFolderPaths.every((p) => expandedPaths.has(p));

  const toggleExpandAll = () => {
    if (allExpanded) setExpandedPaths(new Set());
    else setExpandedPaths(new Set(allFolderPaths));
  };

  if (videoFiles.length === 0) {
    return (
      <div className="text-[12px] text-[var(--text-tertiary)] py-2">
        未检测到可识别的视频文件（共 {files.length} 项）
      </div>
    );
  }

  const allBusyKey = `${shareUrl}#all`;
  const allBusy = preparingKey === allBusyKey;
  const anyBinding = bindingKey !== null && bindingKey !== undefined;
  const isRootBinding = bindingKey === '__root__' || bindingKey === '';

  const renderVideoRow = (
    f: ShareFileItem,
    depth: number,
    showDirSubtext: boolean,
    siblingVideos: ShareFileItem[],
    siblingSubtitles: ShareFileItem[],
    folderName: string
  ) => {
    const epKey = `${shareUrl}#ep:${f.fid}`;
    const epBusy = preparingKey === epKey;
    const parentDir = showDirSubtext ? splitParentPath(f.rel_path, f.file_name) : '';
    const indentPx = depth > 0 ? (isCompact ? Math.min(depth, 2) * 10 : depth * 14) : 0;
    const canPreview = Boolean(onPreviewFiles);

    return (
      <div
        key={f.fid}
        style={indentPx > 0 ? { marginLeft: indentPx } : undefined}
        onClick={() => {
          if (!canPreview || preparingKey) return;
          onPreviewFiles?.([f.fid], f.file_name, epKey, {
            siblingVideos,
            siblingSubtitles,
            folderName,
          });
        }}
        className={`flex items-center justify-between gap-2.5 sm:gap-3 px-2.5 sm:px-3 py-2 rounded-xl transition-all duration-150 group ${
          canPreview
            ? 'hover:bg-white/75 dark:hover:bg-white/10 hover:translate-x-0.5 cursor-pointer'
            : 'bg-white/35 dark:bg-white/[0.02]'
        } ${depth > 0 && isCompact ? 'border-l-2 border-[#2563EB]/25' : ''}`}
      >
        <div className="flex items-center gap-2 min-w-0 flex-1">
          <Film className="w-3.5 h-3.5 text-[var(--text-tertiary)] group-hover:text-[#2563EB] shrink-0 transition-colors" />
          <div className="min-w-0 flex-1">
            <div className="text-[12.5px] sm:text-[13px] truncate text-[var(--text-primary)]">
              {f.file_name}
            </div>
            {parentDir && (
              <div className="text-[11px] truncate text-[var(--text-tertiary)]">{parentDir}</div>
            )}
          </div>
        </div>
        <div className="flex items-center gap-2.5 shrink-0">
          <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums">
            {formatBytes(f.size)}
          </span>
          {canPreview &&
            (epBusy ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2563EB]" />
            ) : (
              <Play className="w-3.5 h-3.5 text-[var(--text-tertiary)] group-hover:text-[#2563EB] transition-colors" />
            ))}
        </div>
      </div>
    );
  };

  const renderSubtitleRow = (
    sub: ShareFileItem,
    depth: number,
    showDirSubtext: boolean,
    parentVideos: ShareFileItem[],
    siblingSubtitles: ShareFileItem[],
    folderName: string,
    folderPath?: string
  ) => {
    const subBusyKey = `${shareUrl}#sub:${sub.fid}`;
    const subBusy = preparingKey === subBusyKey;
    const parentDir = showDirSubtext ? splitParentPath(sub.rel_path, sub.file_name) : '';
    const indentPx = depth > 0 ? (isCompact ? Math.min(depth, 2) * 10 : depth * 14) : 0;
    const canLinkPlay = mode === 'browse' && parentVideos.length > 0 && Boolean(onPreviewFiles);

    const handleSubtitleClick = () => {
      if (!canLinkPlay || preparingKey) return;
      const matched = pickBestSubtitle(
        parentVideos.map((v) => ({ id: v.fid, label: v.file_name, fid: v.fid })),
        sub.file_name,
        { isSingleMovie: false }
      );
      const targetVideo =
        (matched && parentVideos.find((v) => v.fid === matched.id)) || parentVideos[0];
      if (!targetVideo) return;
      onPreviewFiles?.([targetVideo.fid], targetVideo.file_name, subBusyKey, {
        siblingVideos: parentVideos,
        siblingSubtitles,
        folderName,
        folderPath,
        preferredSubtitleName: sub.file_name,
        preferredSubtitleFid: sub.fid,
      });
    };

    return (
      <div
        key={`sub-${sub.fid}`}
        style={indentPx > 0 ? { marginLeft: indentPx } : undefined}
        onClick={handleSubtitleClick}
        title={sub.file_name}
        className={`rounded-xl border border-emerald-500/20 bg-emerald-500/[0.06] transition-colors group ${
          canLinkPlay ? 'hover:bg-emerald-500/[0.12] cursor-pointer' : ''
        } ${depth > 0 && isCompact ? 'border-l-2 border-l-emerald-500/40' : ''}`}
      >
        {isCompact ? (
          /* Mobile adaptive wrapped layout (< 640px) */
          <div className="flex flex-col gap-1.5 px-2.5 py-2">
            <div className="flex items-start gap-2 min-w-0">
              <Subtitles className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0 mt-0.5" />
              <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[10px] font-medium shrink-0">
                字幕
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-[12.5px] leading-snug line-clamp-2 break-all text-[var(--text-primary)]">
                  {sub.file_name}
                </div>
                {parentDir && (
                  <div className="text-[10.5px] truncate text-[var(--text-tertiary)] mt-0.5">
                    {parentDir}
                  </div>
                )}
              </div>
            </div>
            <div className="flex items-center justify-between gap-2 pl-5">
              <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums">
                {formatBytes(sub.size)}
              </span>
              {canLinkPlay &&
                (subBusy ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <span className="px-2 py-0.5 rounded-md bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[10.5px] font-medium">
                    关联播放
                  </span>
                ))}
            </div>
          </div>
        ) : (
          /* PC Desktop compact single-row */
          <div className="flex items-center justify-between gap-3 px-3 py-1.5">
            <div className="flex items-center gap-2 min-w-0 flex-1">
              <Subtitles className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
              <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[10px] font-medium shrink-0">
                字幕
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-[12.5px] truncate text-[var(--text-primary)]">{sub.file_name}</div>
                {parentDir && (
                  <div className="text-[10.5px] truncate text-[var(--text-tertiary)]">{parentDir}</div>
                )}
              </div>
            </div>
            <div className="flex items-center gap-2.5 shrink-0">
              <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums">
                {formatBytes(sub.size)}
              </span>
              {canLinkPlay &&
                (subBusy ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <span className="px-2 py-0.5 rounded-md bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 text-[10.5px] font-medium opacity-80 group-hover:opacity-100 transition-opacity">
                    关联播放
                  </span>
                ))}
            </div>
          </div>
        )}
      </div>
    );
  };

  const renderFolderNode = (node: FolderNode, depth: number): React.ReactNode => {
    const isOpen = expandedPaths.has(node.path);
    const dirKey = `${shareUrl}#dir:${node.path}`;
    const collectKey = `${shareUrl}#collect:${node.path}`;
    const dirBusy = preparingKey === dirKey;
    const collectBusy = collectingKey === collectKey;
    const isBindingThis = bindingKey === node.path || bindingKey === `${shareUrl}#bind:${node.path}`;
    const dirVideos = node.allVideos;
    const dirSubs = node.allSubtitles;
    const dirAllFids = node.allFids;
    const isDolby = node.isDolby;
    const indentPx = depth > 0 ? (isCompact ? Math.min(depth, 2) * 10 : depth * 14) : 0;

    return (
      <div key={node.path} className="space-y-1">
        {isCompact ? (
          /* Mobile 2-Row Card Layout (< 640px) */
          <div
            style={indentPx > 0 ? { marginLeft: indentPx } : undefined}
            onClick={() => toggleFolder(node.path)}
            className={`flex flex-col gap-2 px-3 py-2.5 rounded-xl bg-white/60 dark:bg-white/[0.06] border border-[var(--border-hairline)] transition-colors cursor-pointer ${
              depth > 0 ? 'border-l-2 border-l-[#2563EB]/25' : ''
            }`}
          >
            {/* Row 1: full folder name + chevron + Dolby badge */}
            <div className="flex items-start gap-2 min-w-0 w-full">
              <span
                className={`text-[var(--text-tertiary)] shrink-0 flex items-center mt-0.5 transition-transform duration-150 ${
                  isOpen ? 'rotate-90' : ''
                }`}
              >
                <ChevronRight className="w-3.5 h-3.5" />
              </span>
              {isOpen ? (
                <FolderOpen className="w-4 h-4 text-[#2563EB] shrink-0 mt-0.5" />
              ) : (
                <Folder className="w-4 h-4 text-[#2563EB] shrink-0 mt-0.5" />
              )}
              <div className="min-w-0 flex-1 flex flex-wrap items-center gap-1.5">
                <span className="text-[13px] font-medium leading-snug line-clamp-2 break-all text-[var(--text-primary)]">
                  {node.name}
                </span>
                {isDolby && (
                  <span className="px-1.5 py-0.5 rounded bg-slate-500/12 text-slate-500 dark:text-slate-400 text-[10px] font-medium shrink-0">
                    杜比·易偏色
                  </span>
                )}
              </div>
            </div>

            {/* Row 2: metadata left + touch-friendly buttons right */}
            <div className="flex items-center justify-between gap-2 pl-5">
              <div className="text-[11px] text-[var(--text-tertiary)] tabular-nums truncate">
                {node.totalVideos} 集 · {formatBytes(node.totalSize)}
                {dirSubs.length > 0 ? ' · 含字幕' : ''}
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                {mode === 'bind-source' ? (
                  <button
                    type="button"
                    disabled={anyBinding || dirVideos.length === 0}
                    onClick={(e) => {
                      e.stopPropagation();
                      onSelectSourceFolder?.(node.path, node.name);
                    }}
                    className="px-2.5 py-1.5 rounded-lg text-[11px] font-medium whitespace-nowrap shrink-0 bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white shadow-sm disabled:opacity-45 inline-flex items-center gap-1 cursor-pointer"
                  >
                    {isBindingThis ? (
                      <Loader2 className="w-3 h-3 animate-spin" />
                    ) : (
                      <Check className="w-3 h-3" />
                    )}
                    <span>绑定此目录并补集</span>
                  </button>
                ) : (
                  <>
                    {onCollectFolder && (
                      <button
                        type="button"
                        disabled={!!collectingKey || !!preparingKey || dirAllFids.length === 0}
                        onClick={(e) => {
                          e.stopPropagation();
                          onCollectFolder(dirAllFids, shareTitle || node.name, collectKey, node.path);
                        }}
                        className="px-2.5 py-1.5 rounded-lg text-[11px] font-medium whitespace-nowrap shrink-0 bg-amber-500/14 text-amber-700 dark:text-amber-300 disabled:opacity-45 inline-flex items-center gap-1 cursor-pointer"
                      >
                        {collectBusy ? (
                          <Loader2 className="w-3 h-3 animate-spin" />
                        ) : (
                          <Star className="w-3 h-3 fill-current" />
                        )}
                        <span>收藏</span>
                      </button>
                    )}

                    {onPreviewFiles && (
                      <button
                        type="button"
                        disabled={!!preparingKey || dirVideos.length === 0}
                        onClick={(e) => {
                          e.stopPropagation();
                          onPreviewFiles([dirVideos[0].fid], node.name, dirKey, {
                            siblingVideos: dirVideos,
                            siblingSubtitles: dirSubs,
                            folderName: node.name,
                            folderPath: node.path,
                          });
                        }}
                        className="px-2.5 py-1.5 rounded-lg text-[11px] font-medium whitespace-nowrap shrink-0 bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] disabled:opacity-45 inline-flex items-center gap-1 cursor-pointer"
                      >
                        {dirBusy ? (
                          <Loader2 className="w-3 h-3 animate-spin" />
                        ) : (
                          <Play className="w-3 h-3 fill-current" />
                        )}
                        <span>预览</span>
                      </button>
                    )}
                  </>
                )}
              </div>
            </div>
          </div>
        ) : (
          /* PC Desktop Layout (>= 640px) */
          <div
            style={depth > 0 ? { marginLeft: depth * 14 } : undefined}
            onClick={() => toggleFolder(node.path)}
            className="flex items-center justify-between gap-2 px-2.5 py-2 rounded-xl bg-white/55 dark:bg-white/[0.05] hover:bg-white/85 dark:hover:bg-white/[0.09] border border-[var(--border-hairline)] transition-colors cursor-pointer group"
          >
            <div className="flex items-center gap-2 min-w-0">
              <span
                className={`text-[var(--text-tertiary)] shrink-0 flex items-center transition-transform duration-150 ${
                  isOpen ? 'rotate-90' : ''
                }`}
              >
                <ChevronRight className="w-3.5 h-3.5" />
              </span>
              {isOpen ? (
                <FolderOpen className="w-4 h-4 text-[#2563EB] shrink-0" />
              ) : (
                <Folder className="w-4 h-4 text-[#2563EB] shrink-0" />
              )}
              <span className="text-[13px] font-medium truncate text-[var(--text-primary)]">
                {node.name}
              </span>
              {isDolby && (
                <span className="px-1.5 py-0.5 rounded bg-slate-500/12 text-slate-500 dark:text-slate-400 text-[10px] font-medium shrink-0">
                  杜比·易偏色
                </span>
              )}
              {dirSubs.length > 0 && (
                <span className="hidden md:inline px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 text-[10px] shrink-0">
                  含 {dirSubs.length} 字幕
                </span>
              )}
            </div>

            <div className="flex items-center gap-1.5 shrink-0">
              <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums mr-1">
                {node.totalVideos} 集 · {formatBytes(node.totalSize)}
                {node.totalVideos > 1 && node.totalSize > 0
                  ? ` (均 ${formatBytes(node.totalSize / node.totalVideos)})`
                  : ''}
              </span>

              {mode === 'bind-source' ? (
                <button
                  type="button"
                  disabled={anyBinding || dirVideos.length === 0}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectSourceFolder?.(node.path, node.name);
                  }}
                  className="px-2.5 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap shrink-0 bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white shadow-sm hover:brightness-105 disabled:opacity-45 inline-flex items-center gap-1 transition-all cursor-pointer"
                >
                  {isBindingThis ? (
                    <Loader2 className="w-3 h-3 animate-spin" />
                  ) : (
                    <Check className="w-3 h-3" />
                  )}
                  <span>绑定此目录</span>
                </button>
              ) : (
                <>
                  {onCollectFolder && (
                    <button
                      type="button"
                      disabled={!!collectingKey || !!preparingKey || dirAllFids.length === 0}
                      onClick={(e) => {
                        e.stopPropagation();
                        onCollectFolder(dirAllFids, shareTitle || node.name, collectKey, node.path);
                      }}
                      className="px-2.5 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap shrink-0 bg-amber-500/14 text-amber-700 dark:text-amber-300 hover:bg-amber-500/22 disabled:opacity-45 inline-flex items-center gap-1 transition-colors cursor-pointer"
                    >
                      {collectBusy ? (
                        <Loader2 className="w-3 h-3 animate-spin" />
                      ) : (
                        <Star className="w-3 h-3 fill-current" />
                      )}
                      <span>收藏此文件夹</span>
                    </button>
                  )}

                  {onPreviewFiles && (
                    <button
                      type="button"
                      disabled={!!preparingKey || dirVideos.length === 0}
                      onClick={(e) => {
                        e.stopPropagation();
                        // 点「预览此文件夹」也只先极速转存第 1 集，同时把同目录全部剧集传入播放器按需秒切！
                        onPreviewFiles([dirVideos[0].fid], node.name, dirKey, {
                          siblingVideos: dirVideos,
                          siblingSubtitles: dirSubs,
                          folderName: node.name,
                          folderPath: node.path,
                        });
                      }}
                      className="px-2 py-1 rounded-lg text-[11px] font-medium bg-[#2563EB]/10 text-[#2563EB] dark:text-[#60A5FA] hover:bg-[#2563EB]/18 disabled:opacity-45 inline-flex items-center gap-1 transition-colors cursor-pointer"
                    >
                      {dirBusy ? (
                        <Loader2 className="w-3 h-3 animate-spin" />
                      ) : (
                        <Play className="w-3 h-3 fill-current" />
                      )}
                      <span>预览此文件夹</span>
                    </button>
                  )}
                </>
              )}
            </div>
          </div>
        )}

        {isOpen && (
          <div className="space-y-1 pl-0.5 sm:pl-1">
            {node.children.map((child) => renderFolderNode(child, depth + 1))}
            {node.files.map((f) =>
              renderVideoRow(f, depth + 1, false, node.files, dirSubs, node.name)
            )}
            {node.subtitles.map((sub) =>
              renderSubtitleRow(
                sub,
                depth + 1,
                false,
                node.files.length > 0 ? node.files : dirVideos,
                dirSubs,
                node.name,
                node.path
              )
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 pb-1">
        <span className="text-[11px] text-[var(--text-tertiary)]">
          共 {videoFiles.length} 个视频
          {hasFolders ? ` · ${allFolderPaths.length} 个文件夹` : ''}
          {allSubtitles.length > 0 ? ` · ${allSubtitles.length} 个外挂字幕` : ''}
          {mode === 'bind-source'
            ? ' · 已优先置顶 4K 60Hz 高码目录，请选择要绑定的目录'
            : ' · 点任一集秒播，播放器内自动带出同文件夹选集'}
        </span>

        <div className="flex flex-wrap items-center gap-2">
          {effectiveMode === 'folder' && allFolderPaths.length > 1 && (
            <button
              type="button"
              onClick={toggleExpandAll}
              className="text-[11px] text-[var(--text-secondary)] hover:text-[#2563EB] px-2 py-1 rounded-lg subtle-chip cursor-pointer transition-colors"
            >
              {allExpanded ? '全部折叠' : '全部展开'}
            </button>
          )}

          {mode === 'bind-source' && !hasFolders && onSelectSourceFolder && (
            <button
              type="button"
              disabled={anyBinding || videoFiles.length === 0}
              onClick={() => onSelectSourceFolder('', shareTitle)}
              className="px-3 py-1.5 rounded-xl text-[12px] font-medium bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white shadow-sm hover:brightness-105 disabled:opacity-45 inline-flex items-center gap-1.5 cursor-pointer"
            >
              {isRootBinding ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Link2 className="w-3.5 h-3.5" />
              )}
              绑定整个分享目录
            </button>
          )}

          {mode === 'browse' && !hasFolders && videoFiles.length > 1 && onPreviewFiles && (
            <button
              type="button"
              onClick={() =>
                onPreviewFiles([allFids[0]], shareTitle, allBusyKey, {
                  siblingVideos: flatSortedFiles,
                  siblingSubtitles: allSubtitles,
                  folderName: shareTitle,
                })
              }
              disabled={!!preparingKey}
              className="text-[11px] font-medium text-[#2563EB] hover:underline inline-flex items-center gap-1 cursor-pointer disabled:opacity-45"
            >
              {allBusy && <Loader2 className="w-3 h-3 animate-spin" />}
              从第 1 集开始预览（{videoFiles.length} 集）
            </button>
          )}
        </div>
      </div>

      <div className="space-y-1.5 sm:max-h-80 sm:overflow-y-auto sm:pr-1">
        {effectiveMode === 'folder' ? (
          <>
            {root.children.map((child) => renderFolderNode(child, 0))}
            {root.files.map((f) =>
              renderVideoRow(f, 0, false, root.files, root.subtitles, shareTitle)
            )}
            {root.subtitles.map((sub) =>
              renderSubtitleRow(
                sub,
                0,
                false,
                root.files.length > 0 ? root.files : flatSortedFiles,
                root.subtitles.length > 0 ? root.subtitles : allSubtitles,
                shareTitle
              )
            )}
          </>
        ) : (
          <>
            {flatSortedFiles.map((f) => {
              const pDir = splitParentPath(f.rel_path, f.file_name);
              const sibVids = flatSortedFiles.filter(
                (x) => splitParentPath(x.rel_path, x.file_name) === pDir
              );
              const sibSubs = allSubtitles.filter(
                (x) => splitParentPath(x.rel_path, x.file_name) === pDir
              );
              return renderVideoRow(
                f,
                0,
                true,
                sibVids.length ? sibVids : flatSortedFiles,
                sibSubs,
                pDir || shareTitle
              );
            })}
            {flatSortedSubtitles.map((sub) => {
              const pDir = splitParentPath(sub.rel_path, sub.file_name);
              const sibVids = flatSortedFiles.filter(
                (x) => splitParentPath(x.rel_path, x.file_name) === pDir
              );
              const sibSubs = allSubtitles.filter(
                (x) => splitParentPath(x.rel_path, x.file_name) === pDir
              );
              return renderSubtitleRow(
                sub,
                0,
                true,
                sibVids.length ? sibVids : flatSortedFiles,
                sibSubs.length ? sibSubs : allSubtitles,
                pDir || shareTitle,
                pDir || undefined
              );
            })}
          </>
        )}
      </div>
    </div>
  );
});
