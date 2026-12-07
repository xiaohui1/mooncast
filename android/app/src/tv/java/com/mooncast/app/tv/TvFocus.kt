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
        grid.scrollToPosition(0)
        grid.post { grid.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
        return true
    }

    fun setupLeanbackGrid(grid: VerticalGridView, columns: Int) {
        grid.setNumColumns(columns.coerceAtLeast(1))
        grid.setHasFixedSize(true)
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
        maxColumns: Int
    ) {
        grid.setHasFixedSize(true)
        grid.clipChildren = false
        grid.clipToPadding = false
        grid.horizontalSpacing = spacingPx
        grid.verticalSpacing = spacingPx
        grid.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
            applyFitColumns(grid, itemWidthPx, spacingPx, maxColumns)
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
            ((available + spacingPx) / (itemWidthPx + spacingPx))
                .coerceIn(2, maxColumns.coerceAtLeast(2))
        }
        if (appliedColumns[grid] != cols) {
            appliedColumns[grid] = cols
            grid.setNumColumns(cols)
            enableCyclicGrid(grid, cols)
        }
    }

    /** 记录每个网格当前实际列数（BaseGridView 的 getNumColumns 不可见）。 */
    private val appliedColumns = java.util.WeakHashMap<View, Int>()

    /** 顶栏 Tab 只做轻微放大，避免焦点框超出 Dock 胶囊。 */
    private const val TAB_FOCUS_SCALE = 1.04f
}
