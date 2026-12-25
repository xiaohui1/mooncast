package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.tv.widget.TvFocusCard

/** 右侧来源筛选胶囊：全部 + 各来源条数。 */
data class SourceChip(val key: String, val label: String)

class TvSourceChipAdapter(
    private val onClick: (SourceChip) -> Unit
) : RecyclerView.Adapter<TvSourceChipAdapter.Holder>() {

    private var items: List<SourceChip> = emptyList()
    private var selectedKey: String? = null

    /** [selectedKey] 为 null 表示「全部」 */
    fun submit(list: List<SourceChip>, selectedKey: String?) {
        items = list
        this.selectedKey = selectedKey
        notifyDataSetChanged()
    }

    fun indexOf(key: String?): Int = items.indexOfFirst { it.key == key }

    override fun getItemCount(): Int = items.size

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context)
            .inflate(R.layout.item_tv_source_chip, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val chip = items[position]
        holder.label.text = chip.label
        holder.itemView.isSelected = chip.key == selectedKey
        holder.itemView.setOnClickListener { onClick(chip) }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val itemView: TvFocusCard = view as TvFocusCard
        val label: TextView = view.findViewById(R.id.chip_text)
    }
}
