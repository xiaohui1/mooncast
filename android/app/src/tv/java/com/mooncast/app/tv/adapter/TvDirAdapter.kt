package com.mooncast.app.tv.adapter

import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.R
import com.mooncast.app.api.ShareFileItem

/** 搜索结果「目录」列表：列出分享里的视频文件，选中即播。 */
class TvDirAdapter(
    private val onClick: (ShareFileItem) -> Unit
) : RecyclerView.Adapter<TvDirAdapter.Holder>() {

    private val items = mutableListOf<ShareFileItem>()

    fun submit(list: List<ShareFileItem>) {
        items.clear()
        items.addAll(list)
        notifyDataSetChanged()
    }

    fun itemAt(position: Int): ShareFileItem? = items.getOrNull(position)

    override fun getItemCount(): Int = items.size

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
        val view = LayoutInflater.from(parent.context).inflate(R.layout.item_tv_dir_file, parent, false)
        (view as? com.mooncast.app.tv.widget.TvFocusCard)?.apply {
            // 整行卡片只纵向提亮，横向放大必被屏幕裁掉
            focusScaleX = 1f
            focusScaleY = 1.03f
        }
        return Holder(view)
    }

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val item = items[position]
        holder.name.text = item.fileName
        holder.size.text = formatSize(item.size)
        holder.itemView.setOnClickListener { onClick(item) }
    }

    private fun formatSize(bytes: Long): String {
        if (bytes <= 0L) return ""
        val gb = bytes / 1024.0 / 1024.0 / 1024.0
        return if (gb >= 1.0) String.format("%.2f GB", gb) else String.format("%.0f MB", gb * 1024)
    }

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val name: TextView = view.findViewById(R.id.dir_file_name)
        val size: TextView = view.findViewById(R.id.dir_file_size)
    }
}