package com.mooncast.app.tv

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.MediaItem
import com.mooncast.app.tv.adapter.TvPosterAdapter
import kotlinx.coroutines.launch

/** 私人影库：类型过滤 + 海报网格，点进大屏详情。 */
class TvLibraryFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var filterAll: Button
    private lateinit var filterMovie: Button
    private lateinit var filterTv: Button
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView

    private var filterType = "all"
    private var lastLoadedType: String? = null

    private val adapter = TvPosterAdapter { card ->
        val media = card.payload as? MediaItem ?: return@TvPosterAdapter
        host.openDetail(media.id)
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_tv_library, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        filterAll = view.findViewById(R.id.filter_all)
        filterMovie = view.findViewById(R.id.filter_movie)
        filterTv = view.findViewById(R.id.filter_tv)
        grid = view.findViewById(R.id.library_grid)
        status = view.findViewById(R.id.library_status)

        TvFocus.bindCyclicButtons(listOf(filterAll, filterMovie, filterTv))
        filterAll.setOnClickListener { setFilter("all") }
        filterMovie.setOnClickListener { setFilter("movie") }
        filterTv.setOnClickListener { setFilter("tv") }

        TvFocus.setupLeanbackGridFit(
            grid,
            itemWidthPx = resources.getDimensionPixelSize(R.dimen.tv_poster_width),
            spacingPx = (14 * resources.displayMetrics.density).toInt(),
            maxColumns = POSTER_COLUMNS
        )
        grid.adapter = adapter
        highlightFilter()
    }

    fun reload(force: Boolean = false) {
        if (!isAdded) return
        if (!force && lastLoadedType == filterType && adapter.itemCount > 0) return
        showStatus("正在加载影库…")
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.listLibrary(type = filterType) }
                .onSuccess { list ->
                    lastLoadedType = filterType
                    adapter.submit(list.map { it.toPoster() })
                    if (list.isEmpty()) {
                        showStatus(getString(R.string.tv_library_empty))
                    } else {
                        hideStatus()
                    }
                }
                .onFailure { err ->
                    adapter.submit(emptyList())
                    showStatus(err.message ?: getString(R.string.tv_retry))
                    status.setOnClickListener { reload(force = true) }
                }
        }
    }

    private fun setFilter(type: String) {
        if (filterType == type) return
        filterType = type
        highlightFilter()
        reload(force = true)
    }

    private fun highlightFilter() {
        filterAll.isSelected = filterType == "all"
        filterMovie.isSelected = filterType == "movie"
        filterTv.isSelected = filterType == "tv"
    }

    private fun showStatus(msg: String) {
        status.visibility = View.VISIBLE
        status.text = msg
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.setOnClickListener(null)
    }

    private fun MediaItem.toPoster(): TvPoster = TvPoster(
        id = id.toString(),
        title = title,
        imageUrl = posterPath,
        subtitle = listOfNotNull(
            year.takeIf { it.isNotBlank() },
            if (episodeCount > 1) "${episodeCount} 集" else null
        ).joinToString(" · "),
        rating = rating,
        payload = this
    )

    companion object {
        private const val POSTER_COLUMNS = 6
    }
}
