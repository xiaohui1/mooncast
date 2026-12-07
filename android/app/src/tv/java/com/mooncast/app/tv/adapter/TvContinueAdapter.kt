package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.tv.formatWatchProgress
import com.mooncast.app.tv.loadTvPoster

/** 「继续观看」横向行。 */
class TvContinueAdapter(
    private val onClick: (WatchHistoryItem) -> Unit
) : RecyclerView.Adapter<TvContinueAdapter.Holder>() {

    private val items = mutableListOf<WatchHistoryItem>()

    fun submit(list: List<WatchHistoryItem>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    override fun getItemCount(): Int = items.size

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_continue, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.title.text = item.title
        val (progress, label) = formatWatchProgress(item.positionSec, item.durationSec)
        holder.meta.text = item.episodeName.ifBlank { label }
        holder.progress.progress = progress
        holder.image.loadTvPoster(item.posterPath)
        holder.itemView.setOnClickListener { onClick(item) }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.continue_image)
        val title: TextView = view.findViewById(R.id.continue_title)
        val meta: TextView = view.findViewById(R.id.continue_meta)
        val progress: ProgressBar = view.findViewById(R.id.continue_progress)
    }
}
