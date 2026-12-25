package com.mooncast.app.mobile.ui.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.MediaEpisode

class EpisodeAdapter(
    private val onClick: (MediaEpisode, Int) -> Unit
) : RecyclerView.Adapter<EpisodeAdapter.Holder>() {

    private val items = mutableListOf<MediaEpisode>()
    private var selectedIndex: Int = -1

    fun submit(list: List<MediaEpisode>, selectedIndex: Int = -1) {
        items.clear()
        items.addAll(list)
        this.selectedIndex = selectedIndex
        notifyDataSetChanged()
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.mobile_item_episode, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        val label = when {
            item.title.isNotBlank() && !item.title.matches(Regex("^\\d+$")) -> item.title
            item.episodeNum > 0 -> String.format("%02d", item.episodeNum)
            else -> (position + 1).toString()
        }
        holder.label.text = label
        holder.itemView.isSelected = (position == selectedIndex)
        holder.label.isSelected = (position == selectedIndex)
        holder.itemView.setOnClickListener { onClick(item, position) }
    }

    override fun getItemCount(): Int = items.size

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val label: TextView = view.findViewById(R.id.episode_label)
    }
}
