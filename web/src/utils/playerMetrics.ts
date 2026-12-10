// 移植自猫窝 VideoPlayer.vue：带宽/码率格式化、时钟解析、缓冲检测与分辨率徽章

export function fmtBandwidth(kbps: number): string {
  if (!Number.isFinite(kbps) || kbps <= 0) return '—';
  if (kbps >= 100_000) return '>100 Mbps';
  if (kbps >= 1000) return `${(kbps / 1000).toFixed(1)} Mbps`;
  return `${Math.round(kbps)} kbps`;
}

export function fmtClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '00:00';
  const s = Math.floor(sec);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const r = s % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(r)}` : `${pad(m)}:${pad(r)}`;
}

export function parseClock(input: string): number | null {
  const raw = input.trim();
  if (!raw) return null;
  if (/^\d+(\.\d+)?$/.test(raw)) {
    const n = Number(raw);
    return Number.isFinite(n) && n >= 0 ? n : null;
  }
  const parts = raw.split(':').map((p) => Number(p.trim()));
  if (parts.some((n) => !Number.isFinite(n) || n < 0)) return null;
  if (parts.length === 2) return parts[0] * 60 + parts[1];
  if (parts.length === 3) return parts[0] * 3600 + parts[1] * 60 + parts[2];
  return null;
}

export function bufferedAheadSec(v: HTMLVideoElement | null): number {
  if (!v) return 0;
  try {
    const t = v.currentTime || 0;
    for (let i = 0; i < v.buffered.length; i++) {
      const start = v.buffered.start(i);
      const end = v.buffered.end(i);
      if (t >= start - 0.5 && t <= end + 0.25) {
        return Math.max(0, end - t);
      }
    }
  } catch {
    // ignore
  }
  return 0;
}

export function resolutionBadge(w: number, h: number): string {
  const maxDim = Math.max(w, h);
  if (maxDim >= 3800 || h >= 2100) return '4K';
  if (maxDim >= 2500 || h >= 1400) return '2K';
  if (maxDim >= 1900 || h >= 1000) return '1080P';
  if (maxDim >= 1200 || h >= 700) return '720P';
  if (h > 0) return `${h}P`;
  return '';
}
