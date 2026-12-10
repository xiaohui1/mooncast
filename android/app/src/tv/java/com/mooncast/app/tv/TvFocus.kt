package com.mooncast.app.tv

import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import androidx.leanback.widget.HorizontalGridView
import androidx.leanback.widget.VerticalGridView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.tv.widget.TvFocusCard

/**
 * 遥控器焦点辅助：方向键在行/网格边缘循环，返回键交给 Activity 弹层级。
 */
object TvFocus {

    /** 让一组顶栏 Tab 左右循环，获焦时 1.06 倍缩放。 */
    fun bindCyclicTabs(tabs: List<View>, onSelect: (Int) -> Unit) {
        tabs.forEachIndexed { index, tab ->
            tab.isFocusable = true
            tab.isFocusableInTouchMode = true
            tab.setOnFocusChangeListener { v, hasFocus ->
                val scale = if (hasFocus) TAB_FOCUS_SCALE else 1f
                v.animate().scaleX(scale).scaleY(scale)
                    .setDuration(TvFocusCard.FOCUS_DURATION_MS).start()
            }
            tab.setOnClickListener { onSelect(index) }
            tab.setOnKeyListener { _, keyCode, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (keyCode) {
                    KeyEvent.KEYCODE_DPAD_LEFT -> {
                        val next = if (index == 0) tabs.lastIndex else index - 1
                        tabs[next].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        val next = if (index == tabs.lastIndex) 0 else index + 1
                        tabs[next].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                        onSelect(index)
                        true
                    }
                    else -> false
                }
            }
        }
    }

    fun bindCyclicButtons(buttons: List<View>) {
        if (buttons.size < 2) return
        buttons.forEachIndexed { index, btn ->
            btn.setOnKeyListener { _, keyCode, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (keyCode) {
                    KeyEvent.KEYCODE_DPAD_LEFT -> {
                        val next = if (index == 0) buttons.lastIndex else index - 1
                        buttons[next].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        val next = if (index == buttons.lastIndex) 0 else index + 1
                        buttons[next].requestFocus()
                        true
                    }
                    else -> false
                }
            }
        }
    }

    /** 横向海报行：在首尾按左右键循环。 */
    fun enableCyclicHorizontal(grid: HorizontalGridView) {
        grid.setOnKeyListener { _, keyCode, event ->
            handleLinearWrap(grid, keyCode, event, horizontal = true)
        }
    }

    /** 海报墙：同一行左右循环；上方向键交给顶栏，不在网格里兜底。 */
    fun enableCyclicGrid(grid: VerticalGridView, columns: Int) {
        grid.setOnKeyListener { _, keyCode, event ->
            if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
            val count = grid.adapter?.itemCount ?: 0
            if (count <= 0 || columns <= 0) return@setOnKeyListener false
            val pos = focusedPosition(grid)
            if (pos == RecyclerView.NO_POSITION) return@setOnKeyListener false
            val col = pos % columns
            val rows = (count + columns - 1) / columns
            val row = pos / columns
            when (keyCode) {
                KeyEvent.KEYCODE_DPAD_LEFT -> {
                    if (col == 0) {
                        val target = (pos + columns - 1).coerceAtMost(count - 1)
                        focusItem(grid, target)
                        true
                    } else false
                }
                KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    val lastCol = if (row == rows - 1) ((count - 1) % columns) else columns - 1
                    if (col >= lastCol) {
                        focusItem(grid, row * columns)
                        true
                    } else false
                }
                else -> false
            }
        }
    }

    private fun handleLinearWrap(
        grid: RecyclerView,
        keyCode: Int,
        event: KeyEvent,
        horizontal: Boolean
    ): Boolean {
        if (event.action != KeyEvent.ACTION_DOWN) return false
        val count = grid.adapter?.itemCount ?: 0
        if (count <= 1) return false
        val pos = focusedPosition(grid)
        if (pos == RecyclerView.NO_POSITION) return false
        val left = if (horizontal) KeyEvent.KEYCODE_DPAD_LEFT else KeyEvent.KEYCODE_DPAD_UP
        val right = if (horizontal) KeyEvent.KEYCODE_DPAD_RIGHT else KeyEvent.KEYCODE_DPAD_DOWN
        return when (keyCode) {
            left -> if (pos == 0) {
                focusItem(grid, count - 1)
                true
            } else false
            right -> if (pos == count - 1) {
                focusItem(grid, 0)
                true
            } else false
            else -> false
        }
    }

    private fun focusedPosition(grid: RecyclerView): Int {
        val child = grid.focusedChild ?: return RecyclerView.NO_POSITION
        return grid.getChildAdapterPosition(child)
    }

    private fun focusItem(grid: RecyclerView, position: Int) {
        grid.scrollToPosition(position)
        grid.post {
            grid.findViewHolderForAdapterPosition(position)?.itemView?.requestFocus()
        }
    }

    fun setupLeanbackRow(
        grid: HorizontalGridView,
        rowHeightPx: Int,
        spacingPx: Int = 0,
        nextDown: RecyclerView? = null,
        nextUp: RecyclerView? = null
    ) {
        grid.setHasFixedSize(true)
        grid.windowAlignment = HorizontalGridView.WINDOW_ALIGN_LOW_EDGE
        grid.windowAlignmentOffsetPercent = 0f
        grid.itemAlignmentOffsetPercent = 0f
        grid.setRowHeight(if (rowHeightPx > 0) rowHeightPx else ViewGroup.LayoutParams.WRAP_CONTENT)
        if (spacingPx > 0) grid.horizontalSpacing = spacingPx
        grid.clipChildren = false
        grid.clipToPadding = false
        if (nextDown == null && nextUp == null) {
            enableCyclicHorizontal(grid)
        } else {
            // 横向循环 + 上下跨行：同一个按键监听里处理，避免监听器互相覆盖
            grid.setOnKeyListener { _, keyCode, event ->
                if (event.action == KeyEvent.ACTION_DOWN) {
                    when (keyCode) {
                        KeyEvent.KEYCODE_DPAD_DOWN -> if (focusFirst(nextDown)) return@setOnKeyListener true
                        KeyEvent.KEYCODE_DPAD_UP -> if (focusFirst(nextUp)) return@setOnKeyListener true
                    }
                }
                handleLinearWrap(grid, keyCode, event, horizontal = true)
            }
        }
    }

    /** 把焦点交给另一行的第一张卡，行内没有内容时返回 false 交回系统默认寻找。 */
    private fun focusFirst(grid: RecyclerView?): Boolean {
        if (grid == null || grid.adapter?.itemCount?.let { it > 0 } != true) return false
        grid.post {
            // 网格本身可聚焦：requestFocus 会自动落到第一个可见卡片上，
            // 比拿 adapter position 更可靠（首屏 itemView 还没创建时 position 取不到）。
            if (!grid.requestFocus()) {
                grid.scrollToPosition(0)
                grid.post { grid.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
            }
        }
        return true
    }

    fun setupLeanbackGrid(grid: VerticalGridView, columns: Int, clipOverflow: Boolean = false) {        grid.setNumColumns(columns.coerceAtLeast(1))
        grid.setHasFixedSize(true)
        // 这里不要动 windowAlignment：VerticalGridView 的 HIGH/LOW EDGE 是给行对齐用的，
        // 设成 HIGH_EDGE 后向下滚动会贴住底边，跨到还没创建出来的下一行时直接滚不动。
        //
        // 溢出裁剪交给外面的 ClipFrameLayout（见该类注释）：
        // clipToPadding 会被 Leanback 的 GridLayoutManager 当成排版条件，一开就滚不动；
        // 只开 clipChildren 又不真裁，卡片会画到网格外面盖住标题。
        grid.clipChildren = false
        grid.clipToPadding = false
        enableCyclicGrid(grid, columns)
    }

    /**
     * 按网格可用宽度自动算列数：卡片宽度固定时列数必须跟着屏幕宽度走，
     * 否则超宽的卡片会溢到相邻格子、盖住下一张卡的标题。
     */
    fun setupLeanbackGridFit(
        grid: VerticalGridView,
        itemWidthPx: Int,
        spacingPx: Int,
        maxColumns: Int,
        clipOverflow: Boolean = false
    ) {
        grid.setHasFixedSize(true)
        // 不要设 windowAlignment：VerticalGridView 的 EDGE 对齐会让 scrollToPosition 贴边，
        // 结果是焦点行被挪到视口外、看起来「按↓没反应」。
        // 溢出裁剪由外层 ClipFrameLayout 负责，网格自身两个 clip 开关都必须保持关闭：
        // clipToPadding 会被 Leanback 拿来判「内容是否超出视口」，一开就滚不动。
        grid.clipChildren = false
        grid.clipToPadding = false
        grid.horizontalSpacing = spacingPx
        grid.verticalSpacing = spacingPx
        // 注意：绝对不能在 layout 回调里直接改列数——那时 RecyclerView 正在排版，
        // 改了会对不齐（第一行只排一半、剩下的卡片错位落到下一行）。
        // 统一 post 到下一帧再算。
        grid.addOnLayoutChangeListener { _, l, _, r, _, ol, _, or, _ ->
            if (r - l != or - ol) {
                grid.post { applyFitColumns(grid, itemWidthPx, spacingPx, maxColumns) }
            }
        }
        grid.post { applyFitColumns(grid, itemWidthPx, spacingPx, maxColumns) }
    }

    private fun applyFitColumns(
        grid: VerticalGridView,
        itemWidthPx: Int,
        spacingPx: Int,
        maxColumns: Int
    ) {
        val available = grid.width - grid.paddingStart - grid.paddingEnd
        val cols = if (available <= itemWidthPx) {
            2
        } else {
            // 列宽 = 可用宽度 / 列数，卡片宽度固定，多出来的宽度全变成卡片之间的空隙。
            // 因此按"最接近目标间距"取整列数（而不是一路向下取整），否则间隙会宽得离谱。
            val byTarget = Math.round(available.toFloat() / (itemWidthPx + spacingPx))
            val byFit = available / itemWidthPx // 不重叠的列数上限
            byTarget.coerceAtMost(byFit).coerceIn(2, maxColumns.coerceAtLeast(2))
        }
        if (appliedColumns[grid] != cols) {
            appliedColumns[grid] = cols
            grid.setNumColumns(cols)
            enableCyclicGrid(grid, cols)
            // 列数变化后强制重新排版，确保已存在的子项按新列数重排
            grid.requestLayout()
        }
    }

    /** 记录每个网格当前实际列数（BaseGridView 的 getNumColumns 不可见）。 */
    private val appliedColumns = java.util.WeakHashMap<View, Int>()

    /** 已经算出来的实际列数（setupLeanbackGridFit 里算的）。 */
    fun columnCount(grid: RecyclerView, fallback: Int = 1): Int = appliedColumns[grid] ?: fallback

    /**
     * 网格按行移动焦点：按 adapter position 加减一整行，并让 RecyclerView 滚到目标位置。
     *
     * 为什么不用 Leanback 默认的上下键：焦点是通过代码 requestFocus() 设置时，
     * BaseGridView 内部记录的 mFocusedChild 会失步，表现就是按↓只走一行、之后既不移动也不滚动。
     * 返回 false 表示已在首行/末行，交给上层逻辑（回筛选行 / 回键盘 / 回导航栏）。
     */
    fun stepRow(grid: VerticalGridView, columns: Int, deltaRows: Int): Boolean {
        if (columns <= 0) return false
        val child = grid.focusedChild ?: return false
        val pos = grid.getChildAdapterPosition(child)
        if (pos < 0) return false
        val count = grid.adapter?.itemCount ?: 0
        val target = pos + deltaRows * columns
        if (target < 0 || target >= count) return false
        grid.scrollToPosition(target)
        focusAt(grid, target)
        return true
    }

    /** 滚动后目标行的 ViewHolder 可能下一帧才创建好，取不到就补几帧。 */
    private fun focusAt(grid: RecyclerView, position: Int, attempt: Int = 0) {
        grid.post {
            val holder = grid.findViewHolderForAdapterPosition(position)
            if (holder != null) {
                holder.itemView.requestFocus()
            } else if (attempt < 4) {
                focusAt(grid, position, attempt + 1)
            }
        }
    }

    /** 顶栏 Tab 只做轻微放大，避免焦点框超出 Dock 胶囊。 */
    private const val TAB_FOCUS_SCALE = 1.04f
}
