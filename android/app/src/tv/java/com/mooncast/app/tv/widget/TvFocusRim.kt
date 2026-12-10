package com.mooncast.app.tv.widget

import android.graphics.Canvas
import android.graphics.ColorFilter
import android.graphics.Paint
import android.graphics.PixelFormat
import android.graphics.RectF
import android.graphics.drawable.Drawable
import kotlin.math.min

/**
 * 焦点描边：随弹簧进度从「几乎看不见的细线」渐显成 2dp 白玉白框，下面压一层黑色对比描边，
 * 亮画面（剧照）和暗画面上都能看清。绘制在控件内侧，父级裁剪也不会被切掉。
 */
class TvFocusRim : Drawable() {

    var progress: Float = 0f
        set(value) {
            val clamped = value.coerceIn(0f, 1f)
            if (kotlin.math.abs(clamped - field) < 0.002f) return
            field = clamped
            invalidateSelf()
        }

    var strokeWidth: Float = 0f
        set(value) {
            if (field == value) return
            field = value
            invalidateSelf()
        }

    var radius: Float = 0f
        set(value) {
            if (field == value) return
            field = value
            invalidateSelf()
        }

    private val rimPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        color = FOCUS_COLOR
    }
    private val contrastPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        color = 0xFF000000.toInt()
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        val bounds = bounds
        if (bounds.width() <= 0 || bounds.height() <= 0) return
        val stroke = if (strokeWidth > 0f) strokeWidth else 2f
        val inset = stroke / 2f
        rect.set(
            bounds.left + inset,
            bounds.top + inset,
            bounds.right - inset,
            bounds.bottom - inset
        )
        if (rect.width() <= 0f || rect.height() <= 0f) return
        val maxRadius = min(rect.width(), rect.height()) / 2f
        val r = radius.coerceIn(0f, maxRadius)

        // 未获焦时留一条极淡的轮廓，让卡片在深色底上有边界感
        if (progress < 0.995f) {
            rimPaint.strokeWidth = stroke
            rimPaint.alpha = (IDLE_ALPHA * (1f - progress * 0.7f)).toInt()
            canvas.drawRoundRect(rect, r, r, rimPaint)
        }
        if (progress > 0.005f) {
            val p = progress
            contrastPaint.strokeWidth = stroke * 2f
            contrastPaint.alpha = (182f * p).toInt()
            canvas.drawRoundRect(rect, r, r, contrastPaint)
            rimPaint.strokeWidth = stroke
            rimPaint.alpha = (246f * p).toInt()
            canvas.drawRoundRect(rect, r, r, rimPaint)
        }
    }

    override fun setAlpha(alpha: Int) = Unit

    override fun setColorFilter(colorFilter: ColorFilter?) = Unit

    @Deprecated("Deprecated in Java")
    override fun getOpacity(): Int = PixelFormat.TRANSLUCENT

    private companion object {
        /** 白玉白，和 MarcoMovie 的 TV_FOCUS_STROKE_ARGB 一致 */
        const val FOCUS_COLOR = 0xFFF5F5F7.toInt()
        const val IDLE_ALPHA = 0x12
    }
}
