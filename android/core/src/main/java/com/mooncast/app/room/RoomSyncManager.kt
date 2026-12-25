package com.mooncast.app.room

import android.os.Handler
import android.os.Looper
import com.mooncast.app.data.PrefsStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

/**
 * 一起看房间 WebSocket 同步（原生播放器侧）。
 */
class RoomSyncManager(
    private val prefs: PrefsStore,
    private val roomId: String,
    private val client: OkHttpClient = OkHttpClient.Builder()
        .pingInterval(25, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .build(),
    private val scope: CoroutineScope,
    private val mainHandler: Handler = Handler(Looper.getMainLooper()),
    initialIsHost: Boolean = false,
    initialAllowMemberControl: Boolean = true,
    private val currentUserId: Long = 0L,
    private val callbacks: Callbacks
) {
    interface Callbacks {
        fun onMemberCount(count: Int, max: Int)
        fun onApplyRemoteState(
            playing: Boolean,
            positionSec: Double,
            playbackRate: Double,
            episodeId: Long,
            isHeartbeat: Boolean
        )
        fun onPermissionChanged(allowMemberControl: Boolean, isHost: Boolean) {}
        fun onDissolved(reason: String)
        fun onError(message: String)
    }

    private var ws: WebSocket? = null
    private var reconnectJob: Job? = null
    private var heartbeatJob: Job? = null
    private var attempt = 0
    private val stopped = AtomicBoolean(false)
    private val applyingRemote = AtomicBoolean(false)
    @Volatile var isHost: Boolean = initialIsHost
        private set
    @Volatile var allowMemberControl: Boolean = initialAllowMemberControl
        private set
    @Volatile private var clockOffsetMs: Long = 0L

    fun canControl(): Boolean = isHost || allowMemberControl

    fun isApplyingRemote(): Boolean = applyingRemote.get()

    fun start() {
        stopped.set(false)
        connect()
        heartbeatJob = scope.launch {
            while (isActive && !stopped.get()) {
                delay(25_000)
                sendJson(JSONObject().put("type", "sync_ping").put("client_ts_ms", System.currentTimeMillis()))
            }
        }
    }

    fun stop() {
        stopped.set(true)
        heartbeatJob?.cancel()
        reconnectJob?.cancel()
        ws?.close(1000, "player_exit")
        ws = null
    }

    fun publishLocalState(
        playing: Boolean,
        positionSec: Double,
        playbackRate: Double,
        episodeId: Long,
        action: String = "heartbeat"
    ) {
        if (applyingRemote.get() || !canControl() || episodeId <= 0L) return
        sendJson(
            JSONObject()
                .put("type", "ctrl_state")
                .put("action", action)
                .put("playing", playing)
                .put("position_sec", positionSec.coerceAtLeast(0.0))
                .put("playback_rate", playbackRate.coerceIn(0.25, 4.0))
                .put("episode_id", episodeId)
                .put("client_ts_ms", System.currentTimeMillis())
        )
    }

    private fun connect() {
        if (stopped.get()) return
        val httpBase = prefs.resolveEffectiveBaseUrl().trimEnd('/')
        if (httpBase.isBlank() || roomId.isBlank()) return
        val wsBase = httpBase.replaceFirst("^http".toRegex(RegexOption.IGNORE_CASE), "ws")
        val url = "$wsBase/api/v1/rooms/${java.net.URLEncoder.encode(roomId, "UTF-8")}/ws"
        val headers = buildAuthHeaders()
        val req = Request.Builder().url(url).apply {
            headers.forEach { (k, v) -> addHeader(k, v) }
        }.build()
        ws = client.newWebSocket(req, object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) {
                attempt = 0
                sendJson(
                    JSONObject()
                        .put("type", "sync_ping")
                        .put("client_ts_ms", System.currentTimeMillis())
                )
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                handleMessage(text)
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                scheduleReconnect()
            }

            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                if (!stopped.get()) scheduleReconnect()
            }
        })
    }

    private fun handleMessage(text: String) {
        val msg = runCatching { JSONObject(text) }.getOrNull() ?: return
        when (msg.optString("type")) {
            "sync_pong" -> {
                val clientTs = msg.optLong("client_ts_ms", 0L)
                val serverTs = msg.optLong("server_time_ms", 0L)
                if (clientTs > 0 && serverTs > 0) {
                    val now = System.currentTimeMillis()
                    val rtt = (now - clientTs).coerceAtLeast(0L)
                    clockOffsetMs = serverTs + rtt / 2 - now
                }
            }
            "welcome", "state_sync" -> {
                val msgType = msg.optString("type")
                if (msgType == "welcome") {
                    val roleStr = msg.optString("role", "")
                    if (roleStr.isNotBlank()) {
                        isHost = roleStr == "host"
                    }
                }
                val state = msg.optJSONObject("state") ?: return
                if (state.has("allow_member_control")) {
                    val allow = state.optBoolean("allow_member_control", true)
                    if (allow != allowMemberControl) {
                        allowMemberControl = allow
                        mainHandler.post { callbacks.onPermissionChanged(allow, isHost) }
                    }
                }
                val count = msg.optInt("count", state.optInt("member_count", 0))
                val max = msg.optInt("max_members", 5)
                if (count > 0) {
                    mainHandler.post { callbacks.onMemberCount(count, max) }
                }

                val action = msg.optString("action", "")
                val updatedBy = state.optLong("updated_by_user_id", 0L)
                if (msgType != "welcome" && currentUserId > 0L && updatedBy == currentUserId) {
                    return
                }
                applyRemote(state, msg.optLong("server_time_ms", System.currentTimeMillis()), action == "heartbeat")
            }
            "members_update" -> {
                val count = msg.optInt("count", 0)
                val max = msg.optInt("max_members", 5)
                mainHandler.post { callbacks.onMemberCount(count, max) }
            }
            "permission_update" -> {
                val allow = msg.optBoolean("allow_member_control", true)
                allowMemberControl = allow
                mainHandler.post { callbacks.onPermissionChanged(allow, isHost) }
            }
            "room_dissolved" -> mainHandler.post {
                callbacks.onDissolved(msg.optString("reason", "host_dissolved"))
            }
            "error" -> mainHandler.post {
                callbacks.onError(msg.optString("message", "房间同步错误"))
            }
        }
    }

    private fun applyRemote(state: JSONObject, serverTimeMs: Long, isHeartbeat: Boolean) {
        val playing = state.optBoolean("playing", false)
        val basePos = state.optDouble("position_sec", 0.0)
        val rate = state.optDouble("playback_rate", 1.0).coerceIn(0.25, 4.0)
        val episodeId = state.optLong("episode_id", 0L)
        val updatedAt = state.optLong("updated_at_ms", serverTimeMs)
        val expected = if (playing) {
            val elapsed = ((System.currentTimeMillis() + clockOffsetMs - updatedAt).coerceAtLeast(0L)) / 1000.0
            basePos + elapsed * rate
        } else {
            basePos
        }
        applyingRemote.set(true)
        mainHandler.post {
            callbacks.onApplyRemoteState(playing, expected, rate, episodeId, isHeartbeat)
            mainHandler.postDelayed({ applyingRemote.set(false) }, 900L)
        }
    }

    private fun scheduleReconnect() {
        if (stopped.get()) return
        reconnectJob?.cancel()
        val delayMs = (1000L * (1 shl attempt.coerceAtMost(4))).coerceAtMost(30_000L)
        attempt++
        reconnectJob = scope.launch {
            delay(delayMs)
            connect()
        }
    }

    private fun sendJson(json: JSONObject) {
        val socket = ws ?: return
        runCatching { socket.send(json.toString()) }
    }

    private fun buildAuthHeaders(): Map<String, String> {
        val map = linkedMapOf<String, String>()
        val token = prefs.authToken
        val cookie = prefs.cookieHeader
        if (token.isNotBlank()) map["Authorization"] = "Bearer $token"
        if (cookie.isNotBlank()) map["Cookie"] = cookie
        return map
    }
}
