package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.core.content.ContextCompat
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.MediaEpisode

/** 大屏选集网格。 */
class TvEpisodeAdapter(
    private val onClick: (MediaEpisode, Int) -> Unit
) : ListAdapter<TvEpisodeAdapter.EpisodeRow, TvEpisodeAdapter.Holder>(Diff) {

    /** 把选中态并入 item：DiffUtil 只重绑前后两格，不再整屏刷新导致焦点丢失。 */
    data class EpisodeRow(
        val episode: MediaEpisode,
        val index: Int,
        val selected: Boolean
    )

    private object Diff : DiffUtil.ItemCallback<EpisodeRow>() {
        override fun areItemsTheSame(oldItem: EpisodeRow, newItem: EpisodeRow): Boolean =
            oldItem.index == newItem.index

        override fun areContentsTheSame(oldItem: EpisodeRow, newItem: EpisodeRow): Boolean =
            oldItem.episode == newItem.episode && oldItem.selected == newItem.selected
    }

    fun submit(list: List<MediaEpisode>, selectedIndex: Int = -1) {
        submitList(list.mapIndexed { index, episode ->
            EpisodeRow(episode, index, index == selectedIndex)
        })
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_episode, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val row = getItem(position)
        val item = row.episode
        val name = item.title.ifBlank {
            if (item.episodeNum > 0) "第${item.episodeNum}集" else "第 ${row.index + 1} 集"
        }
        holder.name.text = name
        holder.file.text = item.fileName
        holder.file.visibility = if (item.fileName.isBlank()) View.GONE else View.VISIBLE
        holder.itemView.isSelected = row.selected
        holder.name.setTextColor(
            ContextCompat.getColor(
                holder.itemView.context,
                if (row.selected) R.color.tv_accent else R.color.tv_text
            )
        )
        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) {
                val current = getItem(pos)
                onClick(current.episode, current.index)
            }
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val name: TextView = view.findViewById(R.id.episode_name)
        val file: TextView = view.findViewById(R.id.episode_file)
    }
}
