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
    private var reloadGeneration = 0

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
            spacingPx = resources.getDimensionPixelSize(R.dimen.tv_grid_gap),
            maxColumns = resources.getInteger(R.integer.tv_library_columns),
            // 卡片不再放大，裁剪到网格内即可，避免滚动时盖住上方的筛选栏
            clipOverflow = true
        )
        grid.adapter = adapter
        highlightFilter()
    }

    fun reload(force: Boolean = false) {
        if (!isAdded) return
        if (!force && lastLoadedType == filterType && adapter.itemCount > 0) return
        val generation = ++reloadGeneration
        val requestedType = filterType
        showStatus("正在加载影库…")
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.listLibrary(type = requestedType) }
                .onSuccess { list ->
                    // 快速切换筛选时，丢弃先发出但后返回的旧请求
                    if (!isAdded || generation != reloadGeneration) return@onSuccess
                    lastLoadedType = requestedType
                    adapter.submit(list.map { it.toPoster() })
                    if (list.isEmpty()) {
                        showStatus(getString(R.string.tv_library_empty))
                    } else {
                        hideStatus()
                    }
                }
                .onFailure { err ->
                    if (!isAdded || generation != reloadGeneration) return@onFailure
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
        subtitle = year.takeIf { it.isNotBlank() }.orEmpty(),
        rating = rating,
        // 集数移到封面右上角角标，和首页豆瓣卡保持一致
        badge = if (episodeCount > 1) "全 $episodeCount 集" else "",
        payload = this
    )

}
