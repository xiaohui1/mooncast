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
 * 遥控器内置键盘（对齐设计稿）：6 列字母键 + 底部功能键。
 *
 * 键高、字号、间距都按控件宽度换算，保证任何分辨率下都是同一套比例；
 * 键盘模式（拼音 / 字母 / 123）会重建键位，重建后 [firstKeyId] 会变，
 * 调用方需要在 [setMode] 之后重新串一次焦点。
 */
class TvSearchKeyboard @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : LinearLayout(context, attrs, defStyleAttr) {

    enum class Mode { KEYBOARD, PINYIN, LETTER, NUMBER }

    var onLetter: ((String) -> Unit)? = null
    var onBackspace: (() -> Unit)? = null
    var onClear: (() -> Unit)? = null
    var onSubmit: (() -> Unit)? = null

    var mode: Mode = Mode.PINYIN
        private set

    private val rows = mutableListOf<LinearLayout>()

    /** 第一个字母键的 id，用于把输入框/分段的「下」接进键盘 */
    var firstKeyId: Int = View.NO_ID
        private set

    /** 供外层按卡片宽度换算字号用 */
    var keyUnitPx: Float = 0f
        private set

    private var lastRowHeight = -1f
    private var lastGap = -1f

    init {
        orientation = VERTICAL
        rebuild()
    }

    fun setMode(next: Mode) {
        if (mode == next) return
        mode = next
        rebuild()
    }

    fun focusFirstKey() {
        rows.firstOrNull()?.let { row ->
            for (i in 0 until row.childCount) {
                val child = row.getChildAt(i)
                if (child.isFocusable) {
                    child.requestFocus()
                    return
                }
            }
        }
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

    /** 每行按键：字母模式 6 列，最后一行 3 个字母 + 3 个空位 */
    private fun rebuild() {
        removeAllViews()
        rows.clear()
        firstKeyId = View.NO_ID
        // 重建后行高要重新套用（宽度没变时也逃不掉这一步，否则新行会停在 1px）
        lastRowHeight = -1f
        lastGap = -1f

        val letterRows = when (mode) {
            Mode.KEYBOARD -> listOf("QWERTY", "UIOPAS", "DFGHJK", "LZXCVB", "NM")
            Mode.PINYIN, Mode.LETTER -> listOf("ABCDEF", "GHIJKL", "MNOPQR", "STUVWX", "YZ")
            Mode.NUMBER -> listOf("123456", "7890《》", "-:·/()")
        }
        letterRows.forEach { letters ->
            val row = newRow()
            letters.forEach { ch ->
                val key = newKey(ch.toString(), letter = true) { onLetter?.invoke(ch.toString()) }
                if (firstKeyId == View.NO_ID) firstKeyId = key.id
                row.addView(key)
            }
            // 补空位，保证列宽一致
            repeat(6 - letters.length) { row.addView(newSpacer()) }
            addView(row)
            rows.add(row)
        }

        val actionRow = newRow()
        actionRow.addView(newKey(actionLabel(R.string.tv_search_key_space), wide = 1.45f, action = true) {
            onLetter?.invoke(" ")
        })
        actionRow.addView(newKey(actionLabel(R.string.tv_search_key_backspace), wide = 1.5f, action = true) {
            onBackspace?.invoke()
        })
        actionRow.addView(newKey(actionLabel(R.string.tv_search_key_clear), wide = 1.45f, action = true) {
            onClear?.invoke()
        })
        actionRow.addView(newKey(actionLabel(R.string.tv_search_key_submit), wide = 1.62f, accent = true) {
            onSubmit?.invoke()
        })
        addView(actionRow)
        rows.add(actionRow)

        requestLayout()
    }

    private fun actionLabel(id: Int): String = context.getString(id)

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val width = MeasureSpec.getSize(widthMeasureSpec).toFloat()
        if (width > 0f && rows.isNotEmpty()) {
            // 6 列 + 5 道 2.66% 的缝；键高 = 键宽 × 0.84（设计稿 100×82）
            val gap = width * 0.0266f
            val keyWidth = (width - gap * 5f) / 6f
            val rowHeight = (keyWidth * 0.84f).coerceAtLeast(1f)
            keyUnitPx = keyWidth
            if (Math.abs(rowHeight - lastRowHeight) > 0.5f || Math.abs(gap - lastGap) > 0.5f) {
                lastRowHeight = rowHeight
                lastGap = gap
                rows.forEachIndexed { index, row ->
                    val lp = row.layoutParams as? LayoutParams ?: return@forEachIndexed
                    lp.height = rowHeight.toInt()
                    lp.topMargin = if (index == 0) 0 else gap.toInt()
                    row.layoutParams = lp
                    val half = (gap / 2f).toInt()
                    for (i in 0 until row.childCount) {
                        val child = row.getChildAt(i)
                        val cp = child.layoutParams as? LayoutParams ?: continue
                        if (cp.marginStart != half) {
                            cp.marginStart = half
                            cp.marginEnd = half
                            child.layoutParams = cp
                        }
                    }
                }
                applyKeyTextSize(keyWidth)
            }
        }
        super.onMeasure(widthMeasureSpec, heightMeasureSpec)
    }

    private fun applyKeyTextSize(keyWidth: Float) {
        rows.forEachIndexed { index, row ->
            val isAction = index == rows.lastIndex
            for (i in 0 until row.childCount) {
                val child = row.getChildAt(i) as? TextView ?: continue
                val ratio = if (isAction) 0.26f else 0.36f
                child.setTextSize(TypedValue.COMPLEX_UNIT_PX, keyWidth * ratio)
            }
        }
    }

    private fun newRow(): LinearLayout = LinearLayout(context).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER
        layoutParams = LayoutParams(LayoutParams.MATCH_PARENT, 1)
    }

    private fun newKey(
        label: String,
        letter: Boolean = false,
        wide: Float = 1f,
        accent: Boolean = false,
        action: Boolean = false,
        onClick: () -> Unit
    ): TextView = TextView(context).apply {
        id = View.generateViewId()
        text = label
        gravity = Gravity.CENTER
        includeFontPadding = false
        setTextColor(
            ContextCompat.getColorStateList(
                context,
                if (accent) R.color.tv_search_key_label_accent else R.color.tv_search_key_label
            )
        )
        background = ContextCompat.getDrawable(
            context,
            when {
                accent -> R.drawable.bg_tv_search_key_accent
                action || label.length > 1 -> R.drawable.bg_tv_search_key_action
                else -> R.drawable.bg_tv_search_key
            }
        )
        isFocusable = true
        isFocusableInTouchMode = false
        isClickable = true
        maxLines = 1
        tag = if (letter) "letter" else "action"
        layoutParams = LayoutParams(0, LayoutParams.MATCH_PARENT, wide).apply {
            marginStart = (lastGap.takeIf { it > 0 } ?: 0f).toInt()
            marginEnd = marginStart
        }
        setOnClickListener { onClick() }
    }

    private fun newSpacer(): View = View(context).apply {
        isFocusable = false
        layoutParams = LayoutParams(0, LayoutParams.MATCH_PARENT, 1f).apply {
            marginStart = (lastGap.takeIf { it > 0 } ?: 0f).toInt()
            marginEnd = marginStart
        }
    }
}
