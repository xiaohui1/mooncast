package com.mooncast.player.ui

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.SeekBar
import android.widget.TextView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import com.mooncast.player.DecodeMode
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.R
import com.mooncast.player.SimplePlayerEngineListener
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import java.util.Locale

/**
 * 进度、电量、时钟、分辨率角标、HUD 自动隐藏、锁屏防误触。
 */
abstract class BasePlayerController(
    protected val activity: Activity
) {
    interface Callbacks {
        fun onBack()
        fun onCast()
        fun onStar()
        fun onKernelToggle(current: PlayerKernel)
        fun onQuality()
        fun onEpisode()
        fun onRefresh()
        fun onRotate()
        fun onNeedMpv(track: TrackItem)
        fun onSubtitleSearch() {}
        fun onPrev() {}
        fun onNext() {}
        fun onSkipIntro() {}
        fun onSkipOutro() {}
        fun onClearSkipMarks() {}
        fun onPlaybackProgress(positionMs: Long, durationMs: Long) {}
    }

    protected val handler = Handler(Looper.getMainLooper())
    protected var engine: PlayerEngine? = null
    protected var callbacks: Callbacks? = null
    // @JvmField：避免 Boolean 属性生成 setHudVisible/setStarred/setLocked，与同名方法撞 JVM 签名。
    @JvmField protected var locked: Boolean = false
    @JvmField protected var hudVisible: Boolean = true
    @JvmField protected var seeking: Boolean = false
    @JvmField protected var starred: Boolean = false
    private var speedBeforeLongPress: Float = 1.0f

    protected var txtTitle: TextView? = null
    protected var txtResolution: TextView? = null
    protected var txtClock: TextView? = null
    protected var txtBattery: TextView? = null
    protected var imgBattery: ImageView? = null
    protected var txtPosition: TextView? = null
    protected var txtDuration: TextView? = null
    protected var txtNetSpeed: TextView? = null
    protected var txtSubtitle: TextView? = null
    protected var seekBar: SeekBar? = null
    protected var progressLoading: ProgressBar? = null
    protected var btnPlay: ImageView? = null
    protected var btnPrev: ImageView? = null
    protected var btnNext: ImageView? = null
    protected var btnKernel: TextView? = null
    protected var btnDecode: TextView? = null
    protected var btnSpeed: TextView? = null
    protected var btnAspect: TextView? = null
    protected var btnLoop: TextView? = null
    protected var btnSkipIntro: TextView? = null
    protected var btnSkipOutro: TextView? = null
    protected var btnSkipClear: TextView? = null
    protected var skipIntroSec: Double = 0.0
    protected var skipOutroSec: Double = 0.0
    protected var controlTop: View? = null
    protected var controlCenter: View? = null
    protected var controlBottom: View? = null
    protected var controlRight: View? = null
    protected var telemetryPill: View? = null
    protected var txtTelemetryPill: TextView? = null
    protected var telemetryCard: View? = null
    protected var txtTmContainer: TextView? = null
    protected var txtTmRes: TextView? = null
    protected var txtTmBitrate: TextView? = null
    protected var txtTmSize: TextView? = null
    protected var txtTmBuffer: TextView? = null
    protected var txtTmVcodec: TextView? = null
    protected var txtTmAcodec: TextView? = null
    protected var txtTmDecode: TextView? = null
    protected var txtTmMode: TextView? = null

    private var lastSpeedBytesPerSec: Long = 0L
    private var lastForwardSec: Double = 0.0

    private val tick = object : Runnable {
        override fun run() {
            refreshProgress()
            handler.postDelayed(this, 500)
        }
    }

    private val clockTick = object : Runnable {
        override fun run() {
            txtClock?.text = currentClock()
            handler.postDelayed(this, 15_000)
        }
    }

    // 子类可返回 false 阻止自动隐藏（例如 TV 上焦点正停在底部操作条时不能被定时收回）
    protected open fun canAutoHideHud(): Boolean = true
    private val hideHud = Runnable { if (!locked && !seeking && canAutoHideHud()) setHudVisible(false) }

    private val batteryReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            val level = intent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: return
            val scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, 100).coerceAtLeast(1)
            val pct = (level * 100) / scale
            txtBattery?.text = "$pct%"
        }
    }

    protected val engineListener: PlayerEngineListener = object : SimplePlayerEngineListener() {
        override fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean) {
            progressLoading?.isVisible = isBuffering
            txtNetSpeed?.isVisible = isBuffering
            btnPlay?.setImageResource(if (isPlaying) R.drawable.ic_control_pause else R.drawable.ic_control_play)
            btnPlay?.contentDescription = activity.getString(
                if (isPlaying) R.string.player_desc_pause else R.string.player_desc_play
            )
            if (isPlaying) scheduleHide() else handler.removeCallbacks(hideHud)
        }

        override fun onTracksChanged(tracks: List<TrackItem>) = Unit

        override fun onPlayerError(message: String) {
            progressLoading?.isVisible = false
        }

        override fun onPlaybackEnded() = Unit

        override fun onVideoSizeChanged(size: VideoSizeInfo) {
            if (size.width > 0 && size.height > 0) {
                txtResolution?.text = "${size.width} × ${size.height}"
                if (telemetryPill == null) {
                    txtResolution?.isVisible = true
                }
            }
        }

        override fun onMediaInfo(info: MediaInfoSnapshot) {
            applyMediaInfo(info)
        }

        override fun onNetworkSpeed(bytesPerSec: Long) {
            lastSpeedBytesPerSec = bytesPerSec
            val spd = formatSpeed(bytesPerSec)
            val pct = engine?.getBufferPercent() ?: 100
            txtNetSpeed?.text = if (pct in 1..99) "正在缓冲 $pct% · $spd" else spd
            updateTelemetryPillText()
        }
    }

    open fun bind(engine: PlayerEngine, callbacks: Callbacks) {
        this.engine = engine
        this.callbacks = callbacks
        engine.listener = engineListener
        txtClock?.text = currentClock()
        refreshActionLabels()
        refreshSkipLabels()
        refreshProgress()
        handler.removeCallbacks(tick)
        handler.post(tick)
        handler.removeCallbacks(clockTick)
        handler.post(clockTick)
        runCatching { activity.unregisterReceiver(batteryReceiver) }
        runCatching {
            activity.registerReceiver(batteryReceiver, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        }
        scheduleHide()
    }

    fun setTitle(title: String) {
        txtTitle?.text = title
        txtTitle?.isSelected = true
    }

    fun setStarred(starred: Boolean) {
        this.starred = starred
    }

    fun setHasPrevNext(hasPrev: Boolean, hasNext: Boolean) {
        btnPrev?.isVisible = hasPrev
        btnNext?.isVisible = hasNext
    }

    open fun applyWindowInsets(root: View) {
        ViewCompat.setOnApplyWindowInsetsListener(root) { _, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            controlTop?.setPadding(
                controlTop?.paddingLeft ?: 0,
                bars.top,
                controlTop?.paddingRight ?: 0,
                controlTop?.paddingBottom ?: 0
            )
            controlBottom?.setPadding(
                controlBottom?.paddingLeft ?: 0,
                controlBottom?.paddingTop ?: 0,
                controlBottom?.paddingRight ?: 0,
                bars.bottom + 8
            )
            insets
        }
        root.requestApplyInsets()
    }

    fun isLocked(): Boolean = locked

    fun setHudVisible(visible: Boolean) {
        if (locked && visible.not()) {
            // 锁屏后只留解锁按钮，由子类处理。
        }
        hudVisible = visible
        val vis = if (visible && !locked) View.VISIBLE else View.GONE
        controlTop?.visibility = vis
        controlCenter?.visibility = vis
        controlBottom?.visibility = vis
        controlRight?.visibility = vis
        if (!visible || locked) {
            telemetryCard?.visibility = View.GONE
        }
        if (visible) scheduleHide()
    }

    fun toggleHud() {
        setHudVisible(!hudVisible)
    }

    open fun release() {
        handler.removeCallbacksAndMessages(null)
        runCatching { activity.unregisterReceiver(batteryReceiver) }
        if (engine?.listener === engineListener) {
            engine?.listener = null
        }
        engine = null
        callbacks = null
    }

    protected fun scheduleHide() {
        handler.removeCallbacks(hideHud)
        handler.postDelayed(hideHud, PlayerConfig.HUD_AUTO_HIDE_MS)
    }

    protected fun refreshProgress() {
        val player = engine ?: return
        if (seeking) return
        val duration = player.getDurationMs().coerceAtLeast(0L)
        val position = player.getCurrentPositionMs().coerceAtLeast(0L)
        val buffered = player.getBufferedPositionMs().coerceAtLeast(position)
        txtPosition?.text = formatTime(position)
        txtDuration?.text = formatTime(duration)
        if (duration > 0) {
            seekBar?.progress = ((position * 1000L) / duration).toInt().coerceIn(0, 1000)
            seekBar?.secondaryProgress = ((buffered * 1000L) / duration).toInt().coerceIn(0, 1000)
        }
        lastForwardSec = ((buffered - position).coerceAtLeast(0L)) / 1000.0
        txtTmBuffer?.text = String.format(Locale.US, "前向缓冲：%.1f s", lastForwardSec)
        val info = player.getMediaInfo()
        updateTelemetryPillText(info)
        if (telemetryCard?.isVisible == true) {
            applyMediaInfo(info)
        }
        callbacks?.onPlaybackProgress(position, duration)
    }

    fun setSkipMarks(introSec: Double, outroSec: Double) {
        skipIntroSec = introSec.coerceAtLeast(0.0)
        skipOutroSec = outroSec.coerceAtLeast(0.0)
        refreshSkipLabels()
    }

    protected fun refreshSkipLabels() {
        val hasIntro = skipIntroSec > 0.5
        val hasOutro = skipOutroSec > 0.5
        btnSkipIntro?.text = if (hasIntro) {
            activity.getString(R.string.player_skip_intro_label, formatTime((skipIntroSec * 1000).toLong()))
        } else {
            activity.getString(R.string.player_skip_intro)
        }
        btnSkipOutro?.text = if (hasOutro) {
            activity.getString(R.string.player_skip_outro_label, formatTime((skipOutroSec * 1000).toLong()))
        } else {
            activity.getString(R.string.player_skip_outro)
        }
        btnSkipClear?.isVisible = hasIntro || hasOutro
    }

    open fun showHint(text: String) {}

    protected fun refreshActionLabels() {
        val player = engine ?: return
        btnKernel?.text = player.kernel.label
        btnDecode?.text = player.getDecodeMode().label
        btnSpeed?.text = String.format(Locale.US, "%.2f", player.getSpeed())
        btnAspect?.text = player.getAspect().label
        btnLoop?.text = if (player.isLooping()) {
            activity.getString(R.string.player_loop)
        } else {
            activity.getString(R.string.player_loop_off)
        }
    }

    private fun updateTelemetryPillText(info: MediaInfoSnapshot? = engine?.getMediaInfo()) {
        val pill = txtTelemetryPill ?: return
        val w = info?.width ?: 0
        val h = info?.height ?: 0
        val resText = if (w > 0 && h > 0) "${w}×${h}" else "直链"
        val resTag = when {
            h >= 2000 || w >= 3800 -> "4K"
            h >= 1000 -> "1080P"
            else -> ""
        }
        val resPart = if (resTag.isNotEmpty()) "$resText $resTag" else resText
        val ratePart = when {
            lastSpeedBytesPerSec > 0L -> formatSpeed(lastSpeedBytesPerSec)
            info != null && info.bitrate > 0L -> String.format(Locale.US, "%.1f MB/s", info.bitrate / 8_000_000.0)
            else -> "测速中"
        }
        val bufPart = String.format(Locale.US, "缓冲 %.0fs", lastForwardSec)
        pill.text = "$resPart | $ratePart | $bufPart"
    }

    protected fun applyMediaInfo(info: MediaInfoSnapshot) {
        if (info.width > 0 && info.height > 0) {
            val extra = info.videoCodec.takeIf { it.isNotBlank() }?.let { " · $it" }.orEmpty()
            txtResolution?.text = "${info.width} × ${info.height}$extra"
        }
        btnKernel?.text = info.kernel.ifBlank { engine?.kernel?.label }
        btnDecode?.text = info.decodeMode.ifBlank { engine?.getDecodeMode()?.label }

        updateTelemetryPillText(info)

        val containerTag = info.container.ifBlank { "STREAM" }.uppercase(Locale.US)
        txtTmContainer?.text = containerTag
        txtTmRes?.text = "分辨率：${if (info.width > 0) "${info.width} × ${info.height}" else "—"}"
        val avgMbPerSec = if (info.bitrate > 0L) {
            String.format(Locale.US, "%.1f MB/s", info.bitrate / 8_000_000.0)
        } else {
            "—"
        }
        txtTmBitrate?.text = when {
            lastSpeedBytesPerSec > 0L && info.bitrate > 0L ->
                "加载速率：${formatSpeed(lastSpeedBytesPerSec)}（片源 $avgMbPerSec）"
            lastSpeedBytesPerSec > 0L ->
                "加载速率：${formatSpeed(lastSpeedBytesPerSec)}"
            else ->
                "平均码率：$avgMbPerSec"
        }
        txtTmSize?.text = "文件大小：${formatFileSize(info.fileSize)}"
        val fpsStr = if (info.frameRate > 0f) String.format(Locale.US, " · %.3f fps", info.frameRate) else ""
        txtTmVcodec?.text = "视频编码：${info.videoCodec.ifBlank { "—" }}$fpsStr"
        txtTmAcodec?.text = "音频编码：${info.audioCodec.ifBlank { "—" }}"
        val decRaw = info.decoderVideo.ifBlank { info.decodeMode }.lowercase(Locale.US)
        val decSimple = when {
            info.decoderVideo.contains("杜比") -> info.decoderVideo
            decRaw.contains("软") || decRaw == "no" || decRaw == "none" -> "软解"
            decRaw.contains("硬") || decRaw.contains("mediacodec") || decRaw.contains("hardware") -> "硬解"
            else -> info.decodeMode.ifBlank { "硬解" }
        }
        txtTmDecode?.text = "解码状态：$decSimple"
        txtTmMode?.text = "直链模式：${info.streamMode.ifBlank { "原画 302 直链" }}"
    }

    private fun formatFileSize(bytes: Long): String {
        if (bytes <= 0L) return "—"
        val gb = bytes / (1024.0 * 1024.0 * 1024.0)
        return if (gb >= 1.0) {
            String.format(Locale.US, "%.2f GB", gb)
        } else {
            String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
        }
    }

    protected fun onPlayPause() {
        engine?.togglePlayPause()
        scheduleHide()
    }

    protected fun onSeekChanged(progress: Int, fromUser: Boolean) {
        if (!fromUser) return
        val duration = engine?.getDurationMs() ?: 0L
        val target = duration * progress / 1000L
        txtPosition?.text = formatTime(target)
    }

    protected fun onSeekStart() {
        seeking = true
        handler.removeCallbacks(hideHud)
    }

    protected fun onSeekStop(progress: Int) {
        seeking = false
        val duration = engine?.getDurationMs() ?: 0L
        engine?.seekTo(duration * progress / 1000L)
        scheduleHide()
    }

    protected fun cycleSpeed() {
        val player = engine ?: return
        val steps = PlayerConfig.SPEED_STEPS
        val current = player.getSpeed()
        val index = steps.indexOfFirst { kotlin.math.abs(it - current) < 0.01f }
        val next = steps[(index + 1).coerceAtLeast(0) % steps.size]
        player.setSpeed(next)
        refreshActionLabels()
    }

    protected fun cycleAspect() {
        val player = engine ?: return
        player.setAspect(player.getAspect().next())
        refreshActionLabels()
    }

    protected fun toggleDecode() {
        val player = engine ?: return
        player.setDecodeMode(if (player.getDecodeMode() == DecodeMode.HARDWARE) DecodeMode.SOFTWARE else DecodeMode.HARDWARE)
        refreshActionLabels()
    }

    protected fun toggleLoop() {
        val player = engine ?: return
        player.setLooping(!player.isLooping())
        refreshActionLabels()
    }

    protected fun showTracks(kind: TrackKind) {
        val player = engine ?: return
        val title = when (kind) {
            TrackKind.AUDIO -> activity.getString(R.string.player_track_audio_title)
            TrackKind.VIDEO -> activity.getString(R.string.player_track_video_title)
            TrackKind.TEXT -> activity.getString(R.string.player_track_text_title)
        }
        val rawTracks = player.getTracks().filter { it.kind == kind }
        val tracks = if (kind == TrackKind.TEXT) {
            val anySelected = rawTracks.any { it.selected }
            listOf(com.mooncast.player.track.TrackManager.offSubtitleTrack(selected = !anySelected)) + rawTracks
        } else {
            rawTracks
        }
        TrackBottomSheet.show(
            activity = activity,
            title = title,
            tracks = tracks,
            onSelected = { track ->
                if (!track.supported) {
                    callbacks?.onNeedMpv(track)
                } else {
                    player.selectTrack(track)
                }
            },
            onNeedMpv = { callbacks?.onNeedMpv(it) },
            onSearch = if (kind == TrackKind.TEXT) {
                { callbacks?.onSubtitleSearch() }
            } else {
                null
            },
            onSettings = if (kind == TrackKind.TEXT) {
                { showSubtitleTools() }
            } else {
                null
            }
        )
    }

    protected fun showMediaInfo() {
        MediaInfoSheet.show(activity, engine?.getMediaInfo() ?: return)
    }

    protected fun showSubtitleTools() {
        val player = engine ?: return
        SubtitleSettingSheet.show(
            activity = activity,
            textSizeSp = PlayerConfig().subtitleTextSizeSp,
            offsetMs = 0L,
            onSizeChanged = { player.setSubtitleTextSizeSp(it) },
            onOffsetChanged = { player.setSubtitleOffsetMs(it) },
            onSearch = { callbacks?.onSubtitleSearch() }
        )
    }

    fun onLongPressSpeed(active: Boolean) {
        val player = engine ?: return
        if (active) {
            speedBeforeLongPress = player.getSpeed()
            player.setSpeed(PlayerConfig.LONG_PRESS_SPEED)
        } else {
            player.setSpeed(speedBeforeLongPress)
        }
        refreshActionLabels()
    }

    fun seekToPreview(targetMs: Long) {
        txtPosition?.text = formatTime(targetMs)
    }

    protected fun formatTime(ms: Long): String {
        val total = (ms / 1000L).coerceAtLeast(0L)
        val h = total / 3600
        val m = (total % 3600) / 60
        val s = total % 60
        return if (h > 0) {
            String.format(Locale.US, "%d:%02d:%02d", h, m, s)
        } else {
            String.format(Locale.US, "%d:%02d", m, s)
        }
    }

    protected fun formatSpeed(bytesPerSec: Long): String {
        if (bytesPerSec >= 1_000_000) {
            return String.format(Locale.US, "%.1f MB/s", bytesPerSec / 1_000_000.0)
        }
        if (bytesPerSec >= 1000) {
            return String.format(Locale.US, "%.0f KB/s", bytesPerSec / 1000.0)
        }
        return "$bytesPerSec B/s"
    }

    private fun currentClock(): String {
        val cal = java.util.Calendar.getInstance()
        return String.format(
            Locale.US,
            "%02d:%02d",
            cal.get(java.util.Calendar.HOUR_OF_DAY),
            cal.get(java.util.Calendar.MINUTE)
        )
    }
}
