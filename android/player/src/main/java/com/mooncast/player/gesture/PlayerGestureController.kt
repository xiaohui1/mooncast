package com.mooncast.player.gesture

import android.content.Context
import android.media.AudioManager
import android.provider.Settings
import android.view.GestureDetector
import android.view.MotionEvent
import android.view.View
import android.view.Window
import com.mooncast.player.PlayerConfig
import kotlin.math.abs

/**
 * 手机播放器手势：
 * 左亮度、右音量、横滑精准 Seek 预览、长按 2x 倍速、双击暂停、单击唤起/隐藏 HUD。
 */
class PlayerGestureController(
    context: Context,
    private val window: Window?,
    private val callbacks: Callbacks
) : View.OnTouchListener {

    interface Callbacks {
        fun currentPositionMs(): Long
        fun durationMs(): Long
        fun onSeekPreview(targetMs: Long, deltaMs: Long)
        fun onSeekConfirm(targetMs: Long)
        fun onBrightness(percent: Int)
        fun onVolume(percent: Int)
        fun onLongPressSpeed(active: Boolean)
        fun onDoubleTapPlayPause()
        fun onSingleTapToggleHud()
        fun isLocked(): Boolean
    }

    private val audioManager = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    private val maxVolume = audioManager.getStreamMaxVolume(AudioManager.STREAM_MUSIC).coerceAtLeast(1)
    private val detector: GestureDetector
    private val viewWidthProvider: () -> Int = { lastViewWidth }

    private var lastViewWidth: Int = 1
    private var gesture: Gesture = Gesture.NONE
    private var startX: Float = 0f
    private var startY: Float = 0f
    private var startBrightness: Float = -1f
    private var startVolume: Int = 0
    private var startPositionMs: Long = 0L
    private var pendingSeekMs: Long = 0L
    private var longPressing: Boolean = false

    private val listener = object : GestureDetector.SimpleOnGestureListener() {
        override fun onDown(e: MotionEvent): Boolean = true

        override fun onSingleTapConfirmed(e: MotionEvent): Boolean {
            if (callbacks.isLocked()) return true
            callbacks.onSingleTapToggleHud()
            return true
        }

        override fun onDoubleTap(e: MotionEvent): Boolean {
            if (callbacks.isLocked()) return true
            callbacks.onDoubleTapPlayPause()
            return true
        }

        override fun onLongPress(e: MotionEvent) {
            if (callbacks.isLocked()) return
            longPressing = true
            callbacks.onLongPressSpeed(true)
        }
    }

    init {
        detector = GestureDetector(context, listener)
        detector.setIsLongpressEnabled(true)
    }

    override fun onTouch(v: View, event: MotionEvent): Boolean {
        lastViewWidth = v.width.coerceAtLeast(1)
        detector.onTouchEvent(event)
        if (callbacks.isLocked()) {
            if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) {
                endLongPress()
            }
            return true
        }
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                startX = event.x
                startY = event.y
                gesture = Gesture.NONE
                startVolume = audioManager.getStreamVolume(AudioManager.STREAM_MUSIC)
                startBrightness = currentBrightness()
                startPositionMs = callbacks.currentPositionMs()
                pendingSeekMs = startPositionMs
            }
            MotionEvent.ACTION_MOVE -> {
                if (longPressing) return true
                val dx = event.x - startX
                val dy = event.y - startY
                if (gesture == Gesture.NONE) {
                    if (abs(dx) < TOUCH_SLOP && abs(dy) < TOUCH_SLOP) return true
                    gesture = if (abs(dx) > abs(dy)) {
                        Gesture.SEEK
                    } else if (startX < viewWidthProvider() / 2f) {
                        Gesture.BRIGHTNESS
                    } else {
                        Gesture.VOLUME
                    }
                }
                when (gesture) {
                    Gesture.SEEK -> applySeek(dx, v.width)
                    Gesture.BRIGHTNESS -> applyBrightness(-dy, v.height)
                    Gesture.VOLUME -> applyVolume(-dy, v.height)
                    Gesture.NONE -> Unit
                }
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                if (gesture == Gesture.SEEK) {
                    callbacks.onSeekConfirm(pendingSeekMs)
                }
                gesture = Gesture.NONE
                endLongPress()
            }
        }
        return true
    }

    private fun endLongPress() {
        if (!longPressing) return
        longPressing = false
        callbacks.onLongPressSpeed(false)
    }

    private fun applySeek(dx: Float, width: Int) {
        val duration = callbacks.durationMs().coerceAtLeast(1L)
        // 全屏横滑约等于 2 分钟，大文件也能精细落到秒。
        val delta = (dx / width.coerceAtLeast(1) * 120_000f).toLong()
        pendingSeekMs = (startPositionMs + delta).coerceIn(0L, duration)
        callbacks.onSeekPreview(pendingSeekMs, pendingSeekMs - startPositionMs)
    }

    private fun applyBrightness(dy: Float, height: Int) {
        val delta = dy / height.coerceAtLeast(1)
        val next = (startBrightness + delta).coerceIn(0.01f, 1f)
        val lp = window?.attributes ?: return
        lp.screenBrightness = next
        window.attributes = lp
        callbacks.onBrightness((next * 100).toInt())
    }

    private fun applyVolume(dy: Float, height: Int) {
        val delta = dy / height.coerceAtLeast(1)
        val next = (startVolume + delta * maxVolume).toInt().coerceIn(0, maxVolume)
        audioManager.setStreamVolume(AudioManager.STREAM_MUSIC, next, 0)
        callbacks.onVolume((next * 100f / maxVolume).toInt())
    }

    private fun currentBrightness(): Float {
        val windowBright = window?.attributes?.screenBrightness ?: -1f
        if (windowBright in 0f..1f) return windowBright
        return try {
            Settings.System.getInt(
                window?.context?.contentResolver,
                Settings.System.SCREEN_BRIGHTNESS
            ) / 255f
        } catch (_: Throwable) {
            0.5f
        }
    }

    private enum class Gesture { NONE, SEEK, BRIGHTNESS, VOLUME }

    companion object {
        private const val TOUCH_SLOP = 24f
        const val LONG_PRESS_SPEED = PlayerConfig.LONG_PRESS_SPEED
    }
}
