package com.mooncast.app.mobile.ui

import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.GridLayoutManager
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.PagerSnapHelper
import androidx.recyclerview.widget.RecyclerView
import androidx.swiperefreshlayout.widget.SwipeRefreshLayout
import com.google.android.material.chip.Chip
import com.google.android.material.chip.ChipGroup
import com.mooncast.app.R
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.api.DoubanTab
import com.mooncast.app.mobile.MobileHost
import com.mooncast.app.mobile.bindStatus
import com.mooncast.app.mobile.toast
import com.mooncast.app.mobile.ui.adapter.BannerAdapter
import com.mooncast.app.mobile.ui.adapter.ContinueWatchAdapter
import com.mooncast.app.mobile.ui.adapter.GridSpacingDecoration
import com.mooncast.app.mobile.ui.adapter.PosterAdapter
import com.mooncast.app.mobile.ui.adapter.PosterCard
import kotlinx.coroutines.launch

/** 发现：豆瓣 Banner + 继续观看 + 三列海报墙。点击海报进入搜片。 */
class DiscoverFragment : Fragment() {

    private val host: MobileHost get() = requireActivity() as MobileHost

    private lateinit var refresh: SwipeRefreshLayout
    private lateinit var bannerList: RecyclerView
    private lateinit var continueSection: View
    private lateinit var continueList: RecyclerView
    private lateinit var chips: ChipGroup
    private lateinit var posterGrid: RecyclerView
    private lateinit var status: View

    private val bannerAdapter = BannerAdapter { openSearch(it) }
    private val continueAdapter = ContinueWatchAdapter { resume(it) }
    private val posterAdapter = PosterAdapter { card ->
        val item = card.payload as? DoubanItem ?: return@PosterAdapter
        openSearch(item)
    }

    private var tabs: List<DoubanTab> = emptyList()
    private var activeTab = ""
    private var page = 1
    private var loadingMore = false
    private var hasMore = true
    private val posters = mutableListOf<DoubanItem>()

    private val bannerHandler = Handler(Looper.getMainLooper())
    private var bannerIndex = 0
    private val bannerTick = object : Runnable {
        override fun run() {
            val count = bannerAdapter.itemCount
            if (count > 1 && bannerList.isAttachedToWindow) {
                bannerIndex = (bannerIndex + 1) % count
                bannerList.smoothScrollToPosition(bannerIndex)
            }
            bannerHandler.postDelayed(this, 4500L)
        }
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_discover, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        refresh = view.findViewById(R.id.discover_refresh)
        bannerList = view.findViewById(R.id.banner_list)
        continueSection = view.findViewById(R.id.continue_section)
        continueList = view.findViewById(R.id.continue_list)
        chips = view.findViewById(R.id.category_chips)
        posterGrid = view.findViewById(R.id.poster_grid)
        status = view.findViewById(R.id.discover_status)

        refresh.setColorSchemeResources(R.color.mobile_accent)
        refresh.setOnRefreshListener { loadHome(force = true) }

        bannerList.layoutManager = LinearLayoutManager(requireContext(), RecyclerView.HORIZONTAL, false)
        bannerList.adapter = bannerAdapter
        PagerSnapHelper().attachToRecyclerView(bannerList)

        continueList.layoutManager = LinearLayoutManager(requireContext(), RecyclerView.HORIZONTAL, false)
        continueList.adapter = continueAdapter

        val gap = resources.getDimensionPixelSize(R.dimen.mobile_grid_gap)
        posterGrid.layoutManager = GridLayoutManager(requireContext(), 3)
        posterGrid.adapter = posterAdapter
        posterGrid.isNestedScrollingEnabled = false
        posterGrid.addItemDecoration(GridSpacingDecoration(3, gap))

        view.findViewById<androidx.core.widget.NestedScrollView>(R.id.discover_scroll)
            .setOnScrollChangeListener { v: androidx.core.widget.NestedScrollView, _, _, _, _ ->
                val child = v.getChildAt(0) ?: return@setOnScrollChangeListener
                if (child.bottom - (v.height + v.scrollY) < 480) loadMore()
            }

        loadHome(force = false)
    }

    override fun onResume() {
        super.onResume()
        bannerHandler.removeCallbacks(bannerTick)
        bannerHandler.postDelayed(bannerTick, 4500L)
        loadHistory()
    }

    override fun onPause() {
        super.onPause()
        bannerHandler.removeCallbacks(bannerTick)
    }

    private fun loadHome(force: Boolean) {
        viewLifecycleOwner.lifecycleScope.launch {
            if (!force && posters.isNotEmpty()) {
                refresh.isRefreshing = false
                return@launch
            }
            bindStatus(status, loading = true)
            runCatching { host.services.api.doubanHome() }
                .onSuccess { home ->
                    tabs = home.tabs
                    activeTab = home.activeTab.ifBlank { home.tabs.firstOrNull()?.id.orEmpty() }
                    posters.clear()
                    posters.addAll(home.items)
                    page = 1
                    hasMore = home.items.size >= 12
                    bindStatus(status, loading = false, message = if (posters.isEmpty()) getString(R.string.mobile_empty) else null)
                    bannerAdapter.submit(home.items.take(8))
                    renderChips()
                    renderGrid()
                }
                .onFailure { err ->
                    bindStatus(status, loading = false, message = err.message ?: getString(R.string.mobile_retry)) {
                        loadHome(force = true)
                    }
                }
            refresh.isRefreshing = false
            loadHistory()
        }
    }

    private fun renderChips() {
        chips.removeAllViews()
        tabs.forEach { tab ->
            val chip = Chip(requireContext()).apply {
                setChipStyle()
                text = tab.name
                isCheckable = true
                isChecked = tab.id == activeTab
                setOnClickListener { switchCategory(tab.id) }
            }
            chips.addView(chip)
        }
    }

    private fun Chip.setChipStyle() {
        setChipBackgroundColorResource(R.color.mobile_chip_bg)
        setTextColor(resources.getColorStateList(R.color.mobile_chip_text, requireContext().theme))
        chipStrokeWidth = 0f
        isCheckedIconVisible = false
    }

    private fun switchCategory(tabId: String) {
        if (tabId == activeTab && posters.isNotEmpty()) return
        activeTab = tabId
        viewLifecycleOwner.lifecycleScope.launch {
            bindStatus(status, loading = true)
            runCatching { host.services.api.doubanCategory(tabId, 1) }
                .onSuccess { list ->
                    posters.clear()
                    posters.addAll(list)
                    page = 1
                    hasMore = list.size >= 12
                    bindStatus(status, loading = false, message = if (posters.isEmpty()) getString(R.string.mobile_empty) else null)
                    renderGrid()
                }
                .onFailure { err ->
                    bindStatus(status, loading = false, message = err.message ?: getString(R.string.mobile_retry)) {
                        switchCategory(tabId)
                    }
                }
        }
    }

    private fun loadMore() {
        if (loadingMore || !hasMore || activeTab.isBlank()) return
        loadingMore = true
        viewLifecycleOwner.lifecycleScope.launch {
            val next = page + 1
            runCatching { host.services.api.doubanCategory(activeTab, next) }
                .onSuccess { list ->
                    if (list.isEmpty()) {
                        hasMore = false
                    } else {
                        page = next
                        val seen = posters.map { it.id }.toMutableSet()
                        list.forEach { if (seen.add(it.id)) posters.add(it) }
                        hasMore = list.size >= 12
                        renderGrid()
                    }
                }
            loadingMore = false
        }
    }

    private fun renderGrid() {
        posterAdapter.submit(
            posters.map {
                PosterCard(
                    id = it.id,
                    title = it.title,
                    posterUrl = it.posterUrl,
                    rating = it.rating,
                    payload = it
                )
            }
        )
    }

    private fun loadHistory() {
        viewLifecycleOwner.lifecycleScope.launch {
            val loggedIn = runCatching { host.services.api.me() }.getOrNull()?.authenticated == true
            if (!loggedIn) {
                continueSection.visibility = View.GONE
                return@launch
            }
            val list = runCatching { host.services.api.listHistory() }.getOrNull().orEmpty().take(12)
            continueSection.visibility = if (list.isEmpty()) View.GONE else View.VISIBLE
            continueAdapter.submit(list)
        }
    }

    private fun openSearch(item: DoubanItem) {
        host.openSearch(item.title)
    }

    private fun resume(item: com.mooncast.app.api.WatchHistoryItem) {
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { resumeHistory(requireContext(), host.services.api, item) }
                .onFailure { requireContext().toast(it.message ?: "续播失败") }
        }
    }
}
