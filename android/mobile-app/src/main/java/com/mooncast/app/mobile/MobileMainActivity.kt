package com.mooncast.app.mobile

import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.view.View
import android.webkit.CookieManager
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.Toast
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.BuildConfig
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolveResult
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.mobile.web.MobileWebBridge
import com.mooncast.app.player.MoonCastPlayerActivity
import com.mooncast.app.ui.ServerFallbackDialog
import com.mooncast.app.ui.WindowInsetsApplier
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import kotlinx.coroutines.launch
import org.json.JSONObject

/**
 * 手机端：安全区 WebView 100% 复用 Web 前端 + [MobileWebBridge] 拉起原生播放器。
 */
class MobileMainActivity : AppCompatActivity(), MobileHost {

    override lateinit var services: MobileServices
        private set

    private lateinit var safeContainer: View
    private lateinit var webView: WebView
    private lateinit var loadProgress: ProgressBar
    private lateinit var connecting: View
    private lateinit var errorPanel: View
    private lateinit var errorMessage: TextView
    private lateinit var errorRetry: Button
    private lateinit var errorSwitchServer: Button

    private var baseUrl: String = ""
    private var fileChooserCallback: ValueCallback<Array<Uri>>? = null
    private var lastBackPressMs: Long = 0L
    private var pendingInstallRetry: Boolean = false

    private lateinit var updateManager: AppUpdateManager
    private lateinit var updateDialog: UpdateDialog
    private lateinit var webBridge: MobileWebBridge

    private val pickMedia = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val callback = fileChooserCallback
        fileChooserCallback = null
        if (callback == null) return@registerForActivityResult
        val uris = WebChromeClient.FileChooserParams.parseResult(result.resultCode, result.data)
        callback.onReceiveValue(uris)
    }

    private val playerLauncher = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        if (result.resultCode != Activity.RESULT_OK) return@registerForActivityResult
        val data = result.data ?: return@registerForActivityResult
        val json = JSONObject()
            .put("mediaKey", data.getStringExtra(MoonCastPlayerActivity.RESULT_MEDIA_KEY).orEmpty())
            .put("positionSec", data.getDoubleExtra(MoonCastPlayerActivity.RESULT_POSITION_SEC, 0.0))
            .put("durationSec", data.getDoubleExtra(MoonCastPlayerActivity.RESULT_DURATION_SEC, 0.0))
            .put("episodeName", data.getStringExtra(MoonCastPlayerActivity.RESULT_EPISODE_NAME).orEmpty())
            .put("sessionId", data.getStringExtra(MoonCastPlayerActivity.RESULT_SESSION_ID).orEmpty())
        val js = "window.__mooncastNativeCallback && window.__mooncastNativeCallback('onPlayerClosed', $json);"
        webView.post { webView.evaluateJavascript(js, null) }
    }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_mobile_web)
        services = MobileServices(this)
        updateManager = AppUpdateManager(this, services.prefs, services.api.httpClient)
        updateDialog = UpdateDialog(this, services.prefs, updateManager, this)

        safeContainer = findViewById(R.id.web_safe_container)
        WindowInsetsApplier.apply(this, safeContainer, lightBars = true)

        webView = findViewById(R.id.mooncast_webview)
        loadProgress = findViewById(R.id.web_load_progress)
        connecting = findViewById(R.id.connecting_overlay)
        errorPanel = findViewById(R.id.web_error_panel)
        errorMessage = findViewById(R.id.web_error_message)
        errorRetry = findViewById(R.id.web_error_retry)
        errorSwitchServer = findViewById(R.id.web_error_switch_server)

        webBridge = MobileWebBridge(
            activity = this,
            services = services,
            baseUrlProvider = { baseUrl },
            onOpenPlayer = { args -> MoonCastPlayerActivity.startForResult(this, playerLauncher, args) },
            scope = lifecycleScope,
            onStatusBarTheme = { light -> applyStatusBarTheme(light) },
            updateManager = updateManager,
            updateDialog = updateDialog
        )

        setupWebView()
        setupBackHandling()
        errorRetry.setOnClickListener { reloadWebHome() }
        errorSwitchServer.setOnClickListener {
            startActivity(Intent(this, com.mooncast.app.mobile.ui.ServerConfigActivity::class.java))
        }

        if (savedInstanceState?.getString(STATE_BASE_URL)?.isNotBlank() == true) {
            baseUrl = savedInstanceState.getString(STATE_BASE_URL).orEmpty()
            enterWeb()
            return
        }
        resolveAndEnter()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putString(STATE_BASE_URL, baseUrl)
    }

    override fun onResume() {
        super.onResume()
        webView.onResume()
        if (pendingInstallRetry) {
            pendingInstallRetry = false
        }
        val latestUrl = services.prefs.resolveEffectiveBaseUrl()
        if (latestUrl.isNotBlank() && baseUrl.isNotBlank() && !latestUrl.equals(baseUrl, ignoreCase = true)) {
            baseUrl = latestUrl
            webView.stopLoading()
            webView.clearHistory()
            enterWeb()
            return
        }
        webBridge.syncWebCookiesToPrefs()
    }

    override fun onPause() {
        webBridge.syncWebCookiesToPrefs()
        CookieManager.getInstance().flush()
        webView.onPause()
        super.onPause()
    }

    override fun onStop() {
        webBridge.syncWebCookiesToPrefs()
        CookieManager.getInstance().flush()
        super.onStop()
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun setupWebView() {
        CookieManager.getInstance().setAcceptCookie(true)
        CookieManager.getInstance().setAcceptThirdPartyCookies(webView, true)
        with(webView.settings) {
            javaScriptEnabled = true
            domStorageEnabled = true
            @Suppress("DEPRECATION")
            databaseEnabled = true
            mediaPlaybackRequiresUserGesture = false
            mixedContentMode = WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE
            userAgentString = "${userAgentString} MoonCastAndroid/${BuildConfig.VERSION_NAME}"
            cacheMode = WebSettings.LOAD_DEFAULT
        }
        webView.addJavascriptInterface(webBridge, "MoonCastNative")
        webView.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val uri = request.url ?: return false
                val host = baseUrlHost()
                if (host.isNotBlank() && uri.host?.equals(host, ignoreCase = true) == true) {
                    return false
                }
                if (uri.scheme == "http" || uri.scheme == "https") {
                    startActivity(Intent(Intent.ACTION_VIEW, uri))
                    return true
                }
                return false
            }

            override fun onPageFinished(view: WebView, url: String?) {
                loadProgress.visibility = View.GONE
                webBridge.syncWebCookiesToPrefs()
                CookieManager.getInstance().flush()
                val cookies = CookieManager.getInstance().getCookie(baseUrl)
                if (!cookies.isNullOrBlank()) {
                    services.prefs.cookieHeader = cookies
                }
            }

            override fun onReceivedError(
                view: WebView?,
                errorCode: Int,
                description: String?,
                failingUrl: String?
            ) {
                showErrorPanel(description ?: "页面加载失败")
            }
        }
        webView.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(view: WebView?, newProgress: Int) {
                if (newProgress in 1..99) {
                    loadProgress.visibility = View.VISIBLE
                    loadProgress.progress = newProgress
                } else {
                    loadProgress.visibility = View.GONE
                }
            }

            override fun onShowFileChooser(
                webView: WebView?,
                filePathCallback: ValueCallback<Array<Uri>>,
                fileChooserParams: FileChooserParams
            ): Boolean {
                fileChooserCallback?.onReceiveValue(null)
                fileChooserCallback = filePathCallback
                val intent = fileChooserParams.createIntent()
                runCatching { pickMedia.launch(intent) }.onFailure {
                    fileChooserCallback = null
                    Toast.makeText(this@MobileMainActivity, "无法打开文件选择器", Toast.LENGTH_SHORT).show()
                }
                return true
            }
        }
    }

    private fun resolveAndEnter() {
        connecting.visibility = View.VISIBLE
        errorPanel.visibility = View.GONE
        lifecycleScope.launch {
            val result = runCatching { services.resolver.resolveOnStartup() }
                .getOrElse { EndpointResolveResult.NeedsFallback(it.message ?: "连接失败") }
            when (result) {
                is EndpointResolveResult.Success -> {
                    baseUrl = result.baseUrl
                    enterWeb()
                    silentOtaCheck()
                }
                is EndpointResolveResult.NeedsFallback -> {
                    connecting.visibility = View.VISIBLE
                    ServerFallbackDialog.show(this@MobileMainActivity, result.reason) {
                        baseUrl = services.prefs.resolveEffectiveBaseUrl()
                        if (baseUrl.isNotBlank()) {
                            enterWeb()
                            silentOtaCheck()
                        } else {
                            showErrorPanel(result.reason)
                        }
                    }
                }
            }
        }
    }

    private fun seedAuthCookieForUrl(url: String) {
        val token = services.prefs.authToken.trim()
        val target = url.trim()
        if (token.isBlank() || target.isBlank()) return
        val secureAttr = if (target.startsWith("https://", ignoreCase = true)) "; Secure" else ""
        val cm = CookieManager.getInstance()
        cm.setCookie(target, "mooncast_token=$token; Path=/; Max-Age=2592000$secureAttr")
        cm.flush()
    }

    private fun enterWeb() {
        connecting.visibility = View.GONE
        errorPanel.visibility = View.GONE
        val url = baseUrl.trimEnd('/')
        if (url.isBlank()) {
            showErrorPanel("尚未配置月映服务器")
            return
        }
        seedAuthCookieForUrl(url)
        webView.loadUrl(url)
    }

    private fun reloadWebHome() {
        errorPanel.visibility = View.GONE
        if (baseUrl.isBlank()) {
            resolveAndEnter()
        } else {
            webView.reload()
        }
    }

    private fun showErrorPanel(message: String) {
        connecting.visibility = View.GONE
        errorPanel.visibility = View.VISIBLE
        errorMessage.text = message
    }

    private fun silentOtaCheck() {
        lifecycleScope.launch {
            when (val r = updateManager.check(manual = false)) {
                is UpdateCheckResult.Available -> updateDialog.showAvailable(r.info)
                else -> Unit
            }
        }
    }

    private fun applyStatusBarTheme(lightBackground: Boolean) {
        val bg = if (lightBackground) Color.parseColor("#EEF2FA") else Color.parseColor("#0B0F19")
        window.statusBarColor = bg
        WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = lightBackground
        }
        safeContainer.setBackgroundColor(bg)
    }

    private fun baseUrlHost(): String = runCatching { Uri.parse(baseUrl).host.orEmpty() }.getOrDefault("")

    private fun setupBackHandling() {
        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                webView.evaluateJavascript(
                    "(function(){ return Boolean(window.__mooncastHandleBack && window.__mooncastHandleBack()); })()"
                ) { result ->
                    if (isFinishing || isDestroyed) return@evaluateJavascript
                    if (result == "true") return@evaluateJavascript
                    handleFallbackBackPress()
                }
            }
        })
    }

    private fun handleFallbackBackPress() {
        if (webView.canGoBack()) {
            webView.goBack()
            return
        }
        val now = System.currentTimeMillis()
        if (now - lastBackPressMs < 2000) {
            finish()
        } else {
            lastBackPressMs = now
            Toast.makeText(this@MobileMainActivity, "再按一次退出月映", Toast.LENGTH_SHORT).show()
        }
    }

    override fun openSearch(keyword: String) {
        val q = Uri.encode(keyword)
        webView.loadUrl("${baseUrl.trimEnd('/')}/#/explore?q=$q")
    }

    override fun openMine() {
        webView.loadUrl("${baseUrl.trimEnd('/')}/#/settings")
    }

    companion object {
        private const val STATE_BASE_URL = "mobile_web_base_url"
    }
}