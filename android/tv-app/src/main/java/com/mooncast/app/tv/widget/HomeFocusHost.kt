package com.mooncast.app.tv.widget

import android.content.Context
import android.util.AttributeSet
import android.view.KeyEvent
import android.widget.FrameLayout

/**
 * 首页根容器：在按键下发到具体控件之前先截住上下键，交给 Fragment 按
 * 「分区索引 + 列」显式移动焦点并滚动。
 *
 * 为什么不交给默认的焦点搜索：整页是 NestedScrollView + 一堆横滑行，
 * 默认搜索只保证「目标可见」，会把行标题顶到视口外；而且目标行还没创建出来时
 * 直接找不到焦点，表现就是按↓没反应。
 */
class HomeFocusHost @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : FrameLayout(context, attrs, defStyleAttr) {

    /** 返回 true 表示这次上下键已经处理掉。 */
    var onVerticalKey: ((down: Boolean) -> Boolean)? = null

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.action == KeyEvent.ACTION_DOWN) {
            val down = when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_DOWN -> true
                KeyEvent.KEYCODE_DPAD_UP -> false
                else -> null
            }
            if (down != null) {
                val handled = onVerticalKey?.invoke(down) ?: false
                if (handled) return true
            }
        }
        return super.dispatchKeyEvent(event)
    }
}
