/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Adapted from FongMi/TV leanback VideoActivity HUD（方向键快进退、菜单键抽屉、焦点控制）.
 * Modifications © MoonCast.
 */
package com.mooncast.app.tv.player

import android.view.KeyEvent
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.SeekBar
import android.widget.TextView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import androidx.fragment.app.FragmentActivity
import com.mooncast.app.R
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.TrackKind
import com.mooncast.player.engine.ExoEngine
import com.mooncast.player.ui.BasePlayerController

/**
 * 1:1 复刻 FongMi Leanback 遥控器 HUD（独立归属 `:tv-app`）。
 *
 * 确认键播放/暂停，左右短按 ±10s，长按连进退，菜单键/下键呼出底栏。
 * 片头/片尾跳过按钮与提示仅存在于 TV 端控制器。
 */
class TvVodController(
    activity: FragmentActivity,
    private val overlay: ViewGroup
) : BasePlayerController(activity) {

    interface TvSkipCallbacks {
        fun onSkipIntro()
        fun onSkipOutro()
        fun onClearSkipMarks()
    }

    var skipCallbacks: TvSkipCallbacks? = null

    private val root: View = LayoutInflater.from(activity)
        .inflate(R.layout.view_player_tv_control, overlay, true)
        .let { overlay.findViewById(R.id.tv_root) }

    private val btnRefresh: TextView = root.findViewById(R.id.btn_refresh)
    private val btnQuality: TextView = root.findViewById(R.id.btn_quality)
    private val btnSubtitle: TextView = root.findViewById(R.id.btn_subtitle)
    private val btnAudio: TextView = root.findViewById(R.id.btn_audio)
    private val btnVideo: TextView = root.findViewById(R.id.btn_video)
    private val btnEpisode: TextView = root.findViewById(R.id.btn_episode)
    private val btnSkipIntro: TextView = root.findViewById(R.id.btn_skip_intro)
    private val btnSkipOutro: TextView = root.findViewById(R.id.btn_skip_outro)
    private val btnSkipClear: TextView = root.findViewById(R.id.btn_skip_clear)
    private val txtGesture: TextView = root.findViewById(R.id.txt_gesture)
    private val hideGesture = Runnable { txtGesture.isVisible = false }

    private var skipIntroSec: Double = 0.0
    private var skipOutroSec: Double = 0.0
    private var keyRepeatStartedAt: Long = 0L

    /** 焦点是否停在底部操作条（音轨 / 选集 / 清晰度 …）上。 */
    private var actionFocused: Boolean = false
    private var controlTopInset: Int = -1
    private var controlBottomInset: Int = -1

    private val actionViews: List<View> by lazy {
        listOfNotNull(
            btnKernel, btnDecode, btnSpeed, btnAspect, btnRefresh, btnLoop,
            btnSkipIntro, btnSkipOutro, btnSkipClear,
            btnQuality, btnSubtitle, btnAudio, btnVideo, btnEpisode
        )
    }

    init {
        txtTitle = root.findViewById(R.id.txt_title)
        txtResolution = root.findViewById(R.id.txt_resolution)
        txtClock = root.findViewById(R.id.txt_clock)
        txtPosition = root.findViewById(R.id.txt_position)
        txtDuration = root.findViewById(R.id.txt_duration)
        txtNetSpeed = root.findViewById(R.id.txt_net_speed)
        txtSubtitle = root.findViewById(R.id.txt_subtitle)
        seekBar = root.findViewById(R.id.seek_bar)
        progressLoading = root.findViewById(R.id.progress_loading)
        btnKernel = root.findViewById(R.id.btn_kernel)
        btnDecode = root.findViewById(R.id.btn_decode)
        btnSpeed = root.findViewById(R.id.btn_speed)
        btnAspect = root.findViewById(R.id.btn_aspect)
        btnLoop = root.findViewById(R.id.btn_loop)
        controlTop = root.findViewById(R.id.control_top)
        controlBottom = root.findViewById(R.id.control_bottom)
        applyWindowInsets(root)
        bindClicks()
        bindSeek()
        bindActionFocus()
        refreshSkipLabels()
        root.isFocusableInTouchMode = true
        root.requestFocus()
    }

    /** 记录操作条焦点，焦点在操作条上时不抢遥控器方向键与确认键。 */
    private fun bindActionFocus() {
        val listener = View.OnFocusChangeListener { _, _ ->
            actionFocused = actionViews.any { it.isFocused }
            if (actionFocused) setHudVisible(true)
        }
        actionViews.forEach { it.setOnFocusChangeListener(listener) }
    }

    override fun canAutoHideHud(): Boolean = !actionFocused

    override fun applyWindowInsets(root: View) {
        ViewCompat.setOnApplyWindowInsetsListener(root) { _, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            // TV 沉浸式全屏下保留原有 XML padding，状态栏 insets 只做叠加，避免顶部标题被裁切
            controlTop?.let { top ->
                if (controlTopInset < 0) controlTopInset = top.paddingTop
                val padTop = controlTopInset + bars.top
                if (top.paddingTop != padTop) {
                    top.setPadding(top.paddingLeft, padTop, top.paddingRight, top.paddingBottom)
                }
            }
            controlBottom?.let { bottom ->
                if (controlBottomInset < 0) controlBottomInset = bottom.paddingBottom
                bottom.setPadding(
                    bottom.paddingLeft,
                    bottom.paddingTop,
                    bottom.paddingRight,
                    controlBottomInset + bars.bottom
                )
            }
            insets
        }
        root.requestApplyInsets()
    }

    override fun bind(engine: PlayerEngine, callbacks: Callbacks) {
        super.bind(engine, callbacks)
        refreshSkipLabels()
        // EXO 已通过 PlayerView.subtitleView 渲染文字与 PGS 字幕，移除重复 txtSubtitle 叠加。
        txtSubtitle?.text = ""
        txtSubtitle?.isVisible = false
        if (engine is ExoEngine) {
            engine.onCues = null
        }
    }

    fun setSkipMarks(introSec: Double, outroSec: Double) {
        skipIntroSec = introSec.coerceAtLeast(0.0)
        skipOutroSec = outroSec.coerceAtLeast(0.0)
        refreshSkipLabels()
    }

    private fun refreshSkipLabels() {
        val hasIntro = skipIntroSec > 0.5
        val hasOutro = skipOutroSec > 0.5
        btnSkipIntro.text = if (hasIntro) {
            activity.getString(R.string.player_skip_intro_label, formatTime((skipIntroSec * 1000).toLong()))
        } else {
            activity.getString(R.string.player_skip_intro)
        }
        btnSkipOutro.text = if (hasOutro) {
            activity.getString(R.string.player_skip_outro_label, formatTime((skipOutroSec * 1000).toLong()))
        } else {
            activity.getString(R.string.player_skip_outro)
        }
        btnSkipClear.isVisible = hasIntro || hasOutro
    }

    fun showHint(text: String) {
        txtGesture.text = text
        txtGesture.isVisible = true
        handler.removeCallbacks(hideGesture)
        handler.postDelayed(hideGesture, 1200)
    }

    /**
     * 由宿主 Activity 在 dispatchKeyEvent / onKeyDown 中转发。
     * @return true 表示已消费。
     */
    fun onKeyEvent(event: KeyEvent): Boolean {
        if (event.action != KeyEvent.ACTION_DOWN && event.action != KeyEvent.ACTION_UP) {
            return false
        }
        if (event.action == KeyEvent.ACTION_UP) {
            keyRepeatStartedAt = 0L
            // 操作条上的确认键已在下按时直接触发点击，抬起不再交给焦点项，避免重复触发
            if (hudVisible && actionFocused &&
                (event.keyCode == KeyEvent.KEYCODE_DPAD_CENTER || event.keyCode == KeyEvent.KEYCODE_ENTER)
            ) {
                return true
            }
            return false
        }
        // 焦点在底部操作条上时，方向键交给焦点系统、确认键交给按钮自己，
        // 否则左右会被当成快进快退、确认会被当成播放暂停，操作项永远点不动。
        if (hudVisible && actionFocused) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_LEFT,
                KeyEvent.KEYCODE_DPAD_RIGHT -> return false
                KeyEvent.KEYCODE_DPAD_DOWN -> return true
                KeyEvent.KEYCODE_DPAD_CENTER,
                KeyEvent.KEYCODE_ENTER -> {
                    // 直接触发焦点项点击：走系统默认链路在部分固件上不会回调 onClick
                    if (event.repeatCount == 0) {
                        actionViews.firstOrNull { it.isFocused }?.performClick()
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_UP -> {
                    setHudVisible(false)
                    root.requestFocus()
                    return true
                }
                KeyEvent.KEYCODE_BACK -> {
                    setHudVisible(false)
                    root.requestFocus()
                    return true
                }
            }
        }
        when (event.keyCode) {
            KeyEvent.KEYCODE_DPAD_CENTER,
            KeyEvent.KEYCODE_ENTER,
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE -> {
                if (event.repeatCount == 0) {
                    if (!hudVisible) setHudVisible(true)
                    onPlayPause()
                }
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PLAY -> {
                engine?.play()
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PAUSE -> {
                engine?.pause()
                return true
            }
            KeyEvent.KEYCODE_DPAD_LEFT,
            KeyEvent.KEYCODE_MEDIA_REWIND -> {
                seekByKey(-PlayerConfig.SEEK_STEP_MS, event)
                return true
            }
            KeyEvent.KEYCODE_DPAD_RIGHT,
            KeyEvent.KEYCODE_MEDIA_FAST_FORWARD -> {
                seekByKey(PlayerConfig.SEEK_STEP_MS, event)
                return true
            }
            KeyEvent.KEYCODE_DPAD_DOWN,
            KeyEvent.KEYCODE_MENU -> {
                setHudVisible(true)
                btnAudio.requestFocus()
                return true
            }
            KeyEvent.KEYCODE_DPAD_UP -> {
                setHudVisible(true)
                return true
            }
            KeyEvent.KEYCODE_BACK -> {
                if (hudVisible) {
                    setHudVisible(false)
                    return true
                }
                callbacks?.onBack()
                return true
            }
            KeyEvent.KEYCODE_INFO -> {
                showMediaInfo()
                return true
            }
        }
        return false
    }

    private fun seekByKey(deltaMs: Long, event: KeyEvent) {
        if (!hudVisible) setHudVisible(true)
        val multiplier = if (event.repeatCount > 0) 3 else 1
        val target = (engine?.getCurrentPositionMs() ?: 0L) + deltaMs * multiplier
        engine?.seekTo(target)
        val sign = if (deltaMs >= 0) "+" else ""
        txtGesture.text = "$sign${deltaMs * multiplier / 1000}s"
        txtGesture.isVisible = true
        handler.removeCallbacks(hideGesture)
        handler.postDelayed(hideGesture, 600)
        scheduleHide()
    }

    private fun bindClicks() {
        btnKernel?.setOnClickListener { engine?.kernel?.let { callbacks?.onKernelToggle(it) } }
        btnDecode?.setOnClickListener { toggleDecode() }
        btnSpeed?.setOnClickListener { cycleSpeed() }
        btnAspect?.setOnClickListener { cycleAspect() }
        btnRefresh.setOnClickListener { callbacks?.onRefresh() }
        btnLoop?.setOnClickListener { toggleLoop() }
        btnSkipIntro.setOnClickListener { skipCallbacks?.onSkipIntro() }
        btnSkipOutro.setOnClickListener { skipCallbacks?.onSkipOutro() }
        btnSkipClear.setOnClickListener { skipCallbacks?.onClearSkipMarks() }
        btnQuality.setOnClickListener { callbacks?.onQuality() }
        btnSubtitle.setOnClickListener { showTracks(TrackKind.TEXT) }
        btnAudio.setOnClickListener { showTracks(TrackKind.AUDIO) }
        btnVideo.setOnClickListener { showTracks(TrackKind.VIDEO) }
        btnEpisode.setOnClickListener { callbacks?.onEpisode() }
    }

    private fun bindSeek() {
        seekBar?.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(seekBar: SeekBar?, progress: Int, fromUser: Boolean) {
                onSeekChanged(progress, fromUser)
            }

            override fun onStartTrackingTouch(seekBar: SeekBar?) = onSeekStart()
            override fun onStopTrackingTouch(seekBar: SeekBar?) = onSeekStop(seekBar?.progress ?: 0)
        })
    }
}
