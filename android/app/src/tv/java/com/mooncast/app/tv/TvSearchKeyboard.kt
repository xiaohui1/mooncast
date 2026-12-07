package com.mooncast.app.tv

import android.content.Context
import android.util.AttributeSet
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.content.ContextCompat
import com.mooncast.app.R

/**
 * 遥控器内置键盘：A-Z + 清空/删除/空格/搜索，不需要弹出系统输入法，
 * 专门用来敲拼音首字母（如 ljswr）或英文片名。
 */
class TvSearchKeyboard @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : LinearLayout(context, attrs, defStyleAttr) {

    var onLetter: ((String) -> Unit)? = null
    var onBackspace: (() -> Unit)? = null
    var onClear: (() -> Unit)? = null
    var onSubmit: (() -> Unit)? = null

    /** 每行按键，最后一行是功能键 */
    private val rows = mutableListOf<LinearLayout>()

    /** 第一个字母键的 id，用于把「搜索」按钮的下焦点接进键盘 */
    var firstKeyId: Int = View.NO_ID
        private set

    init {
        orientation = VERTICAL
        val letterRows = listOf("ABCDEFG", "HIJKLMN", "OPQRSTU", "VWXYZ")
        letterRows.forEachIndexed { rowIndex, letters ->
            val row = newRow()
            letters.forEach { ch ->
                val key = newKey(ch.toString(), rowIndex, onClick = { onLetter?.invoke(ch.toString()) })
                if (rowIndex == 0 && firstKeyId == View.NO_ID) firstKeyId = key.id
                row.addView(key)
            }
            // 字母不足 7 个时右侧补空位，保证列宽对齐
            repeat(7 - letters.length) { row.addView(newSpacer()) }
            addView(row, rowParams(if (rowIndex == 0) 0 else dp(8), if (rowIndex == letterRows.lastIndex) dp(8) else 0))
            rows.add(row)
        }

        val actionRow = newRow()
        actionRow.addView(newKey("清空", 4, wide = 2f) { onClear?.invoke() })
        actionRow.addView(newKey("删除", 4, wide = 2f) { onBackspace?.invoke() })
        actionRow.addView(newKey("空格", 4, wide = 1.6f) { onLetter?.invoke(" ") })
        actionRow.addView(newKey("搜索", 4, wide = 2.4f, accent = true) { onSubmit?.invoke() })
        actionRow.addView(newSpacer(0.4f))
        addView(actionRow, rowParams(0, 0))
        rows.add(actionRow)
    }

    fun focusFirstKey() {
        rows.firstOrNull()?.getChildAt(0)?.requestFocus()
    }

    /** 当前焦点在第几行（0 开始），不在键盘里返回 -1 */
    fun rowIndexOf(view: View?): Int {
        var cur: View? = view
        while (cur != null) {
            if (cur.parent === this) return rows.indexOf(cur)
            cur = cur.parent as? View
        }
        return -1
    }

    fun lastRowIndex(): Int = rows.lastIndex

    private fun newRow(): LinearLayout = LinearLayout(context).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER
    }

    private fun rowParams(top: Int, bottom: Int): LayoutParams =
        LayoutParams(LayoutParams.MATCH_PARENT, dp(44)).apply {
            topMargin = top
            this.bottomMargin = bottom
        }

    private fun newKey(
        label: String,
        rowIndex: Int,
        wide: Float = 1f,
        accent: Boolean = false,
        onClick: () -> Unit
    ): TextView = TextView(context).apply {
        id = View.generateViewId()
        text = label
        gravity = Gravity.CENTER
        setTextSize(TypedValue.COMPLEX_UNIT_SP, if (label.length > 1) 15f else 19f)
        setTextColor(
            ContextCompat.getColorStateList(
                context,
                if (accent) R.color.tv_key_text_accent else R.color.tv_chip_text
            )
        )
        background = ContextCompat.getDrawable(
            context,
            if (accent) R.drawable.bg_tv_accent_key else R.drawable.bg_tv_key
        )
        isFocusable = true
        isFocusableInTouchMode = true
        isClickable = true
        tag = rowIndex
        layoutParams = LayoutParams(0, LayoutParams.MATCH_PARENT, wide).apply {
            marginStart = dp(4)
            marginEnd = dp(4)
        }
        setOnClickListener { onClick() }
    }

    private fun newSpacer(weight: Float = 1f): View = View(context).apply {
        layoutParams = LayoutParams(0, LayoutParams.MATCH_PARENT, weight).apply {
            marginStart = dp(4)
            marginEnd = dp(4)
        }
    }

    private fun dp(value: Int): Int = (value * resources.displayMetrics.density).toInt()
}