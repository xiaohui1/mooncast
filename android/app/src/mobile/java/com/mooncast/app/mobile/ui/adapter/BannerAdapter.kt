package com.mooncast.app.mobile.ui.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.mobile.loadPoster
import com.mooncast.app.mobile.ratingText

class BannerAdapter(
    private val onClick: (DoubanItem) -> Unit
) : RecyclerView.Adapter<BannerAdapter.Holder>() {

    private val items = mutableListOf<DoubanItem>()

    fun submit(list: List<DoubanItem>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_banner, parent, false)
        val width = (parent.resources.displayMetrics.widthPixels * 0.82f).toInt()
        view.layoutParams = RecyclerView.LayoutParams(width, ViewGroup.LayoutParams.MATCH_PARENT).apply {
            marginStart = parent.resources.getDimensionPixelSize(R.dimen.mobile_grid_gap) / 2
            marginEnd = parent.resources.getDimensionPixelSize(R.dimen.mobile_grid_gap) / 2
        }
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.image.loadPoster(item.posterUrl)
        holder.title.text = item.title
        val bits = listOfNotNull(
            ratingText(item.rating).takeIf { it.isNotEmpty() },
            item.year.takeIf { it.isNotBlank() },
            item.remarks.takeIf { it.isNotBlank() }
        )
        holder.meta.text = bits.joinToString(" · ")
        holder.itemView.setOnClickListener { onClick(item) }
    }

    override fun getItemCount(): Int = items.size

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.banner_image)
        val title: TextView = view.findViewById(R.id.banner_title)
        val meta: TextView = view.findViewById(R.id.banner_meta)
    }
}
