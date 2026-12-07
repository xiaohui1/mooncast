import React, { useRef, useState } from 'react';
import { RefreshCw } from 'lucide-react';

interface MobilePullToRefreshProps {
  disabled?: boolean;
  onRefresh: () => Promise<void> | void;
  children: React.ReactNode;
}

const TRIGGER_PX = 58;
const MAX_PULL_PX = 96;
const RELEASE_TRANSITION = 'transform 240ms cubic-bezier(0.22, 1, 0.36, 1)';

function hasScrolledAncestor(el: HTMLElement | null): boolean {
  let cur: HTMLElement | null = el;
  while (cur && cur !== document.body && cur !== document.documentElement) {
    if (cur.scrollTop > 1) return true;
    cur = cur.parentElement;
  }
  return false;
}

export const MobilePullToRefresh: React.FC<MobilePullToRefreshProps> = ({
  disabled = false,
  onRefresh,
  children,
}) => {
  const [phase, setPhase] = useState<'idle' | 'pulling' | 'ready' | 'refreshing'>('idle');
  const contentRef = useRef<HTMLDivElement | null>(null);
  const indicatorRef = useRef<HTMLDivElement | null>(null);
  const iconRef = useRef<SVGSVGElement | null>(null);
  const pullYRef = useRef(0);
  const phaseRef = useRef<'idle' | 'pulling' | 'ready' | 'refreshing'>('idle');
  const startRef = useRef<{ x: number; y: number; active: boolean } | null>(null);

  const updatePhase = (next: 'idle' | 'pulling' | 'ready' | 'refreshing') => {
    if (phaseRef.current !== next) {
      phaseRef.current = next;
      setPhase(next);
    }
  };

  const getScrollTop = () =>
    window.scrollY || document.documentElement.scrollTop || document.body.scrollTop || 0;

  const applyGpuTransform = (y: number, animate: boolean) => {
    pullYRef.current = y;
    const content = contentRef.current;
    const indicator = indicatorRef.current;
    const icon = iconRef.current;
    if (content) {
      if (y > 0.5) {
        content.style.transition = animate ? RELEASE_TRANSITION : 'none';
        content.style.transform = `translate3d(0, ${y.toFixed(1)}px, 0)`;
      } else {
        content.style.transition = animate ? RELEASE_TRANSITION : '';
        content.style.transform = '';
      }
    }
    if (indicator) {
      indicator.style.transition = animate ? `${RELEASE_TRANSITION}, opacity 180ms ease-out` : 'none';
      indicator.style.opacity = y > 4 ? `${Math.min(1, y / 34).toFixed(2)}` : '0';
      indicator.style.transform = `translate3d(-50%, ${(y - 40).toFixed(1)}px, 0)`;
    }
    if (icon && phaseRef.current !== 'refreshing') {
      icon.style.transform = `rotate(${Math.min(220, y * 3.2).toFixed(0)}deg)`;
    }
  };

  const handleTouchStart = (e: React.TouchEvent<HTMLDivElement>) => {
    if (disabled || phaseRef.current === 'refreshing') return;
    if (typeof window === 'undefined' || window.innerWidth >= 768) return;
    if (e.touches.length !== 1) return;
    if (getScrollTop() > 2) return;
    const target = e.target as HTMLElement | null;
    if (target?.closest('[role="dialog"], .fixed.inset-0, input, textarea, select')) return;
    if (hasScrolledAncestor(target)) return;
    startRef.current = { x: e.touches[0].clientX, y: e.touches[0].clientY, active: false };
  };

  const handleTouchMove = (e: React.TouchEvent<HTMLDivElement>) => {
    const start = startRef.current;
    if (!start || disabled || phaseRef.current === 'refreshing' || e.touches.length !== 1) return;
    if (getScrollTop() > 2) {
      startRef.current = null;
      if (pullYRef.current > 0) {
        applyGpuTransform(0, true);
        updatePhase('idle');
      }
      return;
    }
    const dx = e.touches[0].clientX - start.x;
    const dy = e.touches[0].clientY - start.y;
    if (!start.active) {
      if (dy < 8) return;
      if (Math.abs(dy) < Math.abs(dx) * 1.4) {
        startRef.current = null;
        return;
      }
      start.active = true;
    }
    if (dy <= 0) {
      applyGpuTransform(0, false);
      updatePhase('idle');
      return;
    }
    const damped = Math.min(MAX_PULL_PX, Math.pow(dy, 0.82) * 2.2);
    applyGpuTransform(damped, false);
    updatePhase(damped >= TRIGGER_PX ? 'ready' : 'pulling');
  };

  const handleTouchEnd = async () => {
    const start = startRef.current;
    startRef.current = null;
    if (!start?.active) return;
    if (pullYRef.current >= TRIGGER_PX) {
      updatePhase('refreshing');
      applyGpuTransform(48, true);
      const startedAt = Date.now();
      try {
        await onRefresh();
      } finally {
        const remain = Math.max(0, 340 - (Date.now() - startedAt));
        window.setTimeout(() => {
          applyGpuTransform(0, true);
          updatePhase('idle');
        }, remain);
      }
    } else {
      applyGpuTransform(0, true);
      updatePhase('idle');
    }
  };

  return (
    <div
      className="relative"
      onTouchStart={handleTouchStart}
      onTouchMove={handleTouchMove}
      onTouchEnd={handleTouchEnd}
      onTouchCancel={() => {
        startRef.current = null;
        if (phaseRef.current !== 'refreshing') {
          applyGpuTransform(0, true);
          updatePhase('idle');
        }
      }}
    >
      <div
        ref={indicatorRef}
        className="md:hidden pointer-events-none absolute top-0 left-1/2 z-20 will-change-transform select-none"
        style={{ opacity: 0, transform: 'translate3d(-50%, -40px, 0)' }}
        aria-live="polite"
      >
        <div className="inline-flex items-center gap-2 px-3.5 py-1.5 rounded-full bg-white/95 dark:bg-slate-900/95 border border-black/5 dark:border-white/10 shadow-md text-[12px] font-medium text-[var(--text-secondary)]">
          <RefreshCw
            ref={iconRef}
            className={`w-3.5 h-3.5 text-[#2563EB] ${phase === 'refreshing' ? 'animate-spin' : ''}`}
          />
          <span>
            {phase === 'refreshing' ? '正在刷新…' : phase === 'ready' ? '释放立即刷新' : '下拉刷新'}
          </span>
        </div>
      </div>
      <div ref={contentRef}>
        {children}
      </div>
    </div>
  );
};
