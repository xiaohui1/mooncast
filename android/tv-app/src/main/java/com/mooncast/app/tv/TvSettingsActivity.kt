package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.player.PlayerKernel
import kotlinx.coroutines.launch

/**
 * 大屏设置：当前线路、默认内核 EXO/MPV、HDMI 音频直通、退出登录。
 * 绝不出现「切换手机/TV 形态」。
 */
class TvSettingsActivity : AppCompatActivity() {

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(com.mooncast.app.tv.TvDisplayScale.wrap(newBase))
    }

    private val services by lazy { tvServices() }

    private lateinit var lineView: TextView
    private lateinit var accountView: TextView
    private lateinit var lanBtn: Button
    private lateinit var syncBtn: Button
    private lateinit var exoBtn: Button
    private lateinit var mpvBtn: Button
    private lateinit var hdmiBtn: Button
    private lateinit var threadsBtn: Button
    private lateinit var colorToneBtn: Button
    private lateinit var logoutBtn: Button

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_settings)
        fadeInContent()
        applyTvInsets(findViewById(R.id.settings_root))
        TvRail.bind(this, TvRail.TAB_SETTINGS)

        lineView = findViewById(R.id.settings_line)
        accountView = findViewById(R.id.settings_account)
        lanBtn = findViewById(R.id.settings_lan)
        syncBtn = findViewById(R.id.settings_sync)
        exoBtn = findViewById(R.id.settings_kernel_exo)
        mpvBtn = findViewById(R.id.settings_kernel_mpv)
        hdmiBtn = findViewById(R.id.settings_hdmi)
        threadsBtn = findViewById(R.id.settings_threads)
        colorToneBtn = findViewById(R.id.settings_color_tone)
        logoutBtn = findViewById(R.id.settings_logout)

        TvFocus.bindCyclicButtons(listOf(lanBtn, syncBtn))
        TvFocus.bindCyclicButtons(listOf(exoBtn, mpvBtn))

        lanBtn.setOnClickListener {
            TvPairingActivity.start(this, showLanManual = true)
        }
        syncBtn.setOnClickListener { reconnect() }
        exoBtn.setOnClickListener { setKernel(PlayerKernel.EXO) }
        mpvBtn.setOnClickListener { setKernel(PlayerKernel.MPV) }
        hdmiBtn.setOnClickListener { toggleHdmi() }
        threadsBtn.setOnClickListener { cycleThreads() }
        colorToneBtn.setOnClickListener {
            services.prefs.colorToneMode = services.prefs.colorToneMode.toggle()
            colorToneBtn.text = "MPV 色彩映射：${services.prefs.colorToneMode.label}"
            tvToast("MPV 色彩映射已切换为 ${services.prefs.colorToneMode.label}")
        }
        logoutBtn.setOnClickListener { logout() }

        if (!com.mooncast.app.BuildConfig.TV_HAS_MPV) {
            mpvBtn.visibility = View.GONE
        }
        bindLine()
        bindKernel()
        bindHdmi()
        bindThreads()
        colorToneBtn.text = "MPV 色彩映射：${services.prefs.colorToneMode.label}"
        loadAccount()
        lanBtn.requestFocus()
    }

    override fun onResume() {
        super.onResume()
        bindLine()
        loadAccount()
    }

    private fun bindLine() {
        val url = services.prefs.resolveEffectiveBaseUrl().ifBlank { getString(R.string.tv_line_unknown) }
        lineView.text = "当前线路：$url"
    }

    private fun loadAccount() {
        if (!services.hasSession()) {
            accountView.text = "账号：未登录"
            return
        }
        lifecycleScope.launch {
            runCatching { services.api.me() }
                .onSuccess { me ->
                    val name = me.displayName.ifBlank { me.username }.ifBlank { "已登录" }
                    accountView.text = "账号：$name"
                }
                .onFailure {
                    accountView.text = "账号：已登录"
                }
        }
    }

    private fun setKernel(kernel: PlayerKernel) {
        if (kernel == PlayerKernel.MPV && !com.mooncast.app.BuildConfig.TV_HAS_MPV) {
            tvToast("低配包仅支持 EXO 内核")
            return
        }
        services.prefs.defaultPlayerKernel = kernel
        bindKernel()
        tvToast("默认内核已设为 ${kernel.label}")
    }

    private fun bindKernel() {
        val hasMpv = com.mooncast.app.BuildConfig.TV_HAS_MPV
        val current = if (hasMpv) services.prefs.defaultPlayerKernel else PlayerKernel.EXO
        exoBtn.isSelected = current == PlayerKernel.EXO
        mpvBtn.isSelected = current == PlayerKernel.MPV
        exoBtn.text = if (current == PlayerKernel.EXO) "✓ EXO" else "EXO"
        mpvBtn.text = if (current == PlayerKernel.MPV) "✓ MPV" else "MPV"
    }

    private fun toggleHdmi() {
        val next = !services.prefs.hdmiPassthrough
        services.prefs.hdmiPassthrough = next
        bindHdmi()
    }

    private fun bindHdmi() {
        val on = services.prefs.hdmiPassthrough
        hdmiBtn.isSelected = on
        hdmiBtn.text = getString(R.string.tv_hdmi) + "：" +
            getString(if (on) R.string.tv_hdmi_on else R.string.tv_hdmi_off)
    }

    private fun cycleThreads() {
        val cycle = intArrayOf(0, 4, 6, 8, 12)
        val idx = cycle.indexOf(services.prefs.proxyThreads)
        services.prefs.proxyThreads = cycle[(idx + 1) % cycle.size]
        bindThreads()
    }

    private fun bindThreads() {
        val saved = services.prefs.proxyThreads
        val eff = services.prefs.effectiveProxyThreads(this)
        threadsBtn.text = if (saved <= 0) {
            "并发拉流：自动（${eff} 线程）"
        } else {
            "并发拉流：${saved} 线程"
        }
    }

    private fun reconnect() {
        lifecycleScope.launch {
            when (val result = services.resolver.resolveOnStartup()) {
                is com.mooncast.app.api.EndpointResolveResult.Success -> {
                    bindLine()
                    tvToast("已连接 ${result.baseUrl}")
                }
                is com.mooncast.app.api.EndpointResolveResult.NeedsFallback -> tvToast(result.reason)
            }
        }
    }

    private fun logout() {
        services.prefs.clearSession()
        tvToast("已退出登录")
        // 交给 TvMainActivity.onResume 打开配对页，避免叠两层
        finish()
    }

    companion object {
        fun start(context: Context) {
            context.startActivity(Intent(context, TvSettingsActivity::class.java))
        }
    }
}
