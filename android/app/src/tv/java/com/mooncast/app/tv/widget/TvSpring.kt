package com.mooncast.app.tv.widget

import kotlin.math.abs
import kotlin.math.exp

/**
 * 临界阻尼弹簧：换目标时保留当前位置和速度，所以连续按方向键时缩放不会一段段跳，而是顺着速度滑过去。
 * 公式与 MarcoMovie 的 MotionSpring 完全一致（frequency 越大越跟手，tolerance 决定何时收尾）。
 */
internal class TvSpring(
    initial: Float,
    private val frequency: Float,
    private val tolerance: Float
) {
    var value: Float = initial
        private set
    var velocity: Float = 0f
        private set
    var target: Float = initial
        private set

    fun target(next: Float) {
        target = next
    }

    fun snap(next: Float) {
        value = next
        target = next
        velocity = 0f
    }

    val moving: Boolean
        get() = abs(value - target) > tolerance || abs(velocity) > tolerance * frequency

    /** 推进 [seconds] 秒；返回是否还需要下一帧。 */
    fun step(seconds: Float): Boolean {
        if (seconds <= 0f) return moving
        val offset = (value - target).toDouble()
        val coupling = velocity + frequency * offset
        val decay = exp((-frequency * seconds).toDouble())
        value = (target + (offset + coupling * seconds) * decay).toFloat()
        velocity = ((velocity - frequency * coupling * seconds) * decay).toFloat()
        if (!moving) {
            snap(target)
            return false
        }
        return true
    }
}
