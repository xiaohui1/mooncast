/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 * Adapted from FongMi/TV dialog_track.xml 交互. Modifications © MoonCast.
 */
package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.core.view.isVisible
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.player.R
import com.mooncast.player.TrackItem
import com.mooncast.player.track.TrackFormatter

/**
 * 白底圆角音轨 / 视轨 / 字幕选择弹窗。
 */
object TrackBottomSheet {

    fun show(
        activity: Activity,
        title: String,
        tracks: List<TrackItem>,
        onSelected: (TrackItem) -> Unit,
        onNeedMpv: ((TrackItem) -> Unit)? = null,
        onSearch: (() -> Unit)? = null,
        onSettings: (() -> Unit)? = null
    ) {
        val view = LayoutInflater.from(activity).inflate(R.layout.sheet_track_selector, null)
        view.findViewById<TextView>(R.id.txt_sheet_title).text = title
        val btnSearch = view.findViewById<TextView>(R.id.btn_sheet_search)
        val btnSettings = view.findViewById<TextView>(R.id.btn_sheet_settings)
        val empty = view.findViewById<TextView>(R.id.txt_sheet_empty)
        lateinit var dialog: Dialog
        btnSearch.isVisible = onSearch != null
        btnSettings.isVisible = onSettings != null
        btnSearch.setOnClickListener {
            dialog.dismiss()
            onSearch?.invoke()
        }
        btnSettings.setOnClickListener {
            dialog.dismiss()
            onSettings?.invoke()
        }
        empty.isVisible = tracks.isEmpty()
        empty.text = activity.getString(R.string.player_track_empty)
        val recycler = view.findViewById<RecyclerView>(R.id.recycler_tracks)
        recycler.isVisible = tracks.isNotEmpty()
        recycler.layoutManager = LinearLayoutManager(activity)
        recycler.adapter = TrackAdapter(tracks) { item ->
            dialog.dismiss()
            if (!item.supported) {
                onNeedMpv?.invoke(item) ?: onSelected(item)
            } else {
                onSelected(item)
            }
        }
        dialog = activity.showPlayerCard(view)
    }

    private class TrackAdapter(
        private val items: List<TrackItem>,
        private val onClick: (TrackItem) -> Unit
    ) : RecyclerView.Adapter<TrackAdapter.Holder>() {

        override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
            val view = LayoutInflater.from(parent.context).inflate(R.layout.item_track, parent, false)
            return Holder(view)
        }

        override fun getItemCount(): Int = items.size

        override fun onBindViewHolder(holder: Holder, position: Int) {
            holder.bind(items[position], onClick)
        }

        class Holder(view: View) : RecyclerView.ViewHolder(view) {
            private val name: TextView = view.findViewById(R.id.txt_track_name)
            private val badge: TextView = view.findViewById(R.id.txt_track_badge)

            fun bind(item: TrackItem, onClick: (TrackItem) -> Unit) {
                name.text = item.displayName.removeSuffix(" ${TrackFormatter.UNSUPPORTED_HINT}").trim()
                badge.isVisible = !item.supported
                badge.text = TrackFormatter.UNSUPPORTED_HINT
                name.alpha = if (item.supported) 1f else 0.55f
                itemView.isSelected = item.selected
                itemView.setOnClickListener { onClick(item) }
            }
        }
    }
}
