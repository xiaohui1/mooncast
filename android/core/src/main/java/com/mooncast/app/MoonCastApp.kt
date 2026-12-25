package com.mooncast.app

import android.app.Application
import com.mooncast.app.data.PrefsStore
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.core.BuildConfig

/**
 * 月映 Application。
 *
 * 首次安装本地订阅为空时，静默写入构建期注入的默认明文订阅地址，
 * 保证开箱即连、零弹窗、零 Toast。
 */
class MoonCastApp : Application() {

    lateinit var prefs: PrefsStore
        private set

    override fun onCreate() {
        super.onCreate()
        instance = this
        DiagnosticLog.init(this)
        prefs = PrefsStore(this)
        seedDefaultSubscriptionIfNeeded()
    }

    /**
     * 仅在本地订阅 URL 为空、且 APK 构建时注入了 DEFAULT_SUB_URL 时写入。
     * 用户一旦改过订阅，以后启动不再覆盖。
     */
    private fun seedDefaultSubscriptionIfNeeded() {
        if (prefs.subscriptionUrl.isNotBlank()) return
        val defaultUrl = BuildConfig.DEFAULT_SUB_URL.trim()
        if (defaultUrl.isBlank()) {
            DiagnosticLog.e("boot", "APK 未注入 DEFAULT_SUB_URL，首次安装仍会要手填")
            return
        }
        prefs.subscriptionUrl = defaultUrl
        DiagnosticLog.i("boot", "seeded default subscription from BuildConfig")
    }

    companion object {
        lateinit var instance: MoonCastApp
            private set
    }
}
