# Go 语言后台架构设计（Backend Architecture）

> 本文档介绍 **月映 · MoonCast** Go 语言服务端的整体架构、核心模块职责、数据持久化模型与播放调度链路。

---

## 1. 设计目标与总体架构

MoonCast 服务端定位为**轻量级个人云影院控制面（Control Plane）**，采用 **Go 1.26 单二进制 + 内嵌 React 19 SPA（`//go:embed`）+ SQLite WAL 单库** 的极简架构：

- **零外部数据库依赖**：仅需挂载一个 `/data` 数据卷即可持久化数据库、本地海报缓存、搜索缓存与运行日志。
- **控制面与数据面分离**：服务端只负责搜索聚合、临时转存调度、元数据刮削、用户权限与签发播放地址；**大体积 4K 视频字节流由客户端直连网盘 CDN**（302 重定向或客户端本地 Range 并发代理），不经 NAS 上传带宽中继。
- **安全与风控隔离**：通过独立的 `httpx` 传输层隔离代理配置与直连请求，配合令牌桶限流与 HMAC 流签名保障多用户与公网穿透场景的安全。

### 系统架构总览

月映采用 **「Go 单二进制一体后端 + React 19 双视图前端 + 多端原生客户端（Android 手机/TV & Win x64 / macOS ARM64 桌面端）+ SQLite WAL 单目录存储 + 夸克 302 原画直连」** 的极简高性能架构，全部核心搜索排序、画质评估、放映室同步与字幕转码均由 **100% 本地确定性算法**驱动，零外部数据库与 AI 依赖。

```mermaid
flowchart TB
    subgraph Client["前端与多端客户端层"]
        PC["Web PC 桌面影院视图<br/>macOS 悬浮毛玻璃 / 多列检索 / 快捷键"]
        MOB["Web 移动端视图 (iPhone/Android 竖横屏)<br/>底部悬浮导航 / 全屏抽屉 / LIFO 返回栈"]
        AND_M["Android 手机端 (android/ :app mobile)<br/>安全区 WebView + MoonCastNative + Media3/libmpv"]
        AND_TV["Android TV 端 (android/ :app tv)<br/>Leanback 遥控器 / 扫码配对 / HDMI 直通"]
        DESK["桌面端客户端 (desktop/ Win x64 & macOS ARM64)<br/>Tauri v2 + mpv 4K 硬解 + 12 线程代理"]
        SYNC["一起看放映室同步引擎<br/>30s NTP RTT 校准 + 三段式防抖追赶"]
        SUB_FE["外挂字幕前端引擎<br/>6 阶段编码探测 + ASS 绘图过滤 + 5 级关联"]
    end

    subgraph Server["核心服务层 · Go 单二进制 (//go:embed 托管静态资源)"]
        API["Chi HTTP / WebSocket 路由<br/>JWT & Visitor 隔离 + 防伪造真实 IP 分档限流"]
        SEARCH["聚合搜片与本地排序引擎<br/>Singleflight + L1/L2 降噪 + 8 线程分页验活 + 9 级排序"]
        LIFE["生命周期与异步清理引擎<br/>临时预览缓存池 + 0ms 异步回收 + 收藏入库"]
        TRACK["自动追更与原子整体换源引擎<br/>4 档画质优选 + 杜比避坑 + 新仓转存/异步清旧"]
        PLAY["302 直连与媒体辅助引擎<br/>QuarkTV 4K 签名 302 + 本地多线程直连 + HLS/字幕代理"]
        ROOM["共享放映室 Hub<br/>权威版本号定序 + 显式指令单向广播 + 3m 空房回收"]
        SCRAPE["双源海报刮削与榜单缓存<br/>TMDB + 豆瓣直连兜底 + 30m 内存/磁盘缓存"]
    end

    subgraph Storage["数据与外部接口层"]
        DB["SQLite WAL (/data/mooncast.db)<br/>用户 / 影库 / 剧集 / 追更 / 历史 / 搜索云同步 / 字幕绑定"]
        QUARK["夸克网盘 & QuarkTV 接口<br/>原画 302 直连播放（零 NAS 代理流量）"]
        TG["多源资源插件与频道聚合"]
    end

    PC & MOB --> API
    AND_M & DESK --> MOB & PLAY
    AND_TV --> API & PLAY
    SYNC <-->|"WebSocket"| ROOM
    SUB_FE --> PLAY
    API --> SEARCH & LIFE & TRACK & PLAY & SCRAPE
    SEARCH --> TG
    SEARCH & LIFE & TRACK & PLAY --> QUARK
    LIFE & TRACK & SCRAPE & ROOM --> DB
```

### 核心架构简介

| 架构支柱 | 核心设计 | 工程收益 |
| :--- | :--- | :--- |
| **单二进制单卷架构** | Go 后端通过 `//go:embed` 内嵌 Vite 前端产物，全部运行状态（SQLite WAL、海报缓存、日志、搜索缓存）收敛在单一 `/data` 目录 | Docker / 飞牛 `.fpk` / 独立二进制开箱即用，零外部数据库依赖，迁移只需拷贝 `/data` |
| **302 极速直连零流量** | Web 端与原生客户端均直接获取 QuarkTV 302 / `dl-pc-zb` 直连流（客户端内置 12 线程本地 Range 代理直连 CDN） | 4K 杜比视界/原盘直接从夸克 CDN 下发至播放器，**0 MB NAS 代理带宽开销** |
| **100% 本地确定性算法** | 搜片 9 级多维排序、目录 4 档 8 级画质评分、放映室 NTP RTT + 三段式防抖同步、字幕 6 阶段编码探测（详见 [核心算法说明](ALGORITHMS.md)） | 零外部 AI 依赖、毫秒级响应、全链路单元测试可回归验证 |
| **共享内核 + 多端协同** | Web PC/Mobile 双视图复用业务内核；Android 手机端通过 `MoonCastNative` 桥接原生双内核与 LIFO 返回栈；TV 端采用 Leanback 原生遥控器 UI；桌面端采用 Tauri v2 + mpv；搜索/观看历史跨端云同步 | 各端兼具原生解码能力（杜比视界/多音轨/ASS）与统一片源检索体验 |
| **全链路异步与原子换仓** | 预览关闭、收藏清理、一键清扫及追更整体换源清旧仓全面异步化；换源采用「先验新源 → 建新仓转存 → 切换 DB → 后台删旧仓」 | 关窗 0ms 秒响无卡顿，换源彻底清理旧云盘文件且绝不丢片 |
| **AGPL-3.0 开源四端独立发布** | 公开仓通过 4 条独立工作流（`release-server` / `release-android` / `release-windows` / `release-macos`，均支持 `dry_run` 演练）按 `release-v*` 标签自动构建服务端双架构二进制、飞牛 `.fpk`、多架构 Docker 镜像、Android 手机/TV `.apk` 及桌面端安装包 | 源码与工程文档完全透明开放，四端独立并行构建、按需发版、一键升级 |

---

## 2. 目录与核心模块划分

| 目录 | 核心职责 |
| :--- | :--- |
| `cmd/mooncast/main.go` | 程序入口：解析参数（含应急重置管理员密码 `--reset-admin-password`）、初始化 SQLite、装配各业务服务与 HTTP 路由、优雅退出 |
| `internal/server/` | Chi 路由、三层 RBAC 鉴权（公开/游客/登录用户/管理员）、分档 IP 限流器 `iprate.go`、REST API 处理器与错误降噪日志中间件 |
| `internal/database/` | SQLite WAL 连接管理、表结构自动迁移、多用户隔离查询与设置读写 |
| `internal/httpx/` | 独立封装的 HTTP Client（避免第三方插件修改 `http.DefaultTransport` 污染网盘直连请求） |
| `internal/quark/` | 夸克双鉴权体系实现：`client.go` / `ops.go` / `share.go`（PC Cookie 管理、目录缓存、分享转存）与 `tv_client.go` / `tv_service.go` / `play302.go`（TV OAuth 签发免 Cookie 302 与 HLS 清单改写） |
| `internal/pansou/` & `internal/pansou_core/` | 搜片门面与聚合插件核心：10 分钟净化候选池、singleflight 防击穿、8 线程并发夸克链接验活、多维画质/体积排序 |
| `internal/lifecycle/` | 「阅后即焚」临时预览目录管理（`/_MoonCast_Tmp/<session_id>`）、心跳续期、TTL/容量阈值异步清理与 **7 天观看历史防误删白名单** |
| `internal/tracker/` | 剧集文件夹级自动追更调度器（支持定时巡检、正则过滤、剧集重命名与源失效原子换源） |
| `internal/scraper/` & `internal/douban/` | 豆瓣热映榜单缓存、TMDB/豆瓣双源元数据刮削与本地海报落盘代理 |
| `internal/room/` | 「一起看」WebSocket 共享放映室：房主进度广播、RTT 时钟校准与成员状态同步 |
| `internal/subtitle/` | 在线字幕检索与外挂字幕格式代理/转换 |
| `internal/updater/` | 服务端与各端版本检查/更新元数据接口 |

---

## 3. 核心业务链路

### 3.1 夸克双鉴权播放链路（PC Cookie + TV OAuth）
1. **PC Cookie（管理与原画基石）**：负责网盘空间管理、分享解析、临时转存、目录清理、收藏入库及为原生端签发直连下载地址。
2. **TV OAuth Token（302 与防风控引擎）**：签发带一次性时效签名的 CDN 直链（支持 302 跳转与 4K/2K/1080P 云转码 HLS），拉流请求不携带主账号 Cookie，有效降低多设备/跨网风控掉号风险；遇到 CDN 缺少 `.m3u8` CORS 头时，服务端仅改写 KB 级清单文本，`.ts` 分片仍直连 CDN。

### 3.2 「阅后即焚」预览池与无感续播
- 用户点击搜索结果后，服务端在 `/_MoonCast_Tmp/` 下创建临时目录并快速轮询转存任务，返回可播文件与同目录字幕列表。
- 播放器心跳（`heartbeat`）延长会话活跃时间；后台定期清理过期或超容量的临时目录，**同时自动跳过近 7 天内出现在 `watch_history` 中的片源**。
- 即使临时目录已被清理，再次从「继续观看」起播时，服务端会自动依据 `media_key` 记录的原始分享信息重新按集映射重建，无需手动重新搜索。

### 3.3 高并发搜片与防雪崩保护
- **分档限流**：`iprate.go` 针对首页榜单、搜片接口（`0.5 req/s, burst 3`）、重解析、播放与流代理设置独立令牌桶。
- **单飞合并 + 候选池缓存**：同一关键词并发搜索走 `singleflight` 合并；结果净化排序后写入 10 分钟内存候选池，前端滚动时按游标分页 8 线程按需验活。

---

## 4. 数据库表结构（SQLite WAL）

1. `app_settings`：全局系统设置（夸克凭证、TV OAuth、TMDB/插件/代理配置、JWT 与流签名密钥、注册开关等）。
2. `users`：多用户账户与角色（`admin` / `user`、`disabled` 状态）。
3. `preview_sessions`：临时预览会话状态、目录 `fid`、心跳时间戳。
4. `media_items`：按 `user_id` 严格隔离的个人收藏影库与海报元数据。
5. `media_episodes`：分集与网盘 `quark_fid` 映射关系（零 `.strm` 文件）。
6. `tv_subscriptions`：文件夹级追更任务配置与最后检查状态。
7. `watch_history`：多端对齐的观看进度、集数名称与封面缓存。
8. `skip_marks`：按用户与影片维度的片头/片尾跳过秒数。
9. `search_history`：登录用户的云端搜片历史同步。

---

## 5. 多用户权限边界（RBAC）

| 权限级别 | 覆盖范围 | 说明 |
| :--- | :--- | :--- |
| **公开 / HMAC 验签** | 健康检查、登录注册、验证码、海报静态资源、`/api/v1/stream/{302,m3u8,ts}` | 播放流依赖服务端签发的短期 HMAC 签名，不暴露长期凭证 |
| **游客可访问 (`OptionalAuth`)** | 豆瓣发现页、搜片与临时预览播放 | 基于 `mooncast_vid` Cookie 隔离游客临时会话 |
| **登录用户 (`RequireUser`)** | 收藏入库、个人影库、追更、观看历史、片头片尾、个人改密 | 严格校验 `row.UserID == claims.UserID`，管理员也无法混看他人私有收藏 |
| **管理员 (`RequireAdmin`)** | 系统设置、夸克双扫码绑定、插件/代理配置、用户管理与重置密码 | 普通用户调用返回 `403 Forbidden` |
