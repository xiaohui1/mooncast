package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem

/** 遥控搜片结果列表。点击后走 preview/prepare 秒播。 */
class TvSearchAdapter(
    private val onClick: (SearchItem) -> Unit,
    /** 结果卡片按「上」时该跳回哪个控件（热门/历史胶囊行） */
    private val focusUpIdProvider: () -> Int = { View.NO_ID }
) : ListAdapter<SearchItem, TvSearchAdapter.Holder>(Diff) {

    private object Diff : DiffUtil.ItemCallback<SearchItem>() {
        override fun areItemsTheSame(oldItem: SearchItem, newItem: SearchItem): Boolean =
            oldItem.url == newItem.url && oldItem.password == newItem.password

        override fun areContentsTheSame(oldItem: SearchItem, newItem: SearchItem): Boolean =
            oldItem == newItem
    }

    fun submit(list: List<SearchItem>) {
        submitList(list)
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_search, parent, false)
        (view as? com.mooncast.app.tv.widget.TvFocusCard)?.apply {
            // 整行宽的卡片只纵向提亮，横向放大一定会被屏幕裁掉
            focusScaleX = 1f
            focusScaleY = 1.03f
        }
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = getItem(position)
        holder.title.text = item.title
        holder.meta.text = buildString {
            append(if (item.verified) "已验活" else "片源")
            if (item.source.isNotBlank()) append(" · ${item.source}")
            if (item.tags.isNotEmpty()) append(" · ${item.tags.joinToString("/")}")
        }
        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos))
        }
        holder.itemView.nextFocusUpId = focusUpIdProvider()
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val title: TextView = view.findViewById(R.id.search_title)
        val meta: TextView = view.findViewById(R.id.search_meta)
    }
}
