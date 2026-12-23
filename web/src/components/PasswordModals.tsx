import React, { useEffect, useState } from 'react';
import { AnimatePresence, motion } from 'framer-motion';
import { Eye, EyeOff, KeyRound, X } from 'lucide-react';
import { api } from '../api';
import type { AdminUser } from '../types';
import { MacButton } from './MacControls';

interface PasswordFieldProps {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  show: boolean;
  onToggleShow: () => void;
  autoComplete: string;
  disabled?: boolean;
}

function PasswordField({
  id,
  label,
  value,
  onChange,
  show,
  onToggleShow,
  autoComplete,
  disabled,
}: PasswordFieldProps) {
  return (
    <div>
      <label htmlFor={id} className="block text-[12px] font-medium text-[var(--text-secondary)] mb-1.5">
        {label}
      </label>
      <div className="relative">
        <input
          id={id}
          type={show ? 'text' : 'password'}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          autoComplete={autoComplete}
          disabled={disabled}
          className="w-full rounded-xl border border-[var(--border-hairline)] bg-white/60 dark:bg-white/5 px-3 py-2.5 pr-10 text-[13px] text-[var(--text-primary)] outline-none focus:border-[#2563EB] focus:ring-2 focus:ring-[#2563EB]/20 disabled:opacity-50"
        />
        <button
          type="button"
          onClick={onToggleShow}
          disabled={disabled}
          tabIndex={-1}
          className="absolute right-2 top-1/2 -translate-y-1/2 p-1.5 rounded-lg text-[var(--text-secondary)] hover:text-[var(--text-primary)] disabled:opacity-50"
          aria-label={show ? '隐藏密码' : '显示密码'}
        >
          {show ? <EyeOff size={16} /> : <Eye size={16} />}
        </button>
      </div>
    </div>
  );
}

interface ModalShellProps {
  open: boolean;
  submitting: boolean;
  onClose: () => void;
  title: string;
  subtitle?: string;
  errorMsg: string;
  onSubmit: (e: React.FormEvent) => void;
  children: React.ReactNode;
  footer: React.ReactNode;
}

function ModalShell({
  open,
  submitting,
  onClose,
  title,
  subtitle,
  errorMsg,
  onSubmit,
  children,
  footer,
}: ModalShellProps) {
  useEffect(() => {
    if (!open || submitting) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, submitting, onClose]);

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.18 }}
          className="fixed inset-0 z-[70] bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
          onClick={() => {
            if (!submitting) onClose();
          }}
        >
          <motion.div
            initial={{ opacity: 0, scale: 0.96, y: 8 }}
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.96, y: 8 }}
            transition={{ type: 'spring', stiffness: 420, damping: 32 }}
            className="w-full max-w-md max-h-[90dvh] overflow-y-auto rounded-3xl glass-sheet border border-[var(--border-hairline)] p-6 shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3 mb-5">
              <div className="flex items-start gap-3 min-w-0">
                <div className="shrink-0 w-10 h-10 rounded-2xl bg-[#2563EB]/10 text-[#2563EB] flex items-center justify-center">
                  <KeyRound size={18} />
                </div>
                <div className="min-w-0">
                  <h2 className="text-[17px] font-semibold text-[var(--text-primary)]">{title}</h2>
                  {subtitle && (
                    <p className="mt-0.5 text-[12px] text-[var(--text-secondary)] truncate">{subtitle}</p>
                  )}
                </div>
              </div>
              <button
                type="button"
                onClick={onClose}
                disabled={submitting}
                className="shrink-0 p-2 rounded-xl text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-50"
                aria-label="关闭"
              >
                <X size={18} />
              </button>
            </div>

            <form onSubmit={onSubmit} className="space-y-4">
              {children}
              {errorMsg && (
                <p className="text-[12px] text-rose-500 leading-relaxed" role="alert">
                  {errorMsg}
                </p>
              )}
              <div className="flex items-center justify-end gap-2 pt-2">{footer}</div>
            </form>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}

export interface ChangePasswordModalProps {
  open: boolean;
  username?: string;
  onClose: () => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export function ChangePasswordModal({ open, username, onClose, onNotify }: ChangePasswordModalProps) {
  const [curPwd, setCurPwd] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [showCur, setShowCur] = useState(false);
  const [showNew, setShowNew] = useState(false);
  const [showConfirm, setShowConfirm] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (!open) return;
    setCurPwd('');
    setNewPwd('');
    setConfirmPwd('');
    setShowCur(false);
    setShowNew(false);
    setShowConfirm(false);
    setSubmitting(false);
    setErrorMsg('');
  }, [open]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!curPwd) {
      setErrorMsg('请输入当前密码');
      return;
    }
    if (newPwd.trim().length < 4) {
      setErrorMsg('新密码至少需要 4 位');
      return;
    }
    if (newPwd !== confirmPwd) {
      setErrorMsg('两次输入的新密码不一致');
      return;
    }
    setErrorMsg('');
    setSubmitting(true);
    try {
      await api.changePassword(curPwd, newPwd);
      onNotify('账号密码已修改');
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : '修改密码失败';
      setErrorMsg(msg);
      onNotify(msg, 'error');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <ModalShell
      open={open}
      submitting={submitting}
      onClose={onClose}
      title="修改账号密码"
      subtitle={username ? `当前账号：@${username}` : undefined}
      errorMsg={errorMsg}
      onSubmit={handleSubmit}
      footer={
        <>
          <MacButton type="button" onClick={onClose} disabled={submitting}>
            取消
          </MacButton>
          <MacButton type="submit" variant="primary" disabled={submitting}>
            {submitting ? '保存中...' : '确认修改'}
          </MacButton>
        </>
      }
    >
      <PasswordField
        id="change-cur-pwd"
        label="当前密码"
        value={curPwd}
        onChange={setCurPwd}
        show={showCur}
        onToggleShow={() => setShowCur((v) => !v)}
        autoComplete="current-password"
        disabled={submitting}
      />
      <PasswordField
        id="change-new-pwd"
        label="新密码（至少 4 位）"
        value={newPwd}
        onChange={setNewPwd}
        show={showNew}
        onToggleShow={() => setShowNew((v) => !v)}
        autoComplete="new-password"
        disabled={submitting}
      />
      <PasswordField
        id="change-confirm-pwd"
        label="确认新密码"
        value={confirmPwd}
        onChange={setConfirmPwd}
        show={showConfirm}
        onToggleShow={() => setShowConfirm((v) => !v)}
        autoComplete="new-password"
        disabled={submitting}
      />
    </ModalShell>
  );
}

export interface AdminEditUserModalProps {
  open: boolean;
  targetUser: AdminUser | null;
  onClose: () => void;
  onSaved?: () => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export function AdminEditUserModal({
  open,
  targetUser,
  onClose,
  onSaved,
  onNotify,
}: AdminEditUserModalProps) {
  const [username, setUsername] = useState('');
  const [displayNameInput, setDisplayNameInput] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [showNew, setShowNew] = useState(false);
  const [showConfirm, setShowConfirm] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (!open || !targetUser) return;
    setUsername(targetUser.username || '');
    setDisplayNameInput(targetUser.display_name || '');
    setNewPwd('');
    setConfirmPwd('');
    setShowNew(false);
    setShowConfirm(false);
    setSubmitting(false);
    setErrorMsg('');
  }, [open, targetUser]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!targetUser) return;
    const trimmedUser = username.trim();
    const trimmedDisplay = displayNameInput.trim();
    if (!trimmedUser) {
      setErrorMsg('用户名不能为空');
      return;
    }
    const wantPasswordChange = newPwd.length > 0 || confirmPwd.length > 0;
    if (wantPasswordChange) {
      if (newPwd.trim().length < 4) {
        setErrorMsg('新密码至少需要 4 位');
        return;
      }
      if (newPwd !== confirmPwd) {
        setErrorMsg('两次输入的新密码不一致');
        return;
      }
    }
    const payload: { username?: string; display_name?: string; new_password?: string } = {};
    if (trimmedUser !== targetUser.username) {
      payload.username = trimmedUser;
    }
    if (trimmedDisplay && trimmedDisplay !== (targetUser.display_name || '')) {
      payload.display_name = trimmedDisplay;
    }
    if (wantPasswordChange) {
      payload.new_password = newPwd;
    }
    if (Object.keys(payload).length === 0) {
      onNotify('未检测到任何修改');
      onClose();
      return;
    }
    setErrorMsg('');
    setSubmitting(true);
    try {
      await api.adminPatchUser(targetUser.id, payload);
      onNotify(`已更新用户 ${trimmedDisplay || trimmedUser} 的信息`);
      onSaved?.();
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : '更新用户信息失败';
      setErrorMsg(msg);
      onNotify(msg, 'error');
    } finally {
      setSubmitting(false);
    }
  };

  const visible = open && !!targetUser;
  const headerName = targetUser?.display_name || targetUser?.username || '';

  return (
    <ModalShell
      open={visible}
      submitting={submitting}
      onClose={onClose}
      title="编辑用户信息"
      subtitle={targetUser ? `${headerName} (@${targetUser.username})` : undefined}
      errorMsg={errorMsg}
      onSubmit={handleSubmit}
      footer={
        <>
          <MacButton type="button" onClick={onClose} disabled={submitting}>
            取消
          </MacButton>
          <MacButton type="submit" variant="primary" disabled={submitting}>
            {submitting ? '保存中...' : '保存修改'}
          </MacButton>
        </>
      }
    >
      <div>
        <label htmlFor="edit-user-username" className="block text-[12px] font-medium text-[var(--text-secondary)] mb-1.5">
          用户名（登录账号）
        </label>
        <input
          id="edit-user-username"
          type="text"
          value={username}
          onChange={(e) => setUsername(e.target.value)}
          disabled={submitting}
          placeholder="请输入用户名"
          className="w-full rounded-xl border border-[var(--border-hairline)] bg-white/60 dark:bg-white/5 px-3 py-2.5 text-[13px] text-[var(--text-primary)] outline-none focus:border-[#2563EB] focus:ring-2 focus:ring-[#2563EB]/20 disabled:opacity-50"
        />
      </div>
      <div>
        <label htmlFor="edit-user-displayname" className="block text-[12px] font-medium text-[var(--text-secondary)] mb-1.5">
          名称（显示昵称）
        </label>
        <input
          id="edit-user-displayname"
          type="text"
          value={displayNameInput}
          onChange={(e) => setDisplayNameInput(e.target.value)}
          disabled={submitting}
          placeholder="请输入显示名称"
          className="w-full rounded-xl border border-[var(--border-hairline)] bg-white/60 dark:bg-white/5 px-3 py-2.5 text-[13px] text-[var(--text-primary)] outline-none focus:border-[#2563EB] focus:ring-2 focus:ring-[#2563EB]/20 disabled:opacity-50"
        />
      </div>
      <div className="pt-2 border-t border-[var(--border-hairline)] space-y-3">
        <PasswordField
          id="edit-new-pwd"
          label="新密码（留空则不修改，≥4 位）"
          value={newPwd}
          onChange={setNewPwd}
          show={showNew}
          onToggleShow={() => setShowNew((v) => !v)}
          autoComplete="new-password"
          disabled={submitting}
        />
        <PasswordField
          id="edit-confirm-pwd"
          label="确认新密码"
          value={confirmPwd}
          onChange={setConfirmPwd}
          show={showConfirm}
          onToggleShow={() => setShowConfirm((v) => !v)}
          autoComplete="new-password"
          disabled={submitting}
        />
        <p className="text-[11px] text-[var(--text-secondary)] leading-relaxed">
          密码留空时默认不修改；如修改用户名，建议通知对方使用新用户名重新登录。
        </p>
      </div>
    </ModalShell>
  );
}

export const AdminResetPasswordModal = AdminEditUserModal;
