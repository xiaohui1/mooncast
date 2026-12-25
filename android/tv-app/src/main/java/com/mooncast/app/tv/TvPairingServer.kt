package com.mooncast.app.tv

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import org.json.JSONObject
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.Inet4Address
import java.net.NetworkInterface
import java.net.ServerSocket
import java.net.Socket
import java.net.URLDecoder
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * 手机扫码推到电视的配置包。任意字段均可选，电视端按有值的项落地。
 */
data class TvPairingPayload(
    val serverUrl: String = "",
    val subscriptionUrl: String = "",
    val passphrase: String = "",
    val username: String = "",
    val password: String = "",
    val authToken: String = ""
)

/** 手机端「确认登录」的处理结果，回显到手机网页上。 */
data class TvPushResult(val ok: Boolean, val message: String)

/**
 * 局域网临时 HTTP 接收服务器。
 *
 * 电视端生成 `http://<TV_LAN_IP>:<PORT>/` 二维码，手机扫码后在网页填写
 * 服务器地址 / 账号 / 密码，点「确认登录」由电视端当场完成探测和登录，
 * 结果直接回显在手机页面上。
 */
class TvPairingServer(
    private val context: Context,
    private val onPayloadReceived: (TvPairingPayload) -> TvPushResult
) {
    private val running = AtomicBoolean(false)
    private var serverSocket: ServerSocket? = null
    // 配对页是短生命周期的本地服务：固定线程池避免局域网大量连接把线程打爆
    private val executor = Executors.newFixedThreadPool(4)
    private val acceptExecutor = Executors.newSingleThreadExecutor()

    var listenPort: Int = 0
        private set

    fun start(): String? {
        if (running.get()) {
            val ip = findLanIpv4(context) ?: return null
            return "http://$ip:$listenPort/"
        }
        return runCatching {
            val ss = ServerSocket(0)
            serverSocket = ss
            listenPort = ss.localPort
            running.set(true)
            acceptExecutor.submit { acceptLoop(ss) }
            val ip = findLanIpv4(context) ?: "127.0.0.1"
            "http://$ip:$listenPort/"
        }.getOrNull()
    }

    fun stop() {
        running.set(false)
        runCatching { serverSocket?.close() }
        serverSocket = null
        runCatching { acceptExecutor.shutdownNow() }
        runCatching { executor.shutdownNow() }
    }

    private fun acceptLoop(ss: ServerSocket) {
        while (running.get() && !ss.isClosed) {
            try {
                val sock = ss.accept()
                executor.submit { handleClient(sock) }
            } catch (_: Throwable) {
                if (!running.get()) break
            }
        }
    }

    private fun handleClient(sock: Socket) {
        sock.use { client ->
            client.soTimeout = 5000
            val reader = BufferedReader(InputStreamReader(client.getInputStream(), Charsets.UTF_8))
            val requestLine = reader.readLine() ?: return
            val parts = requestLine.split(" ")
            val method = parts.getOrNull(0)?.uppercase() ?: "GET"
            val path = parts.getOrNull(1) ?: "/"

            var contentLength = 0
            var contentType = ""
            while (true) {
                val headerLine = reader.readLine() ?: break
                if (headerLine.isEmpty()) break
                val colon = headerLine.indexOf(':')
                if (colon > 0) {
                    val k = headerLine.substring(0, colon).trim().lowercase()
                    val v = headerLine.substring(colon + 1).trim()
                    if (k == "content-length") contentLength = v.toIntOrNull() ?: 0
                    if (k == "content-type") contentType = v.lowercase()
                }
            }

            if (method == "POST" && path.startsWith("/push")) {
                val buf = CharArray(contentLength.coerceIn(0, 65536))
                var readTotal = 0
                while (readTotal < buf.size) {
                    val n = reader.read(buf, readTotal, buf.size - readTotal)
                    if (n <= 0) break
                    readTotal += n
                }
                val rawBody = String(buf, 0, readTotal)
                val payload = parsePayload(rawBody, contentType)
                val result = runCatching { onPayloadReceived(payload) }
                    .getOrElse { TvPushResult(false, "电视端处理失败：${it.message ?: "未知错误"}") }
                sendHtml(client, "200 OK", buildResultHtml(result))
            } else {
                sendHtml(client, "200 OK", buildPairingFormHtml())
            }
        }
    }

    private fun parsePayload(rawBody: String, contentType: String): TvPairingPayload {
        if (contentType.contains("application/json")) {
            val obj = runCatching { JSONObject(rawBody) }.getOrNull() ?: JSONObject()
            return TvPairingPayload(
                serverUrl = obj.optString("server_url", ""),
                subscriptionUrl = obj.optString("subscription_url", ""),
                passphrase = obj.optString("passphrase", ""),
                username = obj.optString("username", ""),
                password = obj.optString("password", ""),
                authToken = obj.optString("token", "")
            )
        }
        val params = linkedMapOf<String, String>()
        rawBody.split("&").forEach { pair ->
            val idx = pair.indexOf('=')
            if (idx > 0) {
                val k = URLDecoder.decode(pair.substring(0, idx), "UTF-8")
                val v = URLDecoder.decode(pair.substring(idx + 1), "UTF-8")
                params[k] = v.trim()
            }
        }
        return TvPairingPayload(
            serverUrl = params["server_url"].orEmpty(),
            subscriptionUrl = params["subscription_url"].orEmpty(),
            passphrase = params["passphrase"].orEmpty(),
            username = params["username"].orEmpty(),
            password = params["password"].orEmpty(),
            authToken = params["token"].orEmpty()
        )
    }

    private fun sendHtml(sock: Socket, status: String, html: String) {
        val bytes = html.toByteArray(Charsets.UTF_8)
        val headers = buildString {
            append("HTTP/1.1 $status\r\n")
            append("Content-Type: text/html; charset=utf-8\r\n")
            append("Content-Length: ${bytes.size}\r\n")
            append("Connection: close\r\n\r\n")
        }.toByteArray(Charsets.UTF_8)
        val out = sock.getOutputStream()
        out.write(headers)
        out.write(bytes)
        out.flush()
    }

    private fun buildPairingFormHtml(): String = """
        <!doctype html>
        <html>
        <head>
          <meta charset="utf-8" />
          <meta name="viewport" content="width=device-width,initial-scale=1" />
          <title>月映 TV 扫码登录</title>
          <style>
            *{box-sizing:border-box}
            html,body{margin:0;padding:0}
            body{background:#0B1120;color:#F8FAFC;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;padding:24px 16px 40px}
            .wrap{width:100%;max-width:440px;margin:0 auto}
            .card{background:#111827;border:1px solid #334155;border-radius:18px;padding:24px 20px}
            h2{margin:0 0 6px;color:#38BDF8;font-size:21px}
            .sub{margin:0 0 8px;color:#94A3B8;font-size:13px;line-height:1.5}
            label{display:block;font-size:13px;color:#94A3B8;margin:16px 0 6px}
            input{width:100%;padding:12px 14px;border-radius:12px;border:1px solid #334155;background:#1E293B;color:#F8FAFC;font-size:16px}
            input:focus{outline:none;border-color:#38BDF8}
            input::placeholder{color:#64748B}
            button{margin-top:22px;width:100%;padding:14px;border:0;border-radius:12px;background:#38BDF8;color:#0B1120;font-size:16px;font-weight:700}
            button:active{background:#2563EB;color:#FFFFFF}
            .tip{margin:14px 0 0;color:#64748B;font-size:12px;text-align:center}
          </style>
        </head>
        <body>
          <div class="wrap"><div class="card">
            <h2>月映 · MoonCast TV</h2>
            <p class="sub">填写账号密码后点「确认登录」，电视端会立即连通并登录</p>
            <form method="POST" action="/push">
              <label>月映服务器地址</label>
              <input name="server_url" placeholder="http://192.168.1.100:5220" autocomplete="off" inputmode="url" />
              <label>月映账号</label>
              <input name="username" placeholder="请输入用户名" autocomplete="username" required />
              <label>月映密码</label>
              <input name="password" type="password" placeholder="请输入密码" autocomplete="current-password" required />
              <button type="submit">确认登录</button>
              <p class="tip">服务器地址留空则使用电视上已保存的地址</p>
            </form>
          </div></div>
        </body>
        </html>
    """.trimIndent()

    private fun buildResultHtml(result: TvPushResult): String {
        val color = if (result.ok) "#34D399" else "#FCA5A5"
        val icon = if (result.ok) "✅" else "⚠️"
        val title = if (result.ok) "登录成功" else "登录失败"
        val escaped = result.message
            .replace("&", "&amp;")
            .replace("<", "&lt;")
            .replace(">", "&gt;")
        return """
        <!doctype html><html><head><meta charset="utf-8">
        <meta name="viewport" content="width=device-width,initial-scale=1">
        <title>$title</title>
        <style>
          html,body{margin:0;padding:0}
          body{background:#0B1120;color:#F8FAFC;font-family:-apple-system,BlinkMacSystemFont,sans-serif;padding:24px 16px 40px}
          .wrap{width:100%;max-width:420px;margin:0 auto}
          .card{background:#111827;border:1px solid #334155;border-radius:18px;padding:26px 22px;text-align:center}
          h2{margin:0 0 10px;color:$color;font-size:20px}
          p{color:#94A3B8;font-size:15px;line-height:1.5;margin:0 0 18px;word-break:break-all}
          a{display:inline-block;color:#38BDF8;text-decoration:none;font-size:15px;border:1px solid #334155;border-radius:12px;padding:10px 18px}
        </style></head>
        <body><div class="wrap"><div class="card">
          <h2>$icon $title</h2>
          <p>$escaped</p>
          <a href="/">返回重新填写</a>
        </div></div></body></html>
        """.trimIndent()
    }

    companion object {
        /**
         * 取电视本机当前用于联网的局域网 IPv4。
         *
         * 旧实现按网卡枚举顺序取第一个 site-local，多网卡 / VPN / 虚拟网卡时会取错。
         * 现在：先用 ConnectivityManager 拿到默认网络关联的网卡名精确匹配；
         * 匹配不到再按网卡名优先级打分（wlan0 / eth0 / en* 优先，排除 docker /
         * veth / tun / vpn / 回环等虚拟网卡），最后兜底任意私网 IPv4。
         */
        fun findLanIpv4(context: Context): String? {
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.M) {
                runCatching {
                    val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
                    val active = cm?.activeNetwork
                    val linkProps = active?.let { cm.getLinkProperties(it) }
                    // 1) 默认网络网卡上的私网 IPv4（activeNetwork / getLinkProperties 需要 API 23）
                    linkProps?.interfaceName?.let { iface ->
                        pickIpv4FromInterface(iface)?.let { return it }
                    }
                }
            }

            // 2) 按网卡名打分挑选（只保留确实持有私网 IPv4 的网卡，空网卡不参与）
            val candidates = runCatching {
                NetworkInterface.getNetworkInterfaces()?.toList().orEmpty()
            }.getOrElse { emptyList() }

            val best = candidates
                .filter { nic -> !nic.isLoopback }
                .filter { nic -> nic.inetAddresses.toList().any { it is Inet4Address && !it.isLoopbackAddress && it.isSiteLocalAddress } }
                .map { nic -> nic to scoreInterface(nic.name) }
                .filter { (_, score) -> score > 0 }
                .sortedByDescending { (_, score) -> score }
                .firstOrNull()

            best?.let { (nic, _) ->
                nic.inetAddresses.toList()
                    .firstOrNull { it is Inet4Address && !it.isLoopbackAddress && it.isSiteLocalAddress }
                    ?.hostAddress
                    ?.let { return it }
            }

            // 3) 兜底：任意非回环私网 IPv4
            return runCatching {
                candidates.flatMap { it.inetAddresses.toList() }
                    .firstOrNull { it is Inet4Address && !it.isLoopbackAddress && it.isSiteLocalAddress }
                    ?.hostAddress
            }.getOrNull()
        }

        private fun pickIpv4FromInterface(ifaceName: String): String? {
            return runCatching {
                val nic = NetworkInterface.getByName(ifaceName) ?: return null
                nic.inetAddresses.toList()
                    .firstOrNull { it is Inet4Address && !it.isLoopbackAddress && it.isSiteLocalAddress }
                    ?.hostAddress
            }.getOrNull()
        }

        /** 网卡名打分：有线/无线真实网卡高分，虚拟/隧道/回环 0 分。 */
        private fun scoreInterface(name: String): Int {
            val n = name.lowercase()
            if (n.isBlank()) return 0
            // 排除虚拟 / 隧道 / 容器 / 回环
            val blocked = listOf("docker", "veth", "br-", "tun", "tap", "vpn", "ppp", "lo",
                "virbr", "rmnet", "sit", "ip6tnl", "wg", "zt", "tailscale")
            if (blocked.any { n.contains(it) }) return 0
            return when {
                n.startsWith("eth") -> 100
                n.startsWith("wlan") || n.startsWith("wl") -> 100
                n.startsWith("en") -> 90
                else -> 10
            }
        }
    }
}
