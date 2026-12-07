package com.mooncast.app.mobile.ui.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem

class SearchResultAdapter(
    private val onClick: (SearchItem) -> Unit
) : RecyclerView.Adapter<SearchResultAdapter.Holder>() {

    private val items = mutableListOf<SearchItem>()
    private var busyUrl: String? = null

    fun submit(list: List<SearchItem>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    fun setBusy(url: String?) {
        busyUrl = url
        notifyDataSetChanged()
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_search, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.title.text = item.title
        holder.busy.visibility = if (item.url == busyUrl) View.VISIBLE else View.GONE
        holder.meta.text = listOf(item.source, item.datetime).filter { it.isNotBlank() }.joinToString(" · ")
        holder.tags.removeAllViews()
        val ctx = holder.itemView.context
        if (item.verified) {
            holder.tags.addView(tagView(ctx, ctx.getString(R.string.mobile_verified), verified = true))
        }
        item.tags.filter { it.isNotBlank() }.take(6).forEach { tag ->
            holder.tags.addView(tagView(ctx, tag, verified = false))
        }
        holder.itemView.setOnClickListener { onClick(item) }
    }

    override fun getItemCount(): Int = items.size

    private fun tagView(ctx: android.content.Context, text: String, verified: Boolean): TextView {
        val pad = (6 * ctx.resources.displayMetrics.density).toInt()
        return TextView(ctx).apply {
            this.text = text
            textSize = 11f
            setTextColor(
                ctx.getColor(if (verified) R.color.mobile_verified else R.color.mobile_text_secondary)
            )
            setBackgroundResource(if (verified) R.drawable.bg_verified else R.drawable.bg_chip_tag)
            setPadding(pad, pad / 2, pad, pad / 2)
            val lp = LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            )
            lp.marginEnd = pad
            layoutParams = lp
        }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val title: TextView = view.findViewById(R.id.search_title)
        val busy: ProgressBar = view.findViewById(R.id.search_busy)
        val tags: LinearLayout = view.findViewById(R.id.search_tags)
        val meta: TextView = view.findViewById(R.id.search_meta)
    }
}
