package com.mooncast.player.engine

import android.util.Log
import okhttp3.ConnectionPool
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import java.util.concurrent.TimeUnit

/**
 * 播放器用的全局 OkHttp 单例。
 *
 * 必须走连接池 + 跨协议 302，替代 Media3 默认的 DefaultHttpDataSource
 * （v1 用 DefaultHttpDataSource 播 22GB 4K HDR 拖动会卡死转圈）。
 *
 * 本对象不附加任何月映鉴权头，调用方自行决定 headers。
 * User-Agent 固定浏览器 UA：夸克 CDN 会拒 okhttp 默认 UA。
 */
object PlayerHttp {
    const val BROWSER_UA =
        "Mozilla/5.0 (Linux; Android 13; Mobile) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Mobile Safari/537.36"
    const val QUARK_PC_UA =
        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) quark-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/537.36 Channel/pckk_other_ch"
    const val QUARK_REFERER = "https://pan.quark.cn/"

    private const val TAG = "MoonCastHttp"

    private val logInterceptor = Interceptor { chain ->
        val req = chain.request()
        val start = System.nanoTime()
        val host = req.url.host
        try {
            val resp = chain.proceed(req)
            val ms = (System.nanoTime() - start) / 1_000_000L
            val range = req.header("Range").orEmpty()
            val skipOk = resp.code == 206 && range.isNotBlank() && !range.startsWith("bytes=0")
            if (!skipOk) {
                Log.i(
                    TAG,
                    "${resp.code} ${req.method} $host ${ms}ms len=${resp.header("Content-Length")} " +
                        "type=${resp.header("Content-Type")} locHost=${resp.header("Location")?.let { it.substringAfter("://").substringBefore('/') }}"
                )
            }
            resp
        } catch (t: Throwable) {
            val ms = (System.nanoTime() - start) / 1_000_000L
            Log.e(TAG, "FAIL ${req.method} $host ${ms}ms ${t.javaClass.simpleName}: ${t.message}")
            throw t
        }
    }

    val client: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .followRedirects(true)
            .followSslRedirects(true)
            .retryOnConnectionFailure(true)
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .writeTimeout(30, TimeUnit.SECONDS)
            .callTimeout(0, TimeUnit.SECONDS)
            .connectionPool(ConnectionPool(8, 5, TimeUnit.MINUTES))
            .addInterceptor { chain ->
                val original = chain.request()
                val builder = original.newBuilder()
                if (original.header("User-Agent").isNullOrBlank()) {
                    builder.header("User-Agent", BROWSER_UA)
                }
                chain.proceed(builder.build())
            }
            .addInterceptor(logInterceptor)
            .build()
    }
}
