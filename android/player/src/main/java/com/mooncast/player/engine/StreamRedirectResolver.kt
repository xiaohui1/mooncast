package com.mooncast.player.engine

import android.util.Log
import androidx.media3.common.MimeTypes
import okhttp3.OkHttpClient
import okhttp3.Request
import java.util.concurrent.TimeUnit

/**
 * TVBox / FongMi 同类做法：先把 302 嗅探成最终 CDN 地址，再交给 Exo/MPV 播。
 *
 * 大文件 MKV 每个 Range 都回头打月映 `/stream/302` 会把直链打失效，表现为
 * 起播后 Seek 或几秒后 Source error。嗅探一次后直连 CDN。
 */
data class ResolvedStream(
    val playUrl: String,
    val sourceUrl: String,
    val mimeType: String?,
    val hops: List<String>,
    val httpCode: Int,
    val contentType: String = "",
    val contentLength: Long = -1L,
    val acceptRanges: String = ""
) {
    fun summary(): String {
        val hopText = if (hops.isEmpty()) "-" else hops.joinToString(" -> ")
        return "play=${hostOf(playUrl)} mime=$mimeType code=$httpCode type=$contentType " +
            "len=$contentLength ranges=$acceptRanges hops=[$hopText]"
    }

    companion object {
        fun hostOf(url: String): String = try {
            val noQuery = url.substringBefore('?')
            val afterScheme = noQuery.substringAfter("://", noQuery)
            afterScheme.substringBefore('/')
        } catch (_: Throwable) {
            url.take(48)
        }
    }
}

object StreamRedirectResolver {
    private const val TAG = "MoonCastStream"
    private const val MAX_HOPS = 6

    fun resolve(
        url: String,
        headers: Map<String, String>,
        client: OkHttpClient = PlayerHttp.client
    ): ResolvedStream {
        val trimmed = url.trim()
        if (trimmed.isEmpty()) {
            return ResolvedStream("", "", null, emptyList(), 0)
        }
        val noFollow = client.newBuilder()
            .followRedirects(false)
            .followSslRedirects(false)
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(8, TimeUnit.SECONDS)
            .build()

        var current = trimmed
        val hops = ArrayList<String>(MAX_HOPS)
        var lastCode = 0
        var contentType = ""
        var contentLength = -1L
        var acceptRanges = ""

        repeat(MAX_HOPS) { index ->
            val req = Request.Builder()
                .url(current)
                .get()
                .header("Range", "bytes=0-1")
                .apply {
                    headers.forEach { (k, v) -> header(k, v) }
                    if (headers.keys.none { it.equals("User-Agent", true) }) {
                        header("User-Agent", PlayerHttp.BROWSER_UA)
                    }
                }
                .build()
            try {
                noFollow.newCall(req).execute().use { resp ->
                    lastCode = resp.code
                    contentType = resp.header("Content-Type").orEmpty()
                    contentLength = resp.header("Content-Length")?.toLongOrNull() ?: -1L
                    acceptRanges = resp.header("Accept-Ranges").orEmpty()
                    val loc = resp.header("Location").orEmpty()
                    hops += "${resp.code} ${ResolvedStream.hostOf(current)}"
                    Log.i(TAG, "hop$index ${resp.code} ${ResolvedStream.hostOf(current)} locHost=${ResolvedStream.hostOf(loc)}")
                    if (resp.isRedirect && loc.isNotBlank()) {
                        current = resp.request.url.resolve(loc)?.toString() ?: loc
                    } else {
                        return ResolvedStream(
                            playUrl = current,
                            sourceUrl = trimmed,
                            mimeType = guessMime(current, contentType),
                            hops = hops,
                            httpCode = lastCode,
                            contentType = contentType,
                            contentLength = contentLength,
                            acceptRanges = acceptRanges
                        )
                    }
                }
            } catch (t: Throwable) {
                Log.w(TAG, "resolve failed at hop$index ${ResolvedStream.hostOf(current)}: ${t.message}")
                hops += "ERR ${t.javaClass.simpleName}"
                return ResolvedStream(
                    playUrl = trimmed,
                    sourceUrl = trimmed,
                    mimeType = guessMime(trimmed, contentType),
                    hops = hops,
                    httpCode = lastCode,
                    contentType = contentType
                )
            }
        }
        return ResolvedStream(
            playUrl = current,
            sourceUrl = trimmed,
            mimeType = guessMime(current, contentType),
            hops = hops,
            httpCode = lastCode,
            contentType = contentType,
            contentLength = contentLength,
            acceptRanges = acceptRanges
        )
    }

    fun looksLikeHls(url: String): Boolean {
        val u = url.lowercase()
        return u.contains(".m3u8") || u.contains("/stream/m3u8/") || u.contains("/index.m3u8")
    }

    fun guessMime(url: String, contentType: String): String? {
        val ct = contentType.substringBefore(';').trim().lowercase()
        if (ct.contains("mpegurl") || ct.contains("m3u8")) return MimeTypes.APPLICATION_M3U8
        if (ct.contains("mpd") || ct.contains("dash")) return MimeTypes.APPLICATION_MPD
        if (looksLikeHls(url)) return MimeTypes.APPLICATION_M3U8
        return null
    }
}
