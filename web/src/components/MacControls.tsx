import React from 'react';
import { motion } from 'framer-motion';

export interface SegmentedOption<T extends string> {
  id: T;
  label: string;
  icon?: React.ReactNode;
}

interface MacSegmentedProps<T extends string> {
  options: SegmentedOption<T>[];
  value: T;
  onChange: (val: T) => void;
  layoutId: string;
  size?: 'sm' | 'md';
  fullWidth?: boolean;
  darkSurface?: boolean;
}

export function MacSegmented<T extends string>({
  options,
  value,
  onChange,
  layoutId,
  size = 'md',
  fullWidth = false,
  darkSurface = false,
}: MacSegmentedProps<T>) {
  return (
    <div
      className={`p-1 rounded-full inline-flex items-center gap-0.5 ${
        fullWidth ? 'w-full' : ''
      } ${
        darkSurface
          ? 'bg-white/10 border border-white/15'
          : 'subtle-chip'
      }`}
    >
      {options.map((opt) => {
        const active = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            onClick={() => onChange(opt.id)}
            className={`relative ${fullWidth ? 'flex-1 justify-center' : ''} ${
              size === 'sm' ? 'px-2.5 py-1 text-[11px]' : 'px-3.5 py-1.5 text-[12px]'
            } rounded-full font-medium inline-flex items-center gap-1.5 transition-colors cursor-pointer select-none ${
              active
                ? darkSurface
                  ? 'text-white'
                  : 'text-[#2563EB] dark:text-white'
                : darkSurface
                ? 'text-white/65 hover:text-white'
                : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
            }`}
          >
            {active && (
              <motion.span
                layoutId={layoutId}
                transition={{ type: 'spring', stiffness: 520, damping: 36 }}
                className={`absolute inset-0 rounded-full ${
                  darkSurface
                    ? 'bg-[#0A84FF] shadow-sm'
                    : 'bg-white dark:bg-[#0A84FF] shadow-sm border border-black/5 dark:border-transparent'
                }`}
              />
            )}
            {opt.icon && <span className="relative z-10 inline-flex">{opt.icon}</span>}
            <span className="relative z-10 whitespace-nowrap">{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
}

interface MacSwitchProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
}

export const MacSwitch: React.FC<MacSwitchProps> = ({ checked, onChange, disabled }) => {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`relative w-[44px] h-[26px] rounded-full p-[3px] transition-colors duration-200 cursor-pointer shrink-0 ${
        checked ? 'bg-[#34C759]' : 'bg-slate-400/35 dark:bg-white/15'
      } ${disabled ? 'opacity-50 cursor-not-allowed' : ''}`}
    >
      <motion.span
        layout
        transition={{ type: 'spring', stiffness: 560, damping: 32 }}
        className={`block w-5 h-5 rounded-full bg-white shadow-md ${
          checked ? 'ml-auto' : 'mr-auto'
        }`}
      />
    </button>
  );
};

interface MacButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: 'primary' | 'secondary' | 'danger';
  size?: 'sm' | 'md';
}

export const MacButton: React.FC<MacButtonProps> = ({
  variant = 'secondary',
  size = 'md',
  className = '',
  children,
  ...rest
}) => {
  const base =
    size === 'sm'
      ? 'px-3 py-1.5 rounded-xl text-[12px]'
      : 'px-4 py-2 rounded-full text-[13px]';
  const style =
    variant === 'primary'
      ? 'bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white shadow-sm shadow-blue-500/25 hover:brightness-105'
      : variant === 'danger'
      ? 'bg-rose-500/12 text-rose-500 border border-rose-500/20 hover:bg-rose-500/20'
      : 'subtle-chip subtle-chip-hover text-[var(--text-primary)]';

  return (
    <motion.button
      whileHover={{ y: -1 }}
      whileTap={{ scale: 0.96 }}
      transition={{ type: 'spring', stiffness: 500, damping: 32 }}
      className={`${base} ${style} font-medium inline-flex items-center justify-center gap-1.5 whitespace-nowrap shrink-0 cursor-pointer disabled:opacity-45 disabled:pointer-events-none transition-colors ${className}`}
      {...(rest as Record<string, unknown>)}
    >
      {children}
    </motion.button>
  );
};
