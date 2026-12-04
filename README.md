<h1 align="center">月映 · MoonCast</h1>

<p align="center">
  <strong>私人夸克 4K 云影院 · 多线程分片直连 · 全端统一观影体验</strong>
</p>

<p align="center">
  <a href="https://github.com/xiaohui1/mooncast/releases">📦 下载中心 (Releases)</a> ·
  <a href="CHANGELOG.md">📝 更新日志 (CHANGELOG)</a> ·
  <a href="docs/ALGORITHMS.md">🧠 核心算法白皮书</a>
</p>

> 本仓库为 **月映 · MoonCast 公开成品与文档仓库**，发布全平台编译成品（飞牛 fnOS `.fpk`、Docker 镜像、Linux 独立二进制、Android 手机/TV `.apk`、Windows `.exe` 与 macOS Apple Silicon `.dmg`）、OTA 更新清单与技术说明。

---

## 为什么做月映 · MoonCast？（项目初心）

平时用网盘看高清影视，常常绕不开几个痛点：
- **找片太折腾**：到处找分享链接、一个个点开验证是否失效，挑半天还要手动转存、手动整理、看完还得手动清理占满的网盘空间；
- **大体积原盘卡顿**：面对动辄 **40~70 GB 的 4K 蓝光原盘（REMUX）**，传统单线程播放拉流跑不满宽带，一拖进度条就转圈，甚至把手机内存撑爆闪退；
- **家庭 NAS 带宽扛不住**：如果让家中 NAS 中转视频流，家庭宽带那点上传带宽根本带不动 4K，外网更是没法看；
- **多端割裂**：手机、电视、Windows、Mac 各用各的播放器，进度、海报墙、影库、字幕和选集全部不同步。

**月映 · MoonCast 的目标很简单**：  
用一台轻量家用 NAS 或服务器作为控制大脑，把 **「搜片验活 → 阅后即焚临时预览 → 收藏入库与自动追更 → 0 NAS 带宽直连播放 → 跨端同步续播」** 串成一套开箱即用、颜值统一、全家老小都能轻松上手的私人 4K 云影院。

---

## 这款应用最适合谁？（适用人群与实测说明）

月映 · MoonCast 并不是一个“大而全”的通用网盘播放器，它专为下面这类需求打造——如果你刚好符合，体验会非常顺手：

- **只用夸克（比如 88VIP 赠送会员），没有其他各种网盘会员**：把单一夸克网盘的搜索、转存、自动清理与 4K 原画播放体验做到极致，不用为了看片到处买一堆会员；
- **只想在线即点即看，不想下载到本地占满硬盘**：片源通过「阅后即焚」临时缓存池在线直连播放，看完自动后台清理释放空间，既不占手机/电脑本地存储，也不把个人网盘搞得乱七八糟；
- **嫌到处找夸克分享链接太折腾**：不想每次看片都要去论坛/频道翻链接、挨个点开试有没有失效、再手动转存；在月映里直接搜片名、自动验活，点开就能播；
- **追求全端一致的 4K 原画观影体验**：希望在 **Android 手机 / 电视、Windows、macOS** 上都能稳定跑满带宽、流畅看高码率 4K 原画（而不是被浏览器压缩画质）。

> **🧪 作者实测范围说明（如实告知）**  
> 本项目目前由作者本人围绕 **飞牛 fnOS 服务端（`.fpk` / Docker）**，在 **Android（手机 / TV）、Windows、macOS（Apple Silicon）** 上完成了完整实机测试并稳定自用。  
> **其他系统或衍生环境（如群晖、威联通、Unraid、极空间等 NAS 或非常规设备架构）暂未逐一实测**——理论上标准 Docker 与 Linux 二进制均可通用部署，如果你在其他设备上遇到兼容性问题，欢迎到 GitHub Issues 或论坛反馈交流！

---

## 实机界面展示（原始分辨率截图）

> 以下均为各端实机原始分辨率截图，点击任意图片可在新标签页查看 100% 原始分辨率大图。

### PC 端 / 桌面端

<p align="center">
  <a href="assets/screenshots/pc-home.png" target="_blank"><img src="assets/screenshots/pc-home.png" alt="PC 端首页：豆瓣热映发现、继续观看与夸克 4K 搜片入口" style="max-width:100%;height:auto;" /></a>
  <br />
  <sub><strong>PC 端首页</strong>（原图 1920×919）：热映海报发现 · 继续观看 · 直达 4K 片源检索</sub>
</p>

<p align="center">
  <a href="assets/screenshots/pc-web-player.png" target="_blank"><img src="assets/screenshots/pc-web-player.png" alt="PC Web 影院播放器：阅后即焚预览、4K 极清 M3U8 与秒切选集" style="max-width:100%;height:auto;" /></a>
  <br />
  <sub><strong>PC Web 影院播放</strong>（原图 1517×855）：阅后即焚预览 · 4K 极清 M3U8 · 一键收藏与秒切选集</sub>
</p>

<p align="center">
  <a href="assets/screenshots/pc-desktop-player-4k.png" target="_blank"><img src="assets/screenshots/pc-desktop-player-4k.png" alt="Windows/macOS 桌面端原生 4K 蓝光原盘播放：实测 41.7 MB/s" style="max-width:100%;height:auto;" /></a>
  <br />
  <sub><strong>桌面端原生 4K 硬解引擎（mpv）</strong>（原图 1152×648）：4K UHD BluRay REMUX 杜比视界原盘 · <strong>多线程拉流实测 41.7 MB/s</strong></sub>
</p>

### 手机端（Android 原生客户端）

<p align="center">
  <a href="assets/screenshots/mobile-player-remux.jpg" target="_blank"><img src="assets/screenshots/mobile-player-remux.jpg" alt="手机端原生 4K 63.62GB 蓝光原盘播放与实时流遥测" style="max-width:100%;height:auto;" /></a>
  <br />
  <sub><strong>手机端原生 4K 蓝光原盘播放</strong>（原图 2640×1216）：实测 <strong>63.62 GB 4K REMUX</strong> · HEVC 硬解 + TrueHD 音轨 · <strong>加载速率 14.6 MB/s（远超 6.3 MB/s 片源码率）</strong> · 实时流遥测</sub>
</p>

<p align="center">
  <a href="assets/screenshots/mobile-home.jpg" target="_blank"><img src="assets/screenshots/mobile-home.jpg" alt="手机端首页：全面屏毛玻璃悬浮导航与热映发现" width="320" style="max-width:100%;height:auto;" /></a>
  <br />
  <sub><strong>手机端首页</strong>（原图 1216×2640）：全面屏悬浮毛玻璃导航 · 豆瓣热映发现 · 一键搜源与继续观看</sub>
</p>

---

## 核心实用功能全览

- **全网高并发搜片与智能验活**：内置多源聚合检索与去重排序，自动剔除失效链接、空包与非影视干扰，8 线程并发按需验活，首屏秒出可用 4K 资源。
- **「阅后即焚」临时预览缓存池（带 7 天历史防误删）**：不用污染个人网盘目录！点开搜到的分享链接自动转存到独立临时池即时开播，超出过期时间或容量上限自动后台清理释放网盘空间；同时近 **7 天内有观看记录** 的片源自动加入防误删白名单，切回继续观看无需反复重下。
- **无感历史续播与智能换源兜底**：哪怕临时缓存已被清理，点击「继续观看」仍会依据原分享映射自动按集无感重建并接续播放；若原分享真失效，自动弹出响应式「智能换源推荐」一键换源续播。
- **个人影库海报墙 & 文件夹级自动追更**：一键将喜欢的剧集收藏入库，支持豆瓣/TMDB 双源海报刮削与元数据管理；连载剧集支持定时自动检测更新并转存新集，源失效支持原子整体换源不丢进度。
- **全能原生播放内核（智能调度 + 色彩映射可选）**：
  - **Android 手机 / TV 端**：Media3 (ExoPlayer) + `libmpv` 双内核全自动硬解调度，按视频体积（`≤5GB / 5~25GB / >25GB`）× 设备运存动态分配缓冲预算，稳播 60GB+ 蓝光原盘不闪退；支持 PGS 蓝光图形字幕、ASS 字幕与免 Key 在线搜字幕；
  - **Windows / macOS 桌面端**：Tauri v2 + 内置 `mpv`（Windows `D3D11VA` / macOS Apple Silicon `VideoToolbox` + `MoltenVK` Vulkan 渲染），支持 4K HDR / 杜比视界与多音轨；
  - **控制面板色彩映射切换**：默认 **明亮模式（Spline，通透不偏暗）**，同时在桌面端与 Android 控制面板保留 **影院模式（BT.2446a）** 可随时切换对比观感（不向播放器工具栏堆砌多余按钮）。
- **「一起看」共享放映室**：支持多人同屏观影、房主进度控制、周期 RTT 时钟校准与平滑变速追赶同步。
- **多端统一体验与省心维护**：支持多用户隔离权限、家庭线路自动测速优选、应用内一键检测更新（带进度条、网速显示与 SHA-256 校验原地覆盖升级）。

---

## 原理解析一：为什么管理后台有两个夸克扫码？（PC 码 vs TV 码）

很多初次部署的朋友都会好奇：**「为什么管理后台有『统一夸克凭证中心（PC 扫码 Cookie）』和『夸克 TV 4K 302 播放引擎（TV 扫码绑定）』两个扫码？能不能只扫一个？」**

这是因为夸克官方将 **PC/Web 网盘接口** 与 **TV 开放平台接口** 设计为两套完全隔离的鉴权体系，它们在月映中各司其职、互不可替代：

```text
                       ┌─────────────────────────────────────────────┐
                       │             月映 · MoonCast 服务端           │
                       └───────────┬─────────────────────┬───────────┘
                                   │                     │
              ① PC 扫码 Cookie     │                     │    ② TV 扫码 OAuth Token
           (drive-pc.quark.cn)     │                     │  (open-api-drive.quark.cn)
                                   ▼                     ▼
     ┌───────────────────────────────────────┐ ┌───────────────────────────────────────┐
     │         网盘「大管家」+ 原画直连       │ │        免 Cookie 302 播放与转码引擎     │
     ├───────────────────────────────────────┤ ├───────────────────────────────────────┤
     │ • 查网盘容量与会员状态                 │ │ • 签发免 Cookie 的 302 直连播放地址    │
     │ • 解析全网分享链接与目录结构           │ │ • 提供浏览器 4K/2K/1080P 云转码 M3U8    │
     │ • 自动临时转存与过期缓存清理           │ │ • 不在拉流请求头暴露主账号 Cookie       │
     │ • 影库收藏与文件夹自动追更             │ │ • 多设备/跨网播放更抗风控、不易踢下线   │
     │ • 为已登录原生客户端签发 PC 原画直连   │ │ • 网页端与游客模式 0 NAS 上传带宽直连   │
     └───────────────────────────────────────┘ └───────────────────────────────────────┘
```

| 对比维度 | ① PC 扫码（Cookie 凭证中心） | ② TV 扫码（TV 4K 302 引擎） |
| :--- | :--- | :--- |
| **是否必须** | **必选**（系统运转基石） | **强烈推荐**（302 与防风控核心） |
| **网盘管理能力** | 查容量、解析分享链接、转存、删除清理、追更 ✅ | 官方未开放分享转存与管理接口 ❌ |
| **客户端 4K 原画直连** | 原生端（手机/TV/Win/Mac）高速直连 ✅ | 提供免 Cookie 原画 302 兜底 ✅ |
| **浏览器网页端多画质** | 原画需经服务端反代 | 直接 302 播放 4K/2K/1080P 云转码 HLS，**0 NAS 流量** ✅ |
| **什么是「免 Cookie」？** | 拉流请求需携带账号 Cookie 与 Referer | 链接自带一次性时效签名，拉流**不传主账号 Cookie**，跨网/多端并发更抗风控不易掉号，且发给家人/游客也绝不泄露账号凭证 |

> **最佳实践**：首次部署时把两个二维码依次扫一遍，就能同时拥有 **「全自动搜片转存清理追更」+「全端 0 NAS 流量 4K 直连」+「免 Cookie 抗风控与网页端云转码」** 的完全体体验。

---

## 原理解析二：客户端多线程分片拉流引擎的优点

传统播放器播网盘大文件时，通常只开 **1 条 HTTP 连接** 顺序拉流。一旦单连接遇到 CDN 限速、网络微抖动或快进拖动，播放 40~70 GB 的 4K 蓝光原盘（码率常达 50~100 Mbps）就会立刻卡顿转圈。

月映的 **Android（手机 / TV）与 Desktop（Windows / macOS）原生客户端** 均在本地内置了 **多线程并发 Range 分片拉流代理引擎**，视频流由客户端**直接连接夸克 CDN（完全不消耗 NAS 宽带）**，带来五大实用优势：

1. **突破单连接限速，带宽直接拉满**：
   - 将视频文件切分为固定大小的分片窗口，使用可配置的并发线程（如 8~16 线程）并行向 CDN 发起 `HTTP Range` 请求；
   - 如上方实机截图所示：桌面端实测拉流可达 **41.7 MB/s**，手机端播放 **63.62 GB 蓝光原盘** 实测 **14.6 MB/s**（超过片源 `6.3 MB/s` 码率两倍以上），高码率 4K 杜比视界全程丝滑无卡顿。
2. **滑动窗口预读，快进拖动秒级响应**：
   - 引擎始终在当前播放位置前方维护一个滑动缓冲窗口；用户快进/回退时，旧在途分片请求会立即取消（Abort），新位置优先抢占全部并发线程，指哪播哪几乎零等待。
3. **动态内存预算，超大原盘稳播不闪退**：
   - 移动端结合视频总体积三档（`≤5GB` / `5~25GB` / `>25GB`）与设备实际可用内存自动收敛缓冲池上限，既保证充足前向缓冲抗弱网抖动，又杜绝播放 70GB REMUX 时因堆内存暴涨导致闪退。
4. **单分片瞬断自动重试，弱网不掉链子**：
   - 单个 TCP 分片遇到波动或超时只重试该小分片，不会像单线程播放那样直接中断整条连接导致播放器报错退出。
5. **纯本地回环代理，0 NAS 流量压力**：
   - 整个多线程并发拉流与合并都在用户的手机/电脑/电视本地完成，飞牛 NAS 或服务端仅在起播和切集时返回几 KB 的元数据 JSON，**家里 30 Mbps 小水管上传也能轻松支持多台设备外网同时看 4K 原画**。

---

## 服务端与多端客户端部署矩阵

所有安装包均在 [GitHub Releases](https://github.com/xiaohui1/mooncast/releases) 与国内 Gitee Release 同步发布，并附带 `SHA256SUMS` 校验文件：

| 平台 / 形态 | 交付产物 | 说明 |
| :--- | :--- | :--- |
| **飞牛 fnOS（x86_64 / ARM64）** | `mooncast_<版本号>_x86.fpk` / `mooncast_<版本号>_arm.fpk` | 飞牛应用中心「手动安装」上传对应架构 `.fpk` 即可使用，支持自定义端口与数据持久化 |
| **Docker Compose** | `ghcr.io/xiaohui1/mooncast:latest` · `mooncast-v<版本号>-docker-kit.zip` | 单 `/data` 目录持久化，支持 `amd64` 与 `arm64` 多架构自动拉取 |
| **Linux 独立二进制** | `mooncast-v<版本号>-linux-amd64.tar.gz` / `linux-arm64.tar.gz` | 单二进制开箱即用，内嵌前端静态资源，指定数据目录即可运行 |
| **Android 手机端** | `mooncast-mobile-v<版本号>.apk` | 全面屏悬浮导航 + Media3/`libmpv` 双内核 + 本地多线程拉流 + 动态内存预算，支持应用内 OTA 原地升级 |
| **Android TV 端** | `mooncast-tv-v<版本号>.apk` | Leanback 遥控器适配、扫码配对、HDMI 音频直通与 4K 硬解，支持 OTA 原地升级 |
| **Windows 桌面端** | `mooncast-windows-x64-v<版本号>-setup.exe` | Tauri v2 + 内置 `mpv` 4K/HDR 硬解与本地多线程代理，支持带进度条在线更新 |
| **macOS 桌面端（Apple Silicon）** | `mooncast-macos-arm64-v<版本号>.dmg` | Apple Silicon（M1-M4）原生 `VideoToolbox` + `MoltenVK` Vulkan 渲染、原生融合顶栏，支持在线更新 |

---

## 快速部署指引

### 1. Docker 一键部署（单目录 `/data` 持久化）

从 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载对应版本的 `mooncast-v<版本号>-docker-kit.zip`：

```bash
mkdir -p mooncast && unzip -q mooncast-v<版本号>-docker-kit.zip -d mooncast
cd mooncast && chmod +x auto-update.sh && docker compose up -d
```

服务默认监听 `5220` 端口，全部数据库、海报缓存与运行日志均保存在挂载的 `/data` 目录中，首次启动可在 `/data/init_credentials.txt` 查看初始管理员凭据。

### 2. 飞牛 fnOS 安装

1. 根据设备处理器架构在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载 `mooncast_<版本号>_x86.fpk` 或 `mooncast_<版本号>_arm.fpk`；
2. 打开飞牛「应用中心 → 手动安装」，上传 `.fpk` 文件并按向导完成安装。

### 3. Android 手机 / Android TV 客户端安装与升级

1. 手机下载 `mooncast-mobile-v<版本号>.apk`，电视/盒子下载 `mooncast-tv-v<版本号>.apk`；
2. 正式版采用固定 Release 签名，后续新版本可直接在 APP 内检测更新并 **原地覆盖升级**；
3. 若此前曾安装过早期测试版（随机签名或 `-debug.apk`），首次切换正式签名版请先卸载旧包一次。

### 4. Windows / macOS（Apple Silicon）桌面端安装

1. **Windows 10/11 (x64)**：下载并运行 `mooncast-windows-x64-v<版本号>-setup.exe`，内置 `mpv` 4K 硬解引擎，覆盖安装会自动关闭旧进程；
2. **macOS (Apple Silicon / M1-M4)**：
   - **方式 A（推荐，无隔离弹窗）**：在终端执行以下命令从国内直连安装（自动清除隔离标记，后续应用内在线更新零弹窗，将 `<版本号>` 替换为具体版本如 `1.5.4`）：
     ```bash
     curl -fL "https://gitee.com/yueguang145/mooncast-endpoints/releases/download/v<版本号>/mooncast-macos-arm64-v<版本号>.dmg" -o /tmp/mc.dmg && hdiutil attach /tmp/mc.dmg -nobrowse -mountpoint /tmp/mc_mnt && rm -rf /Applications/MoonCast.app && cp -R /tmp/mc_mnt/MoonCast.app /Applications/MoonCast.app && hdiutil detach /tmp/mc_mnt && xattr -cr /Applications/MoonCast.app && open /Applications/MoonCast.app
     ```
   - **方式 B（手动下载 `.dmg`）**：拖入「应用程序」后，若系统提示「已损坏」或未签名，执行一次 `xattr -cr /Applications/MoonCast.app`（或在「系统设置 → 隐私与安全性」点击「仍要打开」）即可；
3. 桌面端内建「检查在线更新」（支持进度条、实时网速与多源自动切换）及「色彩映射风格」实时切换。

---

## 相关文档与校验

- 更新详情与版本演进：[`CHANGELOG.md`](CHANGELOG.md)
- 本地确定性算法与工程原理：[`docs/ALGORITHMS.md`](docs/ALGORITHMS.md)
- 安装包完整性校验：每次随 Release 附带 `SHA256SUMS`，下载后可执行 `sha256sum -c SHA256SUMS` 校验。
