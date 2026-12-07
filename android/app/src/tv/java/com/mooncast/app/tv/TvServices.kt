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
}

/** 首页 / 影库 之间的跳转，由 [TvMainActivity] 实现。 */
interface TvHost {
    val services: TvServices
    fun openSearch(keyword: String)
    fun openDetail(mediaId: Long)
    fun openSettings()
}

fun Context.tvServices(): TvServices = TvServices(applicationContext)

fun Activity.applyTvInsets(root: View) {
    WindowInsetsApplier.applyTo(this, root)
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
    val payload: Any
)
