package com.mooncast.app.ui

import android.app.Activity
import android.app.Dialog
import android.content.Context
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.ViewGroup
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import com.mooncast.app.api.EndpointResolver
import com.mooncast.app.data.PrefsStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * 极简兜底连接框：仅当自动订阅全部失效时由 Flavor 主页弹出。
 *
 * 默认只有「服务器地址」+「连接」。
 * 绝不出现「选择客户端形态」。
 */
class ServerFallbackDialog(
    context: Context,
    private val prefs: PrefsStore,
    private val resolver: EndpointResolver,
    private val initialReason: String = "",
    private val onConnected: (baseUrl: String) -> Unit
) : Dialog(context) {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private lateinit var statusView: TextView

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val rootCard = LinearLayout(context).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(44, 40, 44, 40)
            background = GradientDrawable().apply {
                setColor(Color.parseColor("#FFFFFF"))
                cornerRadius = 28f
                setStroke(2, Color.parseColor("#E2E8F0"))
            }
        }

        rootCard.addView(TextView(context).apply {
            text = "连接月映服务器"
            textSize = 20f
            setTextColor(Color.parseColor("#182032"))
        })

        statusView = TextView(context).apply {
            text = initialReason.ifBlank { "自动连接失败，请填写月映服务器地址" }
            textSize = 13f
            setTextColor(Color.parseColor("#5B677D"))
            setPadding(0, 10, 0, 20)
        }
        rootCard.addView(statusView)

        val serverInput = styledInput(
            "服务器地址（例如 http://192.168.x.x:5220）",
            prefs.manualServerUrl.ifBlank { prefs.lastActiveServerUrl }
        )
        rootCard.addView(serverInput)

        val btnConnect = styledButton("连接", "#2563EB")
        rootCard.addView(btnConnect)

        val scroll = ScrollView(context).apply { addView(rootCard) }
        setContentView(scroll)
        window?.setLayout(
            (context.resources.displayMetrics.widthPixels * 0.92f).toInt(),
            ViewGroup.LayoutParams.WRAP_CONTENT
        )
        window?.setBackgroundDrawableResource(android.R.color.transparent)

        btnConnect.setOnClickListener {
            val rawUrl = serverInput.text.toString().trim()
            if (rawUrl.isEmpty()) {
                setStatus("请输入月映服务器地址", isError = true)
                return@setOnClickListener
            }
            setStatus("正在检测 /api/v1/health ...", isError = false)
            btnConnect.isEnabled = false
            scope.launch {
                val probe = withContext(Dispatchers.IO) { resolver.probeSingleUrl(rawUrl, "manual") }
                btnConnect.isEnabled = true
                if (probe.ok) {
                    prefs.manualServerUrl = probe.url
                    prefs.lastActiveServerUrl = probe.url
                    dismiss()
                    onConnected(probe.url)
                } else {
                    setStatus("连接失败（${probe.error}）", isError = true)
                }
            }
        }
    }

    override fun onDetachedFromWindow() {
        super.onDetachedFromWindow()
        scope.cancel()
    }

    private fun setStatus(msg: String, isError: Boolean) {
        statusView.text = msg
        statusView.setTextColor(Color.parseColor(if (isError) "#DC2626" else "#2563EB"))
    }

    private fun styledInput(hintText: String, initial: String, isPassword: Boolean = false): EditText =
        EditText(context).apply {
            hint = hintText
            setText(initial)
            setTextColor(Color.parseColor("#182032"))
            setHintTextColor(Color.parseColor("#8D99AE"))
            textSize = 14f
            setPadding(24, 20, 24, 20)
            inputType = if (isPassword) {
                InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            } else {
                InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            }
            background = GradientDrawable().apply {
                setColor(Color.parseColor("#F5F7FC"))
                cornerRadius = 14f
                setStroke(1, Color.parseColor("#E2E8F0"))
            }
            layoutParams = LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = 12 }
        }

    companion object {
        fun show(
            activity: Activity,
            reason: String,
            onConnected: (baseUrl: String) -> Unit
        ) {
            val prefs = PrefsStore(activity)
            ServerFallbackDialog(
                context = activity,
                prefs = prefs,
                resolver = EndpointResolver(prefs),
                initialReason = reason,
                onConnected = onConnected
            ).apply {
                setCancelable(false)
                setCanceledOnTouchOutside(false)
                show()
            }
        }
    }

    private fun styledButton(label: String, hexColor: String): Button = Button(context).apply {
        text = label
        setTextColor(Color.WHITE)
        textSize = 15f
        gravity = Gravity.CENTER
        background = GradientDrawable().apply {
            setColor(Color.parseColor(hexColor))
            cornerRadius = 14f
        }
        layoutParams = LinearLayout.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.WRAP_CONTENT
        ).apply { bottomMargin = 8 }
    }
}
