/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 * Adapted from FongMi/TV dialog_subtitle_setting.xml（字号 + 偏移精简版）.
 * Modifications © MoonCast.
 */
package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.view.LayoutInflater
import android.widget.SeekBar
import android.widget.TextView
import com.mooncast.player.R
import java.util.Locale

object SubtitleSettingSheet {

    fun show(
        activity: Activity,
        textSizeSp: Float,
        offsetMs: Long,
        onSizeChanged: (Float) -> Unit,
        onOffsetChanged: (Long) -> Unit,
        onSearch: () -> Unit
    ) {
        val view = LayoutInflater.from(activity).inflate(R.layout.sheet_subtitle_tools, null)
        val seekSize = view.findViewById<SeekBar>(R.id.seek_subtitle_size)
        val txtSize = view.findViewById<TextView>(R.id.txt_subtitle_size)
        val txtOffset = view.findViewById<TextView>(R.id.txt_subtitle_offset)
        var size = textSizeSp.coerceIn(12f, 48f)
        var offset = offsetMs
        lateinit var dialog: Dialog

        fun render() {
            txtSize.text = "${size.toInt()}sp"
            txtOffset.text = String.format(Locale.US, "%+.1fs", offset / 1000.0)
        }

        seekSize.max = 36
        seekSize.progress = (size.toInt() - 12).coerceIn(0, 36)
        render()
        seekSize.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(seekBar: SeekBar?, progress: Int, fromUser: Boolean) {
                size = (12 + progress).toFloat()
                render()
                if (fromUser) onSizeChanged(size)
            }

            override fun onStartTrackingTouch(seekBar: SeekBar?) = Unit
            override fun onStopTrackingTouch(seekBar: SeekBar?) = Unit
        })

        fun bump(deltaMs: Long) {
            offset += deltaMs
            render()
            onOffsetChanged(offset)
        }

        view.findViewById<TextView>(R.id.btn_offset_minus_2).setOnClickListener { bump(-2_000) }
        view.findViewById<TextView>(R.id.btn_offset_minus_05).setOnClickListener { bump(-500) }
        view.findViewById<TextView>(R.id.btn_offset_plus_05).setOnClickListener { bump(500) }
        view.findViewById<TextView>(R.id.btn_offset_plus_2).setOnClickListener { bump(2_000) }
        view.findViewById<TextView>(R.id.btn_offset_reset).setOnClickListener {
            offset = 0L
            render()
            onOffsetChanged(0L)
        }
        view.findViewById<TextView>(R.id.btn_subtitle_search).setOnClickListener {
            dialog.dismiss()
            onSearch()
        }
        dialog = activity.showPlayerCard(view)
    }
}
