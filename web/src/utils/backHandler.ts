import { useEffect, useRef } from 'react';

export type BackHandler = () => boolean;

declare global {
  interface Window {
    __mooncastHandleBack?: () => boolean;
  }
}

const handlerStack: BackHandler[] = [];

function dispatchBack(): boolean {
  for (let i = handlerStack.length - 1; i >= 0; i -= 1) {
    try {
      if (handlerStack[i]()) {
        return true;
      }
    } catch {
      // Ignore handler errors so remaining handlers in stack can still run.
    }
  }
  return false;
}

function ensureGlobalHook(): void {
  if (typeof window !== 'undefined' && window.__mooncastHandleBack !== dispatchBack) {
    window.__mooncastHandleBack = dispatchBack;
  }
}

ensureGlobalHook();

/**
 * Registers a LIFO back-navigation handler and returns an unregister function.
 */
export function registerBackHandler(handler: BackHandler): () => void {
  ensureGlobalHook();
  handlerStack.push(handler);
  let removed = false;
  return () => {
    if (removed) return;
    removed = true;
    const idx = handlerStack.lastIndexOf(handler);
    if (idx !== -1) {
      handlerStack.splice(idx, 1);
    }
  };
}

/**
 * Registers a back handler while `active` is true and consumes the back event.
 */
export function useBackHandler(active: boolean, onBack: () => void): void {
  const onBackRef = useRef(onBack);
  onBackRef.current = onBack;

  useEffect(() => {
    if (!active) return;
    return registerBackHandler(() => {
      onBackRef.current();
      return true;
    });
  }, [active]);
}
