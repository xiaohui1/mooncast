package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.GradientDrawable
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.Window
import android.widget.FrameLayout
import android.widget.TextView
import androidx.core.widget.NestedScrollView
import kotlin.math.min

/**
 * 播放器内向内收的白底圆角悬浮卡片：居中显示、自带右上角关闭按钮、点击卡片外空白区域可关闭。
 */
fun Activity.showPlayerCard(content: View): Dialog {
    val dialog = Dialog(this)
    dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
    dialog.setCanceledOnTouchOutside(true)
    val density = resources.displayMetrics.density
    val pad = (20 * density).toInt()
    val maxW = min(
        resources.displayMetrics.widthPixels - pad * 2,
        (460 * density).toInt()
    )
    val maxH = resources.displayMetrics.heightPixels - pad * 2
    val scroll = MaxHeightNestedScrollView(this).apply {
        maxHeightPx = maxH
        isFillViewport = false
        overScrollMode = View.OVER_SCROLL_NEVER
        addView(
            content,
            ViewGroup.LayoutParams(maxW, ViewGroup.LayoutParams.WRAP_CONTENT)
        )
    }
    val closeSize = (32 * density).toInt()
    val closeMargin = (12 * density).toInt()
    val closeBtn = TextView(this).apply {
        text = "✕"
        setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
        setTextColor(Color.parseColor("#475569"))
        gravity = Gravity.CENTER
        contentDescription = "关闭"
        background = GradientDrawable().apply {
            shape = GradientDrawable.OVAL
            setColor(Color.parseColor("#140F172A"))
        }
        setOnClickListener { dialog.dismiss() }
    }
    val cardHolder = FrameLayout(this).apply {
        isClickable = true
        isFocusable = false
        addView(
            scroll,
            FrameLayout.LayoutParams(maxW, ViewGroup.LayoutParams.WRAP_CONTENT)
        )
        addView(
            closeBtn,
            FrameLayout.LayoutParams(closeSize, closeSize, Gravity.TOP or Gravity.END).apply {
                topMargin = closeMargin
                marginEnd = closeMargin
            }
        )
    }
    val wrap = FrameLayout(this).apply {
        setPadding(pad, pad, pad, pad)
        setOnClickListener { dialog.dismiss() }
        addView(
            cardHolder,
            FrameLayout.LayoutParams(maxW, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.CENTER)
        )
    }
    dialog.setContentView(wrap)
    dialog.window?.apply {
        setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
        setLayout(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
        setGravity(Gravity.CENTER)
    }
    dialog.show()
    // 仅电视端自动将焦点给第一个可聚焦条目（手机端完全不执行，零影响）
    val isTv = (resources.configuration.uiMode and Configuration.UI_MODE_TYPE_MASK) ==
        Configuration.UI_MODE_TYPE_TELEVISION
    if (isTv) {
        wrap.post { findFirstFocusable(wrap)?.requestFocus() }
        // 列表是异步布局的，第一帧里可能还没子项，稍后再补一次
        wrap.postDelayed({ findFirstFocusable(wrap)?.requestFocus() }, 150)
    }
    return dialog
}

private fun findFirstFocusable(view: View): View? {
    if (view is ViewGroup) {
        for (i in 0 until view.childCount) {
            val child = view.getChildAt(i)
            if (child.visibility != View.VISIBLE) continue
            findFirstFocusable(child)?.let { return it }
        }
        return null
    }
    return view.takeIf { it.isFocusable }
}

private class MaxHeightNestedScrollView(context: android.content.Context) : NestedScrollView(context) {
    var maxHeightPx: Int = Int.MAX_VALUE

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val capped = View.MeasureSpec.makeMeasureSpec(maxHeightPx, View.MeasureSpec.AT_MOST)
        super.onMeasure(widthMeasureSpec, capped)
    }
}
