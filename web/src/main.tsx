import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import './index.css';
import App from './App';

// 跨版本升级兜底：老标签页未刷新时加载旧哈希懒加载分块（404）自动触发单次刷新
const CHUNK_RELOAD_KEY = 'mooncast_chunk_reloaded';
window.addEventListener('vite:preloadError', (event) => {
  try {
    const last = Number(sessionStorage.getItem(CHUNK_RELOAD_KEY) || '0');
    const now = Date.now();
    if (!last || now - last > 60_000) {
      event.preventDefault();
      sessionStorage.setItem(CHUNK_RELOAD_KEY, String(now));
      window.location.reload();
    }
  } catch {
    // 隐私模式禁用 sessionStorage 时退回默认行为，避免无限刷新
  }
});

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>
);
