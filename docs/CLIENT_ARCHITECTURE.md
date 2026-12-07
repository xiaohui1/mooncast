# 三端客户端架构设计（Client Architecture）

> 本文档介绍 **月映 · MoonCast** 三个原生客户端系列（**Android 手机端**、**Android TV 端**、**Windows / macOS 桌面端**）的工程架构、本地多线程代理与播放内核设计。

---

## 1. 客户端总体定位与共享原则

月映三端原生客户端并非简单的网页套壳，它们共同承担三大核心职责：
1. **本地多线程 Range 分片拉流**：在客户端本地建立回环代理，向网盘 CDN 并发拉取分片并合并喂给播放器，实现 **0 NAS 带宽中继** 与跑满本地宽带。
2. **原生硬解双内核与高阶字幕渲染**：支持 4K HEVC 10bit、HDR10、杜比视界（DV）色彩映射 / 直通，以及 PGS 蓝光图形字幕、ASS 特效字幕与外挂在线搜字幕。
3. **自动线路优选与原地 OTA 升级**：启动时先并行探测缓存线路与明文订阅地址，支持 SHA-256 校验与版本原地覆盖更新。

---

## 2. Android 客户端架构（`android/` 单工程双 Flavor）

Android 工程采用 Gradle `productFlavor` 拆分 **`mobile`（手机）** 与 **`tv`（电视）** 两个独立 APK，底层共享网络、偏好与播放器模块（`:player`），上层 UI 与交互完全独立：

```text
android/
├── app/
│   ├── src/main/        # 共享层：EndpointResolver、ApiClient、PrefsStore、OTA 更新、MoonCastPlayerActivity
│   ├── src/mobile/      # 手机 Flavor：SafeArea WebView + MobileWebBridge + ServerConfigActivity
│   └── src/tv/          # TV Flavor：纯原生 Leanback UI + 局域网配对服务 + 遥控键盘与拼音索引
└── player/              # 独立播放器模块：ExoEngine + MpvEngine + LocalProxy + 动态内存预算 + 字幕/音轨 HUD
```

### 2.1 Android 手机端（`mobile` Flavor）
- **交互架构（WebView + 原生桥）**：
  - `MobileMainActivity` 通过安全区 WebView 复用 React 响应式前端（保证与 Web 端 100% 功能同步）；
  - 遇到播放起播、客户端设置、诊断日志与版本检查时，通过 `MobileWebBridge`（`window.MoonCastNative`）直接拉起原生 `MoonCastPlayerActivity` 或原生底部弹窗（`MobileNativeSettingsSheet`）。
- **智能线路解析与会话同步**：
  - `EndpointResolver` 启动走 Cache-First 并行测活；`ServerConfigActivity` 支持订阅地址管理、手动测速与切服自动清理旧会话重载。
- **播放器内核与动态内存预算**：
  - **Media3 (ExoPlayer) + `libmpv` 双内核**：普通 MP4/MKV/真杜比设备优先走 ExoPlayer 硬件直通，遇到设备不支持杜比视界 profile 或特殊音频/字幕格式时按策略自动回落 `libmpv` 进行 `Spline` / `BT.2446a` 色彩映射，彻底避免绿屏/紫屏。
  - **分级本地代理（`LocalProxy`）**：按视频总体积（`≤5GB` / `5~25GB` / `>25GB`）结合 `ActivityManager.MemoryInfo` 动态计算缓冲窗口大小与并发线程数（`effectiveProxyThreads`），防止手机播放 60GB+ REMUX 时因堆内存溢出闪退。

### 2.2 Android TV 端（`tv` Flavor）
- **纯原生 Leanback 遥控器交互**：
  - 为遥控器 D-Pad 方向键专门设计独立视图（`TvMainActivity`、`TvHomeFragment`、`TvLibraryFragment`、`TvDetailActivity`、`TvSearchActivity`、`TvSettingsActivity`），杜绝手机触控布局强行塞进电视。
- **无输入法遥控搜片**：
  - 内置 `TvSearchKeyboard` 屏幕字母键盘（A-Z + 功能键）与 `PinyinIndex`（基于系统 ICU 汉字转拼音），按片名首字母即可秒搜（如 `ljswr` → 《两京十五日》）；
  - 搜索结果支持弹出完整分享子目录浮层（`TvDirAdapter`），选集时完整透传目录列表至播放器 HUD。
- **分屏扫码登录 & 局域网直连**：
  - `TvPairingActivity` 采用左右分屏设计：左侧支持手填服务器与账号密码，右侧常驻 `TvPairingServer` 本地微服务器生成的局域网二维码；手机扫码后直接在网页填账号密码，由电视当场探测并登录回显结果。
- **TV 播放器焦点与防 ANR 优化**：
  - `TvVodController` 精确区分播放状态与底部操作条获焦状态（焦点停留在操作条时左右键切换按钮、确认键直触且不自动隐藏 HUD）；
  - 通过 Gradle `tv` flavor 资源覆盖（`app/src/tv/res/drawable/bg_control_action.xml`）提供高对比焦点框，切内核操作移至后台线程防止遥控器按键阻塞触发 ANR。

---

## 3. Windows / macOS 桌面端架构（`desktop/`）

桌面端基于 **Tauri v2（Rust 后端 + 系统 WebView2 / WKWebView 前端）+ 独立子进程 `mpv` Sidecar** 打造，兼顾轻量内存占用与桌面级 4K HDR 播放能力：

```text
desktop/src-tauri/src/
├── network/     # EndpointResolver（自动测速优选）与 API Client
├── bridge/      # Tauri Commands + init_script.js（注入桌面壳能力与亮暗/色彩风格同步）
├── player/
│   ├── coordinator.rs      # 起播调度、转码 302 旁路判定、本地代理生命周期与进度回传
│   ├── local_proxy.rs      # Tokio 异步多线程 Range 滑动窗口代理（支持 Abort 快速 Seek）
│   ├── redirect_resolver.rs# 夸克 302 直连地址解析与标准浏览器 UA 注入
│   ├── mpv_process.rs      # mpv 进程启动参数构建（--no-config / --load-scripts=no 隔离本机全局配置）
│   └── mpv_ipc.rs          # Named Pipe (Win) / Unix Socket (macOS) 双向 JSON IPC 控制与遥测
├── room/        # 「一起看」桌面端原生播放器进度同步
├── ui/          # 原生窗口、托盘与独立客户端设置窗口
└── update/      # 带实时速率与 SHA-256 校验的应用内更新器
```

### 3.1 核心技术亮点
- **Rust 高性能本地 Range 代理（`local_proxy.rs`）**：
  - 基于 Tokio 异步运行时实现多并发分片预读；用户拖拽进度条时立刻中断过期在途 Range 请求，将带宽瞬间让渡给新播放位置，实测拉流速率可达 `40+ MB/s`。
  - 当切换到服务端签发的云转码 HLS（`.m3u8`）时，自动旁路本地多线程代理直连播放并防进程闪退。
- **多平台渲染与解码适配（`mpv_process.rs`）**：
  - **Windows x64**：`--gpu-api=d3d11` + `--hwdec=d3d11va-copy`；
  - **macOS Apple Silicon（arm64）**：`--hwdec=videotoolbox-copy` + 随包捆绑的 `libMoltenVK.dylib` Vulkan 渲染；
  - **外部脚本彻底隔离**：显式传入 `--no-config`、`--load-scripts=no` 并移除 `MPV_HOME` 环境变量，确保即便用户电脑全局装过第三方 `mpv` / `uosc` 脚本，也绝不会干扰月映内建控制栏（`mooncast_osc.lua`）。
- **实时色彩映射切换**：默认明亮模式（`--tone-mapping=spline`），并支持在设置窗口实时切换为影院模式（`--tone-mapping=bt.2446a`）。
