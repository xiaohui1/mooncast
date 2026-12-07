import React, { useEffect, useState } from 'react';
import { ChevronRight, Server, Smartphone, Monitor, RefreshCw, FileText } from 'lucide-react';
import {
  openNativeServerSettings,
  triggerNativeCheckUpdate,
  copyNativeDiagnosticLogs,
} from '../utils/nativeBridge';

interface AndroidClientCardProps {
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export const AndroidClientCard: React.FC<AndroidClientCardProps> = ({ onNotify }) => {
  const [platform, setPlatform] = useState<string>('');
  const [versionLabel, setVersionLabel] = useState('安卓客户端');

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.MoonCastNative?.getCapabilities !== 'function') {
      return;
    }
    try {
      const raw = window.MoonCastNative.getCapabilities();
      const parsed = JSON.parse(raw) as {
        platform?: string;
        versionName?: string;
        versionCode?: number;
      };
      const plat = typeof parsed.platform === 'string' ? parsed.platform.toLowerCase() : '';
      if (plat) {
        setPlatform(plat);
      }
      if (parsed.versionName) {
        setVersionLabel(`v${parsed.versionName}${parsed.versionCode ? ` (${parsed.versionCode})` : ''}`);
      } else if (plat === 'windows' || plat === 'macos') {
        setVersionLabel('桌面客户端');
      }
    } catch {
      // keep default label
    }
  }, []);

  const isDesktop = platform === 'windows' || platform === 'macos';
  const clientTitle = isDesktop ? '桌面客户端' : '安卓客户端';
  const ClientIcon = isDesktop ? Monitor : Smartphone;

  const rowClass =
    'w-full flex items-center gap-3 px-3.5 py-3 rounded-2xl hover:bg-black/[0.03] dark:hover:bg-white/[0.05] transition-colors text-left cursor-pointer';

  return (
    <section className="bento-card rounded-[22px] p-4 border border-[#2563EB]/15 bg-[#2563EB]/[0.04]">
      <div className="flex items-center gap-2.5 mb-3">
        <div className="w-9 h-9 rounded-2xl bg-[#2563EB]/15 text-[#2563EB] flex items-center justify-center">
          <ClientIcon className="w-4 h-4" />
        </div>
        <div>
          <h3 className="text-[14px] font-bold">{clientTitle}</h3>
          <p className="text-[11px] text-[var(--text-secondary)]">{versionLabel}</p>
        </div>
      </div>
      <div className="rounded-2xl bg-[var(--surface-elevated)] border border-[var(--border-hairline)] overflow-hidden divide-y divide-[var(--border-hairline)]">
        <button
          type="button"
          className={rowClass}
          onClick={() => {
            if (!openNativeServerSettings()) onNotify('无法打开客户端设置', 'error');
          }}
        >
          <Server className="w-4 h-4 text-emerald-500 shrink-0" />
          <span className="flex-1 text-[13px] font-medium">服务器线路</span>
          <ChevronRight className="w-4 h-4 text-[var(--text-tertiary)]" />
        </button>
        <button
          type="button"
          className={rowClass}
          onClick={() => {
            if (!openNativeServerSettings()) onNotify('无法打开播放器偏好', 'error');
          }}
        >
          <Smartphone className="w-4 h-4 text-[#2563EB] shrink-0" />
          <span className="flex-1 text-[13px] font-medium">原生播放器偏好</span>
          <ChevronRight className="w-4 h-4 text-[var(--text-tertiary)]" />
        </button>
        <button
          type="button"
          className={rowClass}
          onClick={() => {
            if (!triggerNativeCheckUpdate()) onNotify('当前环境不支持在线更新', 'error');
          }}
        >
          <RefreshCw className="w-4 h-4 text-[var(--text-secondary)] shrink-0" />
          <span className="flex-1 text-[13px] font-medium">检查在线更新</span>
          <ChevronRight className="w-4 h-4 text-[var(--text-tertiary)]" />
        </button>
        <button
          type="button"
          className={rowClass}
          onClick={() => {
            if (copyNativeDiagnosticLogs()) {
              onNotify('诊断日志已复制到剪贴板');
            } else {
              onNotify('复制失败', 'error');
            }
          }}
        >
          <FileText className="w-4 h-4 text-[var(--text-secondary)] shrink-0" />
          <span className="flex-1 text-[13px] font-medium">复制诊断日志</span>
          <ChevronRight className="w-4 h-4 text-[var(--text-tertiary)]" />
        </button>
      </div>
    </section>
  );
};