# 月映 · MoonCast 完整部署与升级指南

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

## 1. 三种服务端部署方式

### 1.1 方式一：Docker Compose 一键部署（推荐通用 NAS / Linux 服务器）

1. **目录结构（单卷映射）**：只需映射一个宿主机目录到容器 `/data`，以下全部持久化数据均自动保存在该目录内：
   * `mooncast.db`：SQLite 数据库（用户、影库、追更、历史、设置）
   * `posters/`：本地海报与封面缓存
   * `search-cache/`：内置搜索索引缓存
   * `logs/`：按天分类的运行与播放诊断日志
   * `init_credentials.txt`：首次启动生成的初始管理员账密

2. **启动命令**：在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载 `mooncast-v<版本号>-docker-kit.zip` 并解压：
   ```bash
   mkdir -p mooncast && unzip -q mooncast-v<版本号>-docker-kit.zip -d mooncast
   cd mooncast && chmod +x auto-update.sh && docker compose up -d
   ```

3. **查看初始账号密码**：
   ```bash
   cat ./data/init_credentials.txt
   ```

4. **常用环境变量修改**（编辑 `docker-compose.yml` 中的 `environment` 或 `ports` 后执行 `docker compose up -d` 生效）：
   * `MOONCAST_DATA=/data`：容器内数据目录（一般保持默认即可，通过 `volumes: ./data:/data` 映射到宿主机）
   * `MOONCAST_LISTEN=:5220`：服务监听端口（如需改对外端口，直接改 `ports: "新端口:5220"` 更简单）
   * `TZ=Asia/Shanghai`：时区设置（影响按天日志与定时追更时间）

5. **日常升级**：
   ```bash
   ./auto-update.sh
   # 或手动执行：
   docker compose pull && docker compose up -d
   ```

6. **容器内配置代理说明（直接填 `127.0.0.1` 即可）**：
   * 官方 `docker-compose.yml` 采用标准 `bridge` 端口映射（`5220:5220`，在飞牛/群晖 Docker 面板中可直接点击端口打开页面），同时预置了 `extra_hosts: ["host.docker.internal:host-gateway"]`。
   * 月映后端会自动识别容器环境：您在后台设置页直接填写宿主机本地代理（如 **`http://127.0.0.1:7890`**），程序会自动将其路由至宿主机网关端口，**无需手动改写为 `host.docker.internal`**。

---

### 1.2 方式二：飞牛 fnOS 原生安装包（`.fpk`）部署

1. 在 [Releases](https://github.com/xiaohui1/mooncast/releases) 下载对应设备架构的安装包：
   * Intel / AMD x86 NAS：选择 `mooncast_<版本号>_x86.fpk`
   * ARM64 设备：选择 `mooncast_<版本号>_arm.fpk`
2. 打开飞牛桌面 **「应用中心」→「手动安装」**，上传下载好的 `.fpk` 文件。
3. **安装向导配置**：
   * 可直接自定义服务端口（默认 `5220`）；
   * **强烈建议在安装授权时指定一个独立的数据共享文件夹**（例如在文件管理中新建一个共享目录授权给应用），这样后续卸载/升级应用时，账号、夸克登录态和影库数据都不会丢失。
4. **查看初始账号密码**：
   * 打开飞牛「文件管理」，进入你授权的数据目录 → `data/init_credentials.txt` 即可看到用户名 `admin` 与初始随机密码；
   * 若未单独授权共享目录，可在应用详情或日志目录 `logs/mooncast.log` 中搜索 `init_credentials` 或初始密码日志。
5. **日常升级**：后续有新版时，可在应用内「管理 → 系统更新」查看更新日志与发布页，或上传新版 `.fpk` 覆盖升级。

---

### 1.3 方式三：Linux 独立二进制部署（裸机 / Systemd）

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

   **环境变量一览**：

   | 变量名 | 默认值 | 说明 |
   | :--- | :--- | :--- |
   | `MOONCAST_DATA` | `./data` | 数据持久化根目录（存放 `mooncast.db`、海报缓存、搜索缓存、`init_credentials.txt`） |
   | `MOONCAST_LISTEN` | `:5220` | HTTP 服务监听地址与端口（如 `:5220` 或 `127.0.0.1:5220`） |
   | `MOONCAST_LOGS` | `${MOONCAST_DATA}/logs` | 日志文件目录（可单独指定） |
   | `MOONCAST_RESET_ADMIN_PASSWORD` | 空 | 临时设为新密码（至少 4 位）重启一次即可重置管理员密码（重置后请移除该变量） |
   | `HTTP_PROXY` / `HTTPS_PROXY` | 空 | 仅在需要代理访问 TMDB 刮削时配置（也可直接在网页后台设置） |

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

## 2. 部署完成后如何使用？（4 步快速上手）

1. **登录后台**：浏览器访问 `http://你的设备IP:5220`，输入用户名 `admin` 与 `init_credentials.txt` 中的初始密码登录。
2. **修改密码**：登录后进入右上角「系统设置 / 管理后台」，第一时间修改管理员密码（如需给家人/朋友使用，可顺便开启或管理子账号/访客权限）。
3. **绑定夸克网盘（需配合 88VIP / 夸克会员）**：在设置页面完成夸克账号绑定（**PC 码**负责搜片临时转存与影库入库；**TV 码**负责 4K 原画/杜比视界直连播放，详见首页原理解析）。
4. **开始观影与连接多端客户端**：
   * 网页端直接搜片点击即可播放或收藏追更；
   * **连接手机（Android）/ 电视（Android TV）/ 电脑（Windows / macOS）客户端（重要）**：
     > **关于客户端内置默认订阅地址的说明**：Releases 预编译客户端中可能默认内置了作者的自用/演示订阅路线，**首次连接自建服务端时，请务必先清空默认订阅地址，再填写你自己的服务器地址与端口**（如 `http://你的设备IP:5220`），否则客户端仍会尝试连接默认地址导致无法登录自己的影库。
     * **手机端（Android）**：点击 **「我的」→「服务器路线」**，清空订阅地址，将下方的服务器地址改为你的 NAS / 服务器地址与端口；
     * **电脑端（Windows / macOS）**：点击 **「客户端设置」→「服务器路线」**，去掉默认订阅地址，将下方的服务器地址改为你的服务端地址与端口；
     * **电视端（Android TV）**：在服务端/线路设置中清空默认订阅并填写你的服务端地址；
     * **注意区分内外网地址**：在家中同一局域网内请填写局域网地址（如 `http://192.168.x.x:5220`），在外远程观影请填写你自行配置的公网 IP / 域名 / 穿透地址。

---

## 3. 从源码构建（简要）

* **服务端 + Web**：`cd web && npm install && npm run build`，随后根目录执行 `CGO_ENABLED=0 go build -o mooncast ./cmd/mooncast`
* **Android 手机 / TV**：进入 `android/` 执行 `./gradlew :app:assembleMobileRelease :app:assembleTvRelease`（默认订阅与更新地址通过环境变量 `MOONCAST_DEFAULT_SUB_URL` / `MOONCAST_DEFAULT_UPDATE_URL` 注入，源码不含任何私有配置）
* **Desktop（Win / macOS）**：进入 `desktop/` 执行 `npm install && npx tauri build`（具体见 `.github/workflows/` 构建流水线定义）
