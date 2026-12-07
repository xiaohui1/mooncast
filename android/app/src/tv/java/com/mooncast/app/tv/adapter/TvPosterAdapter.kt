package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.tv.TvPoster
import com.mooncast.app.tv.loadTvPoster
import com.mooncast.app.tv.ratingText

/** 大屏海报墙：豆瓣发现 / 私人影库共用。layoutRes 可切换大卡/首页小卡。 */
class TvPosterAdapter(
    private val layoutRes: Int = R.layout.item_tv_poster,
    private val onClick: (TvPoster) -> Unit
) : RecyclerView.Adapter<TvPosterAdapter.Holder>() {

    private val items = mutableListOf<TvPoster>()

    fun submit(list: List<TvPoster>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    override fun getItemCount(): Int = items.size

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(layoutRes, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.title.text = item.title
        holder.meta.text = item.subtitle
        holder.image.loadTvPoster(item.imageUrl)
        val rating = ratingText(item.rating)
        if (rating.isBlank()) {
            holder.rating.visibility = View.GONE
        } else {
            holder.rating.visibility = View.VISIBLE
            holder.rating.text = rating
        }
        holder.itemView.setOnClickListener { onClick(item) }
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.poster_image)
        val title: TextView = view.findViewById(R.id.poster_title)
        val meta: TextView = view.findViewById(R.id.poster_meta)
        val rating: TextView = view.findViewById(R.id.poster_rating)
    }
}
