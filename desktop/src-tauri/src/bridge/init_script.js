(() => {
  const TRUSTED_ORIGIN = __MOONCAST_TRUSTED_ORIGIN__;
  const PLATFORM = __MOONCAST_PLATFORM__;
  const VERSION_CODE = __MOONCAST_VERSION_CODE__;
  const VERSION_NAME = __MOONCAST_VERSION_NAME__;

  if (!TRUSTED_ORIGIN || window.location.origin.toLowerCase() !== TRUSTED_ORIGIN.toLowerCase()) {
    return;
  }

  function showToast(msg, isError) {
    try {
      const mount = document.body || document.documentElement;
      if (!mount) return;
      let el = document.getElementById('__mooncast_native_toast');
      if (!el) {
        el = document.createElement('div');
        el.id = '__mooncast_native_toast';
        el.style.cssText =
          'position:fixed;right:18px;bottom:18px;z-index:2147483647;max-width:420px;' +
          'padding:10px 14px;border-radius:10px;font-size:13px;line-height:1.45;' +
          'font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;' +
          'box-shadow:0 12px 30px rgba(0,0,0,0.32);transition:opacity 0.2s;pointer-events:none;';
        mount.appendChild(el);
      }
      el.style.background = isError ? 'rgba(185, 28, 28, 0.94)' : 'rgba(15, 23, 42, 0.92)';
      el.style.color = '#f8fafc';
      el.style.border = isError ? '1px solid rgba(254,202,202,0.4)' : '1px solid rgba(148,163,184,0.28)';
      el.textContent = msg;
      el.style.opacity = '1';
      clearTimeout(el.__timer);
      el.__timer = setTimeout(() => {
        el.style.opacity = '0';
      }, isError ? 4500 : 2400);
    } catch (_) {}
  }

  function invokeCommand(cmd, args) {
    const internals = window.__TAURI_INTERNALS__;
    if (!internals || typeof internals.invoke !== 'function') {
      const msg = '桌面原生通道未就绪 (' + cmd + ')';
      showToast(msg, true);
      return Promise.reject(new Error(msg));
    }
    return internals.invoke(cmd, args || {}).catch((err) => {
      const detail = err && err.message ? err.message : String(err || '未知错误');
      showToast('桌面客户端操作失败：' + detail, true);
      throw err;
    });
  }

  function applyTitlebarTheme(isDark) {
    const bar = document.getElementById('__mooncast_titlebar');
    if (!bar) return;
    if (isDark) {
      bar.style.background = 'rgba(15, 23, 42, 0.92)';
      bar.style.color = '#cbd5e1';
      bar.style.borderBottom = '1px solid rgba(148, 163, 184, 0.14)';
    } else {
      bar.style.background = 'rgba(239, 244, 255, 0.94)';
      bar.style.color = '#334155';
      bar.style.borderBottom = '1px solid rgba(148, 163, 184, 0.22)';
    }
  }

  function injectTitlebar() {
    const root = document.documentElement;
    if (!root) return;
    if (PLATFORM === 'macos') {
      if (document.getElementById('__mooncast_macos_toast_style')) return;
      const macStyle = document.createElement('style');
      macStyle.id = '__mooncast_macos_toast_style';
      macStyle.textContent =
        '.fixed.top-4.glass-sheet,.fixed.top-3.glass-sheet{top:44px !important;z-index:2147483645 !important;}';
      (document.head || root).appendChild(macStyle);
      return;
    }
    if (document.getElementById('__mooncast_titlebar')) return;

    const style = document.createElement('style');
    style.id = '__mooncast_titlebar_style';
    style.textContent =
      'html{scroll-padding-top:32px;}' +
      'body{padding-top:32px !important;}' +
      '.fixed.top-4.glass-sheet,.fixed.top-3.glass-sheet{top:48px !important;z-index:2147483645 !important;}' +
      '#__mooncast_titlebar{position:fixed;top:0;left:0;right:0;height:32px;z-index:2147483640;' +
      'display:flex;align-items:center;justify-content:space-between;padding:0 6px 0 12px;' +
      'backdrop-filter:blur(14px);user-select:none;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;}' +
      '#__mooncast_titlebar_drag{flex:1;height:100%;display:flex;align-items:center;gap:8px;font-size:12px;font-weight:500;}' +
      '#__mooncast_titlebar_actions{display:flex;align-items:center;gap:2px;}' +
      '.__mc_tb_btn{height:24px;min-width:34px;padding:0 8px;border:none;border-radius:6px;background:transparent;' +
      'color:inherit;font-size:12px;cursor:pointer;display:flex;align-items:center;justify-content:center;transition:background 0.15s;}' +
      '.__mc_tb_btn:hover{background:rgba(148,163,184,0.2);}' +
      '.__mc_tb_btn.close:hover{background:#ef4444;color:#ffffff;}';
    (document.head || root).appendChild(style);

    const bar = document.createElement('div');
    bar.id = '__mooncast_titlebar';
    bar.innerHTML =
      '<div id="__mooncast_titlebar_drag" data-tauri-drag-region><span>月映 · MoonCast</span></div>' +
      '<div id="__mooncast_titlebar_actions">' +
      '<button class="__mc_tb_btn" id="__mc_tb_min" title="最小化">&#x2014;</button>' +
      '<button class="__mc_tb_btn" id="__mc_tb_max" title="最大化">&#x25A1;</button>' +
      '<button class="__mc_tb_btn close" id="__mc_tb_close" title="关闭">&#x2715;</button>' +
      '</div>';

    const attach = () => {
      if (!document.body || document.getElementById('__mooncast_titlebar')) return;
      document.body.appendChild(bar);
      const isDark = document.documentElement.classList.contains('dark');
      applyTitlebarTheme(isDark);

      const dragEl = bar.querySelector('#__mooncast_titlebar_drag');
      dragEl?.addEventListener('mousedown', (e) => {
        if (e.button === 0 && e.detail === 1) void invokeCommand('desktop_window_drag');
      });
      dragEl?.addEventListener('dblclick', () => {
        void invokeCommand('desktop_window_toggle_maximize');
      });
      bar.querySelector('#__mc_tb_min')?.addEventListener('click', () => {
        void invokeCommand('desktop_window_minimize');
      });
      bar.querySelector('#__mc_tb_max')?.addEventListener('click', () => {
        void invokeCommand('desktop_window_toggle_maximize');
      });
      bar.querySelector('#__mc_tb_close')?.addEventListener('click', () => {
        void invokeCommand('desktop_window_close');
      });
    };

    if (document.body) {
      attach();
    } else {
      window.addEventListener('DOMContentLoaded', attach, { once: true });
    }
  }

  injectTitlebar();

  const capabilitiesJson = JSON.stringify({
    platform: PLATFORM,
    flavor: 'desktop',
    player: 'native',
    ota: true,
    versionCode: VERSION_CODE,
    versionName: VERSION_NAME,
  });

  window.MoonCastNative = {
    getCapabilities() {
      return capabilitiesJson;
    },
    openPlayer(payloadJson) {
      showToast('正在启动 4K 硬解播放器...', false);
      void invokeCommand('native_open_player', {
        payloadJson: typeof payloadJson === 'string' ? payloadJson : JSON.stringify(payloadJson || {}),
      });
    },
    openServerSettings() {
      void invokeCommand('native_open_settings');
    },
    checkUpdate() {
      showToast('正在检查在线更新...', false);
      void invokeCommand('native_check_update', { manual: true }).then((res) => {
        if (!res || typeof res !== 'object') {
          showToast('检查更新完成', false);
          return;
        }
        const st = res.status;
        if (st === 'available' || st === 'Available') {
          const ver = (res.info && (res.info.versionName || res.info.version_name)) || '';
          showToast('发现新版本' + (ver ? ' v' + ver : '') + '，正在打开更新面板...', false);
        } else if (st === 'failed' || st === 'Failed') {
          showToast('检查更新失败：' + (res.reason || '网络异常'), true);
        } else {
          const ver = res.current_name || res.currentName || VERSION_NAME;
          const note = res.note || '当前已是最新版本';
          showToast(note + ' (v' + ver + ')', false);
        }
      });
    },
    copyDiagnosticLogs() {
      void invokeCommand('native_copy_diagnostic_logs').then(() => {
        showToast('诊断日志已复制到剪贴板', false);
      });
    },
    syncAuthToken(token) {
      void invokeCommand('native_sync_auth_token', { token: String(token || '') });
    },
    setStatusBarDarkIcons(lightBg) {
      const dark = !lightBg;
      applyTitlebarTheme(dark);
      void invokeCommand('native_set_window_theme', { dark });
    },
  };

  try {
    window.dispatchEvent(new CustomEvent('mooncast:native-ready'));
  } catch (_) {}
})();
