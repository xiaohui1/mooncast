package com.mooncast.app.tv.widget

import android.content.Context
import android.graphics.Rect
import android.util.AttributeSet
import android.widget.FrameLayout
import com.mooncast.app.R

/**
 * 遥控器获焦卡片：1.08 倍缩放 + 半透明蓝提亮底 + 粗白/蓝高亮边框。
 * 海报、按钮、选集、搜片结果都包一层这个，保证焦点足够远就能看清。
 */
class TvFocusCard @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : FrameLayout(context, attrs, defStyleAttr) {

    init {
        isFocusable = true
        isFocusableInTouchMode = true
        clipToPadding = false
        clipChildren = false
        descendantFocusability = FOCUS_BLOCK_DESCENDANTS
    }

    /** 整行宽卡片（如搜片结果）不能横向放大，否则左右会被屏幕裁掉。 */
    var focusScaleX: Float = FOCUS_SCALE
    var focusScaleY: Float = FOCUS_SCALE

    override fun onFocusChanged(gainFocus: Boolean, direction: Int, previouslyFocusedRect: Rect?) {
        super.onFocusChanged(gainFocus, direction, previouslyFocusedRect)
        val sx = if (gainFocus) focusScaleX else 1f
        val sy = if (gainFocus) focusScaleY else 1f
        animate()
            .scaleX(sx)
            .scaleY(sy)
            .setDuration(FOCUS_DURATION_MS)
            .start()
        foreground = if (gainFocus) context.getDrawable(R.drawable.bg_tv_focus_glow) else null
        elevation = if (gainFocus) 20f else 0f
        isSelected = gainFocus
    }

    companion object {
        const val FOCUS_SCALE = 1.08f
        const val FOCUS_DURATION_MS = 120L
    }
}
