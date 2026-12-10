package com.mooncast.app.tv.widget

import android.graphics.Color

/** 焦点联动用的小工具：颜色插值。 */
object TvColor {
    fun lerp(start: Int, end: Int, fraction: Float): Int {
        if (start == end) return start
        val f = fraction.coerceIn(0f, 1f)
        if (f <= 0f) return start
        if (f >= 1f) return end
        return Color.argb(
            (Color.alpha(start) + (Color.alpha(end) - Color.alpha(start)) * f).toInt(),
            (Color.red(start) + (Color.red(end) - Color.red(start)) * f).toInt(),
            (Color.green(start) + (Color.green(end) - Color.green(start)) * f).toInt(),
            (Color.blue(start) + (Color.blue(end) - Color.blue(start)) * f).toInt()
        )
    }
}
