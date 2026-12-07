import React from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import {
  Compass,
  Film,
  Tv,
  Clock,
  SlidersHorizontal,
  Sun,
  Moon,
  ChevronLeft,
  LogOut,
  LogIn,
  ShieldCheck,
  User as UserIcon,
  X,
} from 'lucide-react';
import type { NavTab, UserMe } from '../types';

interface SidebarProps {
  active: NavTab;
  user: UserMe;
  collapsed: boolean;
  onToggleCollapse: () => void;
  mobileOpen: boolean;
  onCloseMobile: () => void;
  dark: boolean;
  onToggleTheme: (isDark: boolean) => void;
  onSelectTab: (tab: NavTab) => void;
  onOpenAuth: () => void;
  onLogout: () => void;
}

interface NavEntry {
  id: NavTab;
  label: string;
  group: string;
  icon: React.ComponentType<{ className?: string }>;
  needAuth?: boolean;
  adminOnly?: boolean;
}

const NAV_ITEMS: NavEntry[] = [
  { id: 'explore', label: '探索搜片', group: '发现', icon: Compass },
  { id: 'library', label: '私人影库', group: '我的影院', icon: Film, needAuth: true },
  { id: 'subscriptions', label: '剧集追更', group: '我的影院', icon: Tv, needAuth: true },
  { id: 'history', label: '观影历史', group: '我的影院', icon: Clock, needAuth: true },
  { id: 'settings', label: '系统管理', group: '管理', icon: SlidersHorizontal, adminOnly: true },
];

export const Sidebar: React.FC<SidebarProps> = ({
  active,
  user,
  collapsed,
  onToggleCollapse,
  mobileOpen,
  onCloseMobile,
  dark,
  onToggleTheme,
  onSelectTab,
  onOpenAuth,
  onLogout,
}) => {
  const visibleItems = NAV_ITEMS.filter((it) => {
    if (it.adminOnly) return user.authenticated && user.role === 'admin';
    return true;
  });

  const groups = Array.from(new Set(visibleItems.map((i) => i.group)));

  const renderContent = (isMobile = false) => {
    const isCol = !isMobile && collapsed;
    return (
      <div className="h-full flex flex-col justify-between p-3.5 relative select-none">
        {/* Collapse Toggle (Desktop) */}
        {!isMobile && (
          <motion.button
            whileHover={{ scale: 1.08 }}
            whileTap={{ scale: 0.92 }}
            onClick={onToggleCollapse}
            title={isCol ? '展开侧边栏' : '收起侧边栏'}
            className="hidden md:flex absolute -right-3 top-6 w-6 h-6 rounded-full bg-white dark:bg-[#232838] border border-black/10 dark:border-white/15 shadow-md items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] z-20 cursor-pointer"
          >
            <motion.span animate={{ rotate: isCol ? 180 : 0 }} transition={{ type: 'spring', stiffness: 400, damping: 28 }}>
              <ChevronLeft className="w-3.5 h-3.5" />
            </motion.span>
          </motion.button>
        )}

        {/* Top Brand + Nav */}
        <div className="space-y-5">
          <div className={`flex items-center ${isCol ? 'justify-center' : 'justify-between'} px-1 pt-1`}>
            <motion.div
              whileHover={{ scale: 1.02 }}
              onClick={() => {
                onSelectTab('explore');
                if (isMobile) onCloseMobile();
              }}
              className="flex items-center gap-2.5 cursor-pointer"
            >
              <div className="w-9 h-9 rounded-xl bg-gradient-to-br from-[#3B82F6] to-[#2563EB] shadow-md shadow-blue-500/25 flex items-center justify-center shrink-0">
                <svg viewBox="0 0 32 32" className="w-5 h-5" fill="none">
                  <path
                    d="M21.5 19.8A8.5 8.5 0 0 1 12.2 10.5c0-1.6.45-3.1 1.24-4.38A9.5 9.5 0 1 0 25.88 18.56 8.45 8.45 0 0 1 21.5 19.8Z"
                    fill="#FFFFFF"
                  />
                  <circle cx="22.5" cy="9.5" r="2.1" fill="#93C5FD" />
                </svg>
              </div>
              {!isCol && (
                <div className="min-w-0">
                  <div className="text-[16px] font-bold tracking-tight leading-none">月光映</div>
                  <div className="text-[10px] text-[var(--text-tertiary)] mt-1 tracking-wider">
                    MoonCast v2.0
                  </div>
                </div>
              )}
            </motion.div>

            {isMobile && (
              <button
                onClick={onCloseMobile}
                className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            )}
          </div>

          <nav className="space-y-4">
            {groups.map((grp) => (
              <div key={grp} className="space-y-1">
                {!isCol && (
                  <div className="px-3 text-[11px] font-medium text-[var(--text-tertiary)] tracking-wide">
                    {grp}
                  </div>
                )}
                {visibleItems
                  .filter((i) => i.group === grp)
                  .map((item) => {
                    const Icon = item.icon;
                    const isActive = active === item.id;
                    const locked = item.needAuth && !user.authenticated;
                    return (
                      <motion.button
                        key={item.id}
                        whileHover={{ x: isCol ? 0 : 3 }}
                        whileTap={{ scale: 0.97 }}
                        onClick={() => {
                          if (locked) {
                            onOpenAuth();
                          } else {
                            onSelectTab(item.id);
                          }
                          if (isMobile) onCloseMobile();
                        }}
                        title={isCol ? item.label : undefined}
                        className={`relative w-full flex items-center ${
                          isCol ? 'justify-center px-0 py-2.5' : 'px-3 py-2.5 gap-2.5'
                        } rounded-xl text-[13px] font-medium transition-colors cursor-pointer ${
                          isActive
                            ? 'text-[#2563EB] dark:text-white'
                            : locked
                            ? 'text-[var(--text-tertiary)] hover:text-[var(--text-secondary)]'
                            : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        }`}
                      >
                        {isActive && (
                          <motion.span
                            layoutId={isMobile ? 'sidebar-pill-mobile' : 'sidebar-active-pill'}
                            transition={{ type: 'spring', stiffness: 460, damping: 34 }}
                            className="absolute inset-0 rounded-xl bg-[var(--sidebar-active)] shadow-sm border border-white/60 dark:border-white/10"
                          />
                        )}
                        <Icon className="relative z-10 w-4 h-4 shrink-0" />
                        {!isCol && <span className="relative z-10 truncate">{item.label}</span>}
                      </motion.button>
                    );
                  })}
              </div>
            ))}
          </nav>
        </div>

        {/* Bottom Theme Switch + User Card */}
        <div className="space-y-3 pt-4 border-t border-black/5 dark:border-white/10">
          {/* iOS/macOS Light/Dark Slider */}
          <div
            className={`p-1 rounded-full bg-black/5 dark:bg-white/8 border border-white/50 dark:border-white/10 flex items-center ${
              isCol ? 'flex-col gap-1' : 'gap-1'
            }`}
          >
            <button
              onClick={() => onToggleTheme(false)}
              title="浅色冰蓝模式"
              className={`relative flex-1 w-full py-1.5 rounded-full flex items-center justify-center cursor-pointer ${
                !dark ? 'text-[#2563EB]' : 'text-[var(--text-tertiary)]'
              }`}
            >
              {!dark && (
                <motion.span
                  layoutId={isMobile ? 'theme-thumb-mob' : 'theme-thumb'}
                  transition={{ type: 'spring', stiffness: 520, damping: 34 }}
                  className="absolute inset-0 rounded-full bg-white shadow-sm"
                />
              )}
              <Sun className="relative z-10 w-3.5 h-3.5" />
            </button>
            <button
              onClick={() => onToggleTheme(true)}
              title="深色月光模式"
              className={`relative flex-1 w-full py-1.5 rounded-full flex items-center justify-center cursor-pointer ${
                dark ? 'text-white' : 'text-[var(--text-tertiary)]'
              }`}
            >
              {dark && (
                <motion.span
                  layoutId={isMobile ? 'theme-thumb-mob' : 'theme-thumb'}
                  transition={{ type: 'spring', stiffness: 520, damping: 34 }}
                  className="absolute inset-0 rounded-full bg-[#2563EB] shadow-sm"
                />
              )}
              <Moon className="relative z-10 w-3.5 h-3.5" />
            </button>
          </div>

          {/* User Profile Card */}
          {user.authenticated ? (
            <div
              className={`rounded-2xl bg-white/65 dark:bg-white/6 border border-white/70 dark:border-white/10 p-2.5 flex items-center ${
                isCol ? 'justify-center' : 'justify-between gap-2'
              }`}
            >
              <div className="flex items-center gap-2.5 min-w-0">
                <div
                  className={`w-8 h-8 rounded-full flex items-center justify-center shrink-0 text-white shadow-sm ${
                    user.role === 'admin'
                      ? 'bg-gradient-to-br from-amber-400 to-orange-500'
                      : 'bg-gradient-to-br from-blue-500 to-indigo-500'
                  }`}
                >
                  {user.role === 'admin' ? (
                    <ShieldCheck className="w-4 h-4" />
                  ) : (
                    <UserIcon className="w-4 h-4" />
                  )}
                </div>
                {!isCol && (
                  <div className="min-w-0">
                    <div className="text-[13px] font-semibold truncate">
                      {user.display_name || user.username}
                    </div>
                    <div className="text-[10px] text-[var(--text-tertiary)]">
                      {user.role === 'admin' ? '管理员 · 全权配置' : '普通用户'}
                    </div>
                  </div>
                )}
              </div>
              {!isCol && (
                <motion.button
                  whileTap={{ scale: 0.9 }}
                  onClick={onLogout}
                  title="退出登录"
                  className="p-1.5 rounded-lg text-[var(--text-tertiary)] hover:text-rose-500 hover:bg-rose-500/10 cursor-pointer"
                >
                  <LogOut className="w-3.5 h-3.5" />
                </motion.button>
              )}
            </div>
          ) : (
            <motion.button
              whileHover={{ y: -1 }}
              whileTap={{ scale: 0.97 }}
              onClick={() => {
                onOpenAuth();
                if (isMobile) onCloseMobile();
              }}
              className={`w-full rounded-2xl bg-white/75 dark:bg-white/8 hover:bg-white dark:hover:bg-white/12 border border-white/80 dark:border-white/10 p-2.5 flex items-center ${
                isCol ? 'justify-center' : 'gap-2.5'
              } cursor-pointer shadow-xs`}
            >
              <div className="w-8 h-8 rounded-full bg-gradient-to-br from-sky-400 to-blue-600 text-white flex items-center justify-center shrink-0">
                <LogIn className="w-4 h-4" />
              </div>
              {!isCol && (
                <div className="text-left min-w-0">
                  <div className="text-[13px] font-semibold truncate">登录 / 注册</div>
                  <div className="text-[10px] text-[var(--text-tertiary)]">当前为游客搜片模式</div>
                </div>
              )}
            </motion.button>
          )}
        </div>
      </div>
    );
  };

  return (
    <>
      {/* Desktop Sidebar */}
      <motion.aside
        animate={{ width: collapsed ? 76 : 232 }}
        transition={{ type: 'spring', stiffness: 360, damping: 32 }}
        className="hidden md:block shrink-0 h-screen sticky top-0 sidebar-glass z-30"
      >
        {renderContent(false)}
      </motion.aside>

      {/* Mobile Drawer */}
      <AnimatePresence>
        {mobileOpen && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 md:hidden bg-black/40 backdrop-blur-sm"
            onClick={onCloseMobile}
          >
            <motion.aside
              initial={{ x: -260 }}
              animate={{ x: 0 }}
              exit={{ x: -260 }}
              transition={{ type: 'spring', stiffness: 380, damping: 34 }}
              onClick={(e) => e.stopPropagation()}
              className="w-[248px] h-full sidebar-glass"
            >
              {renderContent(true)}
            </motion.aside>
          </motion.div>
        )}
      </AnimatePresence>
    </>
  );
};
