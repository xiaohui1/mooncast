import React, { useCallback, useEffect, useState } from 'react';
import { motion } from 'framer-motion';
import { ArrowRight, Lock, RefreshCw, ShieldCheck, User, X } from 'lucide-react';
import { api } from '../api';
import { syncNativeAuthToken } from '../utils/nativeBridge';
import type { UserMe } from '../types';
import { MacSegmented } from './MacControls';

interface AuthModalProps {
  allowRegister: boolean;
  hint?: string;
  closable?: boolean;
  nativeShell?: boolean;
  onNativeSettings?: () => void;
  onClose: () => void;
  onSuccess: (user: UserMe) => void;
}

export const AuthModal: React.FC<AuthModalProps> = ({
  allowRegister,
  hint,
  closable = true,
  nativeShell = false,
  onNativeSettings,
  onClose,
  onSuccess,
}) => {
  const [mode, setMode] = useState<'login' | 'register'>('login');
  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [captchaId, setCaptchaId] = useState('');
  const [captchaImg, setCaptchaImg] = useState('');
  const [captchaCode, setCaptchaCode] = useState('');
  const [loadingCaptcha, setLoadingCaptcha] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [shakeKey, setShakeKey] = useState(0);

  const loadCaptcha = useCallback(async () => {
    setLoadingCaptcha(true);
    try {
      const res = await api.getAuthCaptcha();
      setCaptchaId(res.captcha_id);
      setCaptchaImg(res.image_data);
      setCaptchaCode('');
    } catch {
      setError('获取图形验证码失败，请点击刷新重试');
    } finally {
      setLoadingCaptcha(false);
    }
  }, []);

  useEffect(() => {
    if (mode === 'register') {
      loadCaptcha();
    }
  }, [mode, loadCaptcha]);

  useEffect(() => {
    if (!closable) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [closable, onClose]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password.trim() || loading) return;
    if (mode === 'register' && !captchaCode.trim()) {
      setError('请输入图形验证码');
      setShakeKey((k) => k + 1);
      return;
    }
    setLoading(true);
    setError('');
    try {
      const res =
        mode === 'login'
          ? await api.login(username.trim(), password)
          : await api.register(username.trim(), displayName.trim(), password, captchaId, captchaCode.trim());
      if (res.token) syncNativeAuthToken(res.token);
      onSuccess({
        authenticated: true,
        id: res.id,
        username: res.username,
        display_name: res.display_name,
        role: res.role,
        allow_register: allowRegister,
      });
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : '操作失败');
      setShakeKey((k) => k + 1);
      if (mode === 'register') {
        loadCaptcha();
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      exit={{ opacity: 0 }}
      className="fixed inset-0 z-[70] flex items-center justify-center p-4 bg-black/35 dark:bg-black/65 backdrop-blur-xl"
      onClick={(e) => {
        if (closable && e.target === e.currentTarget) onClose();
      }}
    >
      <motion.div
        key={shakeKey}
        initial={{ opacity: 0, y: 20, scale: 0.94 }}
        animate={{
          opacity: 1,
          y: 0,
          scale: 1,
          x: shakeKey > 0 ? [0, -8, 8, -6, 6, 0] : 0,
        }}
        exit={{ opacity: 0, y: 14, scale: 0.95 }}
        transition={{ type: 'spring', stiffness: 400, damping: 30, x: { duration: 0.36 } }}
        className="relative w-full max-w-[390px] glass-sheet rounded-[28px] p-7 flex flex-col items-center"
      >
        {closable && (
          <motion.button
            whileTap={{ scale: 0.9 }}
            onClick={onClose}
            className="absolute top-4 right-4 w-8 h-8 rounded-full subtle-chip subtle-chip-hover flex items-center justify-center text-[var(--text-secondary)] cursor-pointer"
          >
            <X className="w-4 h-4" />
          </motion.button>
        )}

        <div className="w-12 h-12 rounded-2xl bg-gradient-to-br from-[#3B82F6] to-[#2563EB] shadow-lg shadow-blue-500/30 flex items-center justify-center">
          <svg viewBox="0 0 32 32" className="w-6 h-6" fill="none">
            <path
              d="M21.5 19.8A8.5 8.5 0 0 1 12.2 10.5c0-1.6.45-3.1 1.24-4.38A9.5 9.5 0 1 0 25.88 18.56 8.45 8.45 0 0 1 21.5 19.8Z"
              fill="#FFFFFF"
            />
            <circle cx="22.5" cy="9.5" r="2.1" fill="#93C5FD" />
          </svg>
        </div>

        <h2 className="mt-3 text-[20px] font-bold tracking-tight">月映 · MoonCast</h2>
        <p className="mt-1 text-[12px] text-[var(--text-secondary)] text-center text-balance leading-relaxed">
          {hint || '登录后解锁专属影库、观影进度、剧集追更与一起看'}
        </p>

        {allowRegister && (
          <div className="w-full mt-5">
            <MacSegmented
              layoutId="auth-mode-seg"
              fullWidth
              value={mode}
              onChange={(v) => {
                setMode(v);
                setError('');
              }}
              options={[
                { id: 'login', label: '账号登录' },
                { id: 'register', label: '注册新用户' },
              ]}
            />
          </div>
        )}

        <form onSubmit={submit} className="w-full mt-4 space-y-2.5">
          <div className="subtle-chip rounded-2xl px-3.5 py-2.5 flex items-center gap-2 focus-within:ring-2 focus-within:ring-[#2563EB]/45 transition-shadow">
            <User className="w-4 h-4 text-[var(--text-tertiary)] shrink-0" />
            <input
              type="text"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full bg-transparent text-[14px] outline-none"
              placeholder="输入用户名"
              autoFocus
            />
          </div>

          {mode === 'register' && (
            <motion.div
              initial={{ opacity: 0, height: 0 }}
              animate={{ opacity: 1, height: 'auto' }}
              className="subtle-chip rounded-2xl px-3.5 py-2.5 flex items-center gap-2 focus-within:ring-2 focus-within:ring-[#2563EB]/45"
            >
              <span className="text-[12px] text-[var(--text-tertiary)] w-8 shrink-0">昵称</span>
              <input
                type="text"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                className="w-full bg-transparent text-[14px] outline-none"
                placeholder="显示昵称（可选）"
              />
            </motion.div>
          )}

          <div className="subtle-chip rounded-2xl pl-3.5 pr-1.5 py-1.5 flex items-center gap-2 focus-within:ring-2 focus-within:ring-[#2563EB]/45 transition-shadow">
            <Lock className="w-4 h-4 text-[var(--text-tertiary)] shrink-0" />
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full bg-transparent text-[14px] outline-none py-1"
              placeholder={mode === 'login' ? '输入登录密码' : '设置密码（至少 4 位）'}
            />
            {mode === 'login' && (
              <motion.button
                whileTap={{ scale: 0.9 }}
                type="submit"
                disabled={loading || !username.trim() || !password}
                className="w-8 h-8 rounded-xl bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white flex items-center justify-center disabled:opacity-35 shadow-sm cursor-pointer shrink-0"
              >
                <ArrowRight className="w-4 h-4" />
              </motion.button>
            )}
          </div>

          {mode === 'register' && (
            <motion.div
              initial={{ opacity: 0, height: 0 }}
              animate={{ opacity: 1, height: 'auto' }}
              className="space-y-2.5"
            >
              <div className="flex items-center gap-2">
                <div className="flex-1 subtle-chip rounded-2xl px-3.5 py-2 flex items-center gap-2 focus-within:ring-2 focus-within:ring-[#2563EB]/45">
                  <ShieldCheck className="w-4 h-4 text-[var(--text-tertiary)] shrink-0" />
                  <input
                    type="text"
                    maxLength={6}
                    value={captchaCode}
                    onChange={(e) => setCaptchaCode(e.target.value.toUpperCase())}
                    className="w-full bg-transparent text-[14px] tracking-widest uppercase outline-none"
                    placeholder="输入验证码"
                  />
                </div>
                <button
                  type="button"
                  onClick={loadCaptcha}
                  disabled={loadingCaptcha}
                  title="点击刷新图形验证码"
                  className="relative h-[42px] w-[124px] rounded-xl overflow-hidden border border-[var(--border-hairline)] bg-slate-100 shrink-0 cursor-pointer flex items-center justify-center"
                >
                  {captchaImg ? (
                    <img src={captchaImg} alt="图形验证码" className="w-full h-full object-cover select-none" />
                  ) : (
                    <RefreshCw className={`w-4 h-4 text-slate-400 ${loadingCaptcha ? 'animate-spin' : ''}`} />
                  )}
                </button>
              </div>
              <motion.button
                whileTap={{ scale: 0.98 }}
                type="submit"
                disabled={loading || !username.trim() || !password || !captchaCode.trim()}
                className="w-full py-2.5 rounded-2xl bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white text-[14px] font-semibold flex items-center justify-center gap-1.5 disabled:opacity-35 shadow-sm cursor-pointer"
              >
                {loading ? '注册中...' : '验证并注册账号'}
                <ArrowRight className="w-4 h-4" />
              </motion.button>
            </motion.div>
          )}

          {error && <p className="text-[12px] text-rose-500 text-center pt-1">{error}</p>}
        </form>
        {!allowRegister && (
          <p className="mt-4 text-[11px] text-[var(--text-tertiary)] text-center">
            仅限管理员开通的账号登录
          </p>
        )}
        {!closable && nativeShell && onNativeSettings && (
          <button
            type="button"
            onClick={onNativeSettings}
            className="mt-3 px-3.5 py-1.5 rounded-full subtle-chip subtle-chip-hover text-[12px] text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
          >
            配置服务器连接
          </button>
        )}
      </motion.div>
    </motion.div>
  );
};
