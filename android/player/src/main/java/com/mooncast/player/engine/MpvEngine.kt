/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * MPV 引擎参考 FongMi MpvUtil / MpvPlayerEngine 的播放参数（vo=gpu、
 * hwdec、sub-ass、bt.2446a），底层改为公开 Maven
 * `dev.jdtech.mpv:libmpv:1.0.0` 实例 API（MPVLib.create），不含私有 AAR。
 * Modifications © MoonCast.
 */
package com.mooncast.player.engine

import android.content.Context
import android.graphics.PixelFormat
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.ViewGroup
import com.mooncast.player.AspectMode
import com.mooncast.player.ColorToneMode
import com.mooncast.player.DecodeMode
import com.mooncast.player.ExternalSubSource
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import com.mooncast.player.track.TrackManager
import dev.jdtech.mpv.MPVLib
import java.io.File
import java.util.Locale
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicBoolean

/**
 * MPV 请求头拆分：
 * - first：User-Agent（不区分大小写；去 \r\n 并 trim，空则 null）
 * - second：其余 header，过滤含英文逗号的值后以英文逗号拼接（mpv 列表格式）
 */
internal fun splitMpvHeaders(headers: Map<String, String>): Pair<String?, String> {
    var userAgent: String? = null
    val fields = mutableListOf<String>()
    for ((rawKey, rawValue) in headers) {
        val key = rawKey.replace("\r", "").replace("\n", "").trim()
        if (key.isEmpty()) continue
        val value = rawValue.replace("\r", "").replace("\n", "").trim()
        if (value.isEmpty()) continue
        if (key.equals("User-Agent", ignoreCase = true)) {
            userAgent = value
            continue
        }
        if (value.contains(',')) continue
        fields += "$key: $value"
    }
    return userAgent to fields.joinToString(",")
}

/** HLS / 云端转码流不应走杜比视界软解路径。 */
internal fun isTranscodeStream(url: String, streamMode: String): Boolean {
    if (StreamRedirectResolver.looksLikeHls(url)) return true
    val mode = streamMode.trim()
    if (mode.isEmpty()) return false
    val keywords = listOf("转码", "极清", "高清", "清晰", "流畅")
    val hit = keywords.any { mode.contains(it) }
    if (!hit) return false
    return !mode.contains("原画")
}

class MpvEngine(
    context: Context,
    private var config: PlayerConfig = PlayerConfig()
) : PlayerEngine, SurfaceHolder.Callback {

    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val trackManager = TrackManager()
    private val disposed = AtomicBoolean(false)

    private var mpv: MPVLib? = null
    private var observer: MPVLib.EventObserver? = null
    private var surfaceView: SurfaceView? = null
    private var attachedContainer: ViewGroup? = null
    private var surfaceReady: Boolean = false
    private var pendingLoad: Boolean = false

    private var availableInternal: Boolean = false
    private var decodeMode: DecodeMode = config.decodeMode
    private var aspectMode: AspectMode = config.aspectMode
    private var playbackSpeed: Float = config.speed
    private var hdmiPassthrough: Boolean = config.hdmiPassthrough
    private var subtitleOffsetMs: Long = config.subtitleOffsetMs
    private var subtitleTextSizeSp: Float = config.subtitleTextSizeSp
    private var looping: Boolean = false

    private var currentUrl: String = ""
    private var currentHeaders: Map<String, String> = emptyMap()
    private var currentTitle: String = ""
    private var currentFileName: String = ""
    private var currentContainer: String = ""
    private var currentStreamMode: String = ""
    private val externalSubs = CopyOnWriteArrayList<ExternalSubSource>()
    private var tracks: List<TrackItem> = emptyList()

    private var videoWidth: Int = 0
    private var videoHeight: Int = 0
    private var videoCodec: String = ""
    private var audioCodec: String = ""
    private var frameRate: Float = 0f
    private var bitrate: Long = 0L
    private var videoDecoder: String = ""
    private var audioDecoder: String = ""

    private var paused: Boolean = false
    private var buffering: Boolean = false
    private var eofReached: Boolean = false
    private var durationMs: Long = 0L
    private var positionMs: Long = 0L
    private var pendingResumeMs: Long = 0L
    private var cacheDurationSec: Double = 0.0
    private var cacheBufferingPct: Int = 100
    private var currentFileSize: Long = 0L
    private var activeDvSoftDecode: Boolean = false
    private var preferredApplied: Boolean = false

    override val kernel: PlayerKernel = PlayerKernel.MPV
    override val isAvailable: Boolean
        get() = availableInternal && mpv != null
    override var listener: PlayerEngineListener? = null

    init {
        try {
            val instance = MPVLib.create(appContext)
            if (instance == null) {
                Log.w(TAG, "MPVLib.create returned null")
                availableInternal = false
            } else {
                mpv = instance
                applyInitOptions(instance)
                instance.init()
                val obs = createObserver()
                observer = obs
                instance.addObserver(obs)
                observePlayback(instance)
                applyRuntimeOptions(instance)
                availableInternal = true
            }
        } catch (t: Throwable) {
            Log.e(TAG, "libmpv unavailable, caller should fall back to ExoEngine", t)
            availableInternal = false
            mpv = null
        }
    }

    private fun applyInitOptions(instance: MPVLib) {
        val vulkan12 = android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.N &&
            appContext.packageManager.hasSystemFeature(
                android.content.pm.PackageManager.FEATURE_VULKAN_HARDWARE_VERSION,
                0x00402000
            )
        instance.setOptionString("vo", "gpu-next")
        if (vulkan12) {
            instance.setOptionString("gpu-api", "vulkan")
            instance.setOptionString("gpu-context", "androidvk")
        } else {
            instance.setOptionString("gpu-api", "opengl")
            instance.setOptionString("gpu-context", "android")
            instance.setOptionString("opengl-es", "yes")
        }
        instance.setOptionString("force-window", "no")
        instance.setOptionString("idle", "yes")
        instance.setOptionString("keep-open", "yes")
        instance.setOptionString("hwdec", hwdecValue(false))
        instance.setOptionString("hwdec-software-fallback", "yes")
        instance.setOptionString("hwdec-codecs", "h264,hevc,mpeg4,mpeg2video,vp8,vp9,av1,vc1")
        instance.setOptionString("ao", "audiotrack,opensles")
        instance.setOptionString("sub-ass", "yes")
        when (config.colorToneMode) {
            ColorToneMode.BRIGHT -> {
                instance.setOptionString("target-colorspace-hint", "no")
                instance.setOptionString("tone-mapping", "spline")
                instance.setOptionString("target-trc", "srgb")
                instance.setOptionString("hdr-compute-peak", "yes")
            }
            ColorToneMode.CINEMA -> {
                instance.setOptionString("target-colorspace-hint", "yes")
                instance.setOptionString("tone-mapping", "bt.2446a")
                instance.setOptionString("target-trc", "auto")
                instance.setOptionString("hdr-compute-peak", "auto")
            }
        }
        val am = appContext.getSystemService(Context.ACTIVITY_SERVICE) as? android.app.ActivityManager
        val memInfo = android.app.ActivityManager.MemoryInfo()
        am?.getMemoryInfo(memInfo)
        val totalBytes = memInfo.totalMem
        val (maxCacheBytes, readaheadSecs) = when {
            am?.isLowRamDevice == true -> "128MiB" to "45"
            totalBytes >= 10_500L * 1024L * 1024L -> "512MiB" to "90"
            totalBytes >= 7_000L * 1024L * 1024L -> "384MiB" to "60"
            else -> "192MiB" to "45"
        }
        instance.setOptionString("cache", "yes")
        instance.setOptionString("stream-buffer-size", "4MiB")
        instance.setOptionString("demuxer-max-bytes", maxCacheBytes)
        instance.setOptionString("demuxer-max-back-bytes", "32MiB")
        instance.setOptionString("cache-secs", readaheadSecs)
        instance.setOptionString("demuxer-readahead-secs", readaheadSecs)
        instance.setOptionString("cache-pause", "yes")
        instance.setOptionString("video-sync", "audio")
        instance.setOptionString("ao-null-untimed", "no")
        val configDir = File(appContext.filesDir, "mpv").apply { mkdirs() }
        instance.setOptionString("config-dir", configDir.absolutePath)
        instance.setOptionString("gpu-shader-cache-dir", configDir.absolutePath)
    }

    private fun observePlayback(instance: MPVLib) {
        instance.observeProperty("time-pos", MPVLib.MpvFormat.MPV_FORMAT_DOUBLE)
        instance.observeProperty("duration", MPVLib.MpvFormat.MPV_FORMAT_DOUBLE)
        instance.observeProperty("pause", MPVLib.MpvFormat.MPV_FORMAT_FLAG)
        instance.observeProperty("paused-for-cache", MPVLib.MpvFormat.MPV_FORMAT_FLAG)
        instance.observeProperty("core-idle", MPVLib.MpvFormat.MPV_FORMAT_FLAG)
        instance.observeProperty("eof-reached", MPVLib.MpvFormat.MPV_FORMAT_FLAG)
        instance.observeProperty("seeking", MPVLib.MpvFormat.MPV_FORMAT_FLAG)
        instance.observeProperty("track-list", MPVLib.MpvFormat.MPV_FORMAT_NONE)
        instance.observeProperty("video-params/w", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("video-params/h", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("dwidth", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("dheight", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("hwdec-current", MPVLib.MpvFormat.MPV_FORMAT_STRING)
        instance.observeProperty("audio-codec-name", MPVLib.MpvFormat.MPV_FORMAT_STRING)
        instance.observeProperty("video-codec", MPVLib.MpvFormat.MPV_FORMAT_STRING)
        instance.observeProperty("audio-codec", MPVLib.MpvFormat.MPV_FORMAT_STRING)
        instance.observeProperty("container-fps", MPVLib.MpvFormat.MPV_FORMAT_DOUBLE)
        instance.observeProperty("demuxer-cache-duration", MPVLib.MpvFormat.MPV_FORMAT_DOUBLE)
        instance.observeProperty("cache-buffering-state", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("cache-speed", MPVLib.MpvFormat.MPV_FORMAT_INT64)
        instance.observeProperty("metadata/icy-title", MPVLib.MpvFormat.MPV_FORMAT_STRING)
    }

    private fun applyRuntimeOptions(instance: MPVLib) {
        instance.setPropertyDouble("speed", playbackSpeed.toDouble())
        instance.setPropertyDouble("sub-delay", subtitleOffsetMs / 1000.0)
        instance.setPropertyDouble("sub-font-size", subtitleTextSizeSp.toDouble())
        instance.setPropertyString("loop-file", if (looping) "inf" else "no")
        applyAspect(instance, aspectMode)
        applyPassthrough(instance)
    }

    private fun hwdecValue(isDolbyVision: Boolean): String {
        if (decodeMode == DecodeMode.SOFTWARE) return "no"
        if (isDolbyVision) return "no"
        return "mediacodec-copy,mediacodec"
    }

    private fun applyPassthrough(instance: MPVLib) {
        if (hdmiPassthrough) {
            instance.setPropertyString("audio-spdif", "ac3,eac3,dts,dts-hd,truehd")
        } else {
            instance.setPropertyString("audio-spdif", "")
        }
    }

    override fun attachView(container: ViewGroup) {
        if (!isAvailable) return
        detachView()
        attachedContainer = container
        val view = SurfaceView(container.context).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT
            )
            holder.setFormat(PixelFormat.RGBA_8888)
            holder.addCallback(this@MpvEngine)
        }
        surfaceView = view
        container.addView(view, 0)
    }

    override fun detachView() {
        surfaceView?.holder?.removeCallback(this)
        runCatching { mpv?.detachSurface() }
        attachedContainer?.removeView(surfaceView)
        surfaceView = null
        attachedContainer = null
        surfaceReady = false
    }

    override fun surfaceCreated(holder: SurfaceHolder) {
        val instance = mpv ?: return
        try {
            instance.attachSurface(holder.surface)
            instance.setOptionString("force-window", "yes")
            instance.setPropertyString("vo", "gpu-next")
            surfaceReady = true
            if (pendingLoad && currentUrl.isNotBlank()) {
                pendingLoad = false
                reallyLoad()
            }
        } catch (t: Throwable) {
            Log.e(TAG, "attachSurface failed", t)
            listener?.onPlayerError(t.message ?: "MPV surface 绑定失败")
        }
    }

    override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) {
        mpv?.setPropertyString("android-surface-size", "${width}x${height}")
    }

    override fun surfaceDestroyed(holder: SurfaceHolder) {
        surfaceReady = false
        runCatching {
            mpv?.setPropertyString("vo", "null")
            mpv?.detachSurface()
        }
    }

    override fun load(
        url: String,
        headers: Map<String, String>,
        resumePositionMs: Long,
        title: String,
        fileName: String,
        externalSubtitles: List<ExternalSubSource>,
        containerHint: String,
        streamMode: String,
        fileSize: Long
    ) {
        if (!isAvailable) {
            listener?.onPlayerError("MPV 内核不可用，请改用 EXO")
            return
        }
        currentUrl = url
        currentHeaders = headers
        currentTitle = title
        currentFileName = fileName
        currentContainer = containerHint.ifBlank { guessContainer(fileName, url) }
        currentStreamMode = streamMode
        currentFileSize = fileSize.coerceAtLeast(0L)
        trackManager.mediaKey = fileName.ifBlank { title }.ifBlank { url }
        externalSubs.clear()
        externalSubs.addAll(externalSubtitles)
        pendingResumeMs = resumePositionMs.coerceAtLeast(0L)
        positionMs = pendingResumeMs
        cacheDurationSec = 0.0
        cacheBufferingPct = 100
        eofReached = false
        preferredApplied = false
        applyHeaders(headers)
        if (surfaceReady) {
            reallyLoad()
        } else {
            pendingLoad = true
        }
    }

    private fun reallyLoad() {
        val instance = mpv ?: return
        val url = currentUrl
        if (url.isBlank()) return
        try {
            val isDv = !isTranscodeStream(url, currentStreamMode) &&
                DolbyVisionCapability.looksLikeDolbyVision(currentFileName, currentTitle)
            activeDvSoftDecode = isDv && decodeMode == DecodeMode.HARDWARE
            instance.setPropertyString("hwdec", hwdecValue(isDv))
            if (isDv) {
                instance.setPropertyString("vd-lavc-threads", "0")
            }
            applyHeaders(currentHeaders)
            instance.setPropertyString(
                "start",
                if (pendingResumeMs > 0L) formatSeconds(pendingResumeMs) else "none"
            )
            instance.command(arrayOf("loadfile", url, "replace"))
            instance.setPropertyBoolean("pause", false)
            paused = false
            externalSubs.forEach { addSubInternal(it, autoSelect = false) }
            if (externalSubs.isNotEmpty()) {
                addSubInternal(externalSubs.last(), autoSelect = true)
            }
            applyRuntimeOptions(instance)
        } catch (t: Throwable) {
            Log.e(TAG, "loadfile failed", t)
            listener?.onPlayerError(t.message ?: "MPV 打开失败")
        }
    }

    private fun applyHeaders(headers: Map<String, String>) {
        val (ua, fieldList) = splitMpvHeaders(headers)
        mpv?.setPropertyString("user-agent", ua ?: PlayerHttp.BROWSER_UA)
        mpv?.setPropertyString("http-header-fields", fieldList)
    }

    override fun play() {
        mpv?.setPropertyBoolean("pause", false)
        paused = false
        emitState()
    }

    override fun pause() {
        mpv?.setPropertyBoolean("pause", true)
        paused = true
        emitState()
    }

    override fun togglePlayPause() {
        if (paused) play() else pause()
    }

    override fun seekTo(positionMs: Long) {
        val target = positionMs.coerceAtLeast(0L)
        this.positionMs = target
        mpv?.command(arrayOf("seek", formatSeconds(target), "absolute+exact"))
    }

    override fun seekBy(deltaMs: Long) {
        seekTo(positionMs + deltaMs)
    }

    override fun setSpeed(speed: Float) {
        playbackSpeed = speed.coerceIn(0.25f, 4.0f)
        mpv?.setPropertyDouble("speed", playbackSpeed.toDouble())
    }

    override fun setAspect(mode: AspectMode) {
        aspectMode = mode
        mpv?.let { applyAspect(it, mode) }
    }

    private fun applyAspect(instance: MPVLib, mode: AspectMode) {
        when (mode) {
            AspectMode.ORIGINAL -> {
                instance.setPropertyString("keepaspect", "yes")
                instance.setPropertyDouble("panscan", 0.0)
                instance.setPropertyString("video-aspect-override", "no")
            }
            AspectMode.FILL -> {
                instance.setPropertyString("keepaspect", "no")
                instance.setPropertyDouble("panscan", 0.0)
                instance.setPropertyString("video-aspect-override", "no")
            }
            AspectMode.RATIO_16_9 -> {
                instance.setPropertyString("keepaspect", "yes")
                instance.setPropertyString("video-aspect-override", "16:9")
            }
            AspectMode.RATIO_4_3 -> {
                instance.setPropertyString("keepaspect", "yes")
                instance.setPropertyString("video-aspect-override", "4:3")
            }
            AspectMode.CROP -> {
                instance.setPropertyString("keepaspect", "yes")
                instance.setPropertyDouble("panscan", 1.0)
                instance.setPropertyString("video-aspect-override", "no")
            }
        }
    }

    override fun selectTrack(track: TrackItem) {
        val instance = mpv ?: return
        if (track.kind == TrackKind.TEXT && track.id == TrackManager.OFF_TRACK_ID) {
            instance.setOptionString("sid", "no")
            instance.setPropertyString("sid", "no")
            mainHandler.post { refreshTracks() }
            return
        }
        trackManager.selectOnMpv(instance, track)
        mainHandler.post { refreshTracks() }
    }

    override fun addExternalSubtitle(source: ExternalSubSource) {
        if (externalSubs.none { it.url == source.url && it.localFilePath == source.localFilePath }) {
            externalSubs += source
        }
        addSubInternal(source, autoSelect = true)
    }

    private fun addSubInternal(source: ExternalSubSource, autoSelect: Boolean) {
        val instance = mpv ?: return
        val path = source.localFilePath?.takeIf { it.isNotBlank() } ?: source.url
        val flag = if (autoSelect) "select" else "auto"
        runCatching {
            instance.command(arrayOf("sub-add", path, flag, source.title))
        }.onFailure { t ->
            Log.w(TAG, "sub-add failed: ${t.message}")
        }
    }

    override fun setSubtitleOffsetMs(offsetMs: Long) {
        subtitleOffsetMs = offsetMs
        mpv?.setPropertyDouble("sub-delay", offsetMs / 1000.0)
    }

    override fun setSubtitleTextSizeSp(sizeSp: Float) {
        subtitleTextSizeSp = sizeSp.coerceIn(12f, 48f)
        mpv?.setPropertyDouble("sub-font-size", subtitleTextSizeSp.toDouble())
    }

    override fun setHdmiPassthrough(enabled: Boolean) {
        if (hdmiPassthrough == enabled) return
        hdmiPassthrough = enabled
        mpv?.let { applyPassthrough(it) }
    }

    override fun setDecodeMode(mode: DecodeMode) {
        if (decodeMode == mode) return
        decodeMode = mode
        val pos = getCurrentPositionMs()
        val selected = tracks.filter { it.selected }
        val isDv = DolbyVisionCapability.looksLikeDolbyVision(currentFileName, currentTitle)
        activeDvSoftDecode = isDv && decodeMode == DecodeMode.HARDWARE
        mpv?.setPropertyString("hwdec", hwdecValue(isDv))
        seekTo(pos)
        mainHandler.postDelayed({
            val instance = mpv ?: return@postDelayed
            selected.forEach { trackManager.selectOnMpv(instance, it) }
            refreshMediaInfo()
        }, 400)
    }

    override fun getCurrentPositionMs(): Long {
        val live = mpv?.getPropertyDouble("time-pos")
        if (live != null && live >= 0) {
            positionMs = (live * 1000.0).toLong()
        }
        return positionMs
    }

    override fun getDurationMs(): Long {
        val live = mpv?.getPropertyDouble("duration")
        if (live != null && live > 0) {
            durationMs = (live * 1000.0).toLong()
        }
        return durationMs
    }

    override fun getBufferedPositionMs(): Long {
        val pos = positionMs
        val buf = pos + (cacheDurationSec * 1000.0).toLong()
        return if (durationMs > 0L) buf.coerceAtMost(durationMs) else buf
    }

    override fun getBufferPercent(): Int = cacheBufferingPct.coerceIn(0, 100)

    override fun isPlaying(): Boolean = isAvailable && !paused && !eofReached && !buffering

    override fun getMediaInfo(): MediaInfoSnapshot = snapshot()

    override fun getTracks(): List<TrackItem> = tracks

    override fun getSpeed(): Float = playbackSpeed

    override fun getAspect(): AspectMode = aspectMode

    override fun getDecodeMode(): DecodeMode = decodeMode

    override fun isLooping(): Boolean = looping

    override fun setLooping(looping: Boolean) {
        this.looping = looping
        mpv?.setPropertyString("loop-file", if (looping) "inf" else "no")
    }

    override fun release() {
        if (!disposed.compareAndSet(false, true)) return
        listener = null
        detachView()
        val instance = mpv
        mpv = null
        availableInternal = false
        runCatching {
            observer?.let { instance?.removeObserver(it) }
            observer = null
            instance?.command(arrayOf("quit"))
            instance?.destroy()
        }
        runCatching {
            File(appContext.cacheDir, "mpv-cache").listFiles()?.forEach { it.deleteRecursively() }
        }
        mainHandler.removeCallbacksAndMessages(null)
    }

    /**
     * libmpv 1.0.0 的 EventObserver 没有 eventEndFile；必须实现 event(Int)
     * 以及全部 eventProperty 重载。播完以 eof-reached FLAG 为准。
     * 观察者在 create() 成功后再实例化，避免 .so 缺失时类加载阶段就崩。
     */
    private fun createObserver(): MPVLib.EventObserver {
        return object : MPVLib.EventObserver {
            override fun eventProperty(property: String) {
                if (property == "track-list") {
                    postMain { refreshTracks() }
                }
            }

            override fun eventProperty(property: String, value: Long) {
                when (property) {
                    "video-params/w", "dwidth" -> if (value > 0) {
                        videoWidth = value.toInt()
                        postMain { emitVideoSize() }
                    }
                    "video-params/h", "dheight" -> if (value > 0) {
                        videoHeight = value.toInt()
                        postMain { emitVideoSize() }
                    }
                    "cache-speed" -> postMain { listener?.onNetworkSpeed(value.coerceAtLeast(0L)) }
                    "cache-buffering-state" -> cacheBufferingPct = value.toInt().coerceIn(0, 100)
                }
            }

            override fun eventProperty(property: String, value: Double) {
                when (property) {
                    "time-pos" -> positionMs = (value * 1000.0).toLong().coerceAtLeast(0L)
                    "duration" -> durationMs = (value * 1000.0).toLong().coerceAtLeast(0L)
                    "container-fps" -> if (value > 0) frameRate = value.toFloat()
                    "demuxer-cache-duration" -> if (value >= 0.0) cacheDurationSec = value
                }
            }

            override fun eventProperty(property: String, value: Boolean) {
                when (property) {
                    "pause" -> {
                        paused = value
                        postMain { emitState() }
                    }
                    "paused-for-cache", "seeking" -> {
                        buffering = value
                        postMain { emitState() }
                    }
                    "eof-reached" -> {
                        eofReached = value
                        if (value && !looping) {
                            postMain { listener?.onPlaybackEnded() }
                        }
                    }
                }
            }

            override fun eventProperty(property: String, value: String) {
                when (property) {
                    "hwdec-current" -> {
                        videoDecoder = decorateHwdec(value)
                        postMain { emitMediaInfo() }
                    }
                    "video-codec" -> {
                        videoCodec = value
                        postMain { emitMediaInfo() }
                    }
                    "audio-codec-name", "audio-codec" -> {
                        audioCodec = value
                        audioDecoder = value
                        postMain { emitMediaInfo() }
                    }
                }
            }

            override fun event(eventId: Int) {
                when (eventId) {
                    MPVLib.MpvEvent.MPV_EVENT_FILE_LOADED -> postMain {
                        val resume = pendingResumeMs
                        pendingResumeMs = 0L
                        if (resume > 1500L && getCurrentPositionMs() < 1000L) {
                            seekTo(resume)
                        }
                        refreshTracks()
                        refreshMediaInfo()
                    }
                    MPVLib.MpvEvent.MPV_EVENT_PLAYBACK_RESTART,
                    MPVLib.MpvEvent.MPV_EVENT_VIDEO_RECONFIG,
                    MPVLib.MpvEvent.MPV_EVENT_AUDIO_RECONFIG -> postMain {
                        refreshTracks()
                        refreshMediaInfo()
                    }
                    MPVLib.MpvEvent.MPV_EVENT_START_FILE -> {
                        eofReached = false
                        buffering = true
                        postMain { emitState() }
                    }
                    MPVLib.MpvEvent.MPV_EVENT_END_FILE -> {
                        // 1.0.0 仍可能经 event() 派发 END_FILE；是否播完以 eof-reached 为准。
                    }
                    MPVLib.MpvEvent.MPV_EVENT_SHUTDOWN -> Log.w(TAG, "mpv shutdown")
                }
            }
        }
    }

    private fun refreshTracks() {
        val instance = mpv ?: return
        tracks = runCatching { trackManager.collectFromMpv(instance) }.getOrElse { emptyList() }
        listener?.onTracksChanged(tracks)
        if (!preferredApplied) {
            val preferred = trackManager.findPreferred(tracks)
            if (preferred != null && tracks.none { it.kind == TrackKind.AUDIO && it.selected && it.id == preferred.id }) {
                trackManager.selectOnMpv(instance, preferred)
            }
            preferredApplied = true
        }
    }

    private fun refreshMediaInfo() {
        val instance = mpv ?: return
        videoWidth = instance.getPropertyInt("dwidth") ?: instance.getPropertyInt("video-params/w") ?: videoWidth
        videoHeight = instance.getPropertyInt("dheight") ?: instance.getPropertyInt("video-params/h") ?: videoHeight
        videoCodec = instance.getPropertyString("video-codec").orEmpty().ifBlank { videoCodec }
        audioCodec = instance.getPropertyString("audio-codec-name").orEmpty().ifBlank { audioCodec }
        videoDecoder = decorateHwdec(instance.getPropertyString("hwdec-current").orEmpty())
        val fps = instance.getPropertyDouble("container-fps")
        if (fps != null && fps > 0) frameRate = fps.toFloat()
        val vbr = instance.getPropertyDouble("video-bitrate") ?: 0.0
        val abr = instance.getPropertyDouble("audio-bitrate") ?: 0.0
        val dur = getDurationMs()
        bitrate = when {
            vbr > 0.0 -> (vbr + abr.coerceAtLeast(0.0)).toLong()
            currentFileSize > 0L && dur > 1000L -> (currentFileSize * 8000L) / dur
            else -> bitrate
        }
        emitVideoSize()
        emitMediaInfo()
    }

    private fun decorateHwdec(value: String): String {
        if (value.isBlank() || value == "no" || value == "none") {
            return if (activeDvSoftDecode) "软解（杜比防偏色）" else "软解"
        }
        return "硬解"
    }

    private fun emitState() {
        listener?.onPlaybackStateChanged(isPlaying(), buffering)
    }

    private fun emitVideoSize() {
        if (videoWidth > 0 && videoHeight > 0) {
            listener?.onVideoSizeChanged(VideoSizeInfo(videoWidth, videoHeight))
        }
    }

    private fun emitMediaInfo() {
        listener?.onMediaInfo(snapshot())
    }

    private fun snapshot(): MediaInfoSnapshot = MediaInfoSnapshot(
        title = currentTitle,
        fileName = currentFileName,
        width = videoWidth,
        height = videoHeight,
        videoCodec = videoCodec,
        audioCodec = audioCodec,
        frameRate = frameRate,
        bitrate = bitrate,
        container = currentContainer,
        decoderVideo = videoDecoder,
        decoderAudio = audioDecoder.ifBlank { audioCodec },
        streamMode = currentStreamMode,
        kernel = kernel.label,
        decodeMode = decodeMode.label,
        fileSize = currentFileSize
    )

    private fun guessContainer(fileName: String, url: String): String {
        val source = fileName.ifBlank { url }
        return source.substringAfterLast('.', "").substringBefore('?').lowercase(Locale.ROOT)
            .takeIf { it.length in 2..5 }.orEmpty()
    }

    private fun formatSeconds(positionMs: Long): String {
        return String.format(Locale.US, "%.3f", positionMs / 1000.0)
    }

    private fun postMain(block: () -> Unit) {
        if (disposed.get()) return
        if (Looper.myLooper() == Looper.getMainLooper()) {
            block()
        } else {
            mainHandler.post {
                if (!disposed.get()) block()
            }
        }
    }

    companion object {
        private const val TAG = "MoonCastMpv"
    }
}
