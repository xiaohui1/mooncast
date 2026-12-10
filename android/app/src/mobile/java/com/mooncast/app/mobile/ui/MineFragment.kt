package com.mooncast.app.mobile.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import com.google.android.material.button.MaterialButton
import com.google.android.material.button.MaterialButtonToggleGroup
import com.google.android.material.slider.Slider
import com.google.android.material.textfield.TextInputEditText
import com.mooncast.app.R
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.app.api.UserMe
import com.mooncast.app.mobile.MobileHost
import com.mooncast.app.mobile.toast
import com.mooncast.player.DecodeMode
import com.mooncast.player.PlayerKernel
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * 我的：账号、当前线路延迟、播放器偏好。
 * 禁止出现「选择客户端形态」或任何手机/TV 切换开关。
 */
class MineFragment : Fragment() {

    private val host: MobileHost get() = requireActivity() as MobileHost

    private lateinit var accountName: TextView
    private lateinit var accountRole: TextView
    private lateinit var loginForm: View
    private lateinit var username: TextInputEditText
    private lateinit var password: TextInputEditText
    private lateinit var btnLogin: MaterialButton
    private lateinit var btnLogout: MaterialButton
    private lateinit var endpointUrl: TextView
    private lateinit var endpointLatency: TextView
    private lateinit var kernelGroup: MaterialButtonToggleGroup
    private lateinit var decodeGroup: MaterialButtonToggleGroup
    private lateinit var qualityGroup: MaterialButtonToggleGroup
    private lateinit var subSizeLabel: TextView
    private lateinit var subSizeSlider: Slider

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_mine, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        accountName = view.findViewById(R.id.account_name)
        accountRole = view.findViewById(R.id.account_role)
        loginForm = view.findViewById(R.id.login_form)
        username = view.findViewById(R.id.login_username)
        password = view.findViewById(R.id.login_password)
        btnLogin = view.findViewById(R.id.btn_login)
        btnLogout = view.findViewById(R.id.btn_logout)
        endpointUrl = view.findViewById(R.id.endpoint_url)
        endpointLatency = view.findViewById(R.id.endpoint_latency)
        kernelGroup = view.findViewById(R.id.kernel_group)
        decodeGroup = view.findViewById(R.id.decode_group)
        qualityGroup = view.findViewById(R.id.quality_group)
        subSizeLabel = view.findViewById(R.id.sub_size_label)
        subSizeSlider = view.findViewById(R.id.sub_size_slider)

        btnLogin.setOnClickListener { doLogin() }
        btnLogout.setOnClickListener {
            host.services.prefs.clearSession()
            bindAccount(null)
            requireContext().toast("已退出登录")
        }
        view.findViewById<View>(R.id.btn_server_config).setOnClickListener {
            ServerConfigActivity.start(requireContext())
        }
        view.findViewById<View>(R.id.btn_copy_logs).setOnClickListener {
            val cm = requireContext().getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
            cm.setPrimaryClip(ClipData.newPlainText("mooncast-diag", DiagnosticLog.snapshot()))
            requireContext().toast(getString(R.string.mobile_logs_copied))
        }

        bindPlayerPrefs()
        kernelGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            host.services.prefs.defaultPlayerKernel =
                if (checkedId == R.id.btn_kernel_mpv) PlayerKernel.MPV else PlayerKernel.EXO
        }
        decodeGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            host.services.prefs.decodeMode =
                if (checkedId == R.id.btn_decode_sw) DecodeMode.SOFTWARE else DecodeMode.HARDWARE
        }
        qualityGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            host.services.prefs.defaultQuality = when (checkedId) {
                R.id.btn_quality_4k -> "4k"
                R.id.btn_quality_1080p -> "1080p"
                else -> "original"
            }
        }
        subSizeSlider.addOnChangeListener { _, value, fromUser ->
            if (!fromUser) return@addOnChangeListener
            host.services.prefs.subtitleTextSizeSp = value
            subSizeLabel.text = getString(R.string.mobile_sub_size) + "  ${value.toInt()}sp"
        }
    }

    override fun onResume() {
        super.onResume()
        refreshAccount()
        refreshEndpoint()
        bindPlayerPrefs()
    }

    private fun bindPlayerPrefs() {
        val prefs = host.services.prefs
        kernelGroup.check(
            if (prefs.defaultPlayerKernel == PlayerKernel.MPV) R.id.btn_kernel_mpv else R.id.btn_kernel_exo
        )
        decodeGroup.check(
            if (prefs.decodeMode == DecodeMode.SOFTWARE) R.id.btn_decode_sw else R.id.btn_decode_hw
        )
        qualityGroup.check(
            when (prefs.defaultQuality) {
                "4k" -> R.id.btn_quality_4k
                "1080p" -> R.id.btn_quality_1080p
                else -> R.id.btn_quality_original
            }
        )
        val size = prefs.subtitleTextSizeSp.coerceIn(12f, 42f)
        subSizeSlider.value = size
        subSizeLabel.text = getString(R.string.mobile_sub_size) + "  ${size.toInt()}sp"
    }

    private fun refreshAccount() {
        viewLifecycleOwner.lifecycleScope.launch {
            val me = runCatching { host.services.api.me() }.getOrNull()
            bindAccount(me)
        }
    }

    private fun bindAccount(me: UserMe?) {
        val loggedIn = me?.authenticated == true
        if (loggedIn) {
            accountName.text = me?.displayName?.ifBlank { me.username } ?: me?.username.orEmpty()
            accountRole.text = me?.role.orEmpty()
            loginForm.visibility = View.GONE
            btnLogout.visibility = View.VISIBLE
        } else {
            accountName.text = getString(R.string.mobile_guest)
            accountRole.text = "登录后可同步影库与观看历史"
            loginForm.visibility = View.VISIBLE
            btnLogout.visibility = View.GONE
        }
    }

    private fun refreshEndpoint() {
        val url = host.services.prefs.resolveEffectiveBaseUrl()
        endpointUrl.text = url.ifBlank { getString(R.string.mobile_offline) }
        if (url.isBlank()) {
            endpointLatency.text = getString(R.string.mobile_offline)
            return
        }
        viewLifecycleOwner.lifecycleScope.launch {
            val probe = host.services.resolver.probeSingleUrlAsync(url, "active")
            endpointLatency.text = if (probe.ok) {
                getString(R.string.mobile_latency_ok, probe.latencyMs.toInt())
            } else {
                probe.error.ifBlank { getString(R.string.mobile_offline) }
            }
            endpointLatency.setTextColor(
                resources.getColor(
                    if (probe.ok) R.color.mobile_accent else R.color.mobile_error,
                    requireContext().theme
                )
            )
        }
    }

    private fun doLogin() {
        val user = username.text?.toString()?.trim().orEmpty()
        val pass = password.text?.toString().orEmpty()
        if (user.isEmpty() || pass.isEmpty()) {
            requireContext().toast("请输入用户名和密码")
            return
        }
        btnLogin.isEnabled = false
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.login(user, pass) }
                .onSuccess { me ->
                    password.setText("")
                    bindAccount(me)
                    requireContext().toast("登录成功")
                }
                .onFailure { requireContext().toast(it.message ?: "登录失败") }
            btnLogin.isEnabled = true
        }
    }
}
