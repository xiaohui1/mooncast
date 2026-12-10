package com.mooncast.app.tv.widget

import android.view.Choreographer

/**
 * 全应用共用一个帧时钟（Choreographer），所有弹簧动效在这里统一步进。
 * 用 Choreographer 而不是 ValueAnimator：弹簧需要真实 dt 才能保证快慢帧下手感一致。
 */
internal object TvMotionLoop {
    fun interface Step {
        /** 返回 true 表示还要继续下一帧。 */
        fun advance(seconds: Float): Boolean
    }

    private val active = ArrayList<Step>()
    private var scheduled = false
    private var lastFrameNanos = 0L

    private val frameCallback = Choreographer.FrameCallback { timeNanos -> tick(timeNanos) }

    fun add(step: Step) {
        if (!active.contains(step)) active.add(step)
        if (!scheduled) {
            scheduled = true
            lastFrameNanos = 0L
            Choreographer.getInstance().postFrameCallback(frameCallback)
        }
    }

    fun remove(step: Step) {
        active.remove(step)
    }

    private fun tick(timeNanos: Long) {
        val seconds = if (lastFrameNanos == 0L) {
            1f / 60f
        } else {
            ((timeNanos - lastFrameNanos) / 1_000_000_000.0).toFloat().coerceIn(0f, 0.05f)
        }
        lastFrameNanos = timeNanos
        // 复制一份再遍历：Step 内部可能在回调里增删其它 Step
        val snapshot = ArrayList(active)
        for (step in snapshot) {
            if (active.contains(step) && !step.advance(seconds)) active.remove(step)
        }
        if (active.isEmpty()) {
            scheduled = false
            lastFrameNanos = 0L
        } else {
            Choreographer.getInstance().postFrameCallback(frameCallback)
        }
    }
}
