package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.DoubanTab

/**
 * 首页分类筛选胶囊（对应豆瓣 Homepage 的 tabs）。
 * 用 isSelected 标记当前分类，高亮由 bg_tv_category_chip 的 selector 处理。
 */
class TvCategoryAdapter(
    private val onClick: (DoubanTab) -> Unit
) : ListAdapter<TvCategoryAdapter.TabItem, TvCategoryAdapter.Holder>(Diff) {

    data class TabItem(val tab: DoubanTab, val selected: Boolean)

    private object Diff : DiffUtil.ItemCallback<TabItem>() {
        override fun areItemsTheSame(old: TabItem, new: TabItem): Boolean =
            old.tab.id == new.tab.id
        override fun areContentsTheSame(old: TabItem, new: TabItem): Boolean =
            old == new
    }

    fun submit(tabs: List<DoubanTab>, activeId: String) {
        // 后端返回的 activeTab 偶尔不在 tabs 列表里，会导致一个高亮项都没有；
        // 兜底选中第一项，保证任何时候都有一个可见的分类处于选中态。
        val effective = if (tabs.any { it.id == activeId }) activeId
        else tabs.firstOrNull()?.id.orEmpty()
        submitList(tabs.map { TabItem(it, it.id == effective) })
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context)
            .inflate(R.layout.item_tv_category_chip, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = getItem(position)
        holder.label.text = item.tab.name
        holder.label.isSelected = item.selected
        holder.itemView.isSelected = item.selected
        holder.itemView.setOnClickListener {
            val pos = holder.bindingAdapterPosition
            if (pos != RecyclerView.NO_POSITION) onClick(getItem(pos).tab)
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val label: TextView = view.findViewById(R.id.category_text)
    }
}
