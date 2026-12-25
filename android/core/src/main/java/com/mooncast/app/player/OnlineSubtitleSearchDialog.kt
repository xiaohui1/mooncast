package com.mooncast.app.player

import android.app.Activity
import android.app.Dialog
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.widget.EditText
import android.widget.ProgressBar
import android.widget.TextView
import androidx.core.view.isVisible
import androidx.lifecycle.LifecycleCoroutineScope
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.api.OnlineSubtitleCandidate
import com.mooncast.player.R
import com.mooncast.player.ui.showPlayerCard
import kotlinx.coroutines.launch

/**
 * 白底内收在线字幕搜索：预填清洗片名、可改词重搜、点选即挂载。
 */
object OnlineSubtitleSearchDialog {

    fun show(
        activity: Activity,
        scope: LifecycleCoroutineScope,
        api: MoonCastApiClient,
        title: String,
        fileName: String,
        onAdopt: (OnlineSubtitleCandidate) -> Unit
    ) {
        val view = LayoutInflater.from(activity).inflate(R.layout.dialog_online_subtitle_search, null)
        val input = view.findViewById<EditText>(R.id.input_subtitle_kw)
        val btnGo = view.findViewById<TextView>(R.id.btn_subtitle_go)
        val btnClear = view.findViewById<TextView>(R.id.btn_subtitle_clear)
        val chipTitle = view.findViewById<TextView>(R.id.chip_by_title)
        val chipFile = view.findViewById<TextView>(R.id.chip_by_file)
        val progress = view.findViewById<ProgressBar>(R.id.progress_subtitle_search)
        val status = view.findViewById<TextView>(R.id.txt_subtitle_status)
        val recycler = view.findViewById<RecyclerView>(R.id.recycler_subtitle_results)
        val titleKw = cleanSubtitleSearchTerm(title).ifBlank { title.trim() }
        val fileKw = cleanSubtitleSearchTerm(fileName).ifBlank { fileName.trim() }
        lateinit var dialog: Dialog
        var searching = false
        var adopting = false

        val adapter = CandidateAdapter { cand ->
            if (adopting) return@CandidateAdapter
            adopting = true
            status.isVisible = true
            status.text = activity.getString(R.string.player_subtitle_adopting)
            progress.isVisible = true
            onAdopt(cand)
            dialog.dismiss()
        }
        recycler.layoutManager = LinearLayoutManager(activity)
        recycler.adapter = adapter

        fun runSearch(kw: String) {
            val query = kw.trim()
            if (query.isEmpty() || searching) return
            searching = true
            progress.isVisible = true
            status.isVisible = true
            status.text = activity.getString(R.string.player_subtitle_searching)
            adapter.submit(emptyList())
            scope.launch {
                val result = runCatching {
                    api.searchOnlineSubtitles(kw = query, filename = fileName, title = title)
                }
                searching = false
                progress.isVisible = false
                result.onSuccess { items ->
                    adapter.submit(items)
                    if (items.isEmpty()) {
                        status.isVisible = true
                        status.text = activity.getString(R.string.player_subtitle_empty)
                    } else {
                        status.isVisible = false
                    }
                }.onFailure { err ->
                    status.isVisible = true
                    status.text = "搜索失败：${err.message ?: "网络异常"}"
                }
            }
        }

        chipTitle.isVisible = titleKw.isNotBlank()
        chipFile.isVisible = fileKw.isNotBlank() && fileKw != titleKw
        input.setText(titleKw.ifBlank { fileKw })
        input.setOnEditorActionListener { _, actionId, _ ->
            if (actionId == EditorInfo.IME_ACTION_SEARCH) {
                runSearch(input.text.toString())
                true
            } else {
                false
            }
        }
        btnGo.setOnClickListener { runSearch(input.text.toString()) }
        btnClear.setOnClickListener { input.setText("") }
        chipTitle.setOnClickListener {
            input.setText(titleKw)
            runSearch(titleKw)
        }
        chipFile.setOnClickListener {
            input.setText(fileKw)
            runSearch(fileKw)
        }
        dialog = activity.showPlayerCard(view)
        val first = titleKw.ifBlank { fileKw }
        if (first.isNotBlank()) runSearch(first)
    }

    private class CandidateAdapter(
        private val onClick: (OnlineSubtitleCandidate) -> Unit
    ) : RecyclerView.Adapter<CandidateAdapter.Holder>() {
        private val items = mutableListOf<OnlineSubtitleCandidate>()

        fun submit(next: List<OnlineSubtitleCandidate>) {
            items.clear()
            items.addAll(next)
            notifyDataSetChanged()
        }

        override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): Holder {
            val view = LayoutInflater.from(parent.context)
                .inflate(R.layout.item_subtitle_candidate, parent, false)
            return Holder(view)
        }

        override fun getItemCount(): Int = items.size

        override fun onBindViewHolder(holder: Holder, position: Int) {
            holder.bind(items[position], onClick)
        }

        class Holder(view: View) : RecyclerView.ViewHolder(view) {
            private val name: TextView = view.findViewById(R.id.txt_sub_name)
            private val lang: TextView = view.findViewById(R.id.txt_sub_lang)
            private val tag: TextView = view.findViewById(R.id.txt_sub_tag)
            private val same: TextView = view.findViewById(R.id.txt_sub_same)
            private val provider: TextView = view.findViewById(R.id.txt_sub_provider)

            fun bind(item: OnlineSubtitleCandidate, onClick: (OnlineSubtitleCandidate) -> Unit) {
                name.text = item.name.ifBlank { item.url }
                lang.isVisible = item.language.isNotBlank()
                lang.text = item.language
                tag.isVisible = item.releaseTag.isNotBlank()
                tag.text = item.releaseTag
                same.isVisible = item.versionMatch
                provider.text = item.provider
                itemView.setOnClickListener { onClick(item) }
            }
        }
    }
}

private val RELEASE_NOISE = Regex(
    "^(?:4k|2160p|1080p|720p|480p|uhd|hdr\\d*|dv|dovi|dolby|vision|remux|bluray|blu-ray|bdrip|webrip|web-dl|webdl|web|hdtv|x265|x264|h265|h264|hevc|avc|av1|aac|ac3|eac3|ddp\\d*(?:\\.\\d)?|dts(?:-?hd)?|truehd|atmos|flac|10bit|8bit|proper|repack|complete|mkv|mp4|ts|m2ts|chs|cht|eng|sub|hq|60fps|120fps)$",
    RegexOption.IGNORE_CASE
)

internal fun cleanSubtitleSearchTerm(raw: String): String {
    val noExt = raw.replace(
        Regex("\\.(mkv|mp4|avi|mov|ts|m2ts|flv|wmv|rmvb|webm)$", RegexOption.IGNORE_CASE),
        ""
    )
    val spaced = noExt
        .replace(Regex("[【】\\[\\]()（）{}]+"), " ")
        .replace(Regex("[._]+"), " ")
        .replace(Regex("第\\s*\\d+\\s*集"), " ")
        .replace(Regex("·"), " ")
        .trim()
    if (spaced.isEmpty()) return ""
    val tokens = spaced.split(Regex("\\s+")).filter { it.isNotBlank() }
    val kept = mutableListOf<String>()
    for (tk in tokens) {
        if (RELEASE_NOISE.matches(tk)) break
        kept += tk
    }
    return (if (kept.isNotEmpty()) kept else tokens).joinToString(" ").trim()
}
