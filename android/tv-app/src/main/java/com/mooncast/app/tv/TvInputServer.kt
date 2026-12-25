package com.mooncast.app.tv

import android.content.Context
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.InputStream
import java.net.ServerSocket
import java.net.Socket
import java.net.URLDecoder
import java.security.SecureRandom
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

/**
 * 手机扫码输入（搜索）用的局域网临时 HTTP 服务。
 *
 * 电视端展示二维码 `http://<TV_LAN_IP>:<PORT>/i/<session_token>/`，手机扫码后打开极简输入页，
 * 输入片名/关键词点「推送到电视」，电视端收到后立即开始搜索。
 *
 * 安全与生命周期约束：
 * - 每次打开二维码都会生成新的随机会话令牌，URL / 表单 / 推送接口都带令牌；
 *   未扫码的同网设备访问 `/`、`/push` 或错误令牌只会得到 404。
 * - 同一会话内允许手机连续多次推送（URL 不变），令牌只在服务停止或超时后失效。
 * - 服务空闲超过 [idleTimeoutMs] 自动失效并触发 [onSessionExpired]；
 *   搜索页离开前台时由 Activity 主动 stop，后台不会再接受推送。
 */
class TvInputServer(
    private val context: Context,
    private val idleTimeoutMs: Long = DEFAULT_IDLE_TIMEOUT_MS,
    private val onTextPushed: (String) -> TvPushResult
) {
    private val running = AtomicBoolean(false)
    private val lock = Any()
    private var serverSocket: ServerSocket? = null
    private var executor: java.util.concurrent.ExecutorService? = null
    private var acceptExecutor: java.util.concurrent.ExecutorService? = null
    private var watchdog: ScheduledExecutorService? = null
    private val lastActivityAt = AtomicLong(0L)

    /** 本次二维码会话令牌：128 bit 随机十六进制串，随 URL 一起展示在二维码里。 */
    val sessionToken: String = newSessionToken()
    private val basePath: String get() = "/i/$sessionToken/"

    val isRunning: Boolean get() = running.get()

    var listenPort: Int = 0
        private set

    /** 空闲超时自动失效时回调（在后台线程调用，调用方自行切主线程）。 */
    var onSessionExpired: (() -> Unit)? = null

    fun start(): String? {
        synchronized(lock) {
            if (running.get()) {
                lastActivityAt.set(System.currentTimeMillis())
                return currentUrl()
            }
            return runCatching {
                val ss = ServerSocket(0)
                val workers = Executors.newFixedThreadPool(4)
                val acceptor = Executors.newSingleThreadExecutor()
                val timer = Executors.newSingleThreadScheduledExecutor()
                serverSocket = ss
                executor = workers
                acceptExecutor = acceptor
                watchdog = timer
                listenPort = ss.localPort
                lastActivityAt.set(System.currentTimeMillis())
                running.set(true)
                acceptor.submit { acceptLoop(ss, workers) }
                val interval = minOf(30_000L, (idleTimeoutMs / 3).coerceAtLeast(50L))
                timer.scheduleWithFixedDelay({ checkIdle() }, interval, interval, TimeUnit.MILLISECONDS)
                currentUrl()
            }.getOrNull()
        }
    }

    fun stop() {
        val oldWorkers: java.util.concurrent.ExecutorService?
        val oldAcceptor: java.util.concurrent.ExecutorService?
        val oldWatchdog: ScheduledExecutorService?
        val oldSocket: ServerSocket?
        synchronized(lock) {
            running.set(false)
            oldSocket = serverSocket
            oldWorkers = executor
            oldAcceptor = acceptExecutor
            oldWatchdog = watchdog
            serverSocket = null
            executor = null
            acceptExecutor = null
            watchdog = null
        }
        runCatching { oldSocket?.close() }
        runCatching { oldWorkers?.shutdownNow() }
        runCatching { oldAcceptor?.shutdownNow() }
        runCatching { oldWatchdog?.shutdownNow() }
    }

    private fun currentUrl(): String {
        val ip = TvPairingServer.findLanIpv4(context) ?: "127.0.0.1"
        return "http://$ip:$listenPort$basePath"
    }

    private fun checkIdle() {
        if (!running.get()) return
        val idle = System.currentTimeMillis() - lastActivityAt.get()
        if (idle >= idleTimeoutMs) {
            stop()
            runCatching { onSessionExpired?.invoke() }
        }
    }

    private fun acceptLoop(ss: ServerSocket, workers: java.util.concurrent.ExecutorService) {
        while (running.get() && !ss.isClosed) {
            try {
                val sock = ss.accept()
                workers.submit { handleClient(sock) }
            } catch (_: Throwable) {
                if (!running.get()) break
            }
        }
    }

    private fun handleClient(sock: Socket) {
        sock.use { client ->
            client.soTimeout = 5000
            val input = BufferedInputStream(client.getInputStream())
            val requestLine = readLine(input) ?: return
            val parts = requestLine.split(" ")
            val method = parts.getOrNull(0)?.uppercase() ?: "GET"
            val rawPath = parts.getOrNull(1) ?: "/"
            val path = rawPath.substringBefore('?')

            var contentLength = 0
            var contentType = ""
            while (true) {
                val headerLine = readLine(input) ?: break
                if (headerLine.isEmpty()) break
                val colon = headerLine.indexOf(':')
                if (colon > 0) {
                    val k = headerLine.substring(0, colon).trim().lowercase()
                    val v = headerLine.substring(colon + 1).trim()
                    if (k == "content-length") contentLength = v.toIntOrNull() ?: 0
                    if (k == "content-type") contentType = v.lowercase()
                }
            }

            if (!hasValidToken(path)) {
                sendHtml(client, "404 Not Found", buildExpiredHtml())
                return
            }
            lastActivityAt.set(System.currentTimeMillis())

            if (method == "POST" && (path == basePath + "push" || path == basePath + "search")) {
                // 按 Content-Length 字节数读满后再整体 UTF-8 解码，JSON 中的中文不会因字节/字符数不一致卡到超时
                val body = readBody(input, contentLength)
                val text = parseText(body, contentType).take(80)
                if (text.isBlank()) {
                    sendHtml(client, "200 OK", buildResultHtml(false, "输入内容为空，请返回重新输入"))
                    return
                }
                val result = runCatching { onTextPushed(text) }
                    .getOrElse { TvPushResult(false, "电视端处理失败：${it.message ?: "未知错误"}") }
                sendHtml(client, "200 OK", buildResultHtml(result.ok, result.message))
            } else if (method == "GET" || method == "HEAD") {
                sendHtml(client, "200 OK", buildInputHtml())
            } else {
                sendHtml(client, "404 Not Found", buildExpiredHtml())
            }
        }
    }

    private fun hasValidToken(path: String): Boolean {
        if (!path.startsWith(basePath)) return false
        val tail = path.removePrefix(basePath)
        return tail.isEmpty() || tail == "push" || tail == "search"
    }

    private fun readLine(input: InputStream): String? {
        val sb = StringBuilder()
        while (true) {
            val b = input.read()
            if (b < 0) return if (sb.isEmpty()) null else sb.toString()
            if (b == '\n'.code) break
            if (sb.length < 8192) sb.append(b.toChar())
        }
        if (sb.isNotEmpty() && sb[sb.length - 1] == '\r') sb.setLength(sb.length - 1)
        return sb.toString()
    }

    private fun readBody(input: InputStream, contentLength: Int): String {
        val len = contentLength.coerceIn(0, 16384)
        if (len == 0) return ""
        val bytes = ByteArray(len)
        var total = 0
        while (total < len) {
            val n = input.read(bytes, total, len - total)
            if (n <= 0) break
            total += n
        }
        return String(bytes, 0, total, Charsets.UTF_8)
    }

    private fun parseText(rawBody: String, contentType: String): String {
        if (contentType.contains("application/json")) {
            val obj = runCatching { JSONObject(rawBody) }.getOrNull() ?: return ""
            return obj.optString("q", obj.optString("text", "")).trim()
        }
        var out = ""
        rawBody.split("&").forEach { pair ->
            val idx = pair.indexOf('=')
            if (idx > 0) {
                val k = URLDecoder.decode(pair.substring(0, idx), "UTF-8")
                if (k == "q" || k == "text") {
                    out = URLDecoder.decode(pair.substring(idx + 1), "UTF-8").trim()
                }
            }
        }
        return out
    }

    private fun sendHtml(sock: Socket, status: String, html: String) {
        val bytes = html.toByteArray(Charsets.UTF_8)
        val headers = buildString {
            append("HTTP/1.1 $status\r\n")
            append("Content-Type: text/html; charset=utf-8\r\n")
            append("Content-Length: ${bytes.size}\r\n")
            append("Cache-Control: no-store\r\n")
            append("Connection: close\r\n\r\n")
        }.toByteArray(Charsets.UTF_8)
        val out = sock.getOutputStream()
        out.write(headers)
        out.write(bytes)
        out.flush()
    }

    private fun escapeHtml(text: String): String = text
        .replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace("\"", "&quot;")

    private fun buildInputHtml(): String = """
        <!doctype html>
        <html lang="zh-CN">
        <head>
          <meta charset="utf-8" />
          <meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1" />
          <title>月映 TV · 手机输入</title>
          <style>
            *{box-sizing:border-box}
            html,body{margin:0;padding:0}
            body{background:#0B1120;color:#F8FAFC;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;padding:24px 16px 40px}
            .wrap{width:100%;max-width:440px;margin:0 auto}
            .card{background:#111827;border:1px solid #334155;border-radius:18px;padding:24px 20px}
            h2{margin:0 0 6px;color:#38BDF8;font-size:21px}
            .sub{margin:0 0 8px;color:#94A3B8;font-size:13px;line-height:1.6}
            label{display:block;font-size:13px;color:#94A3B8;margin:18px 0 6px}
            input{width:100%;padding:13px 14px;border-radius:12px;border:1px solid #334155;background:#1E293B;color:#F8FAFC;font-size:17px}
            input:focus{outline:none;border-color:#38BDF8}
            input::placeholder{color:#64748B}
            button{margin-top:18px;width:100%;padding:14px;border:0;border-radius:12px;background:#38BDF8;color:#0B1120;font-size:16px;font-weight:700}
            button:active{background:#2563EB;color:#FFFFFF}
            .tip{margin:14px 0 0;color:#64748B;font-size:12px;text-align:center;line-height:1.5}
          </style>
        </head>
        <body>
          <div class="wrap"><div class="card">
            <h2>月映 TV · 手机输入</h2>
            <p class="sub">在手机上输入中文片名或关键词，点下方按钮，电视会立刻开始搜索。</p>
            <form method="POST" action="${basePath}push" autocomplete="off">
              <label for="q">片名 / 关键词</label>
              <input id="q" name="q" type="search" placeholder="例如：谢谢你来了、三体、庆余年" maxlength="80" autofocus required />
              <button type="submit">推送到电视搜索</button>
              <p class="tip">电视和手机需要连接同一个局域网；二维码过期后请在电视上重新打开</p>
            </form>
          </div></div>
        </body>
        </html>
    """.trimIndent()

    private fun buildResultHtml(ok: Boolean, message: String): String {
        val color = if (ok) "#34D399" else "#FCA5A5"
        val icon = if (ok) "✅" else "⚠️"
        val title = if (ok) "已推送到电视" else "推送失败"
        return """
        <!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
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
          <p>${escapeHtml(message)}</p>
          <a href="$basePath">继续输入</a>
        </div></div></body></html>
        """.trimIndent()
    }

    private fun buildExpiredHtml(): String = """
        <!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
        <meta name="viewport" content="width=device-width,initial-scale=1">
        <title>二维码已失效</title>
        <style>
          html,body{margin:0;padding:0}
          body{background:#0B1120;color:#F8FAFC;font-family:-apple-system,BlinkMacSystemFont,sans-serif;padding:24px 16px 40px}
          .wrap{width:100%;max-width:420px;margin:0 auto}
          .card{background:#111827;border:1px solid #334155;border-radius:18px;padding:26px 22px;text-align:center}
          h2{margin:0 0 10px;color:#FCA5A5;font-size:20px}
          p{color:#94A3B8;font-size:15px;line-height:1.5;margin:0}
        </style></head>
        <body><div class="wrap"><div class="card">
          <h2>⚠️ 二维码已失效</h2>
          <p>请回到电视搜索页重新打开「手机」二维码后再扫码输入。</p>
        </div></div></body></html>
    """.trimIndent()

    companion object {
        private const val DEFAULT_IDLE_TIMEOUT_MS = 5 * 60 * 1000L

        private fun newSessionToken(): String {
            val bytes = ByteArray(16)
            SecureRandom().nextBytes(bytes)
            return bytes.joinToString("") { "%02x".format(it.toInt() and 0xff) }
        }
    }
}
