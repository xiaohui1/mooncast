package com.mooncast.app.tv.widget

import android.content.Context
import android.graphics.Canvas
import android.graphics.Rect
import android.util.AttributeSet
import android.view.KeyEvent
import android.view.MotionEvent
import android.widget.FrameLayout

/**
 * 遥控器焦点卡：临界阻尼弹簧缩放 + 按下回弹 + 白玉描边渐显。
 *
 * 和 MarcoMovie 的 FocusMotion 用同一套参数：
 * - 焦点弹簧 frequency 17.5（跟手、不飘），按下弹簧 36（更紧，松手立刻回弹）
 * - 按下时整体缩到 0.97、透明度 0.9
 * - 描边 2dp #F5F5F7，随弹簧进度渐显，不会「啪」地跳出来
 * - 换焦点时保留速度，连按方向键缩放顺着速度滑过去，不会一段段跳
 */
class TvFocusCard @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0
) : FrameLayout(context, attrs, defStyleAttr) {

    private val rim = TvFocusRim().apply {
        strokeWidth = 2f * resources.displayMetrics.density
        radius = DEFAULT_RIM_RADIUS_DP * resources.displayMetrics.density
    }

    init {
        isFocusable = true
        // 触摸模式下不抢焦点：触屏单击直接触发 onClick（否则第一次点只聚焦、要点两下）。
        isFocusableInTouchMode = false
        clipToPadding = false
        clipChildren = false
        descendantFocusability = FOCUS_BLOCK_DESCENDANTS
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.M) {
            foreground = rim
        } else {
            // API 21/22 没有 View.setForeground，改为在 draw() 里手动叠加焦点描边
            rim.callback = this
        }
    }

    override fun draw(canvas: Canvas) {
        super.draw(canvas)
        if (android.os.Build.VERSION.SDK_INT < android.os.Build.VERSION_CODES.M) {
            rim.setBounds(0, 0, width, height)
            rim.draw(canvas)
        }
    }

    /** 整行宽卡片（如搜片结果）不能横向放大，否则左右会被屏幕裁掉。 */
    var focusScaleX: Float = FOCUS_SCALE
        set(value) {
            field = value
            if (isFocused) applyFrame(emphasis.value)
        }

    var focusScaleY: Float = FOCUS_SCALE
        set(value) {
            field = value
            if (isFocused) applyFrame(emphasis.value)
        }

    /**
     * 是否绘制白色焦点描边。
     * Hero 通栏大图开启会显得很笨重（整条屏幕被框住），改为只做轻微放大。
     */
    var showFocusFrame: Boolean = true
        set(value) {
            field = value
            if (!value) rim.progress = 0f
        }

    /** 描边圆角（dp），需要和卡片背景圆角对齐。 */
    var rimRadiusDp: Float = DEFAULT_RIM_RADIUS_DP
        set(value) {
            field = value
            rim.radius = value * resources.displayMetrics.density
        }

    /**
     * 内容内缩量（dp）。设置后卡片外框不再放大，改成「内容缩进这么多、聚焦时放大回满」，
     * 这样放大不会超出网格的裁剪边界，白色描边四条边都完整（海报墙用）。
     */
    var contentInsetDp: Float = 0f
        set(value) {
            field = value
            val px = (value * resources.displayMetrics.density).toInt()
            setPadding(px, px, px, px)
        }

    /** 焦点进度回调（0..1）：标题变色、副标题上浮这类联动挂在这里。 */
    var onFocusProgress: ((Float) -> Unit)? = null


    private val emphasis = TvSpring(0f, FOCUS_SPRING_FREQ, FOCUS_SPRING_TOLERANCE)
    private val compression = TvSpring(0f, PRESS_SPRING_FREQ, PRESS_SPRING_TOLERANCE)
    private var step: TvMotionLoop.Step? = null
    private val maxTranslationZ = 2f * resources.displayMetrics.density

    override fun onFocusChanged(gainFocus: Boolean, direction: Int, previouslyFocusedRect: Rect?) {
        super.onFocusChanged(gainFocus, direction, previouslyFocusedRect)
        emphasis.target(if (gainFocus) 1f else 0f)
        if (!gainFocus) compression.target(0f)
        if (!startMotion()) snapToTarget()
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        when (event.keyCode) {
            KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER ->
                setPressFeedback(event.action == KeyEvent.ACTION_DOWN)
        }
        return super.dispatchKeyEvent(event)
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> setPressFeedback(true)
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> setPressFeedback(false)
        }
        return super.onTouchEvent(event)
    }

    override fun onAttachedToWindow() {
        super.onAttachedToWindow()
        rim.radius = rimRadiusDp * resources.displayMetrics.density
        // RecyclerView 重排（submitList / 换来源）会把正在聚焦的卡片 detach 再 attach，
        // detach 时弹簧被复位到 0，attach 后 onFocusChanged 不一定再回调，
        // 于是「焦点还在但描边不亮、也不放大」。这里按当前实际焦点状态重新对齐弹簧。
        emphasis.snap(if (isFocused) 1f else 0f)
        applyFrame(emphasis.value)
    }

    override fun onDetachedFromWindow() {
        stopMotion()
        emphasis.snap(if (isFocused) 1f else 0f)
        compression.snap(0f)
        applyFrame(emphasis.value)
        super.onDetachedFromWindow()
    }

    private fun setPressFeedback(pressed: Boolean) {
        compression.target(if (pressed) 1f else 0f)
        startMotion()
    }

    /** 数据复用后（卡片仍然聚焦）主动刷一次联动，避免标题颜色停在上一条数据的状态。 */
    fun refreshFocusProgress() {
        // 复用/重排后弹簧可能还停在 0，但卡片其实已经拿到焦点：直接对齐，别让描边「丢」
        if (isFocused && emphasis.value < 0.5f) emphasis.snap(1f)
        applyFrame(emphasis.value)
    }

    /** 推进弹簧；返回 false 表示已经稳定、不需要动画循环。 */
    private fun startMotion(): Boolean {
        if (!isAttachedToWindow) return false
        if (!emphasis.step(0f) && !compression.step(0f)) {
            applyFrame(emphasis.value)
            return false
        }
        if (step == null) {
            val runner = TvMotionLoop.Step { seconds ->
                if (!isAttachedToWindow) {
                    step = null
                    return@Step false
                }
                var moving = emphasis.step(seconds)
                moving = compression.step(seconds) || moving
                applyFrame(emphasis.value)
                if (!moving) step = null
                moving
            }
            step = runner
            TvMotionLoop.add(runner)
        }
        return true
    }

    private fun stopMotion() {
        step?.let { TvMotionLoop.remove(it) }
        step = null
    }

    private fun snapToTarget() {
        emphasis.snap(emphasis.target)
        compression.snap(compression.target)
        applyFrame(emphasis.value)
    }

    private fun applyFrame(rawProgress: Float) {
        val f = rawProgress.coerceIn(0f, 1f)
        val press = compression.value.coerceIn(0f, 1f)
        val sx = (1f + (focusScaleX - 1f) * f) * (1f - PRESS_COMPRESSION * press)
        val sy = (1f + (focusScaleY - 1f) * f) * (1f - PRESS_COMPRESSION * press)
        if (contentInsetDp > 0f) {
            // 只缩放内容层：外层尺寸不变，父级网格不会把放大后的描边裁掉
            val content = getChildAt(0)
            if (content != null) {
                if (content.scaleX != sx) content.scaleX = sx
                if (content.scaleY != sy) content.scaleY = sy
            }
        } else {
            if (scaleX != sx) scaleX = sx
            if (scaleY != sy) scaleY = sy
        }
        val nextAlpha = 1f - PRESS_ALPHA_DROP * press
        if (alpha != nextAlpha) alpha = nextAlpha
        rim.progress = if (showFocusFrame) f else 0f
        if (android.os.Build.VERSION.SDK_INT >= 21) {
            val tz = maxTranslationZ * f
            if (translationZ != tz) translationZ = tz
        }
        onFocusProgress?.invoke(f)
    }

    companion object {
        const val FOCUS_SCALE = 1.05f
        /** 顶栏 Tab 这类不走弹簧、只用短补间的地方沿用这个时长。 */
        const val FOCUS_DURATION_MS = 120L

        private const val FOCUS_SPRING_FREQ = 17.5f
        private const val FOCUS_SPRING_TOLERANCE = 0.002f
        private const val PRESS_SPRING_FREQ = 36f
        private const val PRESS_SPRING_TOLERANCE = 0.0025f
        private const val PRESS_COMPRESSION = 0.03f
        private const val PRESS_ALPHA_DROP = 0.1f
        private const val DEFAULT_RIM_RADIUS_DP = 12f
    }
}
