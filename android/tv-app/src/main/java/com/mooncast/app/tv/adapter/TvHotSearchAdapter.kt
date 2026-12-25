package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R

/** 搜索页右侧「热门推荐」：两列编号卡片，确认即按片名搜索。 */
class TvHotSearchAdapter(
    private val onClick: (String) -> Unit
) : ListAdapter<String, TvHotSearchAdapter.Holder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<String>() {
        override fun areItemsTheSame(oldItem: String, newItem: String): Boolean = oldItem == newItem
        override fun areContentsTheSame(oldItem: String, newItem: String): Boolean = oldItem == newItem
    }

    fun submit(list: List<String>) {
        submitList(list)
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_hot_search, parent, false)
        (view as? com.mooncast.app.tv.widget.TvFocusCard)?.apply {
            focusScaleX = 1f
            focusScaleY = 1.02f
        }
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        holder.rank.text = String.format("%02d", position + 1)
        holder.title.text = getItem(position)
        holder.meta.text = "热门剧集 · 确认搜索"
        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val rank: TextView = view.findViewById(R.id.hot_rank)
        val title: TextView = view.findViewById(R.id.hot_title)
        val meta: TextView = view.findViewById(R.id.hot_meta)
    }
}
