package com.mooncast.app.tv

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import androidx.leanback.widget.HorizontalGridView
import com.mooncast.app.R
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.tv.adapter.TvContinueAdapter
import com.mooncast.app.tv.adapter.TvPosterAdapter
import kotlinx.coroutines.launch

/** 首页：继续观看横向行 + 豆瓣海报墙。点海报去遥控搜片。 */
class TvHomeFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var continueTitle: View
    private lateinit var continueRow: HorizontalGridView
    private lateinit var posterGrid: HorizontalGridView
    private lateinit var status: TextView

    private val continueAdapter = TvContinueAdapter { item ->
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { resumeHistory(requireContext(), host.services.api, item) }
                .onFailure { requireContext().tvToast(it.message ?: "续播失败") }
        }
    }
    private val posterAdapter = TvPosterAdapter(R.layout.item_tv_home_poster) { card ->
        val douban = card.payload as? DoubanItem ?: return@TvPosterAdapter
        host.openSearch(douban.title)
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_tv_home, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        continueTitle = view.findViewById(R.id.home_continue_title)
        continueRow = view.findViewById(R.id.home_continue_row)
        posterGrid = view.findViewById(R.id.home_poster_grid)
        status = view.findViewById(R.id.home_status)

        TvFocus.setupLeanbackRow(
            continueRow,
            resources.getDimensionPixelSize(R.dimen.tv_continue_row_height),
            spacingPx = (12 * resources.displayMetrics.density).toInt(),
            nextDown = posterGrid
        )
        continueRow.adapter = continueAdapter

        posterGrid.adapter = posterAdapter
        TvFocus.setupLeanbackRow(
            posterGrid,
            resources.getDimensionPixelSize(R.dimen.tv_home_poster_height),
            spacingPx = (12 * resources.displayMetrics.density).toInt(),
            nextUp = continueRow
        )

        reload()
    }

    fun reload() {
        if (!isAdded) return
        val api = host.services.api
        showStatus("正在加载首页…")
        viewLifecycleOwner.lifecycleScope.launch {
            val history = runCatching { api.listHistory() }.getOrDefault(emptyList())
            val douban = runCatching { api.doubanHome() }
            bindContinue(history)
            douban.onSuccess { home ->
                posterAdapter.submit(
                    home.items
                        .filterNot { HIDDEN_TITLES.any { hide -> it.title.contains(hide) } }
                        .map { item ->
                            TvPoster(
                                id = item.id,
                                title = item.title,
                                imageUrl = item.posterUrl,
                                subtitle = listOfNotNull(
                                    item.year.takeIf { it.isNotBlank() },
                                    item.remarks.takeIf { it.isNotBlank() }
                                ).joinToString(" · "),
                                rating = item.rating,
                                payload = item
                            )
                        }
                )
                hideStatus()
            }.onFailure { err ->
                showStatus(err.message ?: getString(R.string.tv_retry))
                status.setOnClickListener { reload() }
            }
        }
    }

    private fun bindContinue(history: List<com.mooncast.app.api.WatchHistoryItem>) {
        val show = history.isNotEmpty()
        continueTitle.visibility = if (show) View.VISIBLE else View.GONE
        continueRow.visibility = if (show) View.VISIBLE else View.GONE
        if (show) continueAdapter.submit(history.take(20))
    }

    private fun showStatus(msg: String) {
        status.visibility = View.VISIBLE
        status.text = msg
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.setOnClickListener(null)
    }

    companion object {
        // 首页海报墙过滤片名（默认不隐藏任何影片）
        private val HIDDEN_TITLES = emptyList<String>()
    }
}
