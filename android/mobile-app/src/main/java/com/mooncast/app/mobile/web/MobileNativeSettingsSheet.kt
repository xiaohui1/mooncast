package com.mooncast.app.mobile.web

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.view.LayoutInflater
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.google.android.material.bottomsheet.BottomSheetDialog
import com.google.android.material.button.MaterialButton
import com.google.android.material.button.MaterialButtonToggleGroup
import com.mooncast.app.BuildConfig
import com.mooncast.app.R
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.app.mobile.MobileServices
import com.mooncast.app.mobile.ui.ServerConfigActivity
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import com.mooncast.player.DecodeMode
import com.mooncast.player.PlayerKernel
import com.mooncast.player.engine.DolbyVisionPolicy
import kotlinx.coroutines.launch

/**
 * Web 端「客户端设置」对应的原生底部弹窗（XML 分组卡片）。
 */
object MobileNativeSettingsSheet {

    fun show(
        activity: AppCompatActivity,
        services: MobileServices,
        updateManager: AppUpdateManager,
        updateDialog: UpdateDialog,
    ) {
        val prefs = services.prefs
        val sheet = BottomSheetDialog(activity)
        val root = LayoutInflater.from(activity).inflate(R.layout.sheet_mobile_native_settings, null, false)
        sheet.setContentView(root)

        val lineUrl = root.findViewById<TextView>(R.id.settings_line_url)
        val lineLatency = root.findViewById<TextView>(R.id.settings_line_latency)
        val kernelGroup = root.findViewById<MaterialButtonToggleGroup>(R.id.settings_kernel_group)
        val decodeGroup = root.findViewById<MaterialButtonToggleGroup>(R.id.settings_decode_group)
        val qualityGroup = root.findViewById<MaterialButtonToggleGroup>(R.id.settings_quality_group)
        val kernelLabel = root.findViewById<TextView>(R.id.settings_kernel_label)
        val decodeLabel = root.findViewById<TextView>(R.id.settings_decode_label)
        val dvLabel = root.findViewById<TextView>(R.id.settings_dv_label)
        val colorToneLabel = root.findViewById<TextView>(R.id.settings_color_tone_label)
        val threadsLabel = root.findViewById<TextView>(R.id.settings_threads_label)
        val updateBtn = root.findViewById<MaterialButton>(R.id.settings_check_update)

        updateBtn.text = "检查在线更新（当前 v${BuildConfig.VERSION_NAME}）"

        fun formatProxyThreadsLabel(): String {
            val saved = prefs.proxyThreads
            val eff = prefs.effectiveProxyThreads(activity)
            return if (saved <= 0) {
                "并发拉流线程：自动（当前 ${eff} 线程，点击切换）"
            } else {
                "并发拉流线程：${saved} 线程（点击切换）"
            }
        }

        fun bindPlayerPrefs() {
            kernelLabel.text = activity.getString(R.string.mobile_kernel)
            decodeLabel.text = activity.getString(R.string.mobile_decode)
            dvLabel.text = "杜比视界：${prefs.dolbyVisionPolicy.label()}"
            colorToneLabel.text = "MPV 色彩映射：${prefs.colorToneMode.label}（点击切换对比）"
            threadsLabel.text = formatProxyThreadsLabel()
            kernelGroup.check(
                if (prefs.defaultPlayerKernel == PlayerKernel.MPV) R.id.settings_kernel_mpv else R.id.settings_kernel_exo
            )
            decodeGroup.check(
                if (prefs.decodeMode == DecodeMode.SOFTWARE) R.id.settings_decode_sw else R.id.settings_decode_hw
            )
            qualityGroup.check(
                when (prefs.defaultQuality) {
                    "4k" -> R.id.settings_quality_4k
                    "1080p" -> R.id.settings_quality_1080p
                    else -> R.id.settings_quality_original
                }
            )
        }
        bindPlayerPrefs()

        kernelGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            prefs.defaultPlayerKernel =
                if (checkedId == R.id.settings_kernel_mpv) PlayerKernel.MPV else PlayerKernel.EXO
        }
        decodeGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            prefs.decodeMode =
                if (checkedId == R.id.settings_decode_sw) DecodeMode.SOFTWARE else DecodeMode.HARDWARE
        }
        qualityGroup.addOnButtonCheckedListener { _, checkedId, isChecked ->
            if (!isChecked) return@addOnButtonCheckedListener
            prefs.defaultQuality = when (checkedId) {
                R.id.settings_quality_4k -> "4k"
                R.id.settings_quality_1080p -> "1080p"
                else -> "original"
            }
        }
        dvLabel.setOnClickListener {
            prefs.dolbyVisionPolicy = prefs.dolbyVisionPolicy.next()
            bindPlayerPrefs()
        }
        colorToneLabel.setOnClickListener {
            prefs.colorToneMode = prefs.colorToneMode.toggle()
            bindPlayerPrefs()
        }
        threadsLabel.setOnClickListener {
            val cycle = intArrayOf(0, 4, 6, 8, 12)
            val idx = cycle.indexOf(prefs.proxyThreads)
            prefs.proxyThreads = cycle[(idx + 1) % cycle.size]
            bindPlayerPrefs()
        }

        root.findViewById<MaterialButton>(R.id.settings_switch_line).setOnClickListener {
            sheet.dismiss()
            activity.startActivity(Intent(activity, ServerConfigActivity::class.java))
        }

        root.findViewById<MaterialButton>(R.id.settings_copy_logs).setOnClickListener {
            val cm = activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
            cm.setPrimaryClip(ClipData.newPlainText("mooncast-diag", DiagnosticLog.snapshot()))
            Toast.makeText(activity, R.string.mobile_logs_copied, Toast.LENGTH_SHORT).show()
        }

        fun bindLine() {
            val url = prefs.resolveEffectiveBaseUrl().ifBlank { "未连接" }
            lineUrl.text = url
            lineLatency.text = "测速中…"
            activity.lifecycleScope.launch {
                val probe = services.resolver.probeSingleUrlAsync(prefs.resolveEffectiveBaseUrl())
                if (probe.ok) {
                    lineLatency.text = "已连通 · ${probe.latencyMs}ms"
                    lineLatency.setTextColor(activity.getColor(R.color.mobile_verified))
                } else {
                    lineLatency.text = probe.error.ifBlank { activity.getString(R.string.mobile_offline) }
                    lineLatency.setTextColor(activity.getColor(R.color.mobile_error))
                }
            }
        }
        bindLine()

        updateBtn.setOnClickListener {
            activity.lifecycleScope.launch {
                when (val result = updateManager.check(manual = true)) {
                    is UpdateCheckResult.Available -> updateDialog.showAvailable(result.info)
                    is UpdateCheckResult.UpToDate -> {
                        val msg = result.note?.let { "$it（v${result.currentVersionName}）" }
                            ?: "当前已是最新版本 v${result.currentVersionName}"
                        Toast.makeText(activity, msg, Toast.LENGTH_SHORT).show()
                    }
                    is UpdateCheckResult.Failed ->
                        updateDialog.showFailed(result.message) { updateBtn.performClick() }
                }
            }
        }

        sheet.show()
    }
}

private fun DolbyVisionPolicy.label(): String = when (this) {
    DolbyVisionPolicy.AUTO -> "自动"
    DolbyVisionPolicy.COMPAT_MPV -> "兼容优先 MPV"
    DolbyVisionPolicy.NATIVE_EXO -> "真杜比 EXO"
}

private fun DolbyVisionPolicy.next(): DolbyVisionPolicy = when (this) {
    DolbyVisionPolicy.AUTO -> DolbyVisionPolicy.COMPAT_MPV
    DolbyVisionPolicy.COMPAT_MPV -> DolbyVisionPolicy.NATIVE_EXO
    DolbyVisionPolicy.NATIVE_EXO -> DolbyVisionPolicy.AUTO
}