package com.mooncast.app.mobile

import android.content.Context
import android.view.View
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.Toast
import coil.load
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolver
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.data.PrefsStore
import java.util.Locale

/**
 * 手机 Flavor 访问共用业务层的入口。
 * PrefsStore 走同一套 EncryptedSharedPreferences，重复构造不会丢登录态。
 */
class MobileServices(context: Context) {
    val prefs: PrefsStore = PrefsStore(context.applicationContext)
    val api: MoonCastApiClient = MoonCastApiClient(prefs)
    val resolver: EndpointResolver = EndpointResolver(prefs)
}

internal fun Context.mobileServices(): MobileServices = MobileServices(applicationContext)

/** 发现 / 影库 / 搜片 之间的页面跳转，由 [MobileMainActivity] 实现。 */
interface MobileHost {
    val services: MobileServices
    fun openSearch(keyword: String)
    fun openMine()
}

internal fun ImageView.loadPoster(url: String?) {
    val src = url?.trim().orEmpty()
    if (src.isEmpty()) {
        setImageResource(R.drawable.bg_poster_placeholder)
        return
    }
    load(src) {
        crossfade(true)
        placeholder(R.drawable.bg_poster_placeholder)
        error(R.drawable.bg_poster_placeholder)
    }
}

internal fun Context.toast(msg: String) {
    Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
}

internal fun bindStatus(
    container: View,
    loading: Boolean,
    message: String? = null,
    retry: (() -> Unit)? = null
) {
    val box = if (container.id == R.id.status_container) container else container.findViewById(R.id.status_container)
        ?: container
    val progress = box.findViewById<ProgressBar>(R.id.status_progress)
    val text = box.findViewById<TextView>(R.id.status_message)
    if (loading) {
        box.visibility = View.VISIBLE
        progress?.visibility = View.VISIBLE
        text?.text = text.context.getString(R.string.mobile_loading)
        box.setOnClickListener(null)
    } else if (!message.isNullOrBlank()) {
        box.visibility = View.VISIBLE
        progress?.visibility = View.GONE
        text?.text = message
        if (retry != null) {
            box.setOnClickListener { retry() }
        } else {
            box.setOnClickListener(null)
        }
    } else {
        box.visibility = View.GONE
        box.setOnClickListener(null)
    }
}

internal fun formatWatchProgress(positionSec: Double, durationSec: Double): Pair<Int, String> {
    val pos = positionSec.coerceAtLeast(0.0)
    val dur = durationSec.coerceAtLeast(0.0)
    val progress = if (dur > 1) ((pos / dur) * 1000).toInt().coerceIn(0, 1000) else 0
    val mins = (pos / 60).toInt()
    val label = if (mins > 0) "已播 ${mins} 分钟" else "刚刚开始"
    return progress to label
}

internal fun formatBytes(bytes: Long): String {
    if (bytes <= 0L) return ""
    val units = arrayOf("B", "KB", "MB", "GB", "TB")
    var v = bytes.toDouble()
    var i = 0
    while (v >= 1024 && i < units.lastIndex) {
        v /= 1024
        i++
    }
    val text = if (i >= 2) String.format(Locale.US, "%.1f", v) else v.toInt().toString()
    return "$text ${units[i]}"
}

internal fun ratingText(rating: Double): String {
    if (rating <= 0) return ""
    return String.format(Locale.US, "%.1f", rating)
}
