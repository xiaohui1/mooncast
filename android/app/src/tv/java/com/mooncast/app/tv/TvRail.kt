package com.mooncast.app.tv

import android.app.Activity
import android.content.Intent
import android.view.KeyEvent
import android.view.View
import com.mooncast.app.R

/**
 * 顶部导航栏（发现 / 影库 / 历史 / 搜索 / 设置）。
 *
 * 主界面自己管理 Fragment 切换，所以 main 里只复用布局；
 * 搜索页 / 设置页是独立 Activity，用 [bind] 挂上高亮和跨页跳转。
 */
object TvRail {

    const val TAB_HOME = 0
    const val TAB_LIBRARY = 1
    const val TAB_HISTORY = 2
    const val TAB_SEARCH = 3
    const val TAB_SETTINGS = 4

    /** 高亮当前页对应的导航项，并让点击直接跳到目标页。 */
    fun bind(activity: Activity, activeIndex: Int) {
        val items = listOf(
            R.id.rail_home,
            R.id.rail_library,
            R.id.rail_history,
            R.id.rail_search,
            R.id.rail_settings
        ).map { activity.findViewById<View>(it) }

        items.forEachIndexed { index, item ->
            item.isSelected = index == activeIndex
            item.setOnClickListener { if (index != activeIndex) open(activity, index) }
            item.setOnKeyListener { _, keyCode, event ->
                if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
                when (keyCode) {
                    KeyEvent.KEYCODE_DPAD_LEFT -> {
                        items[(index - 1 + items.size) % items.size].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_RIGHT -> {
                        items[(index + 1) % items.size].requestFocus()
                        true
                    }
                    KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                        if (index != activeIndex) open(activity, index)
                        true
                    }
                    else -> false
                }
            }
        }
    }

    /** 跳到目标页；目标就是当前页时什么都不做。 */
    fun open(activity: Activity, index: Int) {
        when (index) {
            TAB_SEARCH -> if (activity !is TvSearchActivity) {
                TvSearchActivity.start(activity)
                activity.finish()
            }
            TAB_SETTINGS -> if (activity !is TvSettingsActivity) {
                TvSettingsActivity.start(activity)
                activity.finish()
            }
            else -> {
                activity.startActivity(
                    Intent(activity, TvMainActivity::class.java)
                        .putExtra(TvMainActivity.EXTRA_TAB, index)
                        .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
                )
                activity.finish()
            }
        }
    }
}
