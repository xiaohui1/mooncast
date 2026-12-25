package com.mooncast.app.update

import android.app.Activity
import android.graphics.Color
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import androidx.appcompat.app.AlertDialog
import androidx.core.view.setPadding
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.lifecycleScope
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.progressindicator.LinearProgressIndicator
import com.mooncast.app.data.PrefsStore
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import java.io.File
import java.text.DecimalFormat
import kotlin.math.roundToInt

class UpdateDialog(
    private val activity: Activity,
    private val prefs: PrefsStore,
    private val manager: AppUpdateManager,
    private val lifecycleOwner: LifecycleOwner
) {
    private var dialog: AlertDialog? = null
    private var downloadJob: Job? = null
    private var pendingApk: File? = null

    fun showAvailable(info: AppUpdateInfo) {
        dismiss()
        val df = DecimalFormat("#.##")
        val sizeMb = if (info.sizeBytes > 0) df.format(info.sizeBytes / 1024.0 / 1024.0) else "—"
        val body = buildString {
            appendLine("版本：${info.versionName}")
            appendLine("体积：${sizeMb} MB")
            appendLine()
            append(info.changelog.ifBlank { "修复与改进" })
        }
        val density = activity.resources.displayMetrics.density
        val padH = (24 * density).roundToInt()
        val padTop = (12 * density).roundToInt()
        val padBottom = (4 * density).roundToInt()
        val maxScrollHeight = (activity.resources.displayMetrics.heightPixels * 0.45f)
            .roundToInt()
            .coerceAtLeast((160 * density).roundToInt())
        val messageView = TextView(activity).apply {
            text = body
            textSize = 14f
            setLineSpacing(0f, 1.25f)
            setPadding(padH, padTop, padH, padBottom)
        }
        val scroll = object : ScrollView(activity) {
            override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
                val capped = MeasureSpec.makeMeasureSpec(maxScrollHeight, MeasureSpec.AT_MOST)
                super.onMeasure(widthMeasureSpec, capped)
            }
        }.apply {
            isVerticalScrollBarEnabled = true
            isScrollbarFadingEnabled = false
            addView(messageView)
        }
        val builder = MaterialAlertDialogBuilder(activity)
            .setTitle("发现新版本")
            .setView(scroll)
            .setPositiveButton("立即升级") { _, _ -> startDownload(info) }
        if (!info.force) {
            builder.setNegativeButton("稍后再说") { d, _ -> d.dismiss() }
                .setNeutralButton("忽略此版") { _, _ ->
                    prefs.ignoredUpdateVersionCode = info.versionCode
                }
        }
        dialog = builder.setCancelable(!info.force).show()
    }

    fun showFailed(message: String, onRetry: () -> Unit) {
        dismiss()
        dialog = MaterialAlertDialogBuilder(activity)
            .setTitle("更新失败")
            .setMessage(message)
            .setPositiveButton("重试") { _, _ -> onRetry() }
            .setNegativeButton("关闭", null)
            .show()
    }

    private fun startDownload(info: AppUpdateInfo) {
        dismiss()
        val root = LinearLayout(activity).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(48)
        }
        val progress = LinearProgressIndicator(activity).apply {
            isIndeterminate = info.sizeBytes <= 0
            max = 100
        }
        val status = TextView(activity)
        val detail = TextView(activity).apply { textSize = 13f }
        root.addView(progress)
        root.addView(status)
        root.addView(detail)
        dialog = MaterialAlertDialogBuilder(activity)
            .setTitle("正在下载")
            .setView(root)
            .setNegativeButton("取消") { _, _ ->
                downloadJob?.cancel()
                pendingApk?.delete()
                pendingApk = null
            }
            .setCancelable(false)
            .show()

        downloadJob = lifecycleOwner.lifecycleScope.launch {
            runCatching {
                val apk = manager.downloadApk(info) { p ->
                    activity.runOnUiThread {
                        if (info.sizeBytes > 0 || p.totalBytes > 0) {
                            progress.isIndeterminate = false
                            val total = (p.totalBytes.takeIf { it > 0 } ?: info.sizeBytes).coerceAtLeast(1)
                            val pct = ((p.downloadedBytes * 100) / total).toInt().coerceIn(0, 100)
                            progress.progress = pct
                            status.text = "已下载 $pct%"
                        } else {
                            progress.isIndeterminate = true
                            status.text = "已下载 ${formatMb(p.downloadedBytes)}"
                        }
                        val speed = formatMb(p.speedBytesPerSec)
                        detail.text = "${formatMb(p.downloadedBytes)} / ${formatMb(p.totalBytes)} · $speed MB/s"
                    }
                }
                pendingApk = apk
                activity.runOnUiThread { tryInstall(apk) }
            }.onFailure { e ->
                activity.runOnUiThread {
                    dismiss()
                    showFailed(e.message ?: "下载失败") { startDownload(info) }
                }
            }
        }
    }

    private fun tryInstall(apk: File) {
        if (!manager.canInstallPackages()) {
            dismiss()
            dialog = MaterialAlertDialogBuilder(activity)
                .setTitle("需要安装权限")
                .setMessage("请在系统设置中允许安装来自月映的更新")
                .setPositiveButton("去设置") { _, _ ->
                    activity.startActivity(manager.createUnknownSourcesIntent())
                }
                .setCancelable(false)
                .show()
            pendingApk = apk
            return
        }
        dismiss()
        manager.installApk(activity, apk)
    }

    fun onResumeRetryInstall() {
        val apk = pendingApk ?: return
        if (manager.canInstallPackages()) {
            manager.installApk(activity, apk)
            pendingApk = null
        }
    }

    fun dismiss() {
        downloadJob?.cancel()
        dialog?.dismiss()
        dialog = null
    }

    companion object {
        private fun formatMb(bytes: Long): String {
            if (bytes <= 0) return "0"
            return DecimalFormat("#.##").format(bytes / 1024.0 / 1024.0)
        }

        fun showUpToDateToast(activity: Activity, versionName: String) {
            android.widget.Toast.makeText(
                activity,
                "当前已是最新版本 v$versionName",
                android.widget.Toast.LENGTH_SHORT
            ).show()
        }
    }
}