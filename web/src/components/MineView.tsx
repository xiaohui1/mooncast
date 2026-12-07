import React from 'react';
import { Shield, SlidersHorizontal, LogIn, LogOut, KeyRound } from 'lucide-react';
import type { NavTab, UserMe } from '../types';
import { AndroidClientCard } from './AndroidClientCard';
import { HistoryView } from './HistoryView';
import type { TheaterInput } from './PreviewTheater';

interface MineViewProps {
  user: UserMe;
  nativeShell: boolean;
  onNavigate: (tab: NavTab) => void;
  onOpenAuth: () => void;
  onOpenChangePassword?: () => void;
  onLogout?: () => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  onPlayHistory: (input: TheaterInput) => void;
  onNeedSwitchSource?: Parameters<typeof HistoryView>[0]['onNeedSwitchSource'];
}

export const MineView: React.FC<MineViewProps> = ({
  user,
  nativeShell,
  onNavigate,
  onOpenAuth,
  onOpenChangePassword,
  onLogout,
  onNotify,
  onPlayHistory,
  onNeedSwitchSource,
}) => {
  return (
    <div className="space-y-5">
      <div className="bento-card rounded-[22px] p-4 flex flex-wrap items-center gap-3">
        <div
          className={`w-12 h-12 rounded-2xl flex items-center justify-center text-white text-sm font-bold shrink-0 ${
            user.authenticated && user.role === 'admin'
              ? 'bg-gradient-to-br from-amber-400 to-orange-500'
              : 'bg-gradient-to-br from-[#3B82F6] to-indigo-600'
          }`}
        >
          {user.authenticated && user.role === 'admin' ? <Shield className="w-5 h-5" /> : '月'}
        </div>
        <div className="flex-1 min-w-[140px]">
          {user.authenticated ? (
            <>
              <div className="text-[15px] font-bold truncate">{user.display_name || user.username}</div>
              <div className="text-[12px] text-[var(--text-secondary)]">
                {user.role === 'admin' ? '管理员' : '已登录 · 多端同步已开启'}
              </div>
            </>
          ) : (
            <>
              <div className="text-[15px] font-bold">游客模式</div>
              <div className="text-[12px] text-[var(--text-secondary)]">登录后可同步影库、追更与观看历史</div>
            </>
          )}
        </div>
        {!user.authenticated && (
          <button
            type="button"
            onClick={onOpenAuth}
            className="px-3 py-1.5 rounded-xl bg-[#2563EB] text-white text-xs font-semibold inline-flex items-center gap-1.5 cursor-pointer shrink-0"
          >
            <LogIn className="w-3.5 h-3.5" /> 登录
          </button>
        )}
        {user.authenticated && (onOpenChangePassword || onLogout) && (
          <div className="flex flex-wrap items-center gap-2 shrink-0 max-w-full">
            {onOpenChangePassword && (
              <button
                type="button"
                onClick={onOpenChangePassword}
                className="min-h-[38px] md:min-h-[32px] px-3 py-1.5 rounded-xl subtle-chip subtle-chip-hover text-xs font-medium inline-flex items-center gap-1.5 cursor-pointer shrink-0"
              >
                <KeyRound className="w-3.5 h-3.5 text-[#2563EB]" /> 修改密码
              </button>
            )}
            {onLogout && (
              <button
                type="button"
                onClick={onLogout}
                className="min-h-[38px] md:min-h-[32px] px-3 py-1.5 rounded-xl subtle-chip text-xs font-medium text-rose-600 dark:text-rose-400 hover:bg-rose-500/12 hover:border-rose-500/25 active:bg-rose-500/15 transition-colors inline-flex items-center gap-1.5 cursor-pointer shrink-0"
              >
                <LogOut className="w-3.5 h-3.5" /> 退出登录
              </button>
            )}
          </div>
        )}
      </div>

      {nativeShell && <AndroidClientCard onNotify={onNotify} />}

      {user.authenticated && user.role === 'admin' && (
        <button
          type="button"
          onClick={() => onNavigate('settings')}
          className="w-full bento-card rounded-[22px] px-4 py-3.5 flex items-center gap-3 text-left cursor-pointer hover:border-[#2563EB]/30 transition-colors"
        >
          <SlidersHorizontal className="w-5 h-5 text-[#2563EB]" />
          <span className="flex-1 text-[14px] font-semibold">管理后台</span>
          <span className="text-[11px] text-[var(--text-tertiary)]">仅管理员</span>
        </button>
      )}

      {user.authenticated ? (
        <HistoryView onNotify={onNotify} onPlayHistory={onPlayHistory} onNeedSwitchSource={onNeedSwitchSource} />
      ) : (
        <div className="bento-card rounded-[22px] p-5 text-center text-[13px] text-[var(--text-secondary)]">
          登录后可在本页查看观看历史并一键续播
        </div>
      )}
    </div>
  );
};