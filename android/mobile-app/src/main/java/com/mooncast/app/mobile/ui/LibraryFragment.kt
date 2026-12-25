package com.mooncast.app.mobile.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.GridLayoutManager
import androidx.recyclerview.widget.RecyclerView
import androidx.swiperefreshlayout.widget.SwipeRefreshLayout
import com.google.android.material.chip.ChipGroup
import com.google.android.material.textfield.TextInputEditText
import com.mooncast.app.R
import com.mooncast.app.api.ApiException
import com.mooncast.app.api.MediaItem
import com.mooncast.app.mobile.MobileHost
import com.mooncast.app.mobile.bindStatus
import com.mooncast.app.mobile.ui.adapter.GridSpacingDecoration
import com.mooncast.app.mobile.ui.adapter.PosterAdapter
import com.mooncast.app.mobile.ui.adapter.PosterCard
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 私人影库：全部 / 电影 / 剧集 / 追更 + 搜索框。 */
class LibraryFragment : Fragment() {

    private val host: MobileHost get() = requireActivity() as MobileHost

    private lateinit var refresh: SwipeRefreshLayout
    private lateinit var grid: RecyclerView
    private lateinit var status: View
    private lateinit var search: TextInputEditText
    private lateinit var chips: ChipGroup

    private val adapter = PosterAdapter { card ->
        val id = card.id.toLongOrNull() ?: return@PosterAdapter
        DetailActivity.start(requireContext(), id)
    }

    private var filter = "all"
    private var searchJob: Job? = null

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_library, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        refresh = view.findViewById(R.id.library_refresh)
        grid = view.findViewById(R.id.library_grid)
        status = view.findViewById(R.id.library_status)
        search = view.findViewById(R.id.library_search)
        chips = view.findViewById(R.id.library_chips)

        refresh.setColorSchemeResources(R.color.mobile_accent)
        refresh.setOnRefreshListener { load() }

        val gap = resources.getDimensionPixelSize(R.dimen.mobile_grid_gap)
        grid.layoutManager = GridLayoutManager(requireContext(), 3)
        grid.adapter = adapter
        grid.addItemDecoration(GridSpacingDecoration(3, gap))

        chips.setOnCheckedStateChangeListener { _, checked ->
            val id = checked.firstOrNull() ?: return@setOnCheckedStateChangeListener
            // 后端 type 仅 all/movie/tv；追更先拉全部再按剧集筛选
            filter = when (id) {
                R.id.chip_movie -> "movie"
                R.id.chip_tv -> "tv"
                R.id.chip_track -> "track"
                else -> "all"
            }
            load()
        }

        search.setOnEditorActionListener { _, action, _ ->
            if (action == EditorInfo.IME_ACTION_SEARCH) {
                load()
                true
            } else false
        }
        search.addTextChangedListener(SimpleTextWatcher {
            searchJob?.cancel()
            searchJob = viewLifecycleOwner.lifecycleScope.launch {
                delay(350)
                load()
            }
        })
    }

    override fun onResume() {
        super.onResume()
        load()
    }

    private fun load() {
        viewLifecycleOwner.lifecycleScope.launch {
            bindStatus(status, loading = true)
            val q = search.text?.toString()?.trim().orEmpty()
            val type = if (filter == "track") "all" else filter
            val result = runCatching { host.services.api.listLibrary(type, q) }
            result.onSuccess { list ->
                val shown = if (filter == "track") list.filter { it.mediaType == "tv" } else list
                bindStatus(
                    status,
                    loading = false,
                    message = if (shown.isEmpty()) getString(R.string.mobile_empty) else null
                )
                adapter.submit(shown.map { it.toCard() })
            }.onFailure { err ->
                val loginRequired = err is ApiException && err.statusCode == 401
                val msg = when {
                    loginRequired -> getString(R.string.mobile_login_required)
                    else -> err.message ?: getString(R.string.mobile_retry)
                }
                bindStatus(status, loading = false, message = msg) {
                    if (loginRequired) host.openMine() else load()
                }
                adapter.submit(emptyList())
            }
            refresh.isRefreshing = false
        }
    }

    private fun MediaItem.toCard() = PosterCard(
        id = id.toString(),
        title = title,
        posterUrl = posterPath,
        rating = rating,
        payload = this
    )
}

/** 轻量文字监听，避免引入额外依赖。 */
internal class SimpleTextWatcher(private val onChanged: (String) -> Unit) : android.text.TextWatcher {
    override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
    override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = Unit
    override fun afterTextChanged(s: android.text.Editable?) {
        onChanged(s?.toString().orEmpty())
    }
}
