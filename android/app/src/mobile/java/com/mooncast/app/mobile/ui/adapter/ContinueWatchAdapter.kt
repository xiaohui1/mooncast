package com.mooncast.app.mobile.ui.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.mobile.formatWatchProgress
import com.mooncast.app.mobile.loadPoster

class ContinueWatchAdapter(
    private val onClick: (WatchHistoryItem) -> Unit
) : RecyclerView.Adapter<ContinueWatchAdapter.Holder>() {

    private val items = mutableListOf<WatchHistoryItem>()

    fun submit(list: List<WatchHistoryItem>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_continue, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.poster.loadPoster(item.posterPath)
        holder.title.text = item.title
        val (progress, played) = formatWatchProgress(item.positionSec, item.durationSec)
        val ep = item.episodeName.ifBlank { "正片" }
        holder.episode.text = "$ep · $played"
        holder.progress.progress = progress
        holder.itemView.setOnClickListener { onClick(item) }
    }

    override fun getItemCount(): Int = items.size

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val poster: ImageView = view.findViewById(R.id.continue_poster)
        val title: TextView = view.findViewById(R.id.continue_title)
        val episode: TextView = view.findViewById(R.id.continue_episode)
        val progress: ProgressBar = view.findViewById(R.id.continue_progress)
    }
}
