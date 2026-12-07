package com.mooncast.player

import com.mooncast.player.engine.DolbyVisionPolicy

/**
 * 播放内核。底栏按钮文案固定为 EXO / MPV。
 */
enum class PlayerKernel(val label: String) {
    EXO("EXO"),
    MPV("MPV");

    fun toggle(): PlayerKernel = if (this == EXO) MPV else EXO
}

/**
 * 解码模式。底栏按钮文案固定为「硬解 / 软解」。
 */
enum class DecodeMode(val label: String) {
    HARDWARE("硬解"),
    SOFTWARE("软解");

    fun toggle(): DecodeMode = if (this == HARDWARE) SOFTWARE else HARDWARE
}

/**
 * 画面比例。底栏按钮按此顺序循环。
 */
enum class AspectMode(val label: String) {
    ORIGINAL("原始"),
    FILL("填充"),
    RATIO_16_9("16:9"),
    RATIO_4_3("4:3"),
    CROP("裁剪");

    fun next(): AspectMode {
        val all = entries
        return all[(ordinal + 1) % all.size]
    }
}

/**
 * MPV 色彩映射风格（仅在客户端设置/控制面板切换，播放器工具栏不增按钮）。
 */
enum class ColorToneMode(val label: String) {
    BRIGHT("明亮 (Spline)"),
    CINEMA("影院 (BT.2446a)");

    fun toggle(): ColorToneMode = if (this == BRIGHT) CINEMA else BRIGHT
}

enum class TrackKind {
    AUDIO,
    VIDEO,
    TEXT
}

/**
 * 独立播放器库的可调参数。缓冲时长针对 20GB~60GB MKV 实测调优，
 * 不要随意改小 maxBuffer，否则大文件 Seek 会再次卡圈。
 */
data class PlayerConfig(
    val kernel: PlayerKernel = PlayerKernel.EXO,
    val decodeMode: DecodeMode = DecodeMode.HARDWARE,
    val aspectMode: AspectMode = AspectMode.ORIGINAL,
    val speed: Float = 1.0f,
    val hdmiPassthrough: Boolean = false,
    val subtitleTextSizeSp: Float = 18f,
    val subtitleOffsetMs: Long = 0L,
    val minBufferMs: Int = MIN_BUFFER_MS,
    val maxBufferMs: Int = MAX_BUFFER_MS,
    val bufferForPlaybackMs: Int = PLAYBACK_BUFFER_MS,
    val bufferForPlaybackAfterRebufferMs: Int = REBUFFER_MS,
    val dolbyVisionPolicy: DolbyVisionPolicy = DolbyVisionPolicy.AUTO,
    val colorToneMode: ColorToneMode = ColorToneMode.BRIGHT
) {
    companion object {
        const val MIN_BUFFER_MS = 8_000
        const val MAX_BUFFER_MS = 30_000
        const val PLAYBACK_BUFFER_MS = 1_500
        const val REBUFFER_MS = 2_500
        val SPEED_STEPS: FloatArray = floatArrayOf(0.75f, 1.0f, 1.25f, 1.5f, 2.0f)
        const val LONG_PRESS_SPEED = 2.0f
        const val HUD_AUTO_HIDE_MS = 4_000L
        const val SEEK_STEP_MS = 10_000L
    }
}
