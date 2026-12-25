package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.ImageView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext

/**
 * 电视端登录页。
 *
 * 主入口：在电视上直接填写「服务器地址 + 用户名 + 密码」登录——
 * 先 [EndpointResolver.probeSingleUrl] 探测连通，再调用 `api.login`。
 *
 * 备选一：局域网扫码登录（[TvPairingServer] 本地 HTTP，手机网页填账号密码后点「确认登录」，电视端当场登录）。
 */
class TvPairingActivity : AppCompatActivity() {

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(com.mooncast.app.tv.TvDisplayScale.wrap(newBase))
    }

    private val services by lazy { tvServices() }

    private lateinit var statusView: TextView
    private lateinit var serverInput: EditText
    private lateinit var usernameInput: EditText
    private lateinit var passwordInput: EditText
    private lateinit var loginBtn: Button

    private lateinit var toggleLanBtn: Button
    private lateinit var lanPanel: View
    private lateinit var lanImage: ImageView
    private lateinit var lanUrlView: TextView

    private var lanPanelVisible = false
    private var busy = false
    private var pairingServer: TvPairingServer? = null
    private val mainHandler = Handler(Looper.getMainLooper())

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_pairing)
        applyTvInsets(findViewById(R.id.pairing_root))

        statusView = findViewById(R.id.pairing_status)
        serverInput = findViewById(R.id.pairing_server_input)
        usernameInput = findViewById(R.id.pairing_username_input)
        passwordInput = findViewById(R.id.pairing_password_input)
        loginBtn = findViewById(R.id.pairing_login)

        toggleLanBtn = findViewById(R.id.pairing_toggle_lan)
        lanPanel = findViewById(R.id.pairing_lan_panel)
        lanImage = findViewById(R.id.pairing_lan_image)
        lanUrlView = findViewById(R.id.pairing_lan_url)

        // 预填上次生效的服务器地址，允许修改
        val prefilledServer = services.prefs.resolveEffectiveBaseUrl()
        if (prefilledServer.isNotBlank()) {
            serverInput.setText(prefilledServer)
        }
        // 状态行常驻占位（空文本），出现提示时不会把下面的字段顶下去
        statusView.text = ""

        loginBtn.setOnClickListener { handleManualLogin() }

        toggleLanBtn.setOnClickListener {
            setStatus("正在刷新二维码…", isError = false)
            startLanServer()
            setStatus("二维码已更新，请用手机重新扫描", isError = false)
        }

        // 右侧扫码区常驻显示，进页面就把局域网推送服务拉起来，不用再展开
        lanPanel.visibility = View.VISIBLE
        startLanServer()

        serverInput.requestFocus()
    }

    override fun onDestroy() {
        pairingServer?.stop()
        pairingServer = null
        super.onDestroy()
    }

    // ---------------------------------------------------------------------
    // 主入口：手填服务器 + 账号 + 密码登录
    // ---------------------------------------------------------------------

    private fun handleManualLogin() {
        if (busy) return

        val rawServer = serverInput.text.toString().trim()
        val username = usernameInput.text.toString().trim()
        val password = passwordInput.text.toString()

        when {
            rawServer.isEmpty() -> {
                showError(getString(R.string.tv_login_err_server_empty))
                serverInput.requestFocus()
                return
            }
            username.isEmpty() -> {
                showError(getString(R.string.tv_login_err_username_empty))
                usernameInput.requestFocus()
                return
            }
            password.isEmpty() -> {
                showError(getString(R.string.tv_login_err_password_empty))
                passwordInput.requestFocus()
                return
            }
        }

        setBusy(true)
        setStatus(getString(R.string.tv_login_probing), isError = false)

        lifecycleScope.launch {
            // probeSingleUrl 是同步方法，必须切到 IO 线程
            val probe = withContext(Dispatchers.IO) {
                services.resolver.probeSingleUrl(rawServer, "manual")
            }
            if (!probe.ok) {
                setBusy(false)
                showError(getString(R.string.tv_login_err_probe, probe.error.ifBlank { "未知错误" }))
                return@launch
            }

            services.prefs.manualServerUrl = probe.url
            services.prefs.lastActiveServerUrl = probe.url
            serverInput.setText(probe.url)

            setStatus(getString(R.string.tv_login_loading), isError = false)
            val result = runCatching { services.api.login(username, password) }
            setBusy(false)
            result.onSuccess { finishOk() }
                .onFailure { err ->
                    showError(getString(R.string.tv_login_err_login, err.message ?: "未知错误"))
                }
        }
    }

    private fun setBusy(value: Boolean) {
        busy = value
        loginBtn.isEnabled = !value
        loginBtn.text = if (value) {
            getString(R.string.tv_login_loading)
        } else {
            getString(R.string.tv_login_action)
        }
    }

    // ---------------------------------------------------------------------
    // 备选一：局域网扫码推送
    // ---------------------------------------------------------------------

    private fun setLanPanelVisible(visible: Boolean) {
        lanPanelVisible = visible
        lanPanel.visibility = if (visible) View.VISIBLE else View.GONE
        if (visible) startLanServer()
    }

    /** 启动局域网临时 HTTP，生成手机可扫的登录页二维码。 */
    private fun startLanServer() {
        pairingServer?.stop()
        val server = TvPairingServer(this) { payload -> handleLanPush(payload) }
        pairingServer = server
        val url = server.start()
        if (url.isNullOrBlank()) {
            lanUrlView.text = "未找到局域网 IPv4，请改用手填地址"
            return
        }
        lanUrlView.text = url
        lanImage.setImageBitmap(QrCodeGenerator.generateBitmap(url, 360))
    }

    /**
     * 手机网页点「确认登录」后的实际动作：探测地址 → 用手机提交的账号密码登录，
     * 结果既回显到电视状态行，也作为返回值回显到手机网页。
     */
    private fun handleLanPush(payload: TvPairingPayload): TvPushResult {
        val username = payload.username.trim()
        val password = payload.password
        postStatus("收到手机提交，正在连接…", isError = false)

        if (username.isBlank() || password.isBlank()) {
            postStatus("手机端未填写账号或密码", isError = true)
            return TvPushResult(false, "请在手机上填写账号和密码后再点「确认登录」")
        }
        if (payload.subscriptionUrl.isNotBlank()) {
            services.prefs.subscriptionUrl = payload.subscriptionUrl
        }
        if (payload.authToken.isNotBlank()) {
            services.prefs.authToken = payload.authToken
        }

        return runBlocking {
            var base = payload.serverUrl.trim()
            if (base.isNotBlank()) {
                val probe = withContext(Dispatchers.IO) {
                    services.resolver.probeSingleUrl(base, "lan")
                }
                if (!probe.ok) {
                    val msg = probe.error.ifBlank { "未知错误" }
                    postStatus("手机提交的地址连不上：$msg", isError = true)
                    return@runBlocking TvPushResult(false, "无法连接服务器：$msg")
                }
                services.prefs.manualServerUrl = probe.url
                services.prefs.lastActiveServerUrl = probe.url
                base = probe.url
                mainHandler.post {
                    serverInput.setText(probe.url)
                    statusView.text = "已连接 $base"
                }
            } else {
                base = services.prefs.resolveEffectiveBaseUrl()
            }

            if (base.isBlank()) {
                postStatus("电视上没有可用的服务器地址", isError = true)
                return@runBlocking TvPushResult(false, "电视端还没有服务器地址，请在手机上填写后重试")
            }

            postStatus("正在用手机提交的账号登录…", isError = false)
            runCatching { services.api.login(username, password) }.fold(
                onSuccess = {
                    postStatus("手机扫码登录成功，正在进入首页", isError = false)
                    // 留一点时间把结果页回给手机，再关页面
                    mainHandler.postDelayed({ finishOk() }, 900)
                    TvPushResult(true, "电视已登录成功，正在进入首页")
                },
                onFailure = { err ->
                    val msg = err.message ?: "未知错误"
                    postStatus("扫码登录失败：$msg", isError = true)
                    TvPushResult(false, "登录失败：$msg")
                }
            )
        }
    }

    private fun postStatus(msg: String, isError: Boolean) {
        mainHandler.post { setStatus(msg, isError) }
    }

    // ---------------------------------------------------------------------
    // 状态展示
    // ---------------------------------------------------------------------

    private fun setStatus(msg: String, isError: Boolean) {
        statusView.text = msg
        val colorRes = if (isError) R.color.tv_error else R.color.tv_accent
        statusView.setTextColor(ContextCompat.getColor(this, colorRes))
    }

    private fun showError(msg: String) {
        setStatus(msg, isError = true)
    }

    private fun finishOk() {
        setResult(RESULT_OK)
        finish()
    }

    companion object {
        const val EXTRA_SHOW_LAN = "show_lan_manual"

        fun intent(context: Context, showLanManual: Boolean): Intent {
            return Intent(context, TvPairingActivity::class.java)
                .putExtra(EXTRA_SHOW_LAN, showLanManual)
        }

        fun start(context: Context, showLanManual: Boolean) {
            context.startActivity(intent(context, showLanManual))
        }
    }
}
