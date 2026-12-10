export interface MoonCastNativeBridge {
  getCapabilities?: () => string;
  openPlayer?: (payloadJson: string) => void;
  openServerSettings?: () => void;
  checkUpdate?: () => void;
  copyDiagnosticLogs?: () => void;
  syncAuthToken?: (token: string) => void;
  setStatusBarDarkIcons?: (lightBg: boolean) => void;
}

declare global {
  interface Window {
    MoonCastNative?: MoonCastNativeBridge;
    __mooncastNativeCallback?: (eventOrPayload: unknown, data?: unknown) => void;
  }
}

export interface NativePlayerEpisode {
  fid: string;
  shareFid?: string;
  name: string;
  fileName?: string;
  size?: number;
  episodeId?: number;
  id?: number;
}

export interface NativePlayerPayload {
  mode: 'library' | 'preview' | 'room';
  title: string;
  fid: string;
  mediaKey: string;
  mediaId?: number;
  sessionId?: string;
  roomId?: string;
  episodeId?: number;
  isHost?: boolean;
  allowMemberControl?: boolean;
  currentUserId?: number;
  posterPath?: string;
  resumeSec?: number;
  currentIndex: number;
  episodes: NativePlayerEpisode[];
  subtitles?: Array<{ fid: string; fileName: string; url: string }>;
  shareUrl?: string;
  sharePwd?: string;
  serverOrigin: string;
  authToken?: string;
}

export interface NativeCallbackHandlers {
  onPlayerClosed?: (data: any) => void;
  onPreviewDestroyed?: (data: any) => void;
}

export function isNativePlayerAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean(window.MoonCastNative?.openPlayer);
}

export function openNativePlayer(payload: NativePlayerPayload): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.openPlayer !== 'function') {
    return false;
  }
  try {
    const normalized: NativePlayerPayload = {
      ...payload,
      serverOrigin: payload.serverOrigin || window.location.origin,
    };
    window.MoonCastNative.openPlayer(JSON.stringify(normalized));
    return true;
  } catch {
    return false;
  }
}

export function openNativeServerSettings(): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.openServerSettings !== 'function') {
    return false;
  }
  try {
    window.MoonCastNative.openServerSettings();
    return true;
  } catch {
    return false;
  }
}

export function triggerNativeCheckUpdate(): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.checkUpdate !== 'function') {
    return false;
  }
  try {
    window.MoonCastNative.checkUpdate();
    return true;
  } catch {
    return false;
  }
}

export function copyNativeDiagnosticLogs(): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.copyDiagnosticLogs !== 'function') {
    return false;
  }
  try {
    window.MoonCastNative.copyDiagnosticLogs();
    return true;
  } catch {
    return false;
  }
}

export function syncNativeAuthToken(token: string): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.syncAuthToken !== 'function') {
    return false;
  }
  try {
    window.MoonCastNative.syncAuthToken(token);
    return true;
  } catch {
    return false;
  }
}

export function syncNativeTheme(dark: boolean): boolean {
  if (typeof window === 'undefined' || typeof window.MoonCastNative?.setStatusBarDarkIcons !== 'function') {
    return false;
  }
  try {
    window.MoonCastNative.setStatusBarDarkIcons(!dark);
    return true;
  } catch {
    return false;
  }
}

function parseMaybeJson(value: unknown): unknown {
  if (typeof value !== 'string') return value;
  const trimmed = value.trim();
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return value;
  try {
    return JSON.parse(trimmed);
  } catch {
    return value;
  }
}

export function subscribeNativeCallbacks(handlers: NativeCallbackHandlers): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }

  const listener = (eventOrPayload: unknown, maybeData?: unknown) => {
    const parsedFirst = parseMaybeJson(eventOrPayload);
    let eventName = '';
    let payloadData: unknown = parseMaybeJson(maybeData);

    if (typeof parsedFirst === 'string') {
      eventName = parsedFirst;
    } else if (parsedFirst && typeof parsedFirst === 'object') {
      const obj = parsedFirst as Record<string, unknown>;
      const rawEvent = obj.event ?? obj.type ?? obj.action ?? obj.name;
      if (typeof rawEvent === 'string') {
        eventName = rawEvent;
      }
      if (payloadData === undefined) {
        payloadData = obj.data !== undefined ? parseMaybeJson(obj.data) : obj;
      }
    }

    const normalized = eventName.trim().toLowerCase().replace(/[_-]/g, '');
    if (normalized === 'onplayerclosed' || normalized === 'playerclosed') {
      handlers.onPlayerClosed?.(payloadData);
    } else if (normalized === 'onpreviewdestroyed' || normalized === 'previewdestroyed') {
      handlers.onPreviewDestroyed?.(payloadData);
    }
  };

  window.__mooncastNativeCallback = listener;
  return () => {
    if (window.__mooncastNativeCallback === listener) {
      delete window.__mooncastNativeCallback;
    }
  };
}