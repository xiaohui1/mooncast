import React from 'react';
import { Clock, Compass, Search, Film, User as UserIcon } from 'lucide-react';
import type { NavTab, UserMe } from '../types';

interface MobileBottomNavProps {
  active: NavTab;
  user: UserMe;
  onSelectTab: (tab: NavTab) => void;
  onOpenAuth: () => void;
}

const TABS: { id: NavTab; label: string; icon: React.ComponentType<{ className?: string }>; requireAuth?: boolean }[] = [
  { id: 'home', label: '首页', icon: Compass },
  { id: 'explore', label: '搜片', icon: Search },
  { id: 'library', label: '影库', icon: Film, requireAuth: true },
  { id: 'history', label: '历史', icon: Clock, requireAuth: true },
  { id: 'mine', label: '我的', icon: UserIcon },
];

export const MobileBottomNav: React.FC<MobileBottomNavProps> = ({ active, user, onSelectTab, onOpenAuth }) => {
  return (
    <nav
      className="md:hidden fixed bottom-3 left-3 right-3 z-40 transform-gpu will-change-transform rounded-full bg-white/85 dark:bg-slate-900/85 backdrop-blur-2xl shadow-lg shadow-slate-900/10 border border-black/5 dark:border-white/10 px-2 py-1.5"
      aria-label="主导航"
    >
      <div className="flex items-stretch justify-between gap-0.5">
        {TABS.map((it) => {
          const Icon = it.icon;
          const isActive =
            it.id === active ||
            (it.id === 'library' && active === 'subscriptions') ||
            (it.id === 'mine' && active === 'settings');
          const locked = Boolean(it.requireAuth && !user.authenticated);
          return (
            <button
              key={it.id}
              type="button"
              onClick={() => {
                if (locked) {
                  onOpenAuth();
                  return;
                }
                onSelectTab(it.id);
              }}
              className={`flex-1 min-w-0 flex flex-col items-center justify-center gap-0.5 py-1.5 rounded-2xl transition-colors cursor-pointer ${
                isActive ? 'bg-[#2563EB]/12 text-[#2563EB]' : 'text-[var(--text-secondary)]'
              }`}
            >
              <Icon className={`w-[22px] h-[22px] ${isActive ? 'text-[#2563EB]' : ''}`} />
              <span className={`text-[11px] font-medium leading-none ${isActive ? 'text-[#2563EB]' : ''}`}>
                {it.label}
              </span>
            </button>
          );
        })}
      </div>
    </nav>
  );
};