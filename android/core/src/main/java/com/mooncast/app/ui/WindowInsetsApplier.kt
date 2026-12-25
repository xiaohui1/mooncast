package com.mooncast.app.ui

import android.app.Activity
import android.view.View
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat

/**
 * 非播放器页面的系统栏安全区。
 *
 * 把 statusBar / navigationBar / 刘海 inset 精确垫到根布局。
 * 手机浅色页传 lightBars=true（深色图标）；TV 深色页保持默认。
 *
 * 全屏播放器 [com.mooncast.app.player.MoonCastPlayerActivity] 不要调用本方法。
 */
object WindowInsetsApplier {

    /** Flavor 页面统一入口；[applyTo] 为同义别名。 */
    fun apply(activity: Activity, root: View, lightBars: Boolean = false) =
        applyTo(activity, root, lightBars)

    fun applyTo(activity: Activity, root: View, lightBars: Boolean = false) {
        val window = activity.window
        WindowCompat.setDecorFitsSystemWindows(window, false)
        val controller = WindowInsetsControllerCompat(window, window.decorView)
        controller.isAppearanceLightStatusBars = lightBars
        controller.isAppearanceLightNavigationBars = lightBars

        // 根布局在 XML 里通常已经有设计留白，inset 只能叠加，不能把原 padding 覆盖掉，
        // 否则全屏设备（inset=0）上页面会直接贴到屏幕边缘。
        val base = intArrayOf(root.paddingLeft, root.paddingTop, root.paddingRight, root.paddingBottom)
        ViewCompat.setOnApplyWindowInsetsListener(root) { view, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            view.setPadding(
                base[0] + bars.left,
                base[1] + bars.top,
                base[2] + bars.right,
                base[3] + bars.bottom
            )
            insets
        }
        ViewCompat.requestApplyInsets(root)
    }
}
