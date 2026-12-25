package com.mooncast.app.debug

import android.content.Context
import android.util.Log
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.CopyOnWriteArrayList

/**
 * 客户端诊断环形日志。不写口令 / Cookie / token 明文。
 * 我的页可一键复制，用来对照 TVBox 秒播 vs 本机 Source error。
 */
object DiagnosticLog {
    private const val TAG = "MoonCast"
    private const val MAX_LINES = 240
    private val lines = CopyOnWriteArrayList<String>()
    private val timeFmt = SimpleDateFormat("HH:mm:ss.SSS", Locale.US)
    private var file: File? = null

    fun init(context: Context) {
        file = File(context.applicationContext.filesDir, "mooncast-diag.log")
        i("boot", "diagnostic log ready")
    }

    fun i(scope: String, message: String) = append("I", scope, message)

    fun w(scope: String, message: String) = append("W", scope, message)

    fun e(scope: String, message: String, error: Throwable? = null) {
        val extra = error?.let { " | ${it.javaClass.simpleName}: ${it.message}" }.orEmpty()
        append("E", scope, message + extra)
        if (error != null) Log.e(TAG, "$scope $message", error)
    }

    fun snapshot(): String {
        val header = "月映诊断日志 ${timeFmt.format(Date())} 共 ${lines.size} 条\n"
        return header + lines.joinToString("\n")
    }

    fun redact(raw: String): String {
        if (raw.isBlank()) return raw
        return raw
            .replace(Regex("(?i)([?&]token=)[^&\\s]+"), "$1***")
            .replace(Regex("(?i)(Bearer )\\S+"), "$1***")
            .replace(Regex("(?i)(Cookie: )[^\\n]+"), "$1***")
            .replace(Regex("(?i)(passphrase|password|key)=[^&\\s]+"), "$1=***")
    }

    private fun append(level: String, scope: String, message: String) {
        val line = "${timeFmt.format(Date())} $level/$scope ${redact(message)}"
        lines.add(line)
        while (lines.size > MAX_LINES) {
            runCatching { lines.removeAt(0) }
        }
        if (level == "E") Log.e(TAG, "$scope $message") else Log.i(TAG, "$scope $message")
        val target = file ?: return
        runCatching {
            target.appendText(line + "\n", Charsets.UTF_8)
            if (target.length() > 256 * 1024) {
                val keep = target.readLines().takeLast(MAX_LINES).joinToString("\n", postfix = "\n")
                target.writeText(keep, Charsets.UTF_8)
            }
        }
    }
}
