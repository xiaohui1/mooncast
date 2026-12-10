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
import com.mooncast.app.api.SearchItem
import com.mooncast.app.tv.loadTvPoster
import com.mooncast.app.tv.widget.TvFocusCard
import com.mooncast.app.tv.widget.TvRatioImageView

/**
 * 搜索结果 / 热门推荐共用的海报卡。
 * 搜索结果是分享链接、没有封面，[SearchCard.poster] 由片名池按片名回查豆瓣补上。
 */
data class SearchCard(
    val id: String,
    val title: String,
    val meta: String,
    val poster: String?,
    val badge: String = "",
    /** 「热门推荐」里的卡片没有片源，点击时按片名直接搜 */
    val item: SearchItem? = null
)

class TvSearchPosterAdapter(
    private val onClick: (SearchCard) -> Unit
) : ListAdapter<SearchCard, TvSearchPosterAdapter.Holder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<SearchCard>() {
        override fun areItemsTheSame(oldItem: SearchCard, newItem: SearchCard): Boolean =
            oldItem.id == newItem.id

        override fun areContentsTheSame(oldItem: SearchCard, newItem: SearchCard): Boolean =
            oldItem == newItem
    }

    fun submit(list: List<SearchCard>) = submitList(list)

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context)
            .inflate(R.layout.item_tv_search_poster, parent, false)
        // 网格开了裁剪：内容先内缩，聚焦时放大回满，描边才不会被边缘切掉
        (view as? TvFocusCard)?.let {
            it.focusScaleX = 1.03f
            it.focusScaleY = 1.03f
            it.contentInsetDp = 3f
            it.rimRadiusDp = 10f
        }
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val card = getItem(position)
        holder.title.text = card.title
        holder.meta.text = card.meta
        holder.cover.clipToOutline = true
        holder.cover.loadTvPoster(card.poster)
        val hasPoster = !card.poster.isNullOrBlank()
        holder.letter.visibility = if (hasPoster) View.GONE else View.VISIBLE
        holder.letter.text = card.title.take(2)

        val badge = card.badge.trim()
        if (badge.isEmpty()) {
            holder.source.visibility = View.GONE
        } else {
            holder.source.visibility = View.VISIBLE
            holder.source.text = badge
            holder.source.backgroundTintList = ContextCompat.getColorStateList(
                holder.itemView.context,
                badgeColor(badge)
            )
        }

        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
    }

    /** 来源角标固定配色，同一个来源每次都是同一种颜色 */
    private fun badgeColor(source: String): Int {
        val palette = intArrayOf(
            R.color.tv_badge_blue, R.color.tv_badge_mint, R.color.tv_badge_amber,
            R.color.tv_badge_pink, R.color.tv_badge_violet
        )
        return palette[(source.hashCode() and 0x7fffffff) % palette.size]
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val cover: TvRatioImageView = view.findViewById(R.id.poster_cover)
        val title: TextView = view.findViewById(R.id.poster_title)
        val meta: TextView = view.findViewById(R.id.poster_meta)
        val source: TextView = view.findViewById(R.id.poster_source)
        val letter: TextView = view.findViewById(R.id.poster_letter)
    }
}
