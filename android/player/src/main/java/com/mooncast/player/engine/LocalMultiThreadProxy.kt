package com.mooncast.player.engine

import android.util.Log
import okhttp3.Call
import okhttp3.ConnectionPool
import okhttp3.Dispatcher
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketException
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.min

/**
 * 进程内回环多线程 Range 代理。视频字节 100% 直连夸克 CDN，不经过 NAS。
 *
 * Exo/MPV 播 `http://127.0.0.1:<port>/s/<id>`；本模块按设备分级并发拉片（默认 8 路，低内存/TV 6 路，动态窗口 threads + 8）。
 */
object LocalMultiThreadProxy {
    private const val TAG = "MoonCastProxy"
    private const val DEFAULT_THREADS = 8
    private const val MAX_THREADS = 16
    private const val FIRST_CHUNK = 256 * 1024
    private const val STEADY_CHUNK = 1024 * 1024
    private const val RETRIES = 3

    fun setCellularMode(@Suppress("UNUSED_PARAMETER") cellular: Boolean) {
        // 无论 Wi-Fi 还是移动网络，统一保持全速并发拉满，避免人为限流卡顿。
    }

    data class Session(
        val id: String,
        val url: String,
        val headers: Map<String, String>,
        @Volatile var totalSize: Long,
        val threads: Int = DEFAULT_THREADS
    )

    @Volatile
    var onSpeed: ((bytesPerSec: Long) -> Unit)? = null

    private val sessions = ConcurrentHashMap<String, Session>()
    private val windowBytes = AtomicLong(0)
    private val lastTickBytes = AtomicLong(0)
    private val lastTickAt = AtomicLong(System.currentTimeMillis())

    private val dispatcher = Dispatcher().apply {
        maxRequests = 48
        maxRequestsPerHost = 16
    }
    private val chunkClient: OkHttpClient = OkHttpClient.Builder()
        .protocols(listOf(Protocol.HTTP_1_1))
        .dispatcher(dispatcher)
        .connectionPool(ConnectionPool(20, 5, TimeUnit.MINUTES))
        .followRedirects(true)
        .followSslRedirects(true)
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(15, TimeUnit.SECONDS)
        .retryOnConnectionFailure(true)
        .build()

    private val acceptPool = Executors.newCachedThreadPool()
    private val workPool = Executors.newFixedThreadPool(MAX_THREADS)

    private var server: ServerSocket? = null
    private val started = AtomicBoolean(false)
    @Volatile private var port: Int = 0

    fun ensureStarted() {
        if (!started.compareAndSet(false, true)) return
        val sock = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
        server = sock
        port = sock.localPort
        Thread({
            while (!sock.isClosed) {
                try {
                    val client = sock.accept()
                    acceptPool.execute { handleClient(client) }
                } catch (_: SocketException) {
                    break
                } catch (t: Throwable) {
                    Log.w(TAG, "accept: ${t.message}")
                }
            }
        }, "mooncast-proxy").apply { isDaemon = true }.start()
        Log.i(TAG, "loopback proxy on 127.0.0.1:$port")
    }

    fun register(
        url: String,
        headers: Map<String, String>,
        knownSize: Long,
        threads: Int = DEFAULT_THREADS
    ): String {
        ensureStarted()
        val id = UUID.randomUUID().toString().replace("-", "").take(16)
        sessions[id] = Session(id, url, headers, knownSize.coerceAtLeast(0L), threads.coerceIn(4, MAX_THREADS))
        return "http://127.0.0.1:$port/s/$id"
    }

    fun clear() {
        sessions.clear()
    }

    private fun handleClient(socket: Socket) {
        socket.soTimeout = 30_000
        runCatching { socket.tcpNoDelay = true }
        val input = BufferedInputStream(socket.getInputStream())
        val output = BufferedOutputStream(socket.getOutputStream())
        val activeCalls: MutableSet<Call> = java.util.Collections.newSetFromMap(ConcurrentHashMap<Call, Boolean>())
        val cancelled = AtomicBoolean(false)
        try {
            val req = readHttpRequest(input) ?: return
            val id = req.path.substringAfter("/s/").substringBefore('/').substringBefore('?')
            val session = sessions[id]
            if (session == null) {
                writeStatus(output, 404, "Not Found")
                return
            }
            if (session.totalSize <= 0L) {
                session.totalSize = probeTotalSize(session, activeCalls)
            }
            val total = session.totalSize
            if (total <= 0L) {
                writeStatus(output, 502, "Bad Gateway")
                return
            }
            val (from, toIncl) = parseRange(req.range, total)
            val length = toIncl - from + 1
            val headers = buildString {
                append("HTTP/1.1 206 Partial Content\r\n")
                append("Content-Type: video/x-matroska\r\n")
                append("Accept-Ranges: bytes\r\n")
                append("Content-Range: bytes $from-$toIncl/$total\r\n")
                append("Content-Length: $length\r\n")
                append("Connection: close\r\n\r\n")
            }
            output.write(headers.toByteArray(Charsets.US_ASCII))
            output.flush()
            if (req.method == "HEAD") return
            streamRange(session, from, toIncl, output, activeCalls, cancelled)
        } catch (_: IOException) {
            // Exo/MPV seek 会掐断旧 Socket
        } catch (t: Throwable) {
            Log.w(TAG, "proxy client: ${t.message}")
        } finally {
            cancelled.set(true)
            activeCalls.forEach { it.cancel() }
            runCatching { socket.close() }
        }
    }

    private fun streamRange(
        session: Session,
        from: Long,
        toIncl: Long,
        output: BufferedOutputStream,
        activeCalls: MutableSet<Call>,
        cancelled: AtomicBoolean
    ) {
        val done = ConcurrentHashMap<Long, ByteArray>()
        val failed = AtomicBoolean(false)
        val lock = Object()
        var nextCursor = from
        var submitIdx = 0L
        var writeIdx = 0L

        val effectiveThreads = session.threads.coerceIn(4, MAX_THREADS)
        val maxWindow = (effectiveThreads + 8).coerceIn(10, 24)
        val sem = Semaphore(effectiveThreads)

        fun pump() {
            while (nextCursor <= toIncl && submitIdx < writeIdx + maxWindow && !failed.get() && !cancelled.get()) {
                val idx = submitIdx++
                val start = nextCursor
                val chunk = if (idx < 2L) FIRST_CHUNK else STEADY_CHUNK
                val end = min(start + chunk - 1L, toIncl)
                nextCursor = end + 1L
                workPool.execute {
                    if (failed.get() || cancelled.get()) return@execute
                    var acquired = false
                    try {
                        sem.acquire()
                        acquired = true
                        if (failed.get() || cancelled.get()) return@execute
                        val body = fetchSlice(session, start, end, activeCalls, cancelled)
                        if (body == null) {
                            failed.set(true)
                            synchronized(lock) { lock.notifyAll() }
                            return@execute
                        }
                        done[idx] = body
                        windowBytes.addAndGet(body.size.toLong())
                        synchronized(lock) { lock.notifyAll() }
                    } finally {
                        if (acquired) sem.release()
                    }
                }
            }
        }

        pump()
        while (writeIdx < submitIdx || nextCursor <= toIncl) {
            if (failed.get() || cancelled.get()) throw IOException("slice fetch failed")
            val body = done.remove(writeIdx)
            if (body == null) {
                synchronized(lock) {
                    if (!done.containsKey(writeIdx) && !failed.get() && !cancelled.get()) {
                        lock.wait(50)
                    }
                }
                continue
            }
            output.write(body)
            output.flush()
            countSpeed(body.size.toLong())
            windowBytes.addAndGet(-body.size.toLong())
            writeIdx++
            pump()
        }
    }

    private fun fetchSlice(
        session: Session,
        start: Long,
        end: Long,
        activeCalls: MutableSet<Call>,
        cancelled: AtomicBoolean
    ): ByteArray? {
        var delay = 120L
        repeat(RETRIES) { attempt ->
            if (cancelled.get()) return null
            val req = Request.Builder().url(session.url).get()
                .header("Range", "bytes=$start-$end")
            session.headers.forEach { (k, v) -> if (v.isNotBlank()) req.header(k, v) }
            val call = chunkClient.newCall(req.build())
            activeCalls.add(call)
            try {
                call.execute().use { resp ->
                    if (resp.code !in 200..206) {
                        Log.w(TAG, "slice HTTP ${resp.code} $start-$end attempt=$attempt")
                        return@use
                    }
                    val bytes = resp.body?.bytes() ?: return@use
                    if (bytes.isNotEmpty()) return bytes
                }
            } catch (t: Throwable) {
                if (call.isCanceled() || cancelled.get()) return null
                Log.w(TAG, "slice fail $start-$end: ${t.message}")
            } finally {
                activeCalls.remove(call)
            }
            if (cancelled.get()) return null
            Thread.sleep(delay)
            delay *= 2
        }
        return null
    }

    private fun probeTotalSize(session: Session, activeCalls: MutableSet<Call>): Long {
        val req = Request.Builder().url(session.url).get()
            .header("Range", "bytes=0-0")
        session.headers.forEach { (k, v) -> if (v.isNotBlank()) req.header(k, v) }
        val call = chunkClient.newCall(req.build())
        activeCalls.add(call)
        return try {
            call.execute().use { resp ->
                val cr = resp.header("Content-Range").orEmpty()
                val total = cr.substringAfter('/', "").toLongOrNull()
                total ?: resp.header("Content-Length")?.toLongOrNull() ?: session.totalSize
            }
        } catch (t: Throwable) {
            Log.w(TAG, "probe size: ${t.message}")
            session.totalSize
        } finally {
            activeCalls.remove(call)
        }
    }

    private fun countSpeed(n: Long) {
        val now = System.currentTimeMillis()
        val prev = lastTickAt.get()
        lastTickBytes.addAndGet(n)
        if (now - prev >= 500L && lastTickAt.compareAndSet(prev, now)) {
            val bytes = lastTickBytes.getAndSet(0)
            val bps = bytes * 1000L / (now - prev).coerceAtLeast(1L)
            onSpeed?.invoke(bps)
        }
    }

    private fun parseRange(raw: String, total: Long): Pair<Long, Long> {
        if (raw.isBlank()) return 0L to (total - 1)
        val spec = raw.removePrefix("bytes=").trim()
        val start = spec.substringBefore('-').toLongOrNull() ?: 0L
        val endPart = spec.substringAfter('-', "")
        val end = endPart.toLongOrNull() ?: (total - 1)
        return start.coerceAtLeast(0L) to end.coerceAtMost(total - 1)
    }

    private data class HttpReq(val method: String, val path: String, val range: String)

    private fun readHttpRequest(input: BufferedInputStream): HttpReq? {
        val buf = ByteArrayOutputStream()
        val tmp = ByteArray(1)
        var last4 = 0
        while (true) {
            val n = input.read(tmp)
            if (n <= 0) return null
            buf.write(tmp[0].toInt())
            last4 = ((last4 shl 8) or (tmp[0].toInt() and 0xff))
            if (buf.size() > 16_384) return null
            if (last4 == 0x0d0a0d0a) break
        }
        val text = buf.toString(Charsets.US_ASCII.name())
        val lines = text.split("\r\n")
        if (lines.isEmpty()) return null
        val parts = lines[0].split(' ')
        if (parts.size < 2) return null
        var range = ""
        for (line in lines.drop(1)) {
            if (line.startsWith("Range:", true)) {
                range = line.substringAfter(':').trim()
            }
        }
        return HttpReq(parts[0].uppercase(), parts[1], range)
    }

    private fun writeStatus(out: BufferedOutputStream, code: Int, msg: String) {
        out.write("HTTP/1.1 $code $msg\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".toByteArray())
        out.flush()
    }
}
