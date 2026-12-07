package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.core.content.ContextCompat
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.MediaEpisode

/** 大屏选集网格。 */
class TvEpisodeAdapter(
    private val onClick: (MediaEpisode, Int) -> Unit
) : RecyclerView.Adapter<TvEpisodeAdapter.Holder>() {

    private val items = mutableListOf<MediaEpisode>()
    private var selectedIndex: Int = -1

    fun submit(list: List<MediaEpisode>, selectedIndex: Int = -1) {
        items.clear()
        items.addAll(list)
        this.selectedIndex = selectedIndex
        notifyDataSetChanged()
    }

    override fun getItemCount(): Int = items.size

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_episode, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        val name = item.title.ifBlank {
            if (item.episodeNum > 0) "第${item.episodeNum}集" else "第 ${position + 1} 集"
        }
        holder.name.text = name
        holder.file.text = item.fileName
        holder.file.visibility = if (item.fileName.isBlank()) View.GONE else View.VISIBLE
        val selected = position == selectedIndex
        holder.itemView.isSelected = selected
        holder.name.setTextColor(
            ContextCompat.getColor(
                holder.itemView.context,
                if (selected) R.color.tv_accent else R.color.tv_text
            )
        )
        holder.itemView.setOnClickListener { onClick(item, position) }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val name: TextView = view.findViewById(R.id.episode_name)
        val file: TextView = view.findViewById(R.id.episode_file)
    }
}
