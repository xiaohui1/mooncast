/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Adapted from FongMi/TV mobile VideoActivity HUD 交互（触控、锁屏、底栏纯文字控制）.
 * Modifications © MoonCast.
 */
package com.mooncast.player.ui

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.SeekBar
import android.widget.TextView
import androidx.core.view.isVisible
import androidx.fragment.app.FragmentActivity
import com.mooncast.player.PlayerEngine
import com.mooncast.player.R
import com.mooncast.player.TrackKind
import com.mooncast.player.gesture.PlayerGestureController

/**
 * 1:1 复刻 FongMi Mobile（图 4）触控 HUD。
 */
class MobileVodController(
    activity: FragmentActivity,
    private val overlay: ViewGroup
) : BasePlayerController(activity) {

    private val root: View = LayoutInflater.from(activity)
        .inflate(R.layout.view_player_mobile_control, overlay, true)
        .let { overlay.findViewById(R.id.mobile_root) }

    private val btnBack: ImageView = root.findViewById(R.id.btn_back)
    private val btnCast: ImageView = root.findViewById(R.id.btn_cast)
    private val btnInfo: ImageView = root.findViewById(R.id.btn_info)
    private val btnStar: ImageView = root.findViewById(R.id.btn_star)
    private val btnHide: ImageView = root.findViewById(R.id.btn_hide)
    private val btnLock: ImageView = root.findViewById(R.id.btn_lock)
    private val btnRotate: ImageView = root.findViewById(R.id.btn_rotate)
    private val btnUnlock: ImageView = root.findViewById(R.id.btn_unlock)
    private val btnRefresh: TextView = root.findViewById(R.id.btn_refresh)
    private val btnQuality: TextView = root.findViewById(R.id.btn_quality)
    private val btnSubtitle: TextView = root.findViewById(R.id.btn_subtitle)
    private val btnAudio: TextView = root.findViewById(R.id.btn_audio)
    private val btnVideo: TextView = root.findViewById(R.id.btn_video)
    private val btnEpisode: TextView = root.findViewById(R.id.btn_episode)
    private val gestureCapsule: View = root.findViewById(R.id.gesture_capsule)
    private val imgGesture: ImageView = root.findViewById(R.id.img_gesture)
    private val txtGesture: TextView = root.findViewById(R.id.txt_gesture)
    private val hideGesture = Runnable { gestureCapsule.isVisible = false }

    private var gestureController: PlayerGestureController? = null

    init {
        txtTitle = root.findViewById(R.id.txt_title)
        txtResolution = root.findViewById(R.id.txt_resolution)
        txtClock = root.findViewById(R.id.txt_clock)
        txtBattery = root.findViewById(R.id.txt_battery)
        imgBattery = root.findViewById(R.id.img_battery)
        txtPosition = root.findViewById(R.id.txt_position)
        txtDuration = root.findViewById(R.id.txt_duration)
        txtNetSpeed = root.findViewById(R.id.txt_net_speed)
        txtSubtitle = root.findViewById(R.id.txt_subtitle)
        seekBar = root.findViewById(R.id.seek_bar)
        progressLoading = root.findViewById(R.id.progress_loading)
        btnPlay = root.findViewById(R.id.btn_play)
        btnPrev = root.findViewById(R.id.btn_prev)
        btnNext = root.findViewById(R.id.btn_next)
        btnKernel = root.findViewById(R.id.btn_kernel)
        btnDecode = root.findViewById(R.id.btn_decode)
        btnSpeed = root.findViewById(R.id.btn_speed)
        btnAspect = root.findViewById(R.id.btn_aspect)
        btnLoop = root.findViewById(R.id.btn_loop)
        controlTop = root.findViewById(R.id.control_top)
        controlCenter = root.findViewById(R.id.control_center)
        controlBottom = root.findViewById(R.id.control_bottom)
        controlRight = root.findViewById(R.id.right) ?: root.findViewById(R.id.right_rail)
        telemetryPill = root.findViewById(R.id.telemetry_pill)
        txtTelemetryPill = root.findViewById(R.id.txt_telemetry_pill)
        telemetryCard = root.findViewById(R.id.telemetry_card)
        txtTmContainer = root.findViewById(R.id.txt_tm_container)
        txtTmRes = root.findViewById(R.id.txt_tm_res)
        txtTmBitrate = root.findViewById(R.id.txt_tm_bitrate)
        txtTmSize = root.findViewById(R.id.txt_tm_size)
        txtTmBuffer = root.findViewById(R.id.txt_tm_buffer)
        txtTmVcodec = root.findViewById(R.id.txt_tm_vcodec)
        txtTmAcodec = root.findViewById(R.id.txt_tm_acodec)
        txtTmDecode = root.findViewById(R.id.txt_tm_decode)
        txtTmMode = root.findViewById(R.id.txt_tm_mode)
        applyWindowInsets(root)
        bindClicks()
        bindSeek()
    }

    override fun bind(engine: PlayerEngine, callbacks: Callbacks) {
        super.bind(engine, callbacks)
        attachGestures()
        // EXO 已通过 PlayerView.subtitleView 原生渲染文字与 PGS 蓝光图形字幕，
        // 严禁再用 txtSubtitle 重复绘制 onCues，彻底杜绝上下双重叠影字幕。
        txtSubtitle?.text = ""
        txtSubtitle?.isVisible = false
        if (engine is com.mooncast.player.engine.ExoEngine) {
            engine.onCues = null
        }
    }

    fun setStarIcon(starred: Boolean) {
        setStarred(starred)
        btnStar.setImageResource(if (starred) R.drawable.ic_control_star_on else R.drawable.ic_control_star)
    }

    fun showGesture(text: String, iconRes: Int) {
        imgGesture.setImageResource(iconRes)
        txtGesture.text = text
        gestureCapsule.isVisible = true
        handler.removeCallbacks(hideGesture)
        handler.postDelayed(hideGesture, 800)
    }

    private fun bindClicks() {
        btnBack.setOnClickListener { callbacks?.onBack() }
        telemetryPill?.setOnClickListener {
            val card = telemetryCard ?: return@setOnClickListener
            val show = !card.isVisible
            card.isVisible = show
            if (show) {
                engine?.getMediaInfo()?.let { applyMediaInfo(it) }
                refreshProgress()
                scheduleHide()
            }
        }
        telemetryCard?.setOnClickListener { telemetryCard?.isVisible = false }
        btnCast.setOnClickListener { callbacks?.onCast() }
        btnInfo.setOnClickListener { showMediaInfo() }
        btnStar.setOnClickListener {
            callbacks?.onStar()
        }
        btnHide.setOnClickListener { setHudVisible(false) }
        btnLock.setOnClickListener { setLocked(true) }
        btnUnlock.setOnClickListener { setLocked(false) }
        btnRotate.setOnClickListener { callbacks?.onRotate() }
        btnPlay?.setOnClickListener { onPlayPause() }
        btnPrev?.setOnClickListener { callbacks?.onPrev() }
        btnNext?.setOnClickListener { callbacks?.onNext() }
        btnKernel?.setOnClickListener {
            engine?.kernel?.let { callbacks?.onKernelToggle(it) }
        }
        btnDecode?.setOnClickListener { toggleDecode() }
        btnSpeed?.setOnClickListener { cycleSpeed() }
        btnAspect?.setOnClickListener { cycleAspect() }
        btnRefresh.setOnClickListener { callbacks?.onRefresh() }
        btnLoop?.setOnClickListener { toggleLoop() }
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

            override fun onStartTrackingTouch(seekBar: SeekBar?) {
                onSeekStart()
            }

            override fun onStopTrackingTouch(seekBar: SeekBar?) {
                onSeekStop(seekBar?.progress ?: 0)
            }
        })
    }

    private fun attachGestures() {
        val player = engine ?: return
        gestureController = PlayerGestureController(
            context = activity,
            window = activity.window,
            callbacks = object : PlayerGestureController.Callbacks {
                override fun currentPositionMs(): Long = player.getCurrentPositionMs()
                override fun durationMs(): Long = player.getDurationMs()
                override fun onSeekPreview(targetMs: Long, deltaMs: Long) {
                    val sign = if (deltaMs >= 0) "+" else "-"
                    val abs = kotlin.math.abs(deltaMs)
                    showGesture(
                        "${formatTime(targetMs)}  $sign${formatTime(abs)}",
                        if (deltaMs >= 0) R.drawable.ic_widget_forward else R.drawable.ic_widget_rewind
                    )
                    seekToPreview(targetMs)
                }

                override fun onSeekConfirm(targetMs: Long) {
                    player.seekTo(targetMs)
                    gestureCapsule.isVisible = false
                }

                override fun onBrightness(percent: Int) {
                    showGesture(
                        activity.getString(R.string.player_brightness, percent),
                        R.drawable.ic_widget_bright
                    )
                }

                override fun onVolume(percent: Int) {
                    showGesture(
                        activity.getString(R.string.player_volume, percent),
                        R.drawable.ic_widget_volume
                    )
                }

                override fun onLongPressSpeed(active: Boolean) {
                    onLongPressSpeedInternal(active)
                    if (active) {
                        showGesture(activity.getString(R.string.player_speed_boost), R.drawable.ic_widget_forward)
                    } else {
                        gestureCapsule.isVisible = false
                    }
                }

                override fun onDoubleTapPlayPause() = onPlayPause()
                override fun onSingleTapToggleHud() = toggleHud()
                override fun isLocked(): Boolean = locked
            }
        )
        overlay.setOnTouchListener(gestureController)
        if (overlay is FrameLayout) {
            overlay.isClickable = true
        }
    }

    private fun onLongPressSpeedInternal(active: Boolean) {
        super.onLongPressSpeed(active)
    }

    override fun release() {
        overlay.setOnTouchListener(null)
        gestureController = null
        super.release()
    }

    private fun setLocked(lock: Boolean) {
        locked = lock
        btnUnlock.isVisible = lock
        btnLock.setImageResource(if (lock) R.drawable.ic_control_lock else R.drawable.ic_control_lock_off)
        if (lock) {
            controlTop?.visibility = View.GONE
            controlCenter?.visibility = View.GONE
            controlBottom?.visibility = View.GONE
            controlRight?.visibility = View.GONE
            hudVisible = false
        } else {
            setHudVisible(true)
        }
    }
}
