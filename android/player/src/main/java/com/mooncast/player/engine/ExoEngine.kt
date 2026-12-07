/*
 * Copyright (C) 2024 FongMi / takagen99
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Exo 引擎适配器参考 FongMi ExoUtil / ExoPlayerEngine 与 takagen99 EXOmPlayer
 * 的硬软解、OkHttpDataSource、MappedTrackInfo 选轨思路；底层改为公开
 * Media3 1.5.1 + OkHttpDataSource + Jellyfin FFmpeg，不含任何私有 AAR。
 * Modifications © MoonCast.
 */
package com.mooncast.player.engine

import android.content.Context
import android.graphics.Color
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.util.TypedValue
import android.view.Gravity
import android.view.ViewGroup
import android.widget.FrameLayout
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Tracks
import androidx.media3.common.VideoSize
import androidx.media3.common.text.CueGroup
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.HttpDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DecoderReuseEvaluation
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.analytics.AnalyticsListener
import androidx.media3.exoplayer.audio.AudioCapabilities
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.audio.DefaultAudioSink
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.trackselection.DefaultTrackSelector
import androidx.media3.exoplayer.upstream.DefaultBandwidthMeter
import androidx.media3.extractor.DefaultExtractorsFactory
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.CaptionStyleCompat
import androidx.media3.ui.PlayerView
import com.mooncast.player.AspectMode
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
import com.mooncast.player.track.TrackFormatter
import com.mooncast.player.track.TrackManager
import java.util.Locale
import java.util.concurrent.CopyOnWriteArrayList

@UnstableApi
class ExoEngine(
    context: Context,
    private var config: PlayerConfig = PlayerConfig()
) : PlayerEngine, Player.Listener, AnalyticsListener {

    private enum class BufferTier {
        SMALL,
        MEDIUM,
        LARGE
    }

    private data class BufferParams(
        val minMs: Int,
        val maxMs: Int,
        val targetBytes: Int
    )

    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val trackManager = TrackManager()
    private val bandwidthMeter = DefaultBandwidthMeter.Builder(appContext).build()

    private val httpFactory: OkHttpDataSource.Factory =
        OkHttpDataSource.Factory(PlayerHttp.client)
            .setUserAgent(PlayerHttp.BROWSER_UA)

    private var exoPlayer: ExoPlayer? = null
    private var playerView: PlayerView? = null
    private var attachedContainer: ViewGroup? = null
    private var trackSelector: DefaultTrackSelector? = null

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
    private var pixelWidthHeightRatio: Float = 1f
    private var videoCodec: String = ""
    private var audioCodec: String = ""
    private var frameRate: Float = 0f
    private var bitrate: Long = 0L
    private var videoDecoder: String = ""
    private var audioDecoder: String = ""

    private var released: Boolean = false
    private var rebuilding: Boolean = false
    private var pendingResumeMs: Long = 0L
    private var currentFileSize: Long = 0L
    private var pendingPlayWhenReady: Boolean = true
    private var preferredApplied: Boolean = false
    private var activeBufferTier: BufferTier = BufferTier.LARGE

    override val kernel: PlayerKernel = PlayerKernel.EXO
    override val isAvailable: Boolean = true
    override var listener: PlayerEngineListener? = null

    var onCues: ((CharSequence) -> Unit)? = null
    override var onRequestMpvFallback: (() -> Unit)? = null
    private var dvFallbackTriggered = false

    init {
        buildPlayer(activeBufferTier)
    }

    private fun tierOf(fileSize: Long): BufferTier {
        val fiveGb = 5L * 1024L * 1024L * 1024L
        val twentyFiveGb = 25L * 1024L * 1024L * 1024L
        return when {
            fileSize <= 0L -> BufferTier.LARGE
            fileSize <= fiveGb -> BufferTier.SMALL
            fileSize <= twentyFiveGb -> BufferTier.MEDIUM
            else -> BufferTier.LARGE
        }
    }

    private fun computeBufferParams(tier: BufferTier): BufferParams {
        val am = appContext.getSystemService(Context.ACTIVITY_SERVICE) as? android.app.ActivityManager
        val memInfo = android.app.ActivityManager.MemoryInfo()
        am?.getMemoryInfo(memInfo)
        val totalBytes = memInfo.totalMem
        val highRamBytes = 10_500L * 1024L * 1024L
        val midRamBytes = 7_000L * 1024L * 1024L
        val isLowMem = am?.isLowRamDevice == true || totalBytes < midRamBytes

        val hardCapBytes = (Runtime.getRuntime().maxMemory() * 0.35)
            .toLong()
            .coerceIn(32L * 1024 * 1024, 192L * 1024 * 1024)
            .toInt()

        val mib = 1024 * 1024
        val targetMib: Int
        val minMs: Int
        val maxMs: Int

        when (tier) {
            BufferTier.SMALL -> if (isLowMem) {
                minMs = 20_000
                maxMs = 45_000
                targetMib = 48
            } else if (totalBytes >= highRamBytes) {
                minMs = 45_000
                maxMs = 90_000
                targetMib = 96
            } else {
                minMs = 45_000
                maxMs = 90_000
                targetMib = 72
            }

            BufferTier.MEDIUM -> if (isLowMem) {
                minMs = 15_000
                maxMs = 30_000
                targetMib = 64
            } else if (totalBytes >= highRamBytes) {
                minMs = 25_000
                maxMs = 50_000
                targetMib = 128
            } else {
                minMs = 25_000
                maxMs = 50_000
                targetMib = 96
            }

            BufferTier.LARGE -> if (isLowMem) {
                minMs = 8_000
                maxMs = 18_000
                targetMib = 64
            } else if (totalBytes >= highRamBytes) {
                minMs = 12_000
                maxMs = 25_000
                targetMib = 160
            } else {
                minMs = 12_000
                maxMs = 25_000
                targetMib = 96
            }
        }

        return BufferParams(
            minMs = minMs,
            maxMs = maxMs,
            targetBytes = (targetMib * mib).coerceAtMost(hardCapBytes)
        )
    }

    private fun buildPlayer(tier: BufferTier) {
        activeBufferTier = tier
        val bufferParams = computeBufferParams(tier)
        val selector = DefaultTrackSelector(appContext)
        trackSelector = selector
        val renderersFactory = createRenderersFactory(decodeMode, hdmiPassthrough)
        val loadControl = DefaultLoadControl.Builder()
            .setBufferDurationsMs(
                bufferParams.minMs,
                bufferParams.maxMs,
                config.bufferForPlaybackMs,
                config.bufferForPlaybackAfterRebufferMs
            )
            .setTargetBufferBytes(bufferParams.targetBytes)
            .setPrioritizeTimeOverSizeThresholds(false)
            .build()
        val extractors = DefaultExtractorsFactory()
            .setConstantBitrateSeekingEnabled(true)
        val mediaSourceFactory = DefaultMediaSourceFactory(appContext, extractors)
            .setDataSourceFactory(DefaultDataSource.Factory(appContext, httpFactory))
        val player = ExoPlayer.Builder(appContext, renderersFactory)
            .setMediaSourceFactory(mediaSourceFactory)
            .setTrackSelector(selector)
            .setLoadControl(loadControl)
            .setBandwidthMeter(bandwidthMeter)
            .setHandleAudioBecomingNoisy(true)
            .setWakeMode(C.WAKE_MODE_NETWORK)
            .build()
        player.setAudioAttributes(
            AudioAttributes.Builder()
                .setUsage(C.USAGE_MEDIA)
                .setContentType(C.AUDIO_CONTENT_TYPE_MOVIE)
                .build(),
            true
        )
        player.playWhenReady = pendingPlayWhenReady
        player.repeatMode = if (looping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
        player.setPlaybackSpeed(playbackSpeed)
        player.addListener(this)
        player.addAnalyticsListener(this)
        exoPlayer = player
        playerView?.player = player
        applySubtitleAppearance()
    }

    /**
     * 硬解：EXTENSION_RENDERER_MODE_ON（绝不能 PREFER）+ 默认硬解优先 + decoder fallback。
     * 软解：只留 softwareOnly / 非 hardwareAccelerated，扩展渲染器 PREFER 走 FFmpeg。
     */
    private fun createRenderersFactory(mode: DecodeMode, passthrough: Boolean): DefaultRenderersFactory {
        val codecSelector = if (mode == DecodeMode.SOFTWARE) {
            MediaCodecSelector { mimeType, requiresSecureDecoder, requiresTunnelingDecoder ->
                val all = MediaCodecSelector.DEFAULT.getDecoderInfos(
                    mimeType,
                    requiresSecureDecoder,
                    requiresTunnelingDecoder
                )
                val sw = all.filter { it.softwareOnly || !it.hardwareAccelerated }
                sw.ifEmpty { all }
            }
        } else {
            MediaCodecSelector { mimeType, requiresSecureDecoder, requiresTunnelingDecoder ->
                val all = MediaCodecSelector.DEFAULT.getDecoderInfos(
                    mimeType,
                    requiresSecureDecoder,
                    requiresTunnelingDecoder
                )
                val (hw, rest) = all.partition { it.hardwareAccelerated && !it.softwareOnly }
                hw + rest
            }
        }
        val extensionMode = if (mode == DecodeMode.SOFTWARE) {
            DefaultRenderersFactory.EXTENSION_RENDERER_MODE_PREFER
        } else {
            DefaultRenderersFactory.EXTENSION_RENDERER_MODE_ON
        }
        return object : DefaultRenderersFactory(appContext) {
            override fun buildAudioSink(
                context: Context,
                enableFloatOutput: Boolean,
                enableAudioOutputPlaybackParams: Boolean
            ): AudioSink {
                val builder = DefaultAudioSink.Builder(context)
                    .setEnableFloatOutput(enableFloatOutput)
                    .setEnableAudioTrackPlaybackParams(enableAudioOutputPlaybackParams)
                if (!passthrough) {
                    // 关闭 HDMI 直通：只声明 PCM 能力，DTS/TrueHD/DDP 走 FFmpeg 软解成 PCM。
                    @Suppress("DEPRECATION")
                    builder.setAudioCapabilities(AudioCapabilities.DEFAULT_AUDIO_CAPABILITIES)
                }
                return builder.build()
            }
        }.apply {
            setExtensionRendererMode(extensionMode)
            setMediaCodecSelector(codecSelector)
            setEnableDecoderFallback(true)
        }
    }

    private fun rebuildKeepingPosition() {
        if (released || rebuilding) return
        rebuilding = true
        val pos = getCurrentPositionMs().coerceAtLeast(pendingResumeMs)
        val play = isPlaying() || pendingPlayWhenReady
        val selected = tracks.filter { it.selected }
        val url = currentUrl
        releasePlayerOnly()
        pendingResumeMs = pos
        pendingPlayWhenReady = play
        buildPlayer(activeBufferTier)
        if (url.isNotBlank()) {
            loadInternal(url, currentHeaders, pos, currentTitle, currentFileName, externalSubs.toList())
            mainHandler.postDelayed({
                if (released) return@postDelayed
                val player = exoPlayer ?: return@postDelayed
                trackManager.restoreSelected(player, selected)
            }, 600)
        }
        rebuilding = false
    }

    private fun releasePlayerOnly() {
        playerView?.player = null
        exoPlayer?.removeListener(this)
        exoPlayer?.removeAnalyticsListener(this)
        exoPlayer?.release()
        exoPlayer = null
        trackSelector = null
    }

    override fun attachView(container: ViewGroup) {
        detachView()
        attachedContainer = container
        val view = PlayerView(container.context).apply {
            useController = false
            layoutParams = FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
                Gravity.CENTER
            )
            setShutterBackgroundColor(Color.BLACK)
            setKeepContentOnPlayerReset(true)
            player = exoPlayer
            subtitleView?.apply {
                setApplyEmbeddedStyles(true)
                setApplyEmbeddedFontSizes(false)
                setStyle(
                    CaptionStyleCompat(
                        Color.WHITE,
                        Color.TRANSPARENT,
                        Color.TRANSPARENT,
                        CaptionStyleCompat.EDGE_TYPE_OUTLINE,
                        Color.BLACK,
                        null
                    )
                )
            }
        }
        playerView = view
        container.addView(view, 0)
        applyAspect(aspectMode)
        applySubtitleAppearance()
    }

    override fun detachView() {
        playerView?.player = null
        attachedContainer?.removeView(playerView)
        playerView = null
        attachedContainer = null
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
        currentTitle = title
        currentFileName = fileName
        dvFallbackTriggered = false
        currentContainer = containerHint.ifBlank { guessContainer(fileName, url) }
        currentStreamMode = streamMode
        currentFileSize = fileSize.coerceAtLeast(0L)
        val newTier = tierOf(currentFileSize)
        if (newTier != activeBufferTier) {
            releasePlayerOnly()
            activeBufferTier = newTier
            buildPlayer(newTier)
        }
        trackManager.mediaKey = fileName.ifBlank { title }.ifBlank { url }
        externalSubs.clear()
        externalSubs.addAll(externalSubtitles)
        videoDecoder = ""
        audioDecoder = ""
        preferredApplied = false
        loadInternal(url, headers, resumePositionMs, title, fileName, externalSubtitles)
    }

    private fun loadInternal(
        url: String,
        headers: Map<String, String>,
        resumePositionMs: Long,
        title: String,
        fileName: String,
        subs: List<ExternalSubSource>
    ) {
        val player = exoPlayer ?: return
        currentUrl = url
        currentHeaders = headers
        pendingResumeMs = resumePositionMs
        httpFactory.setUserAgent(PlayerHttp.BROWSER_UA)
        httpFactory.setDefaultRequestProperties(headers)
        val mime = StreamRedirectResolver.guessMime(url, "")
        val mediaItem = MediaItem.Builder()
            .setUri(url)
            .apply { if (mime != null) setMimeType(mime) }
            .setMediaMetadata(
                androidx.media3.common.MediaMetadata.Builder()
                    .setTitle(title)
                    .setDisplayTitle(fileName.ifBlank { title })
                    .build()
            )
            .setSubtitleConfigurations(subs.map { it.toSubtitleConfig() })
            .build()
        Log.i(TAG, "load ${ResolvedStream.hostOf(url)} mime=$mime headers=${headers.keys.joinToString()} tier=$activeBufferTier targetBytes=${computeBufferParams(activeBufferTier).targetBytes}")
        player.setMediaItem(mediaItem, resumePositionMs.coerceAtLeast(0L))
        player.prepare()
        player.playWhenReady = pendingPlayWhenReady
        player.setPlaybackSpeed(playbackSpeed)
    }

    override fun play() {
        pendingPlayWhenReady = true
        exoPlayer?.play()
    }

    override fun pause() {
        pendingPlayWhenReady = false
        exoPlayer?.pause()
    }

    override fun togglePlayPause() {
        if (isPlaying()) pause() else play()
    }

    override fun seekTo(positionMs: Long) {
        val player = exoPlayer ?: return
        val duration = player.duration
        val target = if (duration > 0) positionMs.coerceIn(0, duration) else positionMs.coerceAtLeast(0)
        player.seekTo(target)
    }

    override fun seekBy(deltaMs: Long) {
        seekTo(getCurrentPositionMs() + deltaMs)
    }

    override fun setSpeed(speed: Float) {
        playbackSpeed = speed.coerceIn(0.25f, 4.0f)
        exoPlayer?.setPlaybackSpeed(playbackSpeed)
    }

    override fun setAspect(mode: AspectMode) {
        aspectMode = mode
        applyAspect(mode)
    }

    private fun applyAspect(mode: AspectMode) {
        val view = playerView ?: return
        view.resizeMode = when (mode) {
            AspectMode.ORIGINAL -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.FILL -> AspectRatioFrameLayout.RESIZE_MODE_FILL
            AspectMode.RATIO_16_9 -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.RATIO_4_3 -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            AspectMode.CROP -> AspectRatioFrameLayout.RESIZE_MODE_ZOOM
        }
        val lp = view.layoutParams ?: return
        lp.width = ViewGroup.LayoutParams.MATCH_PARENT
        lp.height = ViewGroup.LayoutParams.MATCH_PARENT
        if (lp is FrameLayout.LayoutParams) {
            lp.gravity = Gravity.CENTER
        }
        val ratio = when (mode) {
            AspectMode.RATIO_16_9 -> 16f / 9f
            AspectMode.RATIO_4_3 -> 4f / 3f
            else -> 0f
        }
        view.setAspectRatioOverride(ratio)
        view.layoutParams = lp
    }

    override fun selectTrack(track: TrackItem) {
        val player = exoPlayer ?: return
        if (track.kind == TrackKind.TEXT && track.id == TrackManager.OFF_TRACK_ID) {
            trackManager.disableTextOnExo(player)
            val updated = trackManager.collectFromTracks(player.currentTracks)
            tracks = updated
            listener?.onTracksChanged(updated)
            return
        }
        trackManager.selectOnExo(player, track)
    }

    override fun addExternalSubtitle(source: ExternalSubSource) {
        if (externalSubs.any { it.url == source.url || it.localFilePath == source.localFilePath && !source.localFilePath.isNullOrBlank() }) {
            return
        }
        externalSubs += source
        val pos = getCurrentPositionMs()
        if (currentUrl.isNotBlank()) {
            loadInternal(currentUrl, currentHeaders, pos, currentTitle, currentFileName, externalSubs.toList())
        }
    }

    override fun setSubtitleOffsetMs(offsetMs: Long) {
        subtitleOffsetMs = offsetMs
        // Media3 1.5.1 无公开 textOffset API；偏移交给 HUD 的 Cue 展示层消费。
        applySubtitleAppearance()
    }

    override fun setSubtitleTextSizeSp(sizeSp: Float) {
        subtitleTextSizeSp = sizeSp.coerceIn(12f, 48f)
        applySubtitleAppearance()
    }

    private fun applySubtitleAppearance() {
        playerView?.subtitleView?.setFixedTextSize(TypedValue.COMPLEX_UNIT_SP, subtitleTextSizeSp)
        playerView?.subtitleView?.setBottomPaddingFraction(0.08f)
    }

    override fun setHdmiPassthrough(enabled: Boolean) {
        if (hdmiPassthrough == enabled) return
        hdmiPassthrough = enabled
        rebuildKeepingPosition()
    }

    override fun setDecodeMode(mode: DecodeMode) {
        if (decodeMode == mode) return
        decodeMode = mode
        rebuildKeepingPosition()
        emitMediaInfo()
    }

    override fun getCurrentPositionMs(): Long {
        val pos = exoPlayer?.currentPosition ?: 0L
        return if (pos < 0) 0L else pos
    }

    override fun getDurationMs(): Long {
        val duration = exoPlayer?.duration ?: 0L
        return if (duration < 0) 0L else duration
    }

    override fun getBufferedPositionMs(): Long {
        val buf = exoPlayer?.bufferedPosition ?: 0L
        return if (buf < 0) 0L else buf
    }

    override fun getBufferPercent(): Int {
        return (exoPlayer?.bufferedPercentage ?: 100).coerceIn(0, 100)
    }

    override fun isPlaying(): Boolean = exoPlayer?.isPlaying == true

    override fun getMediaInfo(): MediaInfoSnapshot = snapshot()

    override fun getTracks(): List<TrackItem> = tracks

    override fun getSpeed(): Float = playbackSpeed

    override fun getAspect(): AspectMode = aspectMode

    override fun getDecodeMode(): DecodeMode = decodeMode

    override fun isLooping(): Boolean = looping

    override fun setLooping(looping: Boolean) {
        this.looping = looping
        exoPlayer?.repeatMode = if (looping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
    }

    override fun release() {
        if (released) return
        released = true
        listener = null
        onCues = null
        detachView()
        releasePlayerOnly()
        mainHandler.removeCallbacksAndMessages(null)
    }

    override fun onPlaybackStateChanged(playbackState: Int) {
        val player = exoPlayer ?: return
        val buffering = playbackState == Player.STATE_BUFFERING
        val playing = player.playWhenReady && playbackState == Player.STATE_READY
        listener?.onPlaybackStateChanged(playing, buffering)
        if (playbackState == Player.STATE_ENDED) {
            listener?.onPlaybackEnded()
        }
        if (playbackState == Player.STATE_READY) {
            emitMediaInfo()
        }
    }

    override fun onIsPlayingChanged(isPlaying: Boolean) {
        val buffering = exoPlayer?.playbackState == Player.STATE_BUFFERING
        listener?.onPlaybackStateChanged(isPlaying, buffering)
    }

    override fun onTracksChanged(tracks: Tracks) {
        val list = trackManager.collectFromTracks(tracks)
        this.tracks = list
        captureFormatInfo()
        listener?.onTracksChanged(list)
        emitMediaInfo()
        if (!preferredApplied) {
            val preferred = trackManager.findPreferred(list)
            val already = list.any { it.kind == preferred?.kind && it.selected && it.id == preferred.id }
            if (preferred != null && !already && preferred.supported) {
                exoPlayer?.let { trackManager.selectOnExo(it, preferred) }
            }
            preferredApplied = true
        }
    }

    override fun onPlayerError(error: PlaybackException) {
        val http = generateSequence(error as Throwable) { it.cause }
            .filterIsInstance<HttpDataSource.InvalidResponseCodeException>()
            .firstOrNull()
        val message = buildString {
            append(error.errorCodeName)
            http?.let {
                append(" HTTP ").append(it.responseCode)
                append(" ").append(it.dataSpec.uri.host)
            }
            val causeMsg = error.cause?.message?.takeIf { it.isNotBlank() }
            if (causeMsg != null && causeMsg != error.errorCodeName) {
                append(" | ").append(causeMsg)
            }
        }
        Log.e(TAG, "ExoPlayer error: $message", error)
        maybeRequestMpvFallbackForDv()
        listener?.onPlayerError(message)
    }

    override fun onVideoInputFormatChanged(
        eventTime: AnalyticsListener.EventTime,
        format: Format,
        decoderReuseEvaluation: DecoderReuseEvaluation?
    ) {
        if (format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION) {
            val caps = DolbyVisionCapability.detect(appContext)
            if (!caps.supportsTrueDolbyVision) {
                maybeRequestMpvFallbackForDv()
            }
        }
    }

    private fun maybeRequestMpvFallbackForDv() {
        if (dvFallbackTriggered) return
        if (!DolbyVisionCapability.looksLikeDolbyVision(currentFileName, currentTitle)) return
        dvFallbackTriggered = true
        mainHandler.post { onRequestMpvFallback?.invoke() }
    }

    override fun onVideoSizeChanged(videoSize: VideoSize) {
        if (videoSize.width > 0 && videoSize.height > 0) {
            videoWidth = videoSize.width
            videoHeight = videoSize.height
            pixelWidthHeightRatio = if (videoSize.pixelWidthHeightRatio > 0f) {
                videoSize.pixelWidthHeightRatio
            } else {
                1f
            }
            listener?.onVideoSizeChanged(VideoSizeInfo(videoSize.width, videoSize.height))
            emitMediaInfo()
            applyAspect(aspectMode)
        }
    }

    override fun onCues(cueGroup: CueGroup) {
        val text = cueGroup.cues.mapNotNull { it.text }.joinToString("\n")
        onCues?.invoke(text)
    }

    override fun onVideoDecoderInitialized(
        eventTime: AnalyticsListener.EventTime,
        decoderName: String,
        initializedTimestampMs: Long,
        initializationDurationMs: Long
    ) {
        videoDecoder = decorateDecoderName(decoderName)
        emitMediaInfo()
    }

    override fun onAudioDecoderInitialized(
        eventTime: AnalyticsListener.EventTime,
        decoderName: String,
        initializedTimestampMs: Long,
        initializationDurationMs: Long
    ) {
        audioDecoder = decorateDecoderName(decoderName)
        emitMediaInfo()
    }

    override fun onBandwidthEstimate(
        eventTime: AnalyticsListener.EventTime,
        totalLoadTimeMs: Int,
        totalBytesLoaded: Long,
        bitrateEstimate: Long
    ) {
        val bytesPerSec = (bitrateEstimate / 8L).coerceAtLeast(0L)
        listener?.onNetworkSpeed(bytesPerSec)
    }

    private fun captureFormatInfo() {
        val player = exoPlayer ?: return
        player.currentTracks.groups.forEach { group ->
            for (i in 0 until group.length) {
                if (!group.isTrackSelected(i)) continue
                val format = group.getTrackFormat(i)
                when (group.type) {
                    C.TRACK_TYPE_VIDEO -> {
                        videoCodec = format.codecs
                            ?: format.sampleMimeType?.substringAfter('/')
                            ?: videoCodec
                        if (format.frameRate > 0f) {
                            frameRate = format.frameRate
                        }
                        if (format.bitrate != Format.NO_VALUE && format.bitrate > 0) {
                            bitrate = format.bitrate.toLong()
                        }
                        if (format.width > 0) videoWidth = format.width
                        if (format.height > 0) videoHeight = format.height
                    }
                    C.TRACK_TYPE_AUDIO -> {
                        audioCodec = format.codecs
                            ?: format.sampleMimeType?.substringAfter('/')
                            ?: audioCodec
                    }
                }
            }
        }
    }

    private fun decorateDecoderName(name: String): String {
        val lower = name.lowercase(Locale.ROOT)
        val tag = when {
            "ffmpeg" in lower -> "FFmpeg 软解"
            lower.startsWith("c2.android") || "omx.google" in lower || "swcodec" in lower -> "软解"
            else -> "硬解"
        }
        return "$name [$tag]"
    }

    private fun snapshot(): MediaInfoSnapshot {
        val dur = getDurationMs()
        val effectiveBitrate = when {
            bitrate > 0L -> bitrate
            currentFileSize > 0L && dur > 1000L -> (currentFileSize * 8000L) / dur
            else -> 0L
        }
        return MediaInfoSnapshot(
            title = currentTitle,
            fileName = currentFileName,
            width = videoWidth,
            height = videoHeight,
            videoCodec = videoCodec,
            audioCodec = audioCodec,
            frameRate = frameRate,
            bitrate = effectiveBitrate,
            container = currentContainer,
            decoderVideo = videoDecoder,
            decoderAudio = audioDecoder,
            streamMode = currentStreamMode,
            kernel = kernel.label,
            decodeMode = decodeMode.label,
            fileSize = currentFileSize
        )
    }

    private fun emitMediaInfo() {
        listener?.onMediaInfo(snapshot())
    }

    private fun guessContainer(fileName: String, url: String): String {
        val source = fileName.ifBlank { url }
        val ext = source.substringAfterLast('.', "").substringBefore('?').lowercase(Locale.ROOT)
        return ext.takeIf { it.length in 2..5 }.orEmpty()
    }

    private fun ExternalSubSource.toSubtitleConfig(): MediaItem.SubtitleConfiguration {
        val uri = localFilePath?.takeIf { it.isNotBlank() }?.let { Uri.fromFile(java.io.File(it)) }
            ?: Uri.parse(url)
        val mime = mimeType?.takeIf { it.isNotBlank() }
            ?: TrackFormatter.subtitleMimeFromPath(localFilePath ?: url)
        return MediaItem.SubtitleConfiguration.Builder(uri)
            .setMimeType(mime)
            .setLabel(title)
            .setSelectionFlags(C.SELECTION_FLAG_DEFAULT)
            .build()
    }

    private fun PlayerView.setAspectRatioOverride(ratio: Float) {
        // 16:9 / 4:3 通过强制 contentFrame 比例实现；<=0 表示交还视频原始比例。
        val frame = getChildAt(0) as? AspectRatioFrameLayout ?: return
        if (ratio > 0f) {
            frame.setAspectRatio(ratio)
        } else if (videoWidth > 0 && videoHeight > 0) {
            val natural = (videoWidth.toFloat() * pixelWidthHeightRatio) / videoHeight.toFloat()
            frame.setAspectRatio(natural)
        }
    }

    companion object {
        private const val TAG = "MoonCastExo"
    }
}
