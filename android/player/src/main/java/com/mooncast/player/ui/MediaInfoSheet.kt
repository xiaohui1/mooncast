/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 * Adapted from FongMi/TV dialog_info.xml. Modifications © MoonCast.
 */
package com.mooncast.player.ui

import android.app.Activity
import android.view.LayoutInflater
import android.widget.TextView
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.R
import java.util.Locale

object MediaInfoSheet {

    fun show(activity: Activity, info: MediaInfoSnapshot) {
        val view = LayoutInflater.from(activity).inflate(R.layout.sheet_media_info, null)
        view.findViewById<TextView>(R.id.txt_info_title).text =
            info.title.ifBlank { info.fileName }.ifBlank { activity.getString(R.string.player_media_info_title) }
        view.findViewById<TextView>(R.id.txt_info_body).text = buildBody(activity, info)
        activity.showPlayerCard(view)
    }

    private fun buildBody(activity: Activity, info: MediaInfoSnapshot): String {
        val rows = ArrayList<String>(12)
        fun add(labelRes: Int, value: String) {
            if (value.isNotBlank()) {
                rows += "${activity.getString(labelRes)}：${value}"
            }
        }
        if (info.fileName.isNotBlank() && info.fileName != info.title) {
            rows += info.fileName
        }
        add(
            R.string.player_info_resolution,
            if (info.width > 0 && info.height > 0) "${info.width} × ${info.height}" else ""
        )
        add(R.string.player_info_video_codec, info.videoCodec)
        add(R.string.player_info_audio_codec, info.audioCodec)
        if (info.frameRate > 0f) {
            add(R.string.player_info_frame_rate, String.format(Locale.US, "%.3f fps", info.frameRate))
        }
        if (info.bitrate > 0) {
            add(R.string.player_info_bitrate, formatBitrate(info.bitrate))
        }
        add(R.string.player_info_container, info.container)
        add(R.string.player_info_decoder_video, info.decoderVideo)
        add(R.string.player_info_decoder_audio, info.decoderAudio)
        add(R.string.player_info_stream, info.streamMode)
        add(R.string.player_info_kernel, info.kernel)
        add(R.string.player_info_decode, info.decodeMode)
        return rows.joinToString("\n")
    }

    private fun formatBitrate(bps: Long): String {
        return when {
            bps >= 1_000_000 -> String.format(Locale.US, "%.2f Mbps", bps / 1_000_000.0)
            bps >= 1000 -> "${bps / 1000} kbps"
            else -> "$bps bps"
        }
    }
}
