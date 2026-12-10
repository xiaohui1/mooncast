package com.mooncast.app.mobile.web

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.widget.Toast
import com.mooncast.app.debug.DiagnosticLog
import androidx.appcompat.app.AppCompatActivity
import com.mooncast.app.BuildConfig
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.api.PlayerEpisodeArg
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.data.PrefsStore
import com.mooncast.app.mobile.MobileServices
import com.mooncast.app.player.MoonCastPlayerActivity
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

/**
 * WebView JS 桥：暴露为 `window.MoonCastNative`。
 */
class MobileWebBridge(
    private val activity: AppCompatActivity,
    private val services: MobileServices,
    private val baseUrlProvider: () -> String,
    private val onOpenPlayer: (PlayerLaunchArgs) -> Unit,
    private val scope: CoroutineScope,
    private val onStatusBarTheme: (lightBackground: Boolean) -> Unit,
    private val updateManager: AppUpdateManager,
    private val updateDialog: UpdateDialog,
) {
    private val prefs: PrefsStore = services.prefs

    @JavascriptInterface
    fun getCapabilities(): String {
        return JSONObject()
            .put("platform", "android")
            .put("flavor", "mobile")
            .put("player", "native")
            .put("ota", true)
            .put("versionCode", BuildConfig.VERSION_CODE)
            .put("versionName", BuildConfig.VERSION_NAME)
            .toString()
    }

    @JavascriptInterface
    fun openPlayer(payloadJson: String) {
        activity.runOnUiThread {
            syncWebCookiesToPrefs()
            val payload = runCatching { JSONObject(payloadJson) }.getOrNull()
            if (payload == null) {
                Toast.makeText(activity, "播放参数无效", Toast.LENGTH_SHORT).show()
                return@runOnUiThread
            }
            payload.optString("authToken", "").trim().takeIf { it.isNotEmpty() }?.let {
                prefs.authToken = it
            }
            val episodes = parseEpisodes(payload.optJSONArray("episodes"))
            val subtitles = parseSubtitles(payload.optJSONArray("subtitles"))
            val args = PlayerLaunchArgs(
                fid = payload.optString("fid", ""),
                title = payload.optString("title", "月映播放"),
                mode = payload.optString("mode", "library"),
                mediaKey = payload.optString("mediaKey", ""),
                mediaItemId = payload.optLong("mediaId", 0L),
                sessionId = payload.optString("sessionId", ""),
                roomId = payload.optString("roomId", ""),
                episodeId = payload.optLong("episodeId", 0L),
                isHost = payload.optBoolean("isHost", false),
                allowMemberControl = payload.optBoolean("allowMemberControl", true),
                currentUserId = payload.optLong("currentUserId", 0L),
                posterPath = payload.optString("posterPath", ""),
                resumeSec = payload.optDouble("resumeSec", 0.0),
                currentIndex = payload.optInt("currentIndex", 0).coerceAtLeast(0),
                episodes = episodes,
                subtitles = subtitles,
                shareUrl = payload.optString("shareUrl", ""),
                sharePwd = payload.optString("sharePwd", "")
            )
            val hasPlayableTarget = args.fid.isNotBlank() ||
                episodes.getOrNull(args.currentIndex)?.let { it.fid.isNotBlank() || it.shareFid.isNotBlank() } == true
            if (!hasPlayableTarget) {
                Toast.makeText(activity, "缺少播放文件", Toast.LENGTH_SHORT).show()
                return@runOnUiThread
            }
            onOpenPlayer(args)
        }
    }

    @JavascriptInterface
    fun openServerSettings() {
        activity.runOnUiThread {
            MobileNativeSettingsSheet.show(activity, services, updateManager, updateDialog)
        }
    }

    @JavascriptInterface
    fun checkUpdate() {
        activity.runOnUiThread {
            scope.launch {
                when (val result = updateManager.check(manual = true)) {
                    is UpdateCheckResult.Available -> updateDialog.showAvailable(result.info)
                    is UpdateCheckResult.UpToDate -> {
                        val msg = result.note?.let { "$it（v${result.currentVersionName}）" }
                            ?: "当前已是最新版本 v${result.currentVersionName}"
                        Toast.makeText(activity, msg, Toast.LENGTH_SHORT).show()
                    }
                    is UpdateCheckResult.Failed ->
                        updateDialog.showFailed(result.message) { checkUpdate() }
                }
            }
        }
    }

    @JavascriptInterface
    fun copyDiagnosticLogs() {
        activity.runOnUiThread {
            val cm = activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
            cm.setPrimaryClip(ClipData.newPlainText("mooncast-diag", DiagnosticLog.snapshot()))
            Toast.makeText(activity, com.mooncast.app.R.string.mobile_logs_copied, Toast.LENGTH_SHORT).show()
        }
    }

    @JavascriptInterface
    fun syncAuthToken(token: String) {
        activity.runOnUiThread {
            val clean = token.trim()
            val cm = CookieManager.getInstance()
            if (clean.isEmpty()) {
                prefs.clearSession()
                cm.removeAllCookies(null)
                cm.flush()
            } else {
                prefs.authToken = clean
                val base = baseUrlProvider().trimEnd('/')
                if (base.isNotBlank()) {
                    val secureAttr = if (base.startsWith("https://", ignoreCase = true)) "; Secure" else ""
                    cm.setCookie(base, "mooncast_token=$clean; Path=/; Max-Age=2592000$secureAttr")
                }
                cm.flush()
            }
        }
    }

    @JavascriptInterface
    fun setStatusBarDarkIcons(lightBackground: Boolean) {
        activity.runOnUiThread { onStatusBarTheme(lightBackground) }
    }

    fun syncWebCookiesToPrefs() {
        val base = baseUrlProvider().trimEnd('/')
        if (base.isBlank()) return
        val cm = CookieManager.getInstance()
        val cookie = cm.getCookie(base).orEmpty().trim()
        if (cookie.isNotEmpty()) {
            prefs.cookieHeader = cookie
            extractCookieValue(cookie, "mooncast_token")
                ?.takeIf { it.isNotEmpty() }
                ?.let { prefs.authToken = it }
        }
        cm.flush()
    }

    private fun extractCookieValue(cookieHeader: String, name: String): String? {
        return cookieHeader.split(';')
            .map { it.trim() }
            .firstOrNull { it.startsWith("$name=") }
            ?.substringAfter('=')
            ?.trim()
    }

    private fun parseEpisodes(arr: JSONArray?): List<PlayerEpisodeArg> {
        if (arr == null) return emptyList()
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                val name = o.optString("name", o.optString("title", ""))
                val fileName = o.optString("fileName", "").ifBlank { name }
                add(
                    PlayerEpisodeArg(
                        fid = o.optString("fid", ""),
                        title = name,
                        fileName = fileName,
                        episodeName = name,
                        episodeId = o.optLong("episodeId", o.optLong("id", 0L)),
                        shareFid = o.optString("shareFid", "")
                    )
                )
            }
        }
    }

    private fun parseSubtitles(arr: JSONArray?): List<CloudSubtitle> {
        if (arr == null) return emptyList()
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                add(
                    CloudSubtitle(
                        fid = o.optString("fid", ""),
                        fileName = o.optString("fileName", o.optString("name", "")),
                        url = o.optString("url", "")
                    )
                )
            }
        }
    }
}