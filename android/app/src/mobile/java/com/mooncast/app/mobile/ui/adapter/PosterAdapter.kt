package com.mooncast.app.mobile.ui.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.mobile.loadPoster
import com.mooncast.app.mobile.ratingText

data class PosterCard(
    val id: String,
    val title: String,
    val posterUrl: String,
    val rating: Double = 0.0,
    val payload: Any? = null
)

class PosterAdapter(
    private val onClick: (PosterCard) -> Unit
) : RecyclerView.Adapter<PosterAdapter.Holder>() {

    private val items = mutableListOf<PosterCard>()

    fun submit(list: List<PosterCard>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_poster, parent, false)
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.title.text = item.title
        holder.image.loadPoster(item.posterUrl)
        val rating = ratingText(item.rating)
        if (rating.isEmpty()) {
            holder.rating.visibility = View.GONE
        } else {
            holder.rating.visibility = View.VISIBLE
            holder.rating.text = rating
        }
        holder.itemView.setOnClickListener { onClick(item) }
    }

    override fun getItemCount(): Int = items.size

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val image: ImageView = view.findViewById(R.id.poster_image)
        val title: TextView = view.findViewById(R.id.poster_title)
        val rating: TextView = view.findViewById(R.id.poster_rating)
    }
}
