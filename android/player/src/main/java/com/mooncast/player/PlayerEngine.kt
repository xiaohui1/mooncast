package com.mooncast.player

import android.view.ViewGroup

data class TrackItem(
    val id: String,
    val kind: TrackKind,
    val groupIndex: Int,
    val trackIndex: Int,
    val displayName: String,
    val rawLabel: String = "",
    val language: String = "",
    val codec: String = "",
    val channels: Int = 0,
    val bitrateBps: Int = 0,
    val selected: Boolean = false,
    val supported: Boolean = true
)

data class ExternalSubSource(
    val url: String,
    val title: String,
    val mimeType: String? = null,
    val localFilePath: String? = null
)

data class VideoSizeInfo(
    val width: Int,
    val height: Int
)

data class MediaInfoSnapshot(
    val title: String,
    val fileName: String,
    val width: Int,
    val height: Int,
    val videoCodec: String,
    val audioCodec: String,
    val frameRate: Float,
    val bitrate: Long,
    val container: String,
    val decoderVideo: String,
    val decoderAudio: String,
    val streamMode: String,
    val kernel: String,
    val decodeMode: String,
    val fileSize: Long = 0L
)

interface PlayerEngineListener {
    fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean)
    fun onTracksChanged(tracks: List<TrackItem>)
    fun onPlayerError(message: String)
    fun onPlaybackEnded()
    fun onVideoSizeChanged(size: VideoSizeInfo)
    fun onMediaInfo(info: MediaInfoSnapshot)
    fun onNetworkSpeed(bytesPerSec: Long)
}

/**
 * 双内核统一播放引擎。app 模块只依赖本接口，不直接碰 Media3 / libmpv。
 *
 * 安全红线：本接口的 [load] 只透传调用方给的 HTTP 头，
 * 引擎内部绝不会自行附加月映 Authorization / Cookie。
 */
interface PlayerEngine {
    val kernel: PlayerKernel
    val isAvailable: Boolean
    var listener: PlayerEngineListener?

    /** EXO 在 DV 无法硬解时请求 app 切 MPV；默认无操作。 */
    var onRequestMpvFallback: (() -> Unit)?
        get() = null
        set(_) {}

    fun attachView(container: ViewGroup)
    fun detachView()
    fun load(
        url: String,
        headers: Map<String, String> = emptyMap(),
        resumePositionMs: Long = 0L,
        title: String = "",
        fileName: String = "",
        externalSubtitles: List<ExternalSubSource> = emptyList(),
        containerHint: String = "",
        streamMode: String = "",
        fileSize: Long = 0L
    )
    fun play()
    fun pause()
    fun togglePlayPause()
    fun seekTo(positionMs: Long)
    fun seekBy(deltaMs: Long)
    fun setSpeed(speed: Float)
    fun setAspect(mode: AspectMode)
    fun selectTrack(track: TrackItem)
    fun addExternalSubtitle(source: ExternalSubSource)
    fun setSubtitleOffsetMs(offsetMs: Long)
    fun setSubtitleTextSizeSp(sizeSp: Float)
    fun setHdmiPassthrough(enabled: Boolean)
    fun setDecodeMode(mode: DecodeMode)
    fun getCurrentPositionMs(): Long
    fun getDurationMs(): Long
    fun getBufferedPositionMs(): Long = 0L
    fun getBufferPercent(): Int = 100
    fun isPlaying(): Boolean
    fun getMediaInfo(): MediaInfoSnapshot
    fun getTracks(): List<TrackItem>
    fun getSpeed(): Float
    fun getAspect(): AspectMode
    fun getDecodeMode(): DecodeMode
    fun isLooping(): Boolean
    fun setLooping(looping: Boolean)
    fun release()
}

open class SimplePlayerEngineListener : PlayerEngineListener {
    override fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean) = Unit
    override fun onTracksChanged(tracks: List<TrackItem>) = Unit
    override fun onPlayerError(message: String) = Unit
    override fun onPlaybackEnded() = Unit
    override fun onVideoSizeChanged(size: VideoSizeInfo) = Unit
    override fun onMediaInfo(info: MediaInfoSnapshot) = Unit
    override fun onNetworkSpeed(bytesPerSec: Long) = Unit
}
