package com.mooncast.app.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey
import com.mooncast.player.AspectMode
import com.mooncast.player.ColorToneMode
import com.mooncast.player.DecodeMode
import com.mooncast.player.PlayerKernel
import com.mooncast.player.engine.DolbyVisionPolicy

/**
 * 月映客户端本地偏好。
 *
 * JWT / Cookie 走 EncryptedSharedPreferences；
 * 播放器内核与 [com.mooncast.player.PlayerKernel] 对齐，存 EXO / MPV。
 * 手机版与电视版已经分开打包，不再提供「切换客户端形态」。
 */
class PrefsStore(context: Context) {
    private val appContext = context.applicationContext

    private val plainPrefs: SharedPreferences =
        appContext.getSharedPreferences("mooncast_prefs", Context.MODE_PRIVATE)

    private val securePrefs: SharedPreferences = createSecurePrefs(appContext, plainPrefs)

    private fun createSecurePrefs(ctx: Context, fallback: SharedPreferences): SharedPreferences {
        // Android 5.x（API 21/22）上 Android Keystore AES-GCM 支持不完整，
        // 直接退回普通 SharedPreferences，避免旧电视首次启动因加密初始化失败。
        if (android.os.Build.VERSION.SDK_INT < android.os.Build.VERSION_CODES.M) return fallback
        return try {
            val masterKey = MasterKey.Builder(ctx)
                .setKeyScheme(MasterKey.KeyScheme.AES256_GCM)
                .build()
            EncryptedSharedPreferences.create(
                ctx,
                "mooncast_secure_prefs",
                masterKey,
                EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
                EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM
            )
        } catch (_: Throwable) {
            fallback
        }
    }

    var subscriptionUrl: String
        get() = plainPrefs.getString(KEY_SUBSCRIPTION_URL, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_SUBSCRIPTION_URL, value.trim()).apply()

    var subscriptionUserTouched: Boolean
        get() = plainPrefs.getBoolean(KEY_SUB_USER_TOUCHED, false)
        set(value) = plainPrefs.edit().putBoolean(KEY_SUB_USER_TOUCHED, value).apply()

    var manualServerUrl: String
        get() = plainPrefs.getString(KEY_MANUAL_SERVER_URL, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_MANUAL_SERVER_URL, normalizeBaseUrl(value)).apply()

    var lastActiveServerUrl: String
        get() = plainPrefs.getString(KEY_LAST_ACTIVE_SERVER_URL, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_LAST_ACTIVE_SERVER_URL, normalizeBaseUrl(value)).apply()

    /** 上次成功解密的线路清单，Gitee 拉不到订阅时走缓存。 */
    var cachedEndpointsJson: String
        get() = plainPrefs.getString(KEY_CACHED_ENDPOINTS, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_CACHED_ENDPOINTS, value).apply()

    var ignoredUpdateVersionCode: Int
        get() = plainPrefs.getInt(KEY_IGNORED_UPDATE_CODE, 0)
        set(value) = plainPrefs.edit().putInt(KEY_IGNORED_UPDATE_CODE, value).apply()

    var lastUpdateCheckMs: Long
        get() = plainPrefs.getLong(KEY_LAST_UPDATE_CHECK_MS, 0L)
        set(value) = plainPrefs.edit().putLong(KEY_LAST_UPDATE_CHECK_MS, value).apply()

    var authToken: String
        get() = securePrefs.getString(KEY_AUTH_TOKEN, "") ?: ""
        set(value) = securePrefs.edit().putString(KEY_AUTH_TOKEN, value.trim()).apply()

    var cookieHeader: String
        get() = securePrefs.getString(KEY_COOKIE_HEADER, "") ?: ""
        set(value) = securePrefs.edit().putString(KEY_COOKIE_HEADER, value.trim()).apply()

    /**
     * 默认播放内核。兼容 v1 存过的 media3 / libmpv。
     */
    var defaultPlayerKernel: PlayerKernel
        get() = parseKernel(plainPrefs.getString(KEY_PLAYER_KERNEL, PlayerKernel.EXO.name))
        set(value) = plainPrefs.edit().putString(KEY_PLAYER_KERNEL, value.name).apply()

    var decodeMode: DecodeMode
        get() {
            // 一次性迁移：清理旧版本自动降级误写死为 SOFTWARE 的异常状态，恢复默认硬解优先
            if (!plainPrefs.getBoolean(KEY_DECODE_AUTO_MIGRATED, false)) {
                plainPrefs.edit()
                    .putBoolean(KEY_DECODE_AUTO_MIGRATED, true)
                    .putString(KEY_DECODE_MODE, DecodeMode.HARDWARE.name)
                    .apply()
                return DecodeMode.HARDWARE
            }
            return DecodeMode.entries.firstOrNull {
                it.name.equals(plainPrefs.getString(KEY_DECODE_MODE, null), ignoreCase = true)
            } ?: DecodeMode.HARDWARE
        }
        set(value) = plainPrefs.edit()
            .putBoolean(KEY_DECODE_AUTO_MIGRATED, true)
            .putString(KEY_DECODE_MODE, value.name)
            .apply()

    var colorToneMode: ColorToneMode
        get() = ColorToneMode.entries.firstOrNull {
            it.name.equals(plainPrefs.getString(KEY_COLOR_TONE_MODE, null), ignoreCase = true)
        } ?: ColorToneMode.BRIGHT
        set(value) = plainPrefs.edit().putString(KEY_COLOR_TONE_MODE, value.name).apply()

    var aspectMode: AspectMode
        get() = AspectMode.entries.firstOrNull {
            it.name.equals(plainPrefs.getString(KEY_ASPECT, null), ignoreCase = true)
        } ?: AspectMode.ORIGINAL
        set(value) = plainPrefs.edit().putString(KEY_ASPECT, value.name).apply()

    var playbackSpeed: Float
        get() = plainPrefs.getFloat(KEY_SPEED, 1.0f).coerceIn(0.25f, 3.0f)
        set(value) = plainPrefs.edit().putFloat(KEY_SPEED, value.coerceIn(0.25f, 3.0f)).apply()

    var skipIntroSec: Int
        get() = plainPrefs.getInt(KEY_SKIP_INTRO, 0).coerceAtLeast(0)
        set(value) = plainPrefs.edit().putInt(KEY_SKIP_INTRO, value.coerceAtLeast(0)).apply()

    var skipOutroSec: Int
        get() = plainPrefs.getInt(KEY_SKIP_OUTRO, 0).coerceAtLeast(0)
        set(value) = plainPrefs.edit().putInt(KEY_SKIP_OUTRO, value.coerceAtLeast(0)).apply()

    /** 按影片/媒体键缓存片头片尾秒数，登录后还会与服务端 /api/v1/skipmarks 同步。 */
    fun getLocalSkipMarks(mediaKey: String): Pair<Double, Double> {
        val key = mediaKey.trim()
        if (key.isEmpty()) return 0.0 to 0.0
        val raw = plainPrefs.getString("$KEY_SKIP_MARKS_PREFIX$key", "") ?: ""
        if (raw.isBlank()) return 0.0 to 0.0
        val parts = raw.split(",")
        val intro = parts.getOrNull(0)?.toDoubleOrNull()?.takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        val outro = parts.getOrNull(1)?.toDoubleOrNull()?.takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        return intro to outro
    }

    fun setLocalSkipMarks(mediaKey: String, introSec: Double, outroSec: Double) {
        val key = mediaKey.trim()
        if (key.isEmpty()) return
        plainPrefs.edit()
            .putString(
                "$KEY_SKIP_MARKS_PREFIX$key",
                "${introSec.coerceAtLeast(0.0)},${outroSec.coerceAtLeast(0.0)}"
            )
            .apply()
    }

    var subtitleOffsetMs: Long
        get() = plainPrefs.getLong(KEY_SUB_OFFSET, 0L)
        set(value) = plainPrefs.edit().putLong(KEY_SUB_OFFSET, value).apply()

    var hdmiPassthrough: Boolean
        get() = plainPrefs.getBoolean(KEY_HDMI_PASSTHROUGH, false)
        set(value) = plainPrefs.edit().putBoolean(KEY_HDMI_PASSTHROUGH, value).apply()

    var preferredAudioKeyword: String
        get() = plainPrefs.getString(KEY_AUDIO_KEYWORD, "") ?: ""
        set(value) = plainPrefs.edit().putString(KEY_AUDIO_KEYWORD, value.trim()).apply()

    var subtitleTextSizeSp: Float
        get() = plainPrefs.getFloat(KEY_SUB_SIZE_SP, 20f)
        set(value) = plainPrefs.edit().putFloat(KEY_SUB_SIZE_SP, value.coerceIn(12f, 42f)).apply()

    var dolbyVisionPolicy: DolbyVisionPolicy
        get() = DolbyVisionPolicy.fromStored(plainPrefs.getString(KEY_DV_POLICY, null))
        set(value) = plainPrefs.edit().putString(KEY_DV_POLICY, value.name).apply()

    var defaultQuality: String
        get() = normalizeDefaultQuality(plainPrefs.getString(KEY_DEFAULT_QUALITY, null))
        set(value) = plainPrefs.edit().putString(KEY_DEFAULT_QUALITY, normalizeDefaultQuality(value)).apply()

    /** 0 表示自动（常规手机 8 线程，低内存或 TV 6 线程），否则为手动指定 4/6/8/12。 */
    var proxyThreads: Int
        get() = plainPrefs.getInt(KEY_PROXY_THREADS, 0).let {
            if (it == 0) 0 else it.coerceIn(4, 16)
        }
        set(value) = plainPrefs.edit().putInt(
            KEY_PROXY_THREADS,
            if (value <= 0) 0 else value.coerceIn(4, 16)
        ).apply()

    fun effectiveProxyThreads(context: Context): Int {
        val manual = proxyThreads
        if (manual > 0) return manual
        val am = context.getSystemService(Context.ACTIVITY_SERVICE) as? android.app.ActivityManager
        val info = android.app.ActivityManager.MemoryInfo()
        am?.getMemoryInfo(info)
        val lowRam = am?.isLowRamDevice == true || info.totalMem < 5_500_000_000L
        return if (lowRam || isTvMode()) 6 else 8
    }

    fun getMediaAudioPreference(mediaKey: String): String {
        if (mediaKey.isBlank()) return preferredAudioKeyword
        val scoped = plainPrefs.getString("$KEY_MEDIA_AUDIO_PREFIX$mediaKey", "") ?: ""
        return scoped.ifBlank { preferredAudioKeyword }
    }

    fun setMediaAudioPreference(mediaKey: String, keyword: String) {
        val clean = keyword.trim()
        if (clean.isEmpty()) return
        preferredAudioKeyword = clean
        if (mediaKey.isNotBlank()) {
            plainPrefs.edit().putString("$KEY_MEDIA_AUDIO_PREFIX$mediaKey", clean).apply()
        }
    }

    fun getSearchHistory(): List<String> {
        val raw = plainPrefs.getString(KEY_SEARCH_HISTORY, "") ?: ""
        if (raw.isBlank()) return emptyList()
        return raw.split("\n").map { it.trim() }.filter { it.isNotEmpty() }.distinct().take(12)
    }

    fun addSearchHistory(query: String) {
        val q = query.trim()
        if (q.isEmpty()) return
        val updated = (listOf(q) + getSearchHistory()).distinct().take(12)
        plainPrefs.edit().putString(KEY_SEARCH_HISTORY, updated.joinToString("\n")).apply()
    }

    fun clearSearchHistory() {
        plainPrefs.edit().remove(KEY_SEARCH_HISTORY).apply()
    }

    fun clearSession() {
        authToken = ""
        cookieHeader = ""
    }

    fun resolveEffectiveBaseUrl(): String {
        return lastActiveServerUrl.ifBlank { manualServerUrl }
    }

    /** 由独立应用包名（com.mooncast.android.tv）决定，不再提供运行时切换。 */
    fun isTvMode(): Boolean = appContext.packageName.contains(".tv")

    companion object {
        private const val KEY_SUBSCRIPTION_URL = "subscription_url"
        private const val KEY_SUB_USER_TOUCHED = "subscription_user_touched"
        private const val KEY_MANUAL_SERVER_URL = "manual_server_url"
        private const val KEY_LAST_ACTIVE_SERVER_URL = "last_active_server_url"
        private const val KEY_CACHED_ENDPOINTS = "cached_endpoints_json"
        private const val KEY_AUTH_TOKEN = "auth_token"
        private const val KEY_COOKIE_HEADER = "cookie_header"
        private const val KEY_PLAYER_KERNEL = "default_player_kernel"
        private const val KEY_DECODE_MODE = "decode_mode"
        private const val KEY_ASPECT = "aspect_mode"
        private const val KEY_SPEED = "playback_speed"
        private const val KEY_SKIP_INTRO = "skip_intro_sec"
        private const val KEY_SKIP_OUTRO = "skip_outro_sec"
        private const val KEY_SKIP_MARKS_PREFIX = "skip_marks_"
        private const val KEY_SUB_OFFSET = "subtitle_offset_ms"
        private const val KEY_HDMI_PASSTHROUGH = "hdmi_passthrough"
        private const val KEY_AUDIO_KEYWORD = "preferred_audio_keyword"
        private const val KEY_MEDIA_AUDIO_PREFIX = "media_audio_pref_"
        private const val KEY_SUB_SIZE_SP = "subtitle_text_size_sp"
        private const val KEY_SEARCH_HISTORY = "tv_search_history"
        private const val KEY_IGNORED_UPDATE_CODE = "ignored_update_version_code"
        private const val KEY_LAST_UPDATE_CHECK_MS = "last_update_check_ms"
        private const val KEY_DV_POLICY = "dolby_vision_policy"
        private const val KEY_COLOR_TONE_MODE = "color_tone_mode"
        private const val KEY_DECODE_AUTO_MIGRATED = "decode_mode_auto_migrated_v153"
        private const val KEY_PROXY_THREADS = "proxy_threads"
        private const val KEY_DEFAULT_QUALITY = "default_quality"

        fun normalizeDefaultQuality(raw: String?): String {
            return when (raw?.trim()?.lowercase()) {
                "4k" -> "4k"
                "1080p", "1080" -> "1080p"
                else -> "original"
            }
        }

        fun parseKernel(raw: String?): PlayerKernel {
            return when (raw?.trim()?.uppercase()) {
                "MPV", "LIBMPV" -> PlayerKernel.MPV
                else -> PlayerKernel.EXO
            }
        }

        fun normalizeBaseUrl(raw: String): String {
            var s = raw.trim()
            if (s.isEmpty()) return ""
            if (!s.startsWith("http://", ignoreCase = true) &&
                !s.startsWith("https://", ignoreCase = true)
            ) {
                s = "http://$s"
            }
            return s.trimEnd('/')
        }
    }
}
