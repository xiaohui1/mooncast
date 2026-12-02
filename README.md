<h1 align="center">月映 · MoonCast</h1>

<p align="center">
  轻量私有云盘家庭影院 · 4K 原画 302 极速直连 · 多端同步观影
</p>

<p align="center">
  <a href="https://github.com/xiaohui1/mooncast/releases">📦 下载中心 (Releases)</a> ·
  <a href="CHANGELOG.md">📝 更新日志 (CHANGELOG)</a> ·
  <a href="docs/ALGORITHMS.md">🧠 核心算法白皮书</a>
</p>

> 本仓库为 **月映 · MoonCast 公开成品与文档仓库**，仅发布编译成品安装包（飞牛 fnOS `.fpk`、Docker 镜像、Linux 独立二进制、Android 手机/TV `.apk`、Windows `.exe` 与 macOS ARM64 `.dmg`）、更新索引（`version.json` / `packages.json`）、更新日志与脱敏技术文档。

---

## 核心特性

- **4K 原画 302 极速直连（零 NAS 代理流量）**：播放直连获取云盘高码原画流，Android 原生端内置多线程本地 Range 代理直连 CDN，4K 杜比视界与高码 REMUX 秒开流畅、零服务端中转带宽压力。
- **全站聚合搜片与 9 级本地排序**：内置多源聚合搜片与单飞并发合并，双层上下文降噪自动过滤标题党虚标、非影视与空包资源，8 线程按需验活并支持首屏 20 条秒出与滚动续拉。
- **文件夹级精准追更与原子整体换源**：自动按画质评分优选高码片源并主动避开普通屏幕偏色的杜比视界资源；追更源失效后支持一键先验转存再原子切换，旧目录异步清理不丢片。
- **「一起看」共享放映室**：支持多人同看、房主进度控制、30 秒周期 NTP RTT 校准与平滑变速追赶同步，弱网环境自动保护不打断缓冲。
- **全链路外挂字幕与免 Key 在线搜字幕**：内置 6 阶段编码探测（完美兼容 UTF-16 / GBK / UTF-8）与 ASS 矢量绘图过滤，支持无字幕小蓝点推荐与纯透明电影级自绘字幕层。
- **多端统一体验与云端同步**：个人影库、观看历史、搜索历史与字幕偏好跨端云同步；移动端底部悬浮导航搭配全层级返回手势拦截，操作顺滑跟手。

---

## 服务端与多端客户端部署矩阵

所有安装包均在 [GitHub Releases](https://github.com/xiaohui1/mooncast/releases) 页面统一发布，并提供 `SHA256SUMS` 校验文件：

| 平台 / 形态 | 交付产物 | 说明 |
| :--- | :--- | :--- |
| **飞牛 fnOS（x86_64 / ARM64）** | `mooncast_<版本号>_x86.fpk` / `mooncast_<版本号>_arm.fpk` | 飞牛应用中心「手动安装」上传对应架构 `.fpk` 即可使用 |
| **Docker Compose** | `ghcr.io/xiaohui1/mooncast:latest` · `mooncast-v<版本号>-docker-kit.zip` | 单 `/data` 目录持久化，支持 `amd64` 与 `arm64` 多架构自动拉取 |
| **Linux 独立二进制** | `mooncast-v<版本号>-linux-amd64.tar.gz` / `linux-arm64.tar.gz` | 单二进制开箱即用，内嵌前端静态资源，仅需指定数据目录即可运行 |
| **Android 手机端** | `mooncast-mobile-v<版本号>.apk` | 全面屏安全区 WebView + 原生 Media3/libmpv 双内核播放、杜比视界/多音轨/ASS 字幕、全层级返回拦截、支持 OTA 原地升级 |
| **Android TV 端** | `mooncast-tv-v<版本号>.apk` | Leanback 遥控器交互、TV 扫码配对、HDMI 音频直通，支持 OTA 原地升级 |
| **Windows 桌面端** | `mooncast-windows-x64-v<版本号>-setup.exe` | Tauri v2 + 内置 `mpv` 4K/杜比视界硬解引擎、无白边沉浸式控制栏、中文输入法搜字幕、支持在线更新 |
| **macOS 桌面端（Apple Silicon）** | `mooncast-macos-arm64-v<版本号>.dmg` | Apple Silicon（M 系列芯片）原生 `VideoToolbox` 硬解、原生融合顶栏、支持在线更新 |

---

## 快速部署指引

### 1. Docker 一键部署（单目录 `/data` 持久化）

从 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载对应版本的 `mooncast-v<版本号>-docker-kit.zip`：

```bash
mkdir -p mooncast && unzip -q mooncast-v<版本号>-docker-kit.zip -d mooncast
cd mooncast && chmod +x auto-update.sh && docker compose up -d
```

服务默认监听 `5220` 端口，全部数据库、海报缓存与运行日志均保存在挂载的 `/data` 目录中。

### 2. 飞牛 fnOS 安装

1. 根据设备处理器架构在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载 `mooncast_<版本号>_x86.fpk` 或 `mooncast_<版本号>_arm.fpk`；
2. 打开飞牛「应用中心 → 手动安装」，上传 `.fpk` 文件并按向导完成安装。

### 3. Android 手机 / Android TV 客户端安装与升级

1. 手机下载 `mooncast-mobile-v<版本号>.apk`，电视/盒子下载 `mooncast-tv-v<版本号>.apk`；
2. 正式发布版采用固定 Release 签名，后续新版本支持在 APP 内检测更新并 **原地覆盖升级**；
3. 若此前曾安装过早期测试版（随机签名或 `-debug.apk`），首次切换至正式固定签名版时请先卸载旧包一次。

### 4. Windows / macOS（Apple Silicon）桌面端安装

1. **Windows 10/11 (x64)**：下载并运行 `mooncast-windows-x64-v<版本号>-setup.exe`，内置 `mpv` 4K 硬解引擎，覆盖安装会自动关闭旧进程；
2. **macOS (Apple Silicon / M1-M4)**：
   - **方式 A（推荐，无隔离弹窗）**：在终端执行以下命令从国内码云直连安装（自动清除隔离标记，后续 App 内在线更新零弹窗）：
     ```bash
     curl -fL "https://gitee.com/yueguang145/mooncast-endpoints/releases/download/v<版本号>/mooncast-macos-arm64-v<版本号>.dmg" -o /tmp/mc.dmg && hdiutil attach /tmp/mc.dmg -nobrowse -mountpoint /tmp/mc_mnt && rm -rf /Applications/MoonCast.app && cp -R /tmp/mc_mnt/MoonCast.app /Applications/MoonCast.app && hdiutil detach /tmp/mc_mnt && xattr -cr /Applications/MoonCast.app && open /Applications/MoonCast.app
     ```
   - **方式 B（手动下载 `.dmg`）**：拖入「应用程序」后，若微信/浏览器下载触发系统提示「已损坏」或未签名，执行一次 `xattr -cr /Applications/MoonCast.app`（或在「系统设置 → 隐私与安全性」点击「仍要打开」）即可，之后应用内检查更新不再弹窗；
3. 桌面端支持内建「检查更新」与本地诊断日志，自动通过订阅/直连线路接入服务端。

---

## 相关文档与说明

- 更新详情与历史演进：[`CHANGELOG.md`](CHANGELOG.md)
- 本地确定性算法与工程原理：[`docs/ALGORITHMS.md`](docs/ALGORITHMS.md)
- 发布包完整性校验：每次随 Release 附带 `SHA256SUMS`，下载后可执行 `sha256sum -c SHA256SUMS` 校验。
