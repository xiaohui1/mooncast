package com.mooncast.app.mobile.ui

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.inputmethod.InputMethodManager
import android.webkit.CookieManager
import android.widget.ImageButton
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.google.android.material.button.MaterialButton
import com.google.android.material.textfield.TextInputEditText
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolveResult
import com.mooncast.app.mobile.mobileServices
import com.mooncast.app.mobile.toast
import com.mooncast.app.ui.WindowInsetsApplier
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * 原生全屏服务器配置页（明文订阅 URL + 手动测速）。
 * 从「我的」进入，启动时不会自动弹出。
 */
class ServerConfigActivity : AppCompatActivity() {

    private val services by lazy { mobileServices() }

    private lateinit var subUrl: TextInputEditText
    private lateinit var manualUrl: TextInputEditText
    private lateinit var result: TextView
    private lateinit var btnProbe: MaterialButton
    private lateinit var btnSave: MaterialButton
    private var initialDisplayedUrl: String = ""
    private var previousEffectiveUrl: String = ""
    private var initialSubUrl: String = ""

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_server_config)
        WindowInsetsApplier.apply(this, findViewById(R.id.server_root), lightBars = true)

        findViewById<ImageButton>(R.id.btn_back).setOnClickListener { finish() }
        subUrl = findViewById(R.id.input_sub_url)
        manualUrl = findViewById(R.id.input_manual_url)
        result = findViewById(R.id.probe_result)
        btnProbe = findViewById(R.id.btn_probe)
        btnSave = findViewById(R.id.btn_save)

        val prefs = services.prefs
        val effectiveUrl = prefs.resolveEffectiveBaseUrl()
        initialDisplayedUrl = effectiveUrl
        previousEffectiveUrl = effectiveUrl
        initialSubUrl = prefs.subscriptionUrl
        subUrl.setText(initialSubUrl)
        manualUrl.setText(effectiveUrl)

        btnProbe.setOnClickListener { probeManual() }
        btnSave.setOnClickListener { saveAndConnect() }
    }

    private fun probeManual() {
        val raw = manualUrl.text?.toString()?.trim().orEmpty()
        if (raw.isEmpty()) {
            result.text = "请填写服务器地址，例如 http://192.168.x.x:5220"
            return
        }
        btnProbe.isEnabled = false
        lifecycleScope.launch {
            val probe = withContext(Dispatchers.IO) {
                services.resolver.probeSingleUrl(raw, "manual")
            }
            if (probe.ok) {
                services.prefs.manualServerUrl = probe.url
                services.prefs.lastActiveServerUrl = probe.url
                result.setTextColor(getColor(R.color.mobile_verified))
                result.text = "连通成功 · ${probe.latencyMs} ms" +
                    if (probe.version.isNotBlank()) " · ${probe.version}" else ""
            } else {
                result.setTextColor(getColor(R.color.mobile_error))
                result.text = "失败：${probe.error.ifBlank { "无法连接" }}"
            }
            btnProbe.isEnabled = true
        }
    }

    private fun saveAndConnect() {
        (getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager)
            ?.hideSoftInputFromWindow(currentFocus?.windowToken ?: btnSave.windowToken, 0)

        val prefs = services.prefs
        val newSub = subUrl.text?.toString()?.trim().orEmpty()
        val manual = manualUrl.text?.toString()?.trim().orEmpty()
        prefs.subscriptionUserTouched = true
        prefs.subscriptionUrl = newSub
        if (manual.isEmpty()) {
            prefs.manualServerUrl = ""
        } else if (manual == initialDisplayedUrl && (prefs.manualServerUrl.isBlank() || newSub != initialSubUrl)) {
            prefs.manualServerUrl = ""
        } else {
            prefs.manualServerUrl = manual
        }
        val prevCached = prefs.cachedEndpointsJson
        prefs.lastActiveServerUrl = ""
        prefs.cachedEndpointsJson = ""

        btnSave.isEnabled = false
        result.text = getString(R.string.mobile_connecting)
        lifecycleScope.launch {
            val resolved = runCatching { services.resolver.resolveFresh() }
                .getOrElse { EndpointResolveResult.NeedsFallback(it.message ?: "连接失败") }
            when (resolved) {
                is EndpointResolveResult.Success -> {
                    if (!resolved.baseUrl.equals(previousEffectiveUrl, ignoreCase = true)) {
                        prefs.clearSession()
                        CookieManager.getInstance().removeAllCookies(null)
                        CookieManager.getInstance().flush()
                    }
                    result.setTextColor(getColor(R.color.mobile_verified))
                    result.text = "已连接 ${resolved.baseUrl}（${resolved.source}）"
                    toast("服务器已更新")
                    finish()
                }
                is EndpointResolveResult.NeedsFallback -> {
                    if (previousEffectiveUrl.isNotBlank()) {
                        prefs.lastActiveServerUrl = previousEffectiveUrl
                    }
                    if (prevCached.isNotBlank() && prefs.cachedEndpointsJson.isBlank()) {
                        prefs.cachedEndpointsJson = prevCached
                    }
                    result.setTextColor(getColor(R.color.mobile_error))
                    result.text = resolved.reason
                    toast(resolved.reason)
                }
            }
            btnSave.isEnabled = true
        }
    }

    companion object {
        fun start(context: Context) {
            context.startActivity(Intent(context, ServerConfigActivity::class.java))
        }
    }
}
