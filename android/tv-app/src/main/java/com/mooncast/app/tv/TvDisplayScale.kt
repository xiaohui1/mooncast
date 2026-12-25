package com.mooncast.app.tv

import android.content.Context
import android.content.res.Configuration
import kotlin.math.roundToInt

/**
 * TV 端显示归一化。
 *
 * 1) 手机/平板被当成电视盒子用时，系统字体缩放（fontScale 1.3~2.0）会把顶栏和
 *    Hero 标题撑爆、互相重叠；TV 界面统一按 1.0 字体比例排版。
 * 2) 极窄屏（smallestWidth < 360dp，例如高 DPI 小屏设备）会落不到任何 sw 尺寸档，
 *    直接套用最大号默认 dimens，导致整页巨大。这里把密度压到 360dp 档。
 */
object TvDisplayScale {

    const val MIN_SW_DP = 360f

    fun wrap(base: Context): Context {
        val dm = base.resources.displayMetrics
        val minPx = minOf(dm.widthPixels, dm.heightPixels)
        if (minPx <= 0 || dm.density <= 0f) return base
        val cfg = Configuration(base.resources.configuration)
        var changed = false

        val sw = minPx / dm.density
        if (sw < MIN_SW_DP) {
            val targetDpi = (minPx * 160f / MIN_SW_DP).roundToInt().coerceAtLeast(120)
            if (targetDpi < dm.densityDpi) {
                cfg.densityDpi = targetDpi
                changed = true
            }
        }
        if (cfg.fontScale > 1.0f) {
            cfg.fontScale = 1.0f
            changed = true
        }
        return if (changed) base.createConfigurationContext(cfg) else base
    }

    /** 纯函数，便于单测：给定屏幕短边像素与当前 density，返回应使用的 densityDpi（不需要调整时返回原值）。 */
    fun targetDensityDpi(minPx: Int, currentDensityDpi: Int, density: Float, fontScale: Float): Int {
        if (minPx <= 0 || density <= 0f) return currentDensityDpi
        if (minPx / density < MIN_SW_DP) {
            val target = (minPx * 160f / MIN_SW_DP).roundToInt().coerceAtLeast(120)
            if (target < currentDensityDpi) return target
        }
        return currentDensityDpi
    }
}
