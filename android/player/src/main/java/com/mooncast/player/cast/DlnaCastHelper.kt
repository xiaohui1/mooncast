package com.mooncast.player.cast

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log

/**
 * 系统投屏入口预留。完整 DLNA / MediaRouter 栈后续再增强；
 * 当前走系统 ACTION_VIEW 选择器，把播放地址交给已安装的投屏/播放器应用。
 */
class DlnaCastHelper(
    private val context: Context
) {
    fun isSystemCastAvailable(): Boolean = true

    fun startSystemCast(
        url: String,
        title: String,
        mimeType: String = "video/*"
    ): Boolean {
        if (url.isBlank()) return false
        val view = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(Uri.parse(url), mimeType)
            putExtra(Intent.EXTRA_TITLE, title)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        return try {
            context.startActivity(Intent.createChooser(view, context.getString(com.mooncast.player.R.string.player_cast)))
            true
        } catch (e: ActivityNotFoundException) {
            Log.w(TAG, "no activity to handle system cast", e)
            false
        }
    }

    fun stop() {
        // 系统投屏由外部应用接管，此处无需额外会话。
    }

    companion object {
        private const val TAG = "MoonCastCast"
    }
}
