import React, { useEffect, useState } from 'react';
import { AnimatePresence, motion } from 'framer-motion';
import {
  AlertTriangle,
  ChevronRight,
  FolderOpen,
  KeyRound,
  Link2,
  Loader2,
  RefreshCw,
  Search,
  ShieldCheck,
  X,
} from 'lucide-react';
import { api, isShareInvalidError } from '../api';
import type { SearchItem, ShareFileItem } from '../types';
import { MacButton, MacSegmented } from './MacControls';
import { ShareFileBrowser } from './ShareFileBrowser';

export interface ReplaceSourceModalProps {
  open: boolean;
  targetType: 'subscription' | 'library';
  targetId: number;
  title: string;
  existingCount?: number;
  currentStatus?: string;
  onClose: () => void;
  onReplaced: (res: { added_count: number; added_files?: string[] }) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

type ReplaceTab = 'auto' | 'manual';

export const ReplaceSourceModal: React.FC<ReplaceSourceModalProps> = ({
  open,
  targetType,
  targetId,
  title,
  existingCount,
  currentStatus,
  onClose,
  onReplaced,
  onNotify,
}) => {
  const [tab, setTab] = useState<ReplaceTab>('auto');

  // Auto search state
  const [searchKw, setSearchKw] = useState(title);
  const [searching, setSearching] = useState(false);
  const [items, setItems] = useState<SearchItem[]>([]);
  const [expandedURL, setExpandedURL] = useState<string | null>(null);
  const [inspectingURL, setInspectingURL] = useState<string | null>(null);
  const [inspectedFiles, setInspectedFiles] = useState<Record<string, ShareFileItem[]>>({});

  // Manual link state
  const [manualUrl, setManualUrl] = useState('');
  const [manualPwd, setManualPwd] = useState('');
  const [manualTitle, setManualTitle] = useState('');
  const [manualFiles, setManualFiles] = useState<ShareFileItem[] | null>(null);
  const [manualInspecting, setManualInspecting] = useState(false);

  // Binding state
  const [bindingKey, setBindingKey] = useState<string | null>(null);

  const runSearch = async (kw: string, refresh = false) => {
    const trimmed = kw.trim();
    if (!trimmed) return;
    setSearching(true);
    setExpandedURL(null);
    try {
      const res = await api.search(trimmed, refresh);
      const list = res.items || [];
      // Prefer verified results first while keeping original order inside each group
      const verified = list.filter((it) => it.verified);
      const others = list.filter((it) => !it.verified);
      setItems([...verified, ...others]);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '搜索新源失败', 'error');
    } finally {
      setSearching(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    setTab('auto');
    setSearchKw(title);
    setItems([]);
    setExpandedURL(null);
    setInspectingURL(null);
    setInspectedFiles({});
    setManualUrl('');
    setManualPwd('');
    setManualTitle('');
    setManualFiles(null);
    setBindingKey(null);
    if (title.trim()) {
      runSearch(title, false);
    }
  }, [open, targetId, targetType, title]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !bindingKey) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, bindingKey, onClose]);

  const handleToggleInspect = async (item: SearchItem) => {
    if (expandedURL === item.url) {
      setExpandedURL(null);
      return;
    }
    setExpandedURL(item.url);
    if (inspectedFiles[item.url]) return;

    setInspectingURL(item.url);
    try {
      const res = await api.inspectShare(item.url, item.password);
      setInspectedFiles((prev) => ({ ...prev, [item.url]: res.files || [] }));
    } catch (err: unknown) {
      if (isShareInvalidError(err)) {
        setItems((prev) => prev.filter((it) => it.url !== item.url));
      }
      onNotify(err instanceof Error ? err.message : '解析分享目录失败', 'error');
      setExpandedURL(null);
    } finally {
      setInspectingURL(null);
    }
  };

  const handleInspectManual = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const url = manualUrl.trim();
    if (!url) {
      onNotify('请先输入夸克分享链接', 'error');
      return;
    }
    setManualInspecting(true);
    setManualFiles(null);
    try {
      const res = await api.inspectShare(url, manualPwd.trim());
      setManualTitle(res.title || title);
      setManualFiles(res.files || []);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '解析分享目录失败', 'error');
    } finally {
      setManualInspecting(false);
    }
  };

  const executeBindSource = async (
    shareUrl: string,
    sharePwd: string,
    subPath: string,
    busyKey: string
  ) => {
    const cleanUrl = shareUrl.trim();
    if (!cleanUrl) {
      onNotify('分享链接不能为空', 'error');
      return;
    }
    setBindingKey(busyKey);
    try {
      const payload = {
        share_url: cleanUrl,
        share_pwd: sharePwd.trim(),
        share_sub_path: subPath,
        enable_tracking: true,
        run_now: true,
      };
      const res =
        targetType === 'subscription'
          ? await api.replaceSubscriptionSource(targetId, payload)
          : await api.replaceLibrarySource(targetId, payload);

      const added = res.added_count || 0;
      onNotify(
        added > 0
          ? `已整体换源并入库 ${added} 集，旧云盘文件正在后台异步清理`
          : '已绑定新追更源'
      );
      onReplaced({ added_count: added, added_files: res.added_files });
      onClose();
    } catch (err: unknown) {
      if (isShareInvalidError(err) && tab === 'auto') {
        setItems((prev) => prev.filter((it) => it.url !== cleanUrl));
        setExpandedURL((prev) => (prev === cleanUrl ? null : prev));
      }
      onNotify(err instanceof Error ? err.message : '换源绑定失败', 'error');
    } finally {
      setBindingKey(null);
    }
  };

  const statusIsDead = Boolean(
    currentStatus &&
      (currentStatus.includes('已失效') ||
        currentStatus.includes('41012') ||
        currentStatus.includes('取消了分享'))
  );

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-sm flex items-end sm:items-center justify-center sm:p-4"
          onClick={() => !bindingKey && onClose()}
        >
          <motion.div
            initial={{ opacity: 0, y: 24, scale: 0.98 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0, y: 20, scale: 0.98 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            onClick={(e) => e.stopPropagation()}
            className="w-full sm:max-w-3xl rounded-t-3xl sm:rounded-3xl max-h-[90dvh] sm:max-h-[85vh] glass-sheet border border-[var(--border-hairline)] overflow-hidden flex flex-col shadow-2xl"
          >
            {/* Header */}
            <div className="shrink-0 px-4 sm:px-6 pt-4 pb-3 border-b border-[var(--border-hairline)] space-y-3">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-[16px] sm:text-[17px] font-bold truncate max-w-full">
                      整体换源 · {title}
                    </h3>
                    {typeof existingCount === 'number' && existingCount > 0 && (
                      <span className="px-2 py-0.5 rounded-full text-[11px] subtle-chip text-[var(--text-secondary)]">
                        已入库 {existingCount} 集
                      </span>
                    )}
                    {statusIsDead && (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium bg-rose-500/12 text-rose-600 dark:text-rose-400">
                        <AlertTriangle className="w-3 h-3" />
                        原分享已失效
                      </span>
                    )}
                  </div>
                  <p className="text-[11.5px] leading-relaxed text-[var(--text-secondary)] mt-1">
                    绑定新的夸克分享目录后，将校验新源并整体转存全套新集，旧云盘收藏文件会在后台自动异步清理（保留海报与观影进度）。
                  </p>
                </div>

                <button
                  type="button"
                  disabled={!!bindingKey}
                  onClick={onClose}
                  className="w-8 h-8 rounded-full subtle-chip subtle-chip-hover flex items-center justify-center shrink-0 cursor-pointer active:scale-95 transition-all disabled:opacity-45"
                  aria-label="关闭换源弹窗"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              <MacSegmented
                layoutId="replace-source-tab"
                value={tab}
                onChange={setTab}
                fullWidth
                options={[
                  { id: 'auto', label: '自动搜新源', icon: <Search className="w-3.5 h-3.5" /> },
                  { id: 'manual', label: '手动贴新链', icon: <Link2 className="w-3.5 h-3.5" /> },
                ]}
              />
            </div>

            {bindingKey && (
              <div className="shrink-0 px-4 sm:px-6 py-2.5 bg-[#2563EB]/10 border-b border-[#2563EB]/20 flex items-center gap-2 text-[12px] font-medium text-[#2563EB] dark:text-[#60A5FA]">
                <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
                <span>正在转存新源目录并重建片库，大剧集约需数秒，请勿关闭弹窗...</span>
              </div>
            )}

            {/* Body */}
            <div className="flex-1 min-h-0 overflow-y-auto p-4 pb-[max(1rem,env(safe-area-inset-bottom))] sm:p-6 space-y-4">
              {tab === 'auto' ? (
                <>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      runSearch(searchKw, false);
                    }}
                    className="flex flex-wrap sm:flex-nowrap items-center gap-2"
                  >
                    <div className="w-full sm:w-auto flex-1 min-w-0 sm:min-w-[180px] flex items-center gap-2 subtle-chip rounded-xl px-3 py-2 border border-[var(--border-hairline)]">
                      <Search className="w-4 h-4 text-[#2563EB] shrink-0" />
                      <input
                        type="text"
                        value={searchKw}
                        onChange={(e) => setSearchKw(e.target.value)}
                        placeholder="输入剧名关键词搜索新源..."
                        className="w-full min-w-0 bg-transparent text-[13px] outline-none"
                      />
                    </div>
                    <div className="flex items-center gap-2 w-full sm:w-auto justify-end">
                      <MacButton type="submit" variant="primary" size="sm" disabled={searching}>
                        {searching ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <Search className="w-3.5 h-3.5" />
                        )}
                        搜新源
                      </MacButton>
                      <MacButton
                        type="button"
                        size="sm"
                        disabled={searching}
                        onClick={() => runSearch(searchKw, true)}
                      >
                        <RefreshCw className={`w-3.5 h-3.5 ${searching ? 'animate-spin' : ''}`} />
                        刷新
                      </MacButton>
                    </div>
                  </form>

                  {searching ? (
                    <div className="py-12 flex flex-col items-center justify-center gap-2 text-[12.5px] text-[var(--text-secondary)]">
                      <Loader2 className="w-5 h-5 animate-spin text-[#2563EB]" />
                      正在全网检索并验活夸克分享源...
                    </div>
                  ) : items.length === 0 ? (
                    <div className="rounded-2xl subtle-chip py-12 text-center space-y-1.5 text-[12.5px] text-[var(--text-secondary)]">
                      <div>未找到可用新源</div>
                      <div className="text-[11px] text-[var(--text-tertiary)]">
                        可精简剧名重试，或切换到「手动贴新链」直接粘贴网盘分享地址
                      </div>
                    </div>
                  ) : (
                    <div className="space-y-2.5">
                      {items.map((item) => {
                        const isExpanded = expandedURL === item.url;
                        const isInspecting = inspectingURL === item.url;
                        const files = inspectedFiles[item.url] || [];
                        return (
                          <div
                            key={item.url}
                            className="rounded-2xl border border-[var(--border-hairline)] bg-white/50 dark:bg-white/[0.04] overflow-hidden"
                          >
                            <div className="p-3.5 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                              <div
                                className="min-w-0 flex-1 cursor-pointer"
                                onClick={() => handleToggleInspect(item)}
                              >
                                <div className="flex items-center gap-2 flex-wrap">
                                  <span className="text-[13.5px] font-semibold text-[var(--text-primary)] leading-snug break-words">
                                    {item.title}
                                  </span>
                                  {item.password && (
                                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10.5px] bg-amber-500/12 text-amber-600 dark:text-amber-300 border border-amber-500/20">
                                      <KeyRound className="w-3 h-3" /> {item.password}
                                    </span>
                                  )}
                                </div>
                                <div className="mt-1.5 flex items-center flex-wrap gap-1.5">
                                  {item.verified && (
                                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10.5px] font-medium bg-emerald-500/12 text-emerald-600 dark:text-emerald-400">
                                      <ShieldCheck className="w-3 h-3" />
                                      已验活
                                    </span>
                                  )}
                                  {item.tags?.map((tag) => (
                                    <span
                                      key={tag}
                                      className={`px-1.5 py-0.5 rounded text-[10.5px] font-medium ${
                                        tag === '4K' || tag === '杜比' || tag === 'HDR'
                                          ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                                          : 'subtle-chip text-[var(--text-secondary)]'
                                      }`}
                                    >
                                      {tag}
                                    </span>
                                  ))}
                                  <span className="text-[11px] text-[var(--text-tertiary)]">
                                    {item.source} {item.datetime ? `· ${item.datetime}` : ''}
                                  </span>
                                </div>
                              </div>

                              <div className="flex items-center justify-end sm:justify-start gap-2 shrink-0">
                                <MacButton
                                  variant="primary"
                                  size="sm"
                                  onClick={() => handleToggleInspect(item)}
                                  disabled={!!bindingKey}
                                >
                                  <FolderOpen className="w-3.5 h-3.5" />
                                  {isExpanded ? '收起选集' : '展开选集'}
                                  <motion.span animate={{ rotate: isExpanded ? 90 : 0 }}>
                                    <ChevronRight className="w-3.5 h-3.5" />
                                  </motion.span>
                                </MacButton>
                              </div>
                            </div>

                            {isExpanded && (
                              <div className="border-t border-[var(--border-hairline)] bg-white/60 dark:bg-black/20 px-3.5 py-3">
                                {isInspecting ? (
                                  <div className="flex items-center gap-2 py-3 text-[12px] text-[var(--text-secondary)]">
                                    <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
                                    正在读取夸克分享目录结构...
                                  </div>
                                ) : (
                                  <ShareFileBrowser
                                    shareUrl={item.url}
                                    shareTitle={item.title}
                                    files={files}
                                    mode="bind-source"
                                    bindingKey={bindingKey}
                                    onSelectSourceFolder={(subPath) =>
                                      executeBindSource(
                                        item.url,
                                        item.password || '',
                                        subPath,
                                        subPath || '__root__'
                                      )
                                    }
                                  />
                                )}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}
                </>
              ) : (
                <div className="space-y-4">
                  <form onSubmit={handleInspectManual} className="space-y-3">
                    <div className="grid grid-cols-1 sm:grid-cols-12 gap-2.5">
                      <div className="sm:col-span-9 space-y-1">
                        <label className="text-[11.5px] font-medium text-[var(--text-secondary)]">
                          夸克分享链接
                        </label>
                        <input
                          type="url"
                          value={manualUrl}
                          onChange={(e) => setManualUrl(e.target.value)}
                          placeholder="粘贴 https://pan.quark.cn/s/..."
                          className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)] focus:border-[#2563EB]"
                        />
                      </div>
                      <div className="sm:col-span-3 space-y-1">
                        <label className="text-[11.5px] font-medium text-[var(--text-secondary)]">
                          提取码（可选）
                        </label>
                        <input
                          type="text"
                          value={manualPwd}
                          onChange={(e) => setManualPwd(e.target.value)}
                          placeholder="如 aB3d"
                          className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)] focus:border-[#2563EB]"
                        />
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center justify-end gap-2">
                      <MacButton
                        type="button"
                        size="sm"
                        disabled={!manualUrl.trim() || !!bindingKey || manualInspecting}
                        onClick={() =>
                          executeBindSource(manualUrl, manualPwd, '', '__manual_root__')
                        }
                      >
                        {bindingKey === '__manual_root__' ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <Link2 className="w-3.5 h-3.5" />
                        )}
                        直接绑定整包并换源
                      </MacButton>
                      <MacButton
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!manualUrl.trim() || manualInspecting || !!bindingKey}
                      >
                        {manualInspecting ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <FolderOpen className="w-3.5 h-3.5" />
                        )}
                        解析目录
                      </MacButton>
                    </div>
                  </form>

                  {manualInspecting && (
                    <div className="py-10 flex items-center justify-center gap-2 text-[12.5px] text-[var(--text-secondary)]">
                      <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
                      正在解析分享链接目录树...
                    </div>
                  )}

                  {manualFiles && !manualInspecting && (
                    <div className="rounded-2xl border border-[var(--border-hairline)] bg-white/55 dark:bg-white/[0.04] p-3.5 space-y-2">
                      <ShareFileBrowser
                        shareUrl={manualUrl.trim()}
                        shareTitle={manualTitle || title}
                        files={manualFiles}
                        mode="bind-source"
                        bindingKey={bindingKey}
                        onSelectSourceFolder={(subPath) =>
                          executeBindSource(
                            manualUrl,
                            manualPwd,
                            subPath,
                            subPath || '__root__'
                          )
                        }
                      />
                    </div>
                  )}
                </div>
              )}
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
};
