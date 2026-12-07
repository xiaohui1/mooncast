package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import android.widget.Toast
import androidx.recyclerview.widget.GridLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.player.R

data class EpisodeItem(
    val id: String,
    val title: String,
    val selected: Boolean = false
)

object EpisodeSheet {

    fun show(
        activity: Activity,
        episodes: List<EpisodeItem>,
        spanCount: Int = 5,
        onPicked: (EpisodeItem) -> Unit
    ) {
        if (episodes.isEmpty()) {
            Toast.makeText(activity, "没有可切换的选集", Toast.LENGTH_SHORT).show()
            return
        }
        val view = LayoutInflater.from(activity).inflate(R.layout.sheet_episode_picker, null)
        val recycler = view.findViewById<RecyclerView>(R.id.recycler_episodes)
        if (recycler == null) {
            Toast.makeText(activity, "选集列表加载失败", Toast.LENGTH_SHORT).show()
            return
        }
        lateinit var dialog: Dialog
        val cols = spanCount.coerceIn(1, 6)
        val layoutManager = GridLayoutManager(activity, cols)
        recycler.layoutManager = layoutManager
        recycler.adapter = Adapter(episodes) { item ->
            dialog.dismiss()
            onPicked(item)
        }
        dialog = activity.showPlayerCard(view)
        val selectedIdx = episodes.indexOfFirst { it.selected }
        if (selectedIdx > 0) {
            recycler.post {
                val child = layoutManager.findViewByPosition(selectedIdx)
                val scrollParent = view.parent as? androidx.core.widget.NestedScrollView
                if (child != null && scrollParent != null && scrollParent.height > 0) {
                    val targetY = (recycler.top + child.top - scrollParent.height / 3).coerceAtLeast(0)
                    scrollParent.scrollTo(0, targetY)
                } else {
                    val offset = (recycler.height / 3).coerceAtLeast(0)
                    layoutManager.scrollToPositionWithOffset(selectedIdx, offset)
                }
            }
        }
    }

    private class Adapter(
        private val items: List<EpisodeItem>,
        private val onClick: (EpisodeItem) -> Unit
    ) : RecyclerView.Adapter<Adapter.Holder>() {

        override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
            val view = LayoutInflater.from(parent.context)
                .inflate(R.layout.player_item_episode, parent, false)
            return Holder(view)
        }

        override fun getItemCount(): Int = items.size

        override fun onBindViewHolder(holder: Holder, position: Int) {
            holder.bind(items[position], onClick)
        }

        class Holder(view: View) : RecyclerView.ViewHolder(view) {
            private val txt: TextView? = view.findViewById(R.id.txt_episode)

            fun bind(item: EpisodeItem, onClick: (EpisodeItem) -> Unit) {
                val label = txt ?: return
                label.text = item.title
                label.isSelected = item.selected
                itemView.setOnClickListener { onClick(item) }
            }
        }
    }
}