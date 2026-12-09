<h1 align="center">月映 · MoonCast</h1>

<p align="center">
  <strong>私人夸克 4K 云影院 · 多线程分片直连 · 全端统一观影体验</strong>
</p>

<p align="center">
  <a href="https://github.com/xiaohui1/mooncast/releases">📦 下载中心 (Releases)</a> ·
  <a href="CHANGELOG.md">📝 更新日志 (CHANGELOG)</a> ·
  <a href="docs/BACKEND_ARCHITECTURE.md">⚙️ Go 后台架构设计</a> ·
  <a href="docs/CLIENT_ARCHITECTURE.md">📱 三端客户端设计</a> ·
  <a href="docs/ALGORITHMS.md">🧠 核心算法说明</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/License-AGPL--3.0-blue.svg" alt="License" />
  <img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8" alt="Go" />
  <img src="https://img.shields.io/badge/fnOS-Docker%20%2F%20.fpk-0b7285" alt="fnOS" />
</p>

> **开源说明**：本项目现已正式开源，采用 **GNU AGPL-3.0**发布完整源码与构建配置。**任何个人或组织对本项目代码进行修改、二次开发或衍生分发（含修改后对外提供网络服务），均须按同协议完整公开对应源码。**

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
  - **控制面板色彩映射切换**：默认 **明亮模式（Spline，通透不偏暗）**，同时在桌面端与 Android 控制面板保留 **影院模式（BT.2446a）** 可随时切换对比观感。
- **「一起看」共享放映室**：支持多人同屏观影、房主进度控制、周期 RTT 时钟校准与平滑变速追赶同步。
- **多端统一体验与省心维护**：支持多用户隔离权限、家庭线路自动测速优选、应用内一键检测更新（带进度条、网速显示与 SHA-256 校验原地覆盖升级）。

---

## 技术架构文档（点击查看详情）

为保持首页清爽，详细的工程架构与模块设计已拆分为独立文档，点击下方链接即可阅读：

| 文档 | 内容说明 |
| :--- | :--- |
| **[Go 语言后台架构设计 (`docs/BACKEND_ARCHITECTURE.md`)](docs/BACKEND_ARCHITECTURE.md)** | 分层结构、Go 单二进制内嵌前端、`internal/quark` 双鉴权 302 链路、临时预览池与 7 天防误删、文件夹级追更调度、SQLite 8 表设计、RBAC 权限与安全模型 |
| **[三端客户端架构设计 (`docs/CLIENT_ARCHITECTURE.md`)](docs/CLIENT_ARCHITECTURE.md)** | **Android 手机端**（WebView 桥 + 原生播放器 + 动态内存预算）、**Android TV 端**（Leanback 遥控交互 + 局域网配对 + 拼音键盘）、**Windows / macOS 桌面端**（Tauri v2 + Rust 多线程 Range 代理 + mpv IPC） |
| **[核心算法说明 (`docs/ALGORITHMS.md`)](docs/ALGORITHMS.md)** | 搜片去重与评分排序、Range 并发分片调度、杜比视界策略、动态内存缓冲计算等核心算法解析 |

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
| **什么是「免 Cookie」？** | 拉流请求需携带账号 Cookie 与 Referer | 链接自带一次性时效签名，拉流**不传主账号 Cookie**，跨网/多端并发更抗风控不易掉号 |

---

## 原理解析二：客户端多线程分片拉流引擎的优点

月映的 **Android（手机 / TV）与 Desktop（Windows / macOS）原生客户端** 均在本地内置了 **多线程并发 Range 分片拉流代理引擎**，视频流由客户端**直接连接夸克 CDN（完全不消耗 NAS 宽带）**：

1. **突破单连接限速，带宽直接拉满**：将视频按固定窗口切片并行发起 `HTTP Range` 请求，实测桌面端可达 **41.7 MB/s**、手机端 63.62 GB 原盘可达 **14.6 MB/s**。
2. **滑动窗口预读，快进拖动秒级响应**：拖动进度条时立即取消旧在途请求，新位置优先抢占全部并发线程。
3. **动态内存预算，超大原盘稳播不闪退**：结合视频总体积三档（`≤5GB` / `5~25GB` / `>25GB`）与设备运存动态收敛缓冲池上限。
4. **单分片瞬断自动重试**：单个 TCP 分片波动仅重试该小分片，不会中断整条播放链路。
5. **纯本地回环代理，0 NAS 流量压力**：飞牛 NAS / 服务端仅在起播和切集时返回几 KB 元数据 JSON。

---

## 服务端与多端客户端部署矩阵

所有安装包均在 [GitHub Releases](https://github.com/xiaohui1/mooncast/releases) 与国内 Gitee Release 同步发布，并附带 `SHA256SUMS` 校验文件：

| 平台 / 形态 | 交付产物 | 说明 |
| :--- | :--- | :--- |
| **飞牛 fnOS（x86_64 / ARM64）** | `mooncast_<版本号>_x86.fpk` / `mooncast_<版本号>_arm.fpk` | 飞牛应用中心「手动安装」上传对应架构 `.fpk` 即可使用，支持自定义端口与数据持久化 |
| **Docker Compose** | `ghcr.io/xiaohui1/mooncast:latest` · `mooncast-v<版本号>-docker-kit.zip` | 单 `/data` 目录持久化，支持 `amd64` 与 `arm64` 多架构自动拉取 |
| **Linux 独立二进制** | `mooncast-v<版本号>-linux-amd64.tar.gz` / `linux-arm64.tar.gz` | 单二进制开箱即用，内嵌前端静态资源，指定数据目录即可运行 |
| **Android 手机端** | `mooncast-mobile-v<版本号>.apk` | 全面屏悬浮导航 + Media3/`libmpv` 双内核 + 本地多线程拉流 + 动态内存预算 |
| **Android TV 端** | `mooncast-tv-v<版本号>.apk` | Leanback 遥控器适配、分屏扫码配对、内置拼音首字母键盘、HDMI 直通与 4K 硬解 |
| **Windows 桌面端** | `mooncast-windows-x64-v<版本号>-setup.exe` | Tauri v2 + 内置 `mpv` 4K/HDR 硬解与本地多线程代理，支持带进度条在线更新 |
| **macOS 桌面端（Apple Silicon）** | `mooncast-macos-arm64-v<版本号>.dmg` | Apple Silicon（M1-M4）原生 `VideoToolbox` + `MoltenVK` Vulkan 渲染，支持在线更新 |

---

## 快速部署、环境变量与新手上手指南

> [!IMPORTANT]
> **首次启动默认账号密码在哪里看？**  
> 为防止弱口令暴露风险，月映**没有固定默认密码**（不是 `admin/123456`）。首次启动时系统会自动生成随机高强度密码，默认用户名为 **`admin`**，并将凭据写入数据目录下的 **`init_credentials.txt`**（同时打印在首次启动日志中）。  
> 如果找不到该文件或忘记密码，可在数据目录所在机器上执行：
> ```bash
> # 方式一：命令行重置（推荐，执行完自动退出）
> MOONCAST_DATA=/你的/data目录 ./mooncast -reset-admin-password 你的新密码
> # 方式二：Docker 容器内重置
> docker exec -it mooncast /app/mooncast -reset-admin-password 你的新密码
> ```

---

### 1. 三种服务端部署方式

#### 方式一：Docker Compose 一键部署（推荐通用 NAS / Linux 服务器）
1. 在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载 `mooncast-v<版本号>-docker-kit.zip` 并解压：
   ```bash
   mkdir -p mooncast && unzip -q mooncast-v<版本号>-docker-kit.zip -d mooncast
   cd mooncast && chmod +x auto-update.sh && docker compose up -d
   ```
2. **数据持久化位置**：所有数据库（`mooncast.db`）、海报缓存与日志均保存在解压目录同级的 **`./data`** 文件夹中（对应容器内 `/data`）。
3. **查看初始账号密码**：
   ```bash
   cat ./data/init_credentials.txt
   ```
4. **常用环境变量修改**（编辑 `docker-compose.yml` 中的 `environment` 或 `ports` 后执行 `docker compose up -d` 生效）：
   - `MOONCAST_DATA=/data`：容器内数据目录（一般保持默认即可，通过 `volumes: ./data:/data` 映射到宿主机）
   - `MOONCAST_LISTEN=:5220`：服务监听端口（如需改对外端口，直接改 `ports: "新端口:5220"` 更简单）
   - `TZ=Asia/Shanghai`：时区设置（影响自动追更定时与日志时间）

---

#### 方式二：飞牛 fnOS 原生安装包（`.fpk`）部署
1. 在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载对应设备架构的安装包：
   - Intel / AMD x86 NAS：选择 `mooncast_<版本号>_x86.fpk`
   - ARM64 设备：选择 `mooncast_<版本号>_arm.fpk`
2. 打开飞牛桌面 **「应用中心」→「手动安装」**，上传下载好的 `.fpk` 文件。
3. **安装向导配置**：
   - 可直接自定义服务端口（默认 `5220`）；
   - **强烈建议在安装授权时指定一个独立的数据共享文件夹**（例如在文件管理中新建 `/vol1/1000/mooncast` 授权给应用），这样后续卸载/升级应用时，账号、夸克登录态和影库数据都不会丢失。
4. **查看初始账号密码**：
   - 打开飞牛「文件管理」，进入你授权的数据目录 → `data/init_credentials.txt` 即可看到用户名 `admin` 与初始随机密码；
   - 若未单独授权共享目录，可在应用详情或日志目录 `logs/mooncast.log` 中搜索 `init_credentials` 或初始密码日志。

---

#### 方式三：Linux 独立二进制部署（裸机 / Systemd）
1. 在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载对应架构压缩包并解压：
   ```bash
   tar -xzf mooncast-v<版本号>-linux-amd64.tar.gz   # ARM64 请选 linux-arm64
   chmod +x mooncast
   ```
2. **配置环境变量并启动**：
   ```bash
   export MOONCAST_DATA=/opt/mooncast/data   # 强烈建议设为绝对路径；不设则默认为当前目录 ./data
   export MOONCAST_LISTEN=:5220              # 监听端口，默认 :5220
   export TZ=Asia/Shanghai                   # 时区（可选）
   ./mooncast
   ```
   > **环境变量一览**：
   > | 变量名 | 默认值 | 说明 |
   > | :--- | :--- | :--- |
   > | `MOONCAST_DATA` | `./data` | 数据持久化根目录（存放 `mooncast.db`、海报缓存、搜索缓存、`init_credentials.txt`） |
   > | `MOONCAST_LISTEN` | `:5220` | HTTP 服务监听地址与端口（如 `:5220` 或 `127.0.0.1:5220`） |
   > | `MOONCAST_LOGS` | `${MOONCAST_DATA}/logs` | 日志文件目录（可单独指定） |
   > | `MOONCAST_RESET_ADMIN_PASSWORD` | 空 | 临时设为新密码（至少 4 位）重启一次即可重置管理员密码（重置后请移除该变量） |
   > | `HTTP_PROXY` / `HTTPS_PROXY` | 空 | 仅在需要代理访问 TMDB 刮削时配置（也可直接在网页后台设置） |

3. **后台常驻运行（Systemd 示例）**：
   ```ini
   # /etc/systemd/system/mooncast.service
   [Unit]
   Description=MoonCast Server
   After=network.target

   [Service]
   Type=simple
   Environment="MOONCAST_DATA=/opt/mooncast/data"
   Environment="MOONCAST_LISTEN=:5220"
   Environment="TZ=Asia/Shanghai"
   ExecStart=/opt/mooncast/mooncast
   Restart=on-failure

   [Install]
   WantedBy=multi-user.target
   ```
   执行 `systemctl daemon-reload && systemctl enable --now mooncast` 即可开机自启，初始密码在 `/opt/mooncast/data/init_credentials.txt` 查看。

---

### 2. 部署完成后如何使用？（4 步快速上手）
1. **登录后台**：浏览器访问 `http://你的设备IP:5220`，输入用户名 `admin` 与 `init_credentials.txt` 中的初始密码登录。
2. **修改密码**：登录后进入右上角「系统设置 / 管理后台」，第一时间修改管理员密码（如需给家人/朋友使用，可顺便开启或管理子账号/访客权限）。
3. **绑定夸克网盘（需配合 88VIP / 夸克会员）**：在设置页面完成夸克账号绑定（**PC 码**负责搜片临时转存与影库入库；**TV 码**负责 4K 原画/杜比视界直连播放，详见上方原理解析）。
4. **开始观影与连接多端客户端**：
   - 网页端直接搜片点击即可播放或收藏追更；
   - **连接手机（Android）/ 电视（Android TV）/ 电脑（Windows / macOS）客户端（重要）**：
     > **⚠️ 关于客户端内置默认订阅地址的说明**：Releases 预编译客户端中可能默认内置了作者的自用/演示订阅路线，**首次连接自建服务端时，请务必先清空默认订阅地址，再填写你自己的服务器地址与端口**（如 `http://你的设备IP:5220`），否则客户端仍会尝试连接默认地址导致无法登录自己的影库。
     - **手机端（Android）**：点击 **「我的」→「服务器路线」**，清空订阅地址，将下方的服务器地址改为你的 NAS / 服务器地址与端口；
     - **电脑端（Windows / macOS）**：点击 **「客户端设置」→「服务器路线」**，去掉默认订阅地址，将下方的服务器地址改为你的服务端地址与端口；
     - **电视端（Android TV）**：在服务端/线路设置中清空默认订阅并填写你的服务端地址；
     - **注意区分内外网地址**：在家中同一局域网内请填写局域网地址（如 `http://192.168.x.x:5220`），在外远程观影请填写你自行配置的公网 IP / 域名 / 穿透地址。

---

### 3. 从源码构建（简要）
- **服务端 + Web**：`cd web && npm install && npm run build`，随后根目录执行 `CGO_ENABLED=0 go build -o mooncast ./cmd/mooncast`
- **Android 手机 / TV**：进入 `android/` 执行 `./gradlew :app:assembleMobileRelease :app:assembleTvRelease`（默认订阅与更新地址通过环境变量 `MOONCAST_DEFAULT_SUB_URL` / `MOONCAST_DEFAULT_UPDATE_URL` 注入，源码不含任何私有配置）
- **Desktop（Win / macOS）**：进入 `desktop/` 执行 `npm install && npx tauri build`（具体见 `.github/workflows/` 构建流水线定义）

---

## 开源协议与第三方开源致谢

### 1. 本项目开源协议（修改必须开源）
本项目整体采用 **GNU AGPL-3.0** 开源许可协议发布（见仓库根目录 `LICENSE` 与 `NOTICE`）：
- **允许**：自由学习、研究、使用、修改与再分发本项目源码或编译产物；
- **强制义务（Copyleft）**：
  1. **修改必须开源**：任何基于本项目源码的修改版本、衍生项目，在向外分发二进制/源码时，**必须采用相同协议完整开源修改后的全部源码**；若采用 AGPL-3.0，通过网络向第三方提供修改后服务端访问时，同样须向用户提供对应源码；
  2. **保留版权与声明**：必须完整保留原作者及上游第三方项目的版权声明、许可声明与 `NOTICE` 文件；
  3. **禁止商业侵权**：请同时遵守下方上游非商业组件（如 LitePan）的许可限制，勿将本项目直接包装为付费商业 SaaS 出售。

### 2. 第三方开源致谢
本项目在架构与功能实现中集成或参考了以下优秀开源项目，特此致谢并严格遵守其开源许可：

| 上游项目 | 开源协议 | 仓库地址 | 参考 / 集成说明 |
| :--- | :--- | :--- | :--- |
| **PanSou** | MIT | https://github.com/fish2018/pansou | 内置多源聚合搜索核心引擎 |
| **LitePan** | PolyForm Noncommercial 1.0.0 | https://github.com/Ponphil/LitePan | 参考 HTTP 隔离传输、302 播放链路与刮削规则（非商业用途） |
| **quark-auto-save** | GNU AGPL-3.0 | https://github.com/Cp0204/quark-auto-save | 对照实现夸克分享转存闭环与剧集追更思路 |
| **FongMi/TV** | GNU GPL-3.0 | https://github.com/FongMi/TV | Android 播放器内核封装、TV 遥控器 HUD 交互 |
| **takagen99/Box** | GNU AGPL-3.0 | https://github.com/takagen99/Box | 播放器交互细节参考 |

---

## 免责声明

本项目是业余时间维护的**个人媒体库与技术研究工具**，**本身不提供、不存储、不分发任何影视成片、图片资源库或固定播放地址，也不内置资源数据库**。

所有在线检索与播放能力均依赖于使用者自行配置的网盘账号 Cookie / 登录态、自行启用的聚合插件以及对观看内容是否拥有合法权利。请仅用于**个人学习交流与合法观看自有 / 已授权内容**；因使用本项目或违反网盘用户协议、当地法律法规产生的一切风险与责任均由使用者自行承担。
