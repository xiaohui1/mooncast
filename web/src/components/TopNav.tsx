import React, { useEffect, useRef, useState } from 'react';
import { motion } from 'framer-motion';
import {
  Compass,
  Search,
  Film,
  Tv,
  Clock,
  SlidersHorizontal,
  Sun,
  Moon,
  LogOut,
  Shield,
  User as UserIcon,
  Settings,
  KeyRound,
  ChevronDown,
  Users,
} from 'lucide-react';
import type { NavTab, UserMe } from '../types';

interface TopNavProps {
  active: NavTab;
  user: UserMe;
  dark: boolean;
  nativeShell?: boolean;
  onToggleTheme: (dark: boolean) => void;
  onSelectTab: (tab: NavTab) => void;
  onQuickSearch: (kw: string) => void;
  onOpenAuth: () => void;
  onLogout: () => void;
  onOpenChangePassword?: () => void;
  onOpenJoinRoom?: () => void;
  onNativeSettings?: () => void;
  onNativeCheckUpdate?: () => void;
}

interface NavDef {
  id: NavTab;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  requireAuth?: boolean;
  adminOnly?: boolean;
}

const NAV_ITEMS: NavDef[] = [
  { id: 'home', label: '首页', icon: Compass },
  { id: 'explore', label: '搜片', icon: Search },
  { id: 'library', label: '影库', icon: Film, requireAuth: true },
  { id: 'subscriptions', label: '追更', icon: Tv, requireAuth: true },
  { id: 'history', label: '历史', icon: Clock, requireAuth: true },
  { id: 'settings', label: '管理', icon: SlidersHorizontal, adminOnly: true },
];

export const TopNav: React.FC<TopNavProps> = ({
  active,
  user,
  dark,
  nativeShell,
  onToggleTheme,
  onSelectTab,
  onQuickSearch,
  onOpenAuth,
  onLogout,
  onOpenChangePassword,
  onOpenJoinRoom,
  onNativeSettings,
  onNativeCheckUpdate,
}) => {
  const [kw, setKw] = useState('');
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const accountMenuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  useEffect(() => {
    if (!user.authenticated) {
      setAccountMenuOpen(false);
    }
  }, [user.authenticated]);

  useEffect(() => {
    if (!accountMenuOpen) return;

    const onMouseDown = (e: MouseEvent) => {
      if (accountMenuRef.current && !accountMenuRef.current.contains(e.target as Node)) {
        setAccountMenuOpen(false);
      }
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setAccountMenuOpen(false);
      }
    };

    document.addEventListener('mousedown', onMouseDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onMouseDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [accountMenuOpen]);

  const visibleItems = NAV_ITEMS.filter((it) => !it.adminOnly || user.role === 'admin');

  const handleNavClick = (it: NavDef) => {
    if (it.requireAuth && !user.authenticated) {
      onOpenAuth();
      return;
    }
    onSelectTab(it.id);
  };

  return (
    <header className="sticky top-0 z-40 border-b border-[var(--border-hairline)] bg-[var(--surface-glass)] backdrop-blur-2xl">
      <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 h-15 flex items-center justify-between gap-3">
        {/* Left Brand */}
        <button
          type="button"
          onClick={() => onSelectTab('home')}
          className="flex items-center gap-2.5 cursor-pointer shrink-0 group"
        >
          <div className="w-8 h-8 rounded-xl bg-gradient-to-br from-[#3B82F6] to-[#1D4ED8] text-white flex items-center justify-center shadow-md shadow-blue-500/25 group-hover:scale-105 transition-transform">
            <Moon className="w-4 h-4 fill-white/85" />
          </div>
          <div className="text-left leading-tight">
            <div className="text-[14px] font-bold tracking-tight">月映</div>
            <div className="hidden sm:block text-[9px] text-[var(--text-tertiary)] uppercase tracking-widest">
              MoonCast
            </div>
          </div>
        </button>

        {/* Center Top Navigation Tabs (Desktop) */}
        <nav className="hidden md:flex items-center gap-1 p-1 rounded-full subtle-chip">
          {visibleItems.map((it) => {
            const Icon = it.icon;
            const isActive = active === it.id;
            const locked = Boolean(it.requireAuth && !user.authenticated);
            return (
              <button
                key={it.id}
                type="button"
                onClick={() => handleNavClick(it)}
                className={`relative px-3.5 py-1.5 rounded-full text-[13px] font-medium inline-flex items-center gap-1.5 transition-colors cursor-pointer select-none ${
                  isActive
                    ? 'text-[#2563EB] dark:text-white'
                    : locked
                    ? 'text-[var(--text-tertiary)] hover:text-[var(--text-primary)]'
                    : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {isActive && (
                  <motion.span
                    layoutId="topnav-active-pill"
                    transition={{ type: 'spring', stiffness: 460, damping: 34 }}
                    className="absolute inset-0 rounded-full bg-white dark:bg-[#2563EB] shadow-sm border border-black/5 dark:border-transparent"
                  />
                )}
                <Icon className="relative z-10 w-3.5 h-3.5" />
                <span className="relative z-10">{it.label}</span>
              </button>
            );
          })}
        </nav>

        {/* Right Quick Search + Theme + Account */}
        <div className="flex items-center gap-2 min-w-0">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const trimmed = kw.trim();
              if (trimmed) {
                onQuickSearch(trimmed);
                setKw('');
                inputRef.current?.blur();
              } else {
                onSelectTab('explore');
              }
            }}
            className="hidden sm:flex items-center gap-2 rounded-full subtle-chip px-3 py-1.5 w-44 lg:w-60 focus-within:ring-2 focus-within:ring-[#2563EB]/40 transition-all"
          >
            <Search className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
            <input
              ref={inputRef}
              type="text"
              value={kw}
              onChange={(e) => setKw(e.target.value)}
              placeholder="搜影视 / 4K 资源..."
              className="flex-1 min-w-0 bg-transparent text-[12px] outline-none placeholder:text-[var(--text-tertiary)]"
            />
            <kbd className="hidden lg:inline-flex px-1.5 py-0.5 text-[10px] text-[var(--text-tertiary)] bg-black/5 dark:bg-white/10 rounded">
              ⌘K
            </kbd>
          </form>

          {user.authenticated && onOpenJoinRoom && (
            <button
              type="button"
              onClick={onOpenJoinRoom}
              title="输入房间号或粘贴分享链接加入一起看"
              className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 min-h-[32px] rounded-full subtle-chip subtle-chip-hover text-[11px] font-medium text-[#2563EB] cursor-pointer shrink-0"
            >
              <Users className="w-3.5 h-3.5" />
              加入房间
            </button>
          )}

          {nativeShell && (
            <button
              type="button"
              onClick={() => onNativeSettings?.()}
              title="客户端设置"
              className="md:hidden w-9 h-9 rounded-full subtle-chip subtle-chip-hover flex items-center justify-center text-[#2563EB] cursor-pointer shrink-0"
            >
              <Settings className="w-4 h-4" />
            </button>
          )}

          <button
            type="button"
            onClick={() => onToggleTheme(!dark)}
            title={dark ? '切换至柔雾亮色' : '切换至黑曜石深色'}
            className="w-9 h-9 sm:w-8 sm:h-8 rounded-full subtle-chip subtle-chip-hover flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer shrink-0"
          >
            {dark ? <Sun className="w-4 h-4 text-amber-400" /> : <Moon className="w-4 h-4 text-[#2563EB]" />}
          </button>

          {user.authenticated && onOpenJoinRoom && (
            <button
              type="button"
              onClick={onOpenJoinRoom}
              title="输入房间号或粘贴分享链接加入一起看"
              className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 min-h-[32px] rounded-full subtle-chip subtle-chip-hover text-[11px] font-medium text-[#2563EB] cursor-pointer shrink-0"
            >
              <Users className="w-3.5 h-3.5" />
              加入房间
            </button>
          )}

          {nativeShell && (
            <button
              type="button"
              onClick={() => onNativeSettings?.()}
              title="客户端设置（线路 / 播放器 / 检查更新）"
              className="hidden sm:inline-flex px-2.5 py-1 min-h-[32px] rounded-full subtle-chip subtle-chip-hover text-[11px] font-medium text-[#2563EB] cursor-pointer shrink-0"
            >
              客户端设置
            </button>
          )}

          {user.authenticated && onOpenJoinRoom && (
            <button
              type="button"
              onClick={onOpenJoinRoom}
              title="输入房间号或粘贴分享链接加入一起看"
              className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 min-h-[32px] rounded-full subtle-chip subtle-chip-hover text-[11px] font-medium text-[#2563EB] cursor-pointer shrink-0"
            >
              <Users className="w-3.5 h-3.5" />
              加入房间
            </button>
          )}

          {nativeShell && (
            <button
              type="button"
              onClick={() => onNativeCheckUpdate?.()}
              title="检查在线更新"
              className="hidden sm:inline-flex px-2.5 py-1 min-h-[32px] rounded-full subtle-chip subtle-chip-hover text-[11px] font-medium cursor-pointer shrink-0"
            >
              检查更新
            </button>
          )}

          {user.authenticated ? (
            <div ref={accountMenuRef} className="relative shrink-0">
              <button
                type="button"
                onClick={() => setAccountMenuOpen((v) => !v)}
                aria-expanded={accountMenuOpen}
                className="inline-flex items-center gap-1.5 pl-1.5 pr-2 py-1 min-h-[36px] sm:min-h-0 rounded-full subtle-chip shrink-0 cursor-pointer"
              >
                <div
                  className={`w-6 h-6 rounded-full flex items-center justify-center text-white text-[11px] font-bold ${
                    user.role === 'admin'
                      ? 'bg-gradient-to-br from-amber-400 to-orange-500'
                      : 'bg-gradient-to-br from-[#3B82F6] to-indigo-600'
                  }`}
                >
                  {user.role === 'admin' ? <Shield className="w-3 h-3" /> : <UserIcon className="w-3 h-3" />}
                </div>
                <span className="hidden sm:inline text-[12px] font-medium max-w-[88px] truncate">
                  {user.display_name || user.username}
                </span>
                <ChevronDown
                  className={`w-3.5 h-3.5 text-[var(--text-tertiary)] transition-transform ${
                    accountMenuOpen ? 'rotate-180' : ''
                  }`}
                />
              </button>

              {accountMenuOpen && (
                <div className="absolute right-0 mt-2 w-52 rounded-2xl glass-sheet border border-[var(--border-hairline)] shadow-2xl p-1.5 z-50">
                  <div className="px-3 py-2 border-b border-[var(--border-hairline)] mb-1">
                    <div className="text-[13px] font-bold truncate">
                      {user.display_name || user.username}
                    </div>
                    <div className="mt-0.5 flex items-center gap-2 text-[11px] text-[var(--text-tertiary)]">
                      <span className="truncate">@{user.username}</span>
                      <span
                        className={`shrink-0 px-1.5 py-0.5 rounded-md text-[10px] font-medium ${
                          user.role === 'admin'
                            ? 'bg-amber-500/15 text-amber-600 dark:text-amber-400'
                            : 'bg-[#2563EB]/10 text-[#2563EB]'
                        }`}
                      >
                        {user.role === 'admin' ? '管理员' : '普通用户'}
                      </span>
                    </div>
                  </div>

                  {onOpenJoinRoom && (
                    <button
                      type="button"
                      onClick={() => {
                        setAccountMenuOpen(false);
                        onOpenJoinRoom();
                      }}
                      className="w-full flex items-center gap-2.5 px-3 py-2 rounded-xl text-[13px] hover:bg-black/5 dark:hover:bg-white/10 transition-colors cursor-pointer text-left"
                    >
                      <Users className="w-4 h-4 text-[#2563EB]" />
                      加入一起看房间
                    </button>
                  )}

                  <button
                    type="button"
                    onClick={() => {
                      setAccountMenuOpen(false);
                      onOpenChangePassword?.();
                    }}
                    className="w-full flex items-center gap-2.5 px-3 py-2 rounded-xl text-[13px] hover:bg-black/5 dark:hover:bg-white/10 transition-colors cursor-pointer text-left"
                  >
                    <KeyRound className="w-4 h-4 text-[#2563EB]" />
                    修改密码
                  </button>

                  <button
                    type="button"
                    onClick={() => {
                      setAccountMenuOpen(false);
                      onLogout();
                    }}
                    className="w-full flex items-center gap-2.5 px-3 py-2 rounded-xl text-[13px] text-rose-500 hover:bg-rose-500/10 transition-colors cursor-pointer text-left"
                  >
                    <LogOut className="w-4 h-4" />
                    退出登录
                  </button>
                </div>
              )}
            </div>
          ) : (
            <button
              type="button"
              onClick={onOpenAuth}
              className="px-3.5 py-1.5 min-h-[36px] sm:min-h-0 rounded-full bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white text-[12px] font-medium shadow-sm shadow-blue-500/25 hover:brightness-105 transition-all cursor-pointer shrink-0"
            >
              登录
            </button>
          )}
        </div>
      </div>

    </header>
  );
};