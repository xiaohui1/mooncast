package com.mooncast.app.tv

import android.app.Activity
import android.content.Context
import android.view.View
import android.widget.ImageView
import android.widget.Toast
import coil.load
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolver
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.data.PrefsStore
import com.mooncast.app.ui.WindowInsetsApplier
import java.net.URLDecoder
import java.net.URLEncoder
import java.util.Locale

/**
 * 电视 Flavor 访问共用业务层的入口。
 * PrefsStore 走同一套 EncryptedSharedPreferences，重复构造不会丢登录态。
 */
class TvServices(context: Context) {
    val prefs: PrefsStore = PrefsStore(context.applicationContext)
    val api: MoonCastApiClient = MoonCastApiClient(prefs)
    val resolver: EndpointResolver = EndpointResolver(prefs)

    fun hasSession(): Boolean = prefs.authToken.isNotBlank() || prefs.cookieHeader.isNotBlank()

    companion object {
        @Volatile
        private var shared: TvServices? = null

        /** TV 各页面共用一套 API / OkHttp 连接池，避免每次开 Activity 都新建客户端。 */
        fun from(context: Context): TvServices {
            shared?.let { return it }
            return synchronized(this) {
                shared ?: TvServices(context.applicationContext).also { shared = it }
            }
        }
    }
}

/** 首页 / 影库 之间的跳转，由 [TvMainActivity] 实现。 */
interface TvHost {
    val services: TvServices
    fun openSearch(keyword: String)
    fun openDetail(mediaId: Long)
    fun openSettings()
}

fun Context.tvServices(): TvServices = TvServices.from(this)

fun Activity.applyTvInsets(root: View) {
    WindowInsetsApplier.applyTo(this, root)
}

/**
 * 豆瓣图片尺寸升级。
 *
 * 服务端代理（/api/v1/douban/poster?u=…）里的 `u` 是豆瓣原始图片地址，服务端优先取
 * `pic.normal`，也就是 `/view/photo/s_ratio_poster/…`，实测只有 270×405。这种图当海报卡
 * 够用，但铺满整屏当背景会被放大约 14 倍，糊得看不清人脸。
 *
 * 豆瓣同一张图有多个尺寸变体（实测同一张海报）：
 *  - `s_ratio_poster` 270×405
 *  - `m_ratio_poster` 540×810
 *  - `l_ratio_poster` 1080×1620
 *  - `x_ratio_poster` 2000×3000（原图，最清晰）
 * 背景层改用 x，个别图没有 x 时由调用方退到 l；毛玻璃层反正要糊，用 m 省内存。
 */
object TvDoubanImage {

    private const val POSTER_PROXY = "douban/poster?u="
    private val RATIO_SIZE = Regex("""/photo/(?:s|m|xs|l|x)_ratio_poster/""")
    private val PUBLIC_SIZE = Regex("""/photo/(?:s|m|xs|l|x)/public/""")

    /** 原图尺寸（2000 宽），用于整屏背景。 */
    fun large(url: String?): String = resize(url, "x")

    /** 次一级的大图（1080 宽），x 取不到时兜底。 */
    fun fallbackLarge(url: String?): String = resize(url, "l")

    /** 中等尺寸，用于会被模糊 / 缩小显示的层。 */
    fun medium(url: String?): String = resize(url, "m")

    private fun resize(url: String?, token: String): String {
        val src = url?.trim().orEmpty()
        if (src.isEmpty()) return src
        val at = src.indexOf(POSTER_PROXY)
        if (at < 0) return upgrade(src, token)

        val head = src.substring(0, at + POSTER_PROXY.length)
        val tail = src.substring(at + POSTER_PROXY.length)
        // `u` 之后可能还有别的查询参数，原样保留
        val cut = tail.indexOf('&')
        val encoded = if (cut >= 0) tail.substring(0, cut) else tail
        val suffix = if (cut >= 0) tail.substring(cut) else ""
        val raw = runCatching { URLDecoder.decode(encoded, "UTF-8") }.getOrNull() ?: return src
        val upgraded = upgrade(raw, token)
        if (upgraded == raw) return src
        // 和服务端的 url.QueryEscape 保持一致：斜杠也转义，避免 ?u= 里出现裸路径分隔符
        val reencoded = URLEncoder.encode(upgraded, "UTF-8").replace("+", "%20")
        return head + reencoded + suffix
    }

    private fun upgrade(rawUrl: String, token: String): String {
        RATIO_SIZE.find(rawUrl)?.let {
            return rawUrl.replaceRange(it.range, "/photo/${token}_ratio_poster/")
        }
        PUBLIC_SIZE.find(rawUrl)?.let {
            return rawUrl.replaceRange(it.range, "/photo/$token/public/")
        }
        return rawUrl
    }
}

/** 首页整屏背景：走豆瓣原图（2000 宽），避免低清图被放大后糊成一片；取不到再退到 1080 大图。 */
fun ImageView.loadTvBackdrop(url: String?, fadeMs: Int = 0) {
    val src = url?.trim().orEmpty()
    if (src.isEmpty()) {
        setImageResource(R.drawable.bg_tv_backdrop_ambient)
        return
    }
    val original = TvDoubanImage.large(src)
    load(original) {
        crossfade(fadeMs)
        placeholder(R.drawable.bg_tv_backdrop_ambient)
        error(R.drawable.bg_tv_backdrop_ambient)
        listener(onError = { _, _ ->
            // 某些老条目没有原图档，退回 1080 大图，总比留一张占位图或 270 宽缩略图强
            val fallback = TvDoubanImage.fallbackLarge(src)
            if (fallback != original) {
                load(fallback) {
                    crossfade(fadeMs)
                    placeholder(R.drawable.bg_tv_backdrop_ambient)
                    error(R.drawable.bg_tv_backdrop_ambient)
                }
            }
        })
    }
}

fun ImageView.loadTvPoster(url: String?) {
    val src = url?.trim().orEmpty()
    if (src.isEmpty()) {
        setImageResource(R.drawable.bg_tv_poster_placeholder)
        return
    }
    load(src) {
        crossfade(true)
        placeholder(R.drawable.bg_tv_poster_placeholder)
        error(R.drawable.bg_tv_poster_placeholder)
    }
}

/** 页面进入淡入：Activity 直接出现太生硬，加一层 180ms 缓入（和页面切换同一个节奏）。 */
fun Activity.fadeInContent(durationMs: Long = 180L) {
    val content = findViewById<android.view.ViewGroup>(android.R.id.content) ?: return
    val root = content.getChildAt(0) ?: return
    root.animate().cancel()
    root.alpha = 0f
    root.animate()
        .alpha(1f)
        .setDuration(durationMs)
        .setInterpolator(android.view.animation.PathInterpolator(0.22f, 1f, 0.36f, 1f))
        .start()
}

fun Context.tvToast(msg: String) {
    Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
}

fun ratingText(rating: Double): String {
    if (rating <= 0) return ""
    return String.format(Locale.US, "%.1f", rating)
}

fun formatWatchProgress(positionSec: Double, durationSec: Double): Pair<Int, String> {
    val pos = positionSec.coerceAtLeast(0.0)
    val dur = durationSec.coerceAtLeast(0.0)
    val progress = if (dur > 1) ((pos / dur) * 1000).toInt().coerceIn(0, 1000) else 0
    val mins = (pos / 60).toInt()
    val label = if (mins > 0) "已播 ${mins} 分钟" else "刚刚开始"
    return progress to label
}

data class TvPoster(
    val id: String,
    val title: String,
    val imageUrl: String,
    val subtitle: String,
    val rating: Double = 0.0,
    /** 封面右上角角标，如「更新至12集」「全24集」；为空则不显示。 */
    val badge: String = "",
    val payload: Any
)
