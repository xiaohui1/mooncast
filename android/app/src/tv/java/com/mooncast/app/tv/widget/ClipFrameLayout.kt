package com.mooncast.app.tv.widget

import android.content.Context
import android.graphics.Canvas
import android.util.AttributeSet
import android.widget.FrameLayout

/**
 * 只做一件事：把子 View 的绘制严格裁在自己的边界内。
 *
 * 为什么不用 `clipChildren / clipToPadding`：
 * - Leanback 的 GridLayoutManager 会用 `getClipToPadding()` 参与排版计算，
 *   网格一旦打开 clipToPadding，就会被判定成「内容没超出视口」，按↓根本滚不动；
 * - 只开 clipChildren 在 Android 上并不真正裁剪，滚动时卡片会画到网格外面，
 *   直接盖住上面的标题/筛选行（搜索结果页就是这么坏的）。
 *
 * 这里在 dispatchDraw 里自己 clipRect：Canvas 裁剪只影响绘制，不参与任何测量/滚动计算，
 * 所以既能挡住溢出内容，又不影响 Leanback 的滚动。
 */
class ClipFrameLayout @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : FrameLayout(context, attrs, defStyleAttr) {

    init {
        clipChildren = false
        clipToPadding = false
    }

    override fun dispatchDraw(canvas: Canvas) {
        val save = canvas.save()
        canvas.clipRect(0f, 0f, width.toFloat(), height.toFloat())
        super.dispatchDraw(canvas)
        canvas.restoreToCount(save)
    }
}
