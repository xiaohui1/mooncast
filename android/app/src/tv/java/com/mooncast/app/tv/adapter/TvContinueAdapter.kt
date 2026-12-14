package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.ProgressBar
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.tv.formatWatchProgress
import com.mooncast.app.tv.loadTvPoster
import com.mooncast.app.tv.widget.TvFocusCard

/** 「观看历史 / 继续观看」卡片适配器。DiffUtil 保证进度更新时不会整行重建、焦点不丢。 */
class TvContinueAdapter(
    private val onClick: (WatchHistoryItem) -> Unit
) : ListAdapter<WatchHistoryItem, TvContinueAdapter.Holder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<WatchHistoryItem>() {
        override fun areItemsTheSame(oldItem: WatchHistoryItem, newItem: WatchHistoryItem): Boolean {
            // 部分历史记录 id 为 0，用 mediaKey 兜底区分条目
            return if (oldItem.id != 0L || newItem.id != 0L) {
                oldItem.id == newItem.id
            } else {
                oldItem.mediaKey == newItem.mediaKey
            }
        }

        override fun areContentsTheSame(oldItem: WatchHistoryItem, newItem: WatchHistoryItem): Boolean =
            oldItem == newItem
    }

    fun submit(list: List<WatchHistoryItem>) {
        submitList(list)
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_continue, parent, false)
        (view as? TvFocusCard)?.let {
            val density = parent.resources.displayMetrics.density
            val radiusDp = if (density > 0f) {
                parent.resources.getDimension(R.dimen.tv_card_radius_large) / density
            } else {
                CARD_RIM_RADIUS_DP
            }
            it.focusScaleX = CARD_FOCUS_SCALE
            it.focusScaleY = CARD_FOCUS_SCALE
            it.rimRadiusDp = radiusDp
        }
        val holder = Holder(view)
        holder.image.clipToOutline = true
        return holder
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = getItem(position)
        holder.title.text = item.title
        val (progress, label) = formatWatchProgress(item.positionSec, item.durationSec)
        val ep = item.episodeName.trim()
        holder.meta.text = if (ep.isNotBlank()) "$ep · $label" else label
        holder.progress.progress = progress
        holder.image.loadTvPoster(item.posterPath)
        (holder.itemView as? TvFocusCard)?.refreshFocusProgress()
        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.continue_image)
        val title: TextView = view.findViewById(R.id.continue_title)
        val meta: TextView = view.findViewById(R.id.continue_meta)
        val progress: ProgressBar = view.findViewById(R.id.continue_progress)
    }

    private companion object {
        const val CARD_FOCUS_SCALE = 1.03f
        const val CARD_RIM_RADIUS_DP = 18f
    }
}
