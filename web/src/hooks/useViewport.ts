import { useEffect, useState } from 'react';

export interface ViewportState {
  width: number;
  height: number;
  isMobile: boolean; // width < 768
  isTabletOrMobile: boolean; // width < 1024
  isDesktop: boolean; // width >= 1024
  isLandscape: boolean; // width > height
  isCompactLandscape: boolean; // mobile/phone landscape (width > height && height <= 500)
  isTouch: boolean;
}

function readViewport(): ViewportState {
  if (typeof window === 'undefined') {
    return {
      width: 1280,
      height: 800,
      isMobile: false,
      isTabletOrMobile: false,
      isDesktop: true,
      isLandscape: true,
      isCompactLandscape: false,
      isTouch: false,
    };
  }
  const width = window.innerWidth;
  const height = window.innerHeight;
  const isLandscape = width > height;
  const isTouch =
    'ontouchstart' in window ||
    (typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0) ||
    window.matchMedia('(pointer: coarse)').matches;
  return {
    width,
    height,
    isMobile: width < 768,
    isTabletOrMobile: width < 1024,
    isDesktop: width >= 1024,
    isLandscape,
    isCompactLandscape: isLandscape && height <= 500,
    isTouch,
  };
}

export function useViewport(): ViewportState {
  const [vp, setVp] = useState<ViewportState>(readViewport);

  useEffect(() => {
    const update = () => setVp(readViewport());
    window.addEventListener('resize', update);
    window.addEventListener('orientationchange', update);
    return () => {
      window.removeEventListener('resize', update);
      window.removeEventListener('orientationchange', update);
    };
  }, []);

  return vp;
}
